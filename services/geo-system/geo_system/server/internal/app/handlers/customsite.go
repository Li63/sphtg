// customsite.go 自定义站点 portal handlers(铺矩阵·自定义站点,迁移 0169)。
package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/customsite"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// CustomSiteHandler 自定义站点 portal handler。
type CustomSiteHandler struct {
	Svc     *customsite.Service
	Tenants *tenant.Service
}

// gate 逐请求门控:企业未开通自定义站点 → 403(服务层 EnsureEnabled 另有兜底)。
func (h *CustomSiteHandler) gate(c *gin.Context) (int64, bool) {
	cl := middleware.MustClaims(c)
	o, err := h.Tenants.Get(cl.TenantID)
	if err != nil || o == nil || o.CustomSiteEnabled != 1 {
		c.JSON(http.StatusForbidden, gin.H{"error": "企业未开通自定义站点发布", "code": "custom_site_disabled"})
		return 0, false
	}
	return cl.TenantID, true
}

// List GET /api/v1/portal/customsite/sites
func (h *CustomSiteHandler) List(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	rows, err := h.Svc.List(tid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	platform, err := h.Svc.Platform(tid)
	if err != nil {
		c.JSON(500, gin.H{"error": "加载站群偏好失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "cluster": platform})
}

func (h *CustomSiteHandler) ClusterChoices(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	choices, err := h.Svc.PlatformSites(c.Request.Context(), tid)
	if err != nil {
		c.JSON(502, gin.H{"error": "站群目录暂时不可用"})
		return
	}
	c.JSON(200, gin.H{"choices": choices})
}

func (h *CustomSiteHandler) ClusterPreferences(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	var req struct {
		CategoryID int64    `json:"category_id"`
		Sites      []string `json:"sites"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "偏好格式无效"})
		return
	}
	if err := h.Svc.SetPreference(c.Request.Context(), tid, req.CategoryID, req.Sites); err != nil {
		c.JSON(400, gin.H{"error": "保存失败，请确认分类和优先站点有效"})
		return
	}
	c.JSON(200, gin.H{"ok": true})
}

// siteSaveReq 建/改站点请求体(凭据传明文,服务端加密;改站点留空=不改)。
type siteSaveReq struct {
	ID            int64  `json:"id"`
	Name          string `json:"name" binding:"required"`
	HomeURL       string `json:"home_url"`
	SiteType      string `json:"site_type" binding:"required"`
	PublishStatus string `json:"publish_status"`
	ImageMode     string `json:"image_mode"`
	DailyLimit    int    `json:"daily_limit"`
	Enabled       *int8  `json:"enabled"`

	WPBaseURL     string `json:"wp_base_url"`
	WPUsername    string `json:"wp_username"`
	WPAppPassword string `json:"wp_app_password"`
	WPCategoryID  int64  `json:"wp_category_id"`
	WPTags        string `json:"wp_tags"`

	ClusterEnvironment string          `json:"cluster_environment"`
	ClusterSites       []string        `json:"cluster_sites"`
	WHURL              string          `json:"wh_url"`
	WHSecret           string          `json:"wh_secret"`
	WHFormat           string          `json:"wh_format"`
	WHHeaders          json.RawMessage `json:"wh_headers"`
	WHTimeoutSec       int             `json:"wh_timeout_sec"`

	CMSCategoryID   string `json:"cms_category_id"`
	CMSCategoryName string `json:"cms_category_name"`
}

// Save POST /api/v1/portal/customsite/sites(建) / PUT /api/v1/portal/customsite/sites/:id(改)
func (h *CustomSiteHandler) Save(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	var req siteSaveReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if idStr := c.Param("id"); idStr != "" {
		req.ID, _ = strconv.ParseInt(idStr, 10, 64)
	}
	// 缺省值前端一般会带;这里兜底,避免老客户端缺字段落进非法值分支。
	if req.PublishStatus == "" {
		req.PublishStatus = "publish"
	}
	if req.ImageMode == "" {
		req.ImageMode = "upload"
	}
	site, err := h.Svc.Save(customsite.SaveInput{
		ID: req.ID, TenantID: tid, UserID: cl.UserID,
		Name: req.Name, HomeURL: req.HomeURL, SiteType: req.SiteType,
		PublishStatus: req.PublishStatus, ImageMode: req.ImageMode,
		DailyLimit: req.DailyLimit, Enabled: req.Enabled,
		WPBaseURL: req.WPBaseURL, WPUsername: req.WPUsername, WPAppPassword: req.WPAppPassword,
		WPCategoryID: req.WPCategoryID, WPTags: req.WPTags,
		ClusterEnvironment: req.ClusterEnvironment, ClusterSites: req.ClusterSites,
		WHURL: req.WHURL, WHSecret: req.WHSecret, WHFormat: req.WHFormat,
		WHHeaders: req.WHHeaders, WHTimeoutSec: req.WHTimeoutSec,
		CMSCategoryID: req.CMSCategoryID, CMSCategoryName: req.CMSCategoryName,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, site)
}

// Delete DELETE /api/v1/portal/customsite/sites/:id
func (h *CustomSiteHandler) Delete(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(tid, id); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, customsite.ErrNotFound) {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetEnabled PATCH /api/v1/portal/customsite/sites/:id/enabled  body {enabled:0|1}
func (h *CustomSiteHandler) SetEnabled(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SetEnabled(tid, id, req.Enabled); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Test POST /api/v1/portal/customsite/sites/:id/test — 测试连接(WP=验证凭据+拉分类;webhook=签名 ping)。
func (h *CustomSiteHandler) Test(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	res, err := h.Svc.TestConnection(c.Request.Context(), tid, id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

// TestPublish POST /api/v1/portal/customsite/sites/:id/test-publish — 发一篇测试稿(WP 强制存草稿)。
func (h *CustomSiteHandler) TestPublish(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	res, err := h.Svc.TestPublish(c.Request.Context(), tid, id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

// Plugin GET /api/v1/portal/customsite/sites/:id/plugin — 下载 CMS 接入插件
// (pbootcms/eyoucms;内容注入该站点已保存的通信密钥,故必须登录且站点归属本企业)。
func (h *CustomSiteHandler) Plugin(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	name, content, err := h.Svc.PluginFile(tid, id)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, customsite.ErrNotFound) {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.Header("Content-Disposition", `attachment; filename="`+name+`"`)
	c.Data(http.StatusOK, "application/octet-stream", content)
}

// Dispatch POST /api/v1/portal/customsite/dispatch  body {article_id|article_ids[], site_ids[]}
// 选文发布到一组站点:建 pending 发布记录(免审免费),对账循环异步 HTTP 直发。
func (h *CustomSiteHandler) Dispatch(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	var req struct {
		ArticleID  int64    `json:"article_id"`
		ArticleIDs *[]int64 `json:"article_ids"`
		SiteIDs    []int64  `json:"site_ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.ArticleID <= 0 && (req.ArticleIDs == nil || len(*req.ArticleIDs) == 0) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "article_id 与 article_ids 至少提供一项"})
		return
	}

	// 未传 article_ids 时继续调用旧单篇方法,保持原有错误与响应语义。
	if req.ArticleIDs == nil {
		res, err := h.Svc.Dispatch(customsite.DispatchInput{
			TenantID: tid, UserID: cl.UserID, ArticleID: req.ArticleID, SiteIDs: req.SiteIDs,
		})
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, res)
		return
	}

	articleIDs := make([]int64, 0, len(*req.ArticleIDs)+1)
	articleIDs = append(articleIDs, *req.ArticleIDs...)
	if req.ArticleID > 0 {
		articleIDs = append(articleIDs, req.ArticleID)
	}
	articleIDs = dedupPositiveIDs(articleIDs)
	if len(articleIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "article_id 与 article_ids 至少提供一项"})
		return
	}
	res, err := h.Svc.BatchDispatch(customsite.BatchDispatchInput{
		TenantID: tid, UserID: cl.UserID, ArticleIDs: articleIDs, SiteIDs: req.SiteIDs,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

func dedupPositiveIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// ArticleLinks fetches existing results only. It never submits an article.
func (h *CustomSiteHandler) ArticleLinks(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	values := strings.Split(c.Query("article_ids"), ",")
	if len(values) > 200 {
		c.JSON(400, gin.H{"error": "每次最多查询 200 篇文章"})
		return
	}
	ids := make([]int64, 0, len(values))
	for _, raw := range values {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(400, gin.H{"error": "文章编号无效"})
			return
		}
		ids = append(ids, id)
	}
	items, err := h.Svc.ArticleLinks(tid, ids)
	if err != nil {
		c.JSON(500, gin.H{"error": "读取网站发布链接失败"})
		return
	}
	c.JSON(200, gin.H{"items": items})
}

// ListRecords GET /api/v1/portal/customsite/records — 自定义站点发布记录(独立于 selfmedia 列表)。
func (h *CustomSiteHandler) ListRecords(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	siteID, _ := strconv.ParseInt(c.Query("site_id"), 10, 64)
	articleID, _ := strconv.ParseInt(c.Query("article_id"), 10, 64)
	rows, total, err := h.Svc.ListRecords(customsite.ListRecordsOpts{
		TenantID:  tid,
		SiteID:    siteID,
		Status:    c.Query("status"),
		ArticleID: articleID,
		Page:      atoiDefault(c.Query("page"), 1),
		PageSize:  atoiDefault(c.Query("page_size"), 20),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// RetryRecord POST /api/v1/portal/customsite/records/:id/retry — 失败记录重置为 pending 重发。
func (h *CustomSiteHandler) RetryRecord(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.RetryRecord(tid, id); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, customsite.ErrNotFound) {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
