package handlers

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/go-rod/rod"
	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/douyinlife"
	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

type lifeLoginSession struct {
	ID        int64
	TenantID  int64
	UserID    int64
	GroupID   string
	Page      *rod.Page
	Release   func()
	Status    string
	ExpiresAt time.Time
	Cancel    func()
	active    int
	closed    bool
}

type DouyinLifeHandler struct {
	Svc      *douyinlife.Service
	mu       sync.Mutex
	sessions map[string]*lifeLoginSession
}

type lifeBindingInput struct {
	OverviewURL string `json:"overview_url"`
	GroupID     string `json:"group_id"`
}

func (h *DouyinLifeHandler) requestedGroup(ctx context.Context, tenantID int64, req lifeBindingInput) (string, int, string) {
	if req.OverviewURL != "" || req.GroupID != "" {
		return "", http.StatusBadRequest, "商家主体由官方页面识别，请勿提交 overview_url 或 group_id"
	}
	b, err := h.Svc.GetBinding(ctx, tenantID)
	if err != nil && !errors.Is(err, douyinlife.ErrNotBound) {
		return "", http.StatusInternalServerError, "读取绑定失败"
	}
	if b != nil {
		return b.GroupID, 0, ""
	}
	return "", 0, "" // First login discovers the company inside the official page.
}

func (h *DouyinLifeHandler) requireAdmin(c *gin.Context) bool {
	if jwt.Role(middleware.MustClaims(c).Role) == jwt.RoleOrgAdmin {
		return true
	}
	c.JSON(http.StatusForbidden, gin.H{"code": "read_only_member", "error": "仅企业管理员可绑定抖音来客"})
	return false
}

func (h *DouyinLifeHandler) Binding(c *gin.Context) {
	b, err := h.Svc.PublicBinding(c.Request.Context(), middleware.MustClaims(c).TenantID)
	if errors.Is(err, douyinlife.ErrNotBound) {
		c.JSON(http.StatusOK, gin.H{"binding": nil})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取绑定失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"binding": b})
}

func (h *DouyinLifeHandler) CookieImport(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	var req struct {
		lifeBindingInput
		CookieText string `json:"cookie_text"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	cl := middleware.MustClaims(c)
	groupID, status, problem := h.requestedGroup(c.Request.Context(), cl.TenantID, req.lifeBindingInput)
	if status != 0 {
		c.JSON(status, gin.H{"error": problem})
		return
	}
	if len(req.CookieText) > 512*1024 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Cookie 内容过大"})
		return
	}
	bundle, err := platform.ParseCookieInputForPlatform([]byte(req.CookieText), "https://life.douyin.com")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Cookie 格式无效"})
		return
	}
	if groupID == "" {
		groupID, err = h.Svc.DiscoverGroupID(c.Request.Context(), cl.TenantID, bundle)
		if err != nil {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "merchant_discovery_unavailable", "error": "无法从官方登录态识别当前商家，请在官方页面登录并选择公司后再试"})
			return
		}
	}
	// A pasted cookie must prove that this exact group can render its official
	// overview. Parsing a session-looking token is never sufficient.
	_, bundle, err = h.Svc.ValidateCredential(c.Request.Context(), cl.TenantID, groupID, bundle)
	if err != nil {
		if errors.Is(err, douyinlife.ErrAccessDenied) {
			c.JSON(http.StatusForbidden, gin.H{"code": "merchant_forbidden", "error": err.Error()})
			return
		}
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "login_validation_failed", "error": "Cookie 无法访问该商家主体的来客概览"})
		return
	}
	if err = h.Svc.SaveVerified(c.Request.Context(), cl.TenantID, groupID, "", bundle); err != nil {
		if errors.Is(err, douyinlife.ErrGroupConflict) {
			c.JSON(http.StatusConflict, gin.H{"code": "group_conflict", "error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存绑定失败"})
		return
	}
	h.Binding(c)
}

func newLifeSessionID() (int64, error) {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return 0, err
	}
	id := int64(binary.BigEndian.Uint64(raw) & 0x001fffffffffffff)
	if id == 0 {
		return newLifeSessionID()
	}
	return id, nil
}

func (h *DouyinLifeHandler) sessionResponse(s *lifeLoginSession) gin.H {
	h.mu.Lock()
	status := s.Status
	h.mu.Unlock()
	return gin.H{"id": s.ID, "status": status, "network_route": gin.H{"mode": "direct", "proxy": nil},
		"viewer_url": "/api/v1/portal/douyin-life/login-sessions/" + strconv.FormatInt(s.ID, 10) + "/viewer"}
}

func (h *DouyinLifeHandler) CreateLoginSession(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	var req lifeBindingInput
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	cl := middleware.MustClaims(c)
	groupID, status, problem := h.requestedGroup(c.Request.Context(), cl.TenantID, req)
	if status != 0 {
		c.JSON(status, gin.H{"error": problem})
		return
	}
	id, err := newLifeSessionID()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建登录会话失败"})
		return
	}
	page, release, err := h.Svc.NewPage(cl.TenantID, []byte(strconv.FormatInt(id, 10)), "login")
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "远程浏览器暂不可用"})
		return
	}
	entryURL := douyinlife.OfficialEntryURL()
	if groupID != "" {
		entryURL = douyinlife.HomeURL(groupID)
	}
	if err = page.Timeout(30 * time.Second).Navigate(entryURL); err != nil && !douyinlife.LifePageAvailable(page) {
		release()
		c.JSON(http.StatusBadGateway, gin.H{"error": "无法打开抖音来客登录页"})
		return
	}
	s := &lifeLoginSession{ID: id, TenantID: cl.TenantID, UserID: cl.UserID, GroupID: groupID, Page: page, Release: release, Status: "pending", ExpiresAt: time.Now().Add(15 * time.Minute)}
	h.mu.Lock()
	if h.sessions == nil {
		h.sessions = map[string]*lifeLoginSession{}
	}
	h.sessions[strconv.FormatInt(id, 10)] = s
	h.mu.Unlock()
	time.AfterFunc(15*time.Minute, func() { h.closeSession(strconv.FormatInt(id, 10)) })
	c.JSON(http.StatusOK, h.sessionResponse(s))
}

func (h *DouyinLifeHandler) getSession(c *gin.Context) (*lifeLoginSession, bool) {
	cl := middleware.MustClaims(c)
	h.mu.Lock()
	s := h.sessions[c.Param("id")]
	if s == nil || s.closed || s.TenantID != cl.TenantID || s.UserID != cl.UserID || time.Now().After(s.ExpiresAt) {
		h.mu.Unlock()
		c.JSON(http.StatusNotFound, gin.H{"error": "登录会话不存在或已过期"})
		return nil, false
	}
	s.active++
	h.mu.Unlock()
	return s, true
}

func (h *DouyinLifeHandler) finishSession(s *lifeLoginSession) {
	h.mu.Lock()
	s.active--
	release := s.closed && s.active == 0
	h.mu.Unlock()
	if release {
		s.Release()
	}
}

func (h *DouyinLifeHandler) GetLoginSession(c *gin.Context) {
	s, ok := h.getSession(c)
	if !ok {
		return
	}
	defer h.finishSession(s)
	c.JSON(http.StatusOK, h.sessionResponse(s))
}

func (h *DouyinLifeHandler) ConfirmLoginSession(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	s, ok := h.getSession(c)
	if !ok {
		return
	}
	defer h.finishSession(s)
	h.mu.Lock()
	success := s.Status == "success"
	h.mu.Unlock()
	if success {
		c.JSON(http.StatusOK, h.sessionResponse(s))
		return
	}
	bundle, err := douyinlife.CollectBundle(s.Page)
	if err != nil || len(bundle.Cookies) == 0 {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "login_validation_failed", "error": "尚未检测到来客登录态"})
		return
	}
	groupID := s.GroupID
	if groupID == "" {
		groupID, err = douyinlife.CurrentOfficialGroupID(s.Page)
		if err != nil {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "merchant_discovery_unavailable", "error": "请先在抖音来客官方页面登录并选择要绑定的公司"})
			return
		}
	}
	_, bundle, err = h.Svc.ValidateCredential(c.Request.Context(), s.TenantID, groupID, bundle)
	if err != nil {
		if errors.Is(err, douyinlife.ErrAccessDenied) {
			c.JSON(http.StatusForbidden, gin.H{"code": "merchant_forbidden", "error": err.Error()})
			return
		}
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "login_validation_failed", "error": "尚未验证该商家主体的来客概览访问权限"})
		return
	}
	if err = h.Svc.SaveVerified(c.Request.Context(), s.TenantID, groupID, "", bundle); err != nil {
		if errors.Is(err, douyinlife.ErrGroupConflict) {
			c.JSON(http.StatusConflict, gin.H{"code": "group_conflict", "error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存登录态失败"})
		return
	}
	h.mu.Lock()
	s.Status = "success"
	s.GroupID = groupID
	h.mu.Unlock()
	c.JSON(http.StatusOK, h.sessionResponse(s))
}

func (h *DouyinLifeHandler) closeSession(id string) {
	h.mu.Lock()
	s := h.sessions[id]
	delete(h.sessions, id)
	var cancel func()
	var release func()
	if s != nil {
		s.closed = true
		cancel = s.Cancel
		if s.active == 0 {
			release = s.Release
		}
	}
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if release != nil {
		release()
	}
}

func (h *DouyinLifeHandler) CancelLoginSession(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	s, ok := h.getSession(c)
	if !ok {
		return
	}
	defer h.finishSession(s)
	h.closeSession(strconv.FormatInt(s.ID, 10))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *DouyinLifeHandler) ViewerWS(c *gin.Context) {
	if !h.requireAdmin(c) {
		return
	}
	s, ok := h.getSession(c)
	if !ok {
		return
	}
	defer h.finishSession(s)
	h.mu.Lock()
	pending := s.Status == "pending"
	h.mu.Unlock()
	if !pending {
		c.JSON(http.StatusConflict, gin.H{"error": "登录会话已结束"})
		return
	}
	conn, err := viewerWSUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(c.Request.Context())
	h.mu.Lock()
	if s.closed {
		h.mu.Unlock()
		cancel()
		return
	}
	s.Cancel = cancel
	h.mu.Unlock()
	defer cancel()
	_, _ = prober.RunViewer(ctx, s.Page, conn, prober.ViewerOpts{}, zap.NewNop())
}

func (h *DouyinLifeHandler) Overview(c *gin.Context) {
	cl := middleware.MustClaims(c)
	start, end := strings.TrimSpace(c.Query("start_date")), strings.TrimSpace(c.Query("end_date"))
	if start == "" || end == "" {
		now := time.Now().In(time.FixedZone("Asia/Shanghai", 8*3600))
		start = now.AddDate(0, 0, -7).Format("2006-01-02")
		end = now.AddDate(0, 0, -1).Format("2006-01-02")
	}
	sd, se := time.Parse("2006-01-02", start)
	ed, ee := time.Parse("2006-01-02", end)
	if se != nil || ee != nil || ed.Before(sd) || ed.Sub(sd) > 90*24*time.Hour {
		c.JSON(http.StatusBadRequest, gin.H{"error": "日期范围无效或超过 90 天"})
		return
	}
	out, err := h.Svc.ReadOverview(c.Request.Context(), cl.TenantID, start, end, strings.TrimSpace(c.Query("account_id")))
	if errors.Is(err, douyinlife.ErrNotBound) {
		c.JSON(http.StatusNotFound, gin.H{"code": "not_bound", "error": "尚未绑定抖音来客"})
		return
	}
	if errors.Is(err, douyinlife.ErrLoginRequired) {
		c.JSON(http.StatusUnauthorized, gin.H{"code": "login_expired", "error": "抖音来客登录态已过期，请重新登录"})
		return
	}
	if errors.Is(err, douyinlife.ErrAccessDenied) {
		c.JSON(http.StatusForbidden, gin.H{"code": "merchant_forbidden", "error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询概览失败"})
		return
	}
	c.JSON(http.StatusOK, out)
}
