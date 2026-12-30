// handlers/selfmedia.go 自媒体发文 portal 入口(铺矩阵·自媒体账号管理)。
//
// 路由(全部挂 portalG,已过 Auth + TenantGate;每个 handler 再按 selfmedia_enabled 门控):
//
//	GET    /portal/selfmedia/platforms                 平台规则列表(封面是否必须/标题长度等)
//	GET    /portal/selfmedia/accounts                  本企业自媒体账号列表
//	DELETE /portal/selfmedia/accounts/:id              删除账号
//	POST   /portal/selfmedia/accounts/:id/check        活性检测
//	PUT    /portal/selfmedia/accounts/:id/daily-limit  设置每日发布上限(企业自设)
//	PUT    /portal/selfmedia/accounts/:id/publish-config 设置账号发布参数(敏感字段加密)
//	GET    /portal/selfmedia/accounts/:id/config-options 读取平台动态分类选项
//	POST   /portal/selfmedia/accounts/:id/dry-run        真站填表但不提交
//	POST   /portal/selfmedia/login-sessions            发起交互式登录(开浏览器)
//	GET    /portal/selfmedia/login-sessions/:id        轮询登录会话状态
//	POST   /portal/selfmedia/login-sessions/:id/confirm 用户「我已完成登录」
//	DELETE /portal/selfmedia/login-sessions/:id        取消登录
//	GET    /portal/selfmedia/login-sessions/:id/viewer  实时浏览器 WS(用户自助登录)
//	POST   /portal/selfmedia/dispatch                   选文发布到一组账号(免审,留记录)
//	GET    /portal/selfmedia/settings                   读发布设置(文章去重模式)
//	PUT    /portal/selfmedia/settings                   改发布设置(客户自助)
//	GET    /portal/selfmedia/records                    发布记录列表 + 实时状态
//	POST   /portal/selfmedia/records/cancel-pending      批量停止排队中的发布任务
//	POST   /portal/selfmedia/records/batch-delete        多选批量删除/中断(排队中/发布中/失败)
//	GET    /portal/selfmedia/records/:id                单条记录详情(含步骤流水)
//	POST   /portal/selfmedia/records/:id/retry          失败重试
//	DELETE /portal/selfmedia/records/:id                删除排队中 / 发布中(中断) / 失败的记录
//	GET    /portal/selfmedia/records/:id/viewer         实时发文画面 WS
package handlers

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	"github.com/yuanxujie/geo-system/internal/domain/imagejob"
	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/infra/captcha"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// SelfMediaHandler 自媒体发文 portal handler。
type SelfMediaHandler struct {
	Svc      *selfmedia.Service
	Tenants  *tenant.Service
	Articles *article.Service
	ImageJob *imagejob.Service // 发布前「配图就绪」硬门禁(R13);可 nil
	// 浏览器引擎路由(纯新增):engine=python 时登录 viewer 反代到 geo-pybrowser。
	// 均为 nil 时恒走 go(行为不变)。
	PyResolver *browserengine.Resolver
	PySup      *pybrowser.Supervisor
	// DebugBundleRoot = cfg.Storage.Root(= Python 落盘调试包的相对路径基准)。空 = 下载端点不可用。
	// 新调试包仅含脱敏元数据；历史包可能含旧版敏感登录态，因此统一只放在
	// <root>/selfmedia_debug 下，并仅允许超管代入经 DownloadDebugBundle 取用。
	DebugBundleRoot string
	// CaptchaVendor 返回当前生效的打码 vendor(读【系统设置】,超管后台可运行时改;nil=未启用/未配 token)。
	// 供内部端点 CaptchaSolve 调用:返回 nil 时该端点返 503,Python 执行器遇码回落人工兜底。
	CaptchaVendor func() captcha.Vendor
}

// AdminConfirmUnknownReceipt records a super-admin's exact, read-only
// confirmation that a platform received one previously unknown submission.
// It cannot create or retry a platform submission.
func (h *SelfMediaHandler) AdminConfirmUnknownReceipt(c *gin.Context) {
	recordID, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || recordID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的发文记录 ID"})
		return
	}
	var request struct {
		TenantID                    int64  `json:"tenant_id"`
		ArticleID                   int64  `json:"article_id"`
		AccountID                   int64  `json:"account_id"`
		PlatformCode                string `json:"platform_code"`
		EvidenceSource              string `json:"evidence_source"`
		ExactAccountArticleVerified bool   `json:"exact_account_article_verified"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提供准确的企业、文章、账号和平台核验信息"})
		return
	}
	clientIP := c.ClientIP()
	if len(clientIP) > 45 {
		clientIP = ""
	}
	userAgent := c.Request.UserAgent()
	if len(userAgent) > 500 {
		userAgent = userAgent[:500]
	}
	err = h.Svc.ConfirmUnknownReceiptManually(selfmedia.ManualReceiptConfirmation{
		TenantID: request.TenantID, RecordID: recordID,
		ArticleID: request.ArticleID, AccountID: request.AccountID,
		PlatformCode: request.PlatformCode, EvidenceSource: request.EvidenceSource,
		ExactAccountArticleVerified: request.ExactAccountArticleVerified,
		AdminUserID:                 middleware.MustClaims(c).UserID,
		ClientIP:                    clientIP, UserAgent: userAgent,
	})
	if err != nil {
		switch {
		case errors.Is(err, selfmedia.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "发文记录不存在"})
		case errors.Is(err, selfmedia.ErrUnknownVerificationRejected):
			c.JSON(http.StatusConflict, gin.H{"error": "记录状态或人工核验信息不符合校正条件"})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "人工核验校正失败"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": recordID, "status": publish.StatusSuccess})
}

// AdminRevokeAutomaticVerification is restricted to the super-admin route
// group and retains the final-submit evidence that blocks another submission.
func (h *SelfMediaHandler) AdminRevokeAutomaticVerification(c *gin.Context) {
	recordID, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || recordID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的发文记录 ID"})
		return
	}
	var request struct {
		TenantID int64  `json:"tenant_id"`
		Reason   string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提供企业和撤销原因"})
		return
	}
	clientIP := c.ClientIP()
	if len(clientIP) > 45 {
		clientIP = ""
	}
	userAgent := c.Request.UserAgent()
	if len(userAgent) > 500 {
		userAgent = userAgent[:500]
	}
	err = h.Svc.RevokeAutomaticVerification(request.TenantID, recordID,
		middleware.MustClaims(c).UserID, request.Reason, clientIP, userAgent)
	if err != nil {
		switch {
		case errors.Is(err, selfmedia.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "发文记录不存在"})
		case errors.Is(err, selfmedia.ErrUnknownVerificationRejected):
			c.JSON(http.StatusConflict, gin.H{"error": "记录状态或撤销原因不符合校正条件"})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "撤销自动核验失败"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": recordID, "status": publish.StatusFailed})
}

// AdminClearOrphanAccountGuard releases one fail-closed browser guard only
// after a super-admin explicitly confirms the former executor is stopped. The
// route is registered exclusively under /api/v1/admin; this handler must never
// be exposed through tenant or desktop route groups.
func (h *SelfMediaHandler) AdminListOrphanAccountGuards(c *gin.Context) {
	guards, err := h.Svc.ListOrphanAccountGuards()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取账号保护状态失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": guards})
}

func (h *SelfMediaHandler) AdminClearOrphanAccountGuard(c *gin.Context) {
	sessionID, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || sessionID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的保护会话 ID"})
		return
	}
	var request struct {
		TenantID                 int64 `json:"tenant_id"`
		AccountID                int64 `json:"account_id"`
		OldBrowserProcessStopped bool  `json:"old_browser_process_stopped"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提供企业、账号和旧浏览器已停止确认"})
		return
	}
	claims := middleware.MustClaims(c)
	guard, err := h.Svc.ClearOrphanAccountGuard(
		request.TenantID, request.AccountID, sessionID, claims.UserID,
		request.OldBrowserProcessStopped,
	)
	if err != nil {
		switch {
		case errors.Is(err, selfmedia.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "账号保护会话不存在"})
		case errors.Is(err, selfmedia.ErrOrphanGuardConfirmationRequired):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		case errors.Is(err, selfmedia.ErrOrphanGuardNotClearable):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "解除账号保护失败"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"id": guard.ID, "tenant_id": guard.TenantID, "account_id": guard.TargetAccountID,
		"platform_code": guard.PlatformCode, "status": guard.Status, "cleared": true,
	})
}

// gate 逐请求门控:企业未开通自媒体发文 → 403。WS 与普通接口都先过这关。
func (h *SelfMediaHandler) gate(c *gin.Context) (int64, bool) {
	cl := middleware.MustClaims(c)
	o, err := h.Tenants.Get(cl.TenantID)
	if err != nil || o == nil || o.SelfmediaEnabled != 1 {
		c.JSON(http.StatusForbidden, gin.H{"error": "企业未开通自媒体发文", "code": "selfmedia_disabled"})
		return 0, false
	}
	return cl.TenantID, true
}

// ── 平台规则 ──

func (h *SelfMediaHandler) ListPlatforms(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	policy, ok := readOnlinePolicy(c, h.Svc, tid)
	if !ok {
		return
	}
	items := make([]gin.H, 0)
	for _, s := range h.Svc.Platforms() {
		acceptance, acceptanceErr := h.Svc.DesktopAcceptance(s.Code)
		availabilityReason := ""
		if acceptanceErr != nil {
			acceptance.Status = selfmedia.DesktopAcceptancePending
			availabilityReason = "桌面平台验收状态暂时无法读取"
		} else if acceptance.Status != selfmedia.DesktopAcceptanceAccepted {
			availabilityReason = "该平台尚未通过真实后台桌面验收"
		}
		items = append(items, gin.H{
			"code":                         s.Code,
			"name":                         s.Name,
			"enabled":                      s.Enabled,
			"login_enabled":                s.CanLogin(),
			"desktop_publish_enabled":      acceptanceErr == nil && acceptance.Status == selfmedia.DesktopAcceptanceAccepted,
			"desktop_capability":           acceptance.CodeAvailable,
			"desktop_acceptance_status":    acceptance.Status,
			"desktop_minimum_revision":     acceptance.MinimumExecutorRevision,
			"desktop_unavailable_reason":   availabilityReason,
			"cover_required":               s.CoverRequired,
			"require_inline_image":         s.RequireInlineImage,
			"title_min":                    s.TitleMin,
			"title_max":                    s.TitleMax,
			"content_min":                  s.ContentMin,
			"schedule_enabled":             s.ScheduleEnabled,
			"min_publish_interval_seconds": s.MinPublishIntervalSeconds,
			"max_schedule_days":            s.MaxScheduleDays,
			"note":                         s.Note,
			"account_config_fields":        s.AccountConfigFields,
			// 给前端「粘贴 Cookie」帮助面板展示该平台必需的 cookie 名(便于用户核对是否导全)。
			"required_cookie_names": s.RequiredCookieNames,
		})
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "online_publish_enabled": policy.Allowed, "online_publish_disabled_reason": policy.Reason})
}

func readOnlinePolicy(c *gin.Context, svc *selfmedia.Service, tenantID int64) (selfmedia.OnlinePublishPolicy, bool) {
	if svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "自媒体服务不可用"})
		return selfmedia.OnlinePublishPolicy{}, false
	}
	policy, err := svc.OnlinePublishPolicy(tenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取线上发布权限失败"})
		return policy, false
	}
	return policy, true
}

func allowSelfmediaChannel(c *gin.Context, svc *selfmedia.Service, tenantID int64, channel string) bool {
	channel = strings.TrimSpace(channel)
	if channel == publish.ExecutionDesktop {
		return true
	}
	if channel != "" && channel != publish.ExecutionOnline {
		c.JSON(http.StatusBadRequest, gin.H{"error": "自媒体执行渠道必须为 online 或 desktop"})
		return false
	}
	policy, ok := readOnlinePolicy(c, svc, tenantID)
	if !ok {
		return false
	}
	if !policy.Allowed {
		c.JSON(http.StatusForbidden, gin.H{"code": "online_publish_disabled", "error": policy.Reason})
	}
	return policy.Allowed
}

func writeOnlineDisabled(c *gin.Context, err error) bool {
	if !errors.Is(err, selfmedia.ErrOnlinePublishNotAllowed) {
		return false
	}
	c.JSON(http.StatusForbidden, gin.H{"code": "online_publish_disabled", "error": err.Error()})
	return true
}

// watchOnlineSessionRoute periodically re-verifies online proxy authorization
// while an interactive login/manual browser viewer stays connected.
func (h *SelfMediaHandler) watchOnlineSessionRoute(parent context.Context, tenantID, proxyID int64, onRevoked func()) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	go func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pid := proxyID
				if err := h.Svc.CheckOnlineRoute(tenantID, &pid); err != nil {
					if onRevoked != nil {
						onRevoked()
					}
					cancel()
					return
				}
			}
		}
	}()
	return ctx, cancel
}

// AddAccountByCookie 「粘贴 Cookie 文本」新增账号(交互式登录之外的第二种添加方式)。
func (h *SelfMediaHandler) AddAccountByCookie(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	var req struct {
		PlatformCode string `json:"platform_code"`
		CookieText   string `json:"cookie_text"`
		AccountName  string `json:"account_name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	id, err := h.Svc.AddAccountByCookie(tid, cl.UserID, req.PlatformCode, req.CookieText, req.AccountName)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ids, err := h.Svc.LoginAccountIDs(tid, id)
	if err != nil {
		// 保存已提交；读回失败不能误导用户再次粘贴并生成重复账号。
		ids = []int64{id}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "account_id": id, "account_ids": ids})
}

// ── 账号 ──

// accountWithProxy 账号行 + 该账号的出口代理展示(只读查询,未分配为 null)。
// 嵌入内联序列化:原有字段名不变,纯新增 proxy 字段,老前端零感知。
type accountWithProxy struct {
	platformaccount.Account
	Proxy *proxy.Display `json:"proxy,omitempty"`
}

func (h *SelfMediaHandler) ListAccounts(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	// 自媒体账号是企业共享的账号清单：成员可以查看本企业全部账号；
	// 重新登录、浏览器会话等涉及登录态的操作仍在各自 handler/service 中按创建人隔离。
	rows, err := h.Svc.ListAccountsForActor(tid, cl.UserID, true)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 每账号的出口代理 IP(脱敏只读;让企业知道"我的账号从哪个 IP 出去",与 metric my-proxy 对称)。
	proxies := h.Svc.AccountProxyDisplays(tid, rows)
	items := make([]accountWithProxy, len(rows))
	for i, r := range rows {
		items[i] = accountWithProxy{Account: r, Proxy: proxies[r.ID]}
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *SelfMediaHandler) DeleteAccount(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Svc.DeleteAccount(tid, id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *SelfMediaHandler) CheckAccountHealth(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	rep, err := h.Svc.CheckHealth(c.Request.Context(), tid, id)
	if writeOnlineDisabled(c, err) {
		return
	}
	resp := gin.H{"status": rep.Status, "note": rep.Note}
	if rep.Status == "" {
		resp["status"] = "unknown"
		if err != nil {
			resp["note"] = err.Error()
		}
	}
	c.JSON(http.StatusOK, resp)
}

// SetAccountDailyLimit 企业为自有自媒体账号设置「每日发布上限」(0=不限)。
func (h *SelfMediaHandler) SetAccountDailyLimit(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req struct {
		DailyPublishLimit int `json:"daily_publish_limit"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.DailyPublishLimit < 0 || req.DailyPublishLimit > 1000 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "每日上限需在 0~1000 之间(0=不限)"})
		return
	}
	if err := h.Svc.SetAccountDailyLimit(tid, id, req.DailyPublishLimit); err != nil {
		if errors.Is(err, selfmedia.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "账号不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "daily_publish_limit": req.DailyPublishLimit})
}

// SetAccountName 企业为自有自媒体账号设置自定义显示名(备注名),覆盖默认平台名/自动编号。
func (h *SelfMediaHandler) SetAccountName(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req struct {
		AccountName string `json:"account_name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	name := strings.TrimSpace(req.AccountName)
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "账号名不能为空"})
		return
	}
	if len([]rune(name)) > 120 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "账号名最长 120 个字"})
		return
	}
	if err := h.Svc.RenameAccount(tid, id, name); err != nil {
		switch {
		case errors.Is(err, selfmedia.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "账号不存在"})
		case errors.Is(err, selfmedia.ErrPlatformDisabled):
			c.JSON(http.StatusBadRequest, gin.H{"error": "该账号不是自媒体账号"})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "account_name": name})
}

// SetAccountPublishConfig 保存账号级发布参数。字段白名单及敏感标记来自 selfmedia.Spec；
// 电话、地址等 Sensitive 字段只落加密列，响应只返回 has_value。
func (h *SelfMediaHandler) SetAccountPublishConfig(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Config map[string]string `json:"config"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Config == nil {
		req.Config = map[string]string{}
	}
	result, err := h.Svc.UpdateAccountPublishConfig(c.Request.Context(), tid, id, req.Config)
	if err != nil {
		switch {
		case errors.Is(err, selfmedia.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "账号不存在"})
		case errors.Is(err, selfmedia.ErrPlatformDisabled):
			c.JSON(http.StatusBadRequest, gin.H{"error": "该账号不是自媒体账号"})
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":               true,
		"config":           result.Config,
		"sensitive_config": result.SensitiveConfig,
	})
}

var accountConfigOptionQueryKeys = map[string]struct{}{
	"field": {}, "city_code": {}, "category_code": {}, "zone_id": {}, "topic_id": {},
}

func accountConfigOptionsInputFromQuery(c *gin.Context) (selfmedia.AccountConfigOptionsInput, error) {
	for key, values := range c.Request.URL.Query() {
		if _, ok := accountConfigOptionQueryKeys[key]; !ok || len(values) != 1 {
			return selfmedia.AccountConfigOptionsInput{}, selfmedia.ErrConfigOptionsInvalid
		}
	}
	return selfmedia.AccountConfigOptionsInput{
		Field:        c.Query("field"),
		CityCode:     c.Query("city_code"),
		CategoryCode: c.Query("category_code"),
		ZoneID:       c.Query("zone_id"),
		TopicID:      c.Query("topic_id"),
	}, nil
}

// GetAccountConfigOptions 仅回传公开分类的 label/value。账号 Cookie/Storage 只在
// geo-server → pybrowser 内部请求中使用，不进入 portal JSON。
func (h *SelfMediaHandler) GetAccountConfigOptions(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	in, err := accountConfigOptionsInputFromQuery(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": selfmedia.ErrConfigOptionsInvalid.Error()})
		return
	}
	result, err := h.Svc.AccountConfigOptions(c.Request.Context(), tid, id, in)
	if writeOnlineDisabled(c, err) {
		return
	}
	if err != nil {
		switch {
		case errors.Is(err, selfmedia.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "账号不存在"})
		case errors.Is(err, selfmedia.ErrConfigOptionsInvalid), errors.Is(err, selfmedia.ErrConfigOptionsUnsupported):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		default:
			// 不把 pybrowser/平台的原始错误体透传到门户。
			c.JSON(http.StatusBadGateway, gin.H{"error": selfmedia.ErrConfigOptionsUnavailable.Error()})
		}
		return
	}
	c.JSON(http.StatusOK, result)
}

// DryRunAccountPublish 强制执行安全 dry-run：读取服务端已保存的加密账号配置，
// 填写真站表单并校验最终按钮，但不创建发布记录、不改变文章状态且不点击提交。
func (h *SelfMediaHandler) DryRunAccountPublish(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	accountID, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req struct {
		ArticleID          int64 `json:"article_id" form:"article_id"`
		DeclareAIGenerated bool  `json:"declare_ai_generated" form:"declare_ai_generated"`
		Inspect            bool  `json:"inspect" form:"inspect"`
	}
	if err := c.ShouldBind(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	cl := middleware.MustClaims(c)
	result, err := h.Svc.DryRunAccountPublish(c.Request.Context(), selfmedia.DryRunInput{
		TenantID:           tid,
		UserID:             cl.UserID,
		AccountID:          accountID,
		ArticleID:          req.ArticleID,
		DeclareAIGenerated: req.DeclareAIGenerated,
		Inspect:            req.Inspect,
	})
	if writeOnlineDisabled(c, err) {
		return
	}
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, result)
}

// DryRunInspectionViewerWS exposes only a read-only local dry-run viewer.
func (h *SelfMediaHandler) DryRunInspectionViewerWS(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	id := c.Param("id")
	if !h.Svc.CanViewDryRunInspection(tid, cl.UserID, jwt.Role(cl.Role) == jwt.RoleOrgAdmin, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "查看会话不存在"})
		return
	}
	if h.PySup != nil {
		if py, ready, err := DialViewer(h.PySup, id); err == nil && ready {
			conn, upgradeErr := viewerWSUpgrader.Upgrade(c.Writer, c.Request, nil)
			if upgradeErr != nil {
				_ = py.Close()
				return
			}
			defer conn.Close()
			_ = ProxyViewer(context.Background(), conn, py, true, h.Svc.Logger())
			return
		}
	}
	c.JSON(http.StatusConflict, gin.H{"error": "查看页面尚未就绪"})
}

func (h *SelfMediaHandler) CloseDryRunInspection(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	if err := h.Svc.CloseDryRunInspection(c.Request.Context(), tid, cl.UserID, jwt.Role(cl.Role) == jwt.RoleOrgAdmin, c.Param("id")); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"closed": true})
}

// AcceptancePublishAccount 对待开放平台执行一次真实验收。服务层先创建不可重复的发布记录，
// 再执行单次提交；失败或结果未知保留记录且不自动重试/转投。
func (h *SelfMediaHandler) AcceptancePublishAccount(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleOrgAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅企业管理员可执行真站发布验收", "code": "org_admin_required"})
		return
	}
	accountID, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req struct {
		ArticleID          int64 `json:"article_id" form:"article_id"`
		DeclareAIGenerated bool  `json:"declare_ai_generated" form:"declare_ai_generated"`
		RetryPreSubmit     bool  `json:"retry_pre_submit" form:"retry_pre_submit"`
	}
	if err := c.ShouldBind(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	result, err := h.Svc.AcceptancePublishAccount(c.Request.Context(), selfmedia.AcceptancePublishInput{
		TenantID: tid, UserID: cl.UserID, AccountID: accountID, ArticleID: req.ArticleID,
		DeclareAIGenerated: req.DeclareAIGenerated, RetryPreSubmit: req.RetryPreSubmit,
	})
	if err != nil {
		writeAcceptancePublishError(c, result, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, result)
}

func writeAcceptancePublishError(c *gin.Context, result *selfmedia.AcceptancePublishResult, err error) {
	if result != nil {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "result": result})
		return
	}
	if errors.Is(err, selfmedia.ErrPlatformDisabled) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "rollout_gate_closed"})
		return
	}
	c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
}

// ── 交互式登录 ──

func (h *SelfMediaHandler) CreateLoginSession(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	var req struct {
		PlatformCode string `json:"platform_code"`
		// TargetAccountID 0=新增账号 >0=重新登录刷新该账号(支持同平台多账号)。
		TargetAccountID int64 `json:"target_account_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	sess, err := h.Svc.CreateLoginSessionForActor(tid, cl.UserID, jwt.Role(cl.Role) == jwt.RoleOrgAdmin, req.PlatformCode, req.TargetAccountID)
	if writeOnlineDisabled(c, err) {
		return
	}
	if err != nil {
		if errors.Is(err, selfmedia.ErrProxyUnavailable) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": "proxy_unavailable", "error": err.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, sess)
}

func (h *SelfMediaHandler) GetLoginSession(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	sess, err := h.Svc.GetLoginSessionForActor(tid, cl.UserID, jwt.Role(cl.Role) == jwt.RoleOrgAdmin, id)
	if err != nil {
		if errors.Is(err, selfmedia.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, sess)
}

func (h *SelfMediaHandler) ConfirmLoginSession(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	sess, getErr := h.Svc.GetLoginSessionForActor(tid, cl.UserID, jwt.Role(cl.Role) == jwt.RoleOrgAdmin, id)
	if getErr != nil || sess == nil {
		if errors.Is(getErr, selfmedia.ErrNotFound) || sess == nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在或已结束"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": getErr.Error()})
		return
	}
	proxyID := sess.ProxyID
	if routeErr := h.Svc.CheckOnlineRoute(tid, &proxyID); routeErr != nil {
		_ = h.Svc.CancelLoginSessionForActor(tid, cl.UserID, jwt.Role(cl.Role) == jwt.RoleOrgAdmin, id)
		if writeOnlineDisabled(c, routeErr) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": routeErr.Error()})
		return
	}
	if err := h.Svc.ConfirmLoginSessionForActor(tid, cl.UserID, jwt.Role(cl.Role) == jwt.RoleOrgAdmin, id); err != nil {
		if errors.Is(err, selfmedia.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在或已结束"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *SelfMediaHandler) CancelLoginSession(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	if err := h.Svc.CancelLoginSessionForActor(tid, cl.UserID, jwt.Role(cl.Role) == jwt.RoleOrgAdmin, id); err != nil {
		if errors.Is(err, selfmedia.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// LoginViewerWS 实时浏览器 WS:用户在前端自助登录(screencast + 输入转发)。复用 metric prober.RunViewer。
func (h *SelfMediaHandler) LoginViewerWS(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	sess, err := h.Svc.GetLoginSessionForActor(tid, cl.UserID, jwt.Role(cl.Role) == jwt.RoleOrgAdmin, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
		return
	}
	if sess.Status != selfmedia.LoginStatusWaiting {
		c.JSON(http.StatusBadRequest, gin.H{"error": "当前会话不在可操作阶段"})
		return
	}
	proxyID := sess.ProxyID
	if routeErr := h.Svc.CheckOnlineRoute(tid, &proxyID); routeErr != nil {
		_ = h.Svc.CancelLoginSessionForActor(tid, cl.UserID, jwt.Role(cl.Role) == jwt.RoleOrgAdmin, id)
		if writeOnlineDisabled(c, routeErr) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": routeErr.Error()})
		return
	}
	viewerCtx, releaseViewer, attached := h.Svc.AcquireSessionViewer(id)
	if !attached {
		c.JSON(http.StatusConflict, gin.H{"error": "登录会话正在关闭,请稍候"})
		return
	}
	defer releaseViewer()
	viewerCtx, stopWatch := h.watchOnlineSessionRoute(viewerCtx, tid, proxyID, func() {
		_ = h.Svc.CancelLoginSessionForActor(tid, cl.UserID, jwt.Role(cl.Role) == jwt.RoleOrgAdmin, id)
	})
	defer stopWatch()

	// 选路按「登录 page 实际在哪」判定,而非连接期重跑 UsePython —— 后者每次现场探活 Healthy(),会与
	// 登录 worker 起点的引擎判定漂移(子进程瞬时不健康、或登录途中热切 browser_engine flag),一旦漂移
	// 两端皆黑屏(对齐 RecordViewerWS 的页面优先策略)。权威信号:go 登录 worker 把 rod.Page 注册进
	// session pages;python 登录 worker 把 page 注册进子进程 viewer_registry(session_id=会话 id)。
	// 1) go 登录:页面在本进程 → 内置 RunViewer(登录需输入转发,readonly=false)。
	if page := h.Svc.GetSessionPage(id); page != nil {
		conn, err := viewerWSUpgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = prober.RunViewer(viewerCtx, page, conn, prober.ViewerOpts{}, h.Svc.Logger())
		return
	}

	// 2) 无 go page:登录 page 在 geo-pybrowser,反代其内部 viewer WS(就绪判定由 Python 持有)。
	//    readonly=false:登录需把前端鼠标/键盘转发给 Python(过验证码/拖滑块/扫码后点按)。
	if h.PySup != nil {
		if py, ready, derr := DialViewer(h.PySup, strconv.FormatInt(id, 10)); derr == nil && ready {
			conn, uerr := viewerWSUpgrader.Upgrade(c.Writer, c.Request, nil)
			if uerr != nil {
				_ = py.Close()
				return
			}
			defer conn.Close()
			_ = ProxyViewer(viewerCtx, conn, py, false, h.Svc.Logger())
			return
		}
	}

	c.JSON(http.StatusConflict, gin.H{"error": "登录页准备中,请稍候"})
}

// ── 手动打开平台 ──

func (h *SelfMediaHandler) CreateManualBrowserSession(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	accountID, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	sess, err := h.Svc.CreateManualBrowserSession(tid, cl.UserID, accountID)
	if writeOnlineDisabled(c, err) {
		return
	}
	if err != nil {
		switch {
		case errors.Is(err, selfmedia.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "账号不存在"})
		case errors.Is(err, selfmedia.ErrManualSessionConflict):
			body := gin.H{"code": "account_session_active", "error": "该账号已有远程窗口正在使用"}
			if guard := h.Svc.ActiveAccountRecoveryGuard(tid, accountID); guard != nil {
				body["code"] = "account_recovery_required"
				body["error"] = "上次浏览器执行结果未确认，账号处于安全保护中；请联系管理员核对后解除保护"
				body["guard_id"] = guard.ID
				body["record_id"] = guard.RecordID
			} else if active := h.Svc.ActiveManualBrowserSession(tid, accountID); active != nil {
				body["phase"] = active.Phase
				body["expires_at"] = active.ExpiresAt
			}
			c.JSON(http.StatusConflict, body)
		case errors.Is(err, selfmedia.ErrAccountPublishing):
			c.JSON(http.StatusConflict, gin.H{"code": "account_task_active", "error": "该账号正在执行发布任务，请等待任务完成"})
		case errors.Is(err, selfmedia.ErrPlatformDisabled):
			c.JSON(http.StatusBadRequest, gin.H{"error": "该账号不是可操作的自媒体账号"})
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		}
		return
	}
	c.JSON(http.StatusOK, sess)
}

func (h *SelfMediaHandler) GetManualBrowserSession(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	sess, err := h.Svc.GetManualBrowserSession(tid, id)
	if err != nil {
		if errors.Is(err, selfmedia.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, sess)
}

func (h *SelfMediaHandler) SaveManualBrowserSession(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	sess, err := h.Svc.SaveManualBrowserSession(tid, id)
	if err != nil {
		switch {
		case errors.Is(err, selfmedia.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在或已结束"})
		case errors.Is(err, selfmedia.ErrManualSessionBusy), errors.Is(err, selfmedia.ErrManualSessionExpiring), errors.Is(err, selfmedia.ErrManualBrowserNotReady):
			c.JSON(http.StatusConflict, gin.H{"code": "session_transition_in_progress", "error": err.Error()})
		case errors.Is(err, selfmedia.ErrManualCredentialReject):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return
	}
	c.JSON(http.StatusOK, sess)
}

func (h *SelfMediaHandler) CloseManualBrowserSession(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Svc.CloseManualBrowserSession(tid, id); err != nil {
		switch {
		case errors.Is(err, selfmedia.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
		case errors.Is(err, selfmedia.ErrManualSessionBusy):
			c.JSON(http.StatusConflict, gin.H{"code": "session_transition_in_progress", "error": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ManualBrowserViewerWS connects to the engine that owns the manual page.
func (h *SelfMediaHandler) ManualBrowserViewerWS(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	sess, err := h.Svc.GetManualBrowserSession(tid, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
		return
	}
	if sess.Status != selfmedia.LoginStatusWaiting || sess.Phase != selfmedia.LoginPhaseManualBrowse {
		c.JSON(http.StatusBadRequest, gin.H{"error": "当前会话不在可操作阶段"})
		return
	}
	proxyID := sess.ProxyID
	if routeErr := h.Svc.CheckOnlineRoute(tid, &proxyID); routeErr != nil {
		_ = h.Svc.CloseManualBrowserSession(tid, id)
		if writeOnlineDisabled(c, routeErr) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": routeErr.Error()})
		return
	}
	page := h.Svc.GetSessionPage(id)
	viewerCtx, releaseViewer, attached := h.Svc.AcquireSessionViewer(id)
	if !attached {
		c.JSON(http.StatusConflict, gin.H{"error": "平台窗口正在关闭,请稍候"})
		return
	}
	defer releaseViewer()
	viewerCtx, stopWatch := h.watchOnlineSessionRoute(viewerCtx, tid, proxyID, func() {
		_ = h.Svc.CloseManualBrowserSession(tid, id)
	})
	defer stopWatch()
	if page != nil {
		conn, upgradeErr := viewerWSUpgrader.Upgrade(c.Writer, c.Request, nil)
		if upgradeErr != nil {
			return
		}
		defer conn.Close()
		_, _ = prober.RunViewer(viewerCtx, page, conn, prober.ViewerOpts{}, h.Svc.Logger())
		return
	}
	if h.PySup != nil {
		if py, ready, dialErr := DialViewer(h.PySup, strconv.FormatInt(id, 10)); dialErr == nil && ready {
			conn, upgradeErr := viewerWSUpgrader.Upgrade(c.Writer, c.Request, nil)
			if upgradeErr != nil {
				_ = py.Close()
				return
			}
			defer conn.Close()
			_ = ProxyViewer(viewerCtx, conn, py, false, h.Svc.Logger())
			return
		}
	}
	c.JSON(http.StatusConflict, gin.H{"error": "平台页面准备中,请稍候"})
}

// ── 发布 ──

func (h *SelfMediaHandler) Dispatch(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	cl := middleware.MustClaims(c)
	var req struct {
		ArticleID  int64   `json:"article_id"`
		AccountIDs []int64 `json:"account_ids"`
		// DeclareAIGenerated 由企业客户在发文界面自行勾选的「内容由 AI 生成」声明开关。
		DeclareAIGenerated bool   `json:"declare_ai_generated"`
		ScheduleAt         string `json:"schedule_at"`
		ExecutionChannel   string `json:"execution_channel"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 配图就绪硬门禁(R13):AI 生图未完成时不允许手动发布(否则发出去没配图)。
	// 只在 handler 层拦手动流;automationexec 自动流不经此 handler、靠 domain 软等待兜底,不受影响。
	// 查询出错按"不拦"放行(门禁是体验优化,绝不能因临时查询故障把发布卡死)。
	if h.ImageJob != nil {
		if ready, pending, ierr := h.ImageJob.ArticleImagesReady(c.Request.Context(), tid, req.ArticleID); ierr == nil && !ready {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": fmt.Sprintf("文章配图正在生成中(还剩 %d 张),请等配图完成后再发布", pending),
				"code":  "images_not_ready",
			})
			return
		}
	}
	var scheduleAt *time.Time
	if raw := strings.TrimSpace(req.ScheduleAt); raw != "" {
		parsed, parseErr := time.Parse(time.RFC3339, raw)
		if parseErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "schedule_at 必须是带时区的 RFC3339 时间"})
			return
		}
		scheduleAt = &parsed
	}
	res, err := h.Svc.Dispatch(selfmedia.DispatchInput{
		TenantID:           tid,
		UserID:             cl.UserID,
		ArticleID:          req.ArticleID,
		AccountIDs:         req.AccountIDs,
		DeclareAIGenerated: req.DeclareAIGenerated,
		ScheduleAt:         scheduleAt,
		ExecutionChannel:   req.ExecutionChannel,
	})
	if writeOnlineDisabled(c, err) {
		return
	}
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

// selfMediaRecordDTO 记录 + 文章标题(列表/详情展示)。
type selfMediaRecordDTO struct {
	publish.Record
	ArticleTitle string `json:"article_title"`
	// FinalSubmitProtected also covers legacy failed rows whose checkpoint lived
	// only in extra or whose platform receipt was recorded before status unknown
	// existed. The portal uses it to hide unsafe retry/delete controls.
	FinalSubmitProtected      bool                          `json:"final_submit_protected"`
	HistoricalSubmitProtected bool                          `json:"historical_submit_protected"`
	ManualReviewToken         string                        `json:"manual_review_token"`
	ManualReviewActions       selfmedia.ManualReviewActions `json:"manual_review_actions"`
	// DebugBundleAvailable 仅超管代入(impersonating)且该失败记录确有调试包时为 true,供前端显示「下载调试包」。
	// 普通租户恒 false;extra.debug_bundle_path(内部服务器路径)在 newRecordDTO 中已被剥离,绝不外露。
	DebugBundleAvailable bool `json:"debug_bundle_available,omitempty"`
}

// parseRecordDateRange 解析发布记录的 YYYY-MM-DD 日期范围（按北京自然日，返回 [startAt, endAt) 半开区间）。
func parseRecordDateRange(startRaw, endRaw string) (*time.Time, *time.Time, string) {
	startStr := strings.TrimSpace(startRaw)
	endStr := strings.TrimSpace(endRaw)
	if startStr == "" && endStr == "" {
		return nil, nil, ""
	}
	beijing := time.FixedZone("CST", 8*3600)
	var startDay, endDay time.Time
	var startAt, endAt *time.Time
	if startStr != "" {
		parsed, err := time.ParseInLocation("2006-01-02", startStr, beijing)
		if err != nil {
			return nil, nil, "开始日期格式无效，应为 YYYY-MM-DD"
		}
		startDay = parsed
		startAt = &parsed
	}
	if endStr != "" {
		parsed, err := time.ParseInLocation("2006-01-02", endStr, beijing)
		if err != nil {
			return nil, nil, "结束日期格式无效，应为 YYYY-MM-DD"
		}
		endDay = parsed
		nextDay := parsed.AddDate(0, 0, 1)
		endAt = &nextDay
	}
	if startAt != nil && endAt != nil && endDay.Before(startDay) {
		return nil, nil, "结束日期不能早于开始日期"
	}
	return startAt, endAt, ""
}

func (h *SelfMediaHandler) ListRecords(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	startAt, endAt, dateErr := parseRecordDateRange(c.Query("start_date"), c.Query("end_date"))
	if dateErr != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": dateErr})
		return
	}
	canDebug := h.canDownloadDebug(c)
	opts := selfmedia.ListRecordsOpts{
		TenantID:     tid,
		PlatformCode: c.Query("platform_code"),
		Status:       c.Query("status"),
		ArticleID:    atoi64(c.Query("article_id")),
		StartAt:      startAt,
		EndAt:        endAt,
		Page:         atoiDefault(c.Query("page"), 1),
		PageSize:     atoiDefault(c.Query("page_size"), 20),
	}
	rows, total, err := h.Svc.ListRecords(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	titles := h.titlesFor(tid, rows)
	items := make([]selfMediaRecordDTO, 0, len(rows))
	for i := range rows {
		historical, historyErr := h.Svc.HasManualSubmitHistory(rows[i].ID)
		if historyErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "发文历史读取失败"})
			return
		}
		item := newRecordDTO(rows[i], titles[rows[i].ArticleID], canDebug)
		item.HistoricalSubmitProtected = historical
		actions, actionErr := h.Svc.ManualReviewActionsForRecord(rows[i])
		if actionErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "人工核验状态读取失败"})
			return
		}
		item.ManualReviewActions = actions
		items = append(items, item)
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
}

func (h *SelfMediaHandler) GetRecord(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	rec, err := h.Svc.GetRecord(tid, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "记录不存在"})
		return
	}
	titles := h.titlesFor(tid, []publish.Record{*rec})
	historical, err := h.Svc.HasManualSubmitHistory(rec.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "发文历史读取失败"})
		return
	}
	item := newRecordDTO(*rec, titles[rec.ArticleID], h.canDownloadDebug(c))
	item.HistoricalSubmitProtected = historical
	actions, actionErr := h.Svc.ManualReviewActionsForRecord(*rec)
	if actionErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "人工核验状态读取失败"})
		return
	}
	item.ManualReviewActions = actions
	c.JSON(http.StatusOK, item)
}

func (h *SelfMediaHandler) RetryRecord(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Svc.RetryRecord(tid, id); err != nil {
		if writeOnlineDisabled(c, err) {
			return
		}
		if errors.Is(err, selfmedia.ErrAcceptanceLocked) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "acceptance_locked"})
			return
		}
		if errors.Is(err, selfmedia.ErrFinalSubmitProtected) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "final_submit_protected"})
			return
		}
		if errors.Is(err, selfmedia.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "记录不存在或非失败态"})
			return
		}
		if errors.Is(err, selfmedia.ErrDuplicateNoRetry) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "duplicate_no_retry"})
			return
		}
		if errors.Is(err, selfmedia.ErrRetryNotSafe) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "retry_not_safe"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *SelfMediaHandler) ChangeExecutionChannel(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req struct {
		ExecutionChannel string `json:"execution_channel"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "执行渠道格式无效"})
		return
	}
	if err := h.Svc.ChangeExecutionChannel(tid, id, req.ExecutionChannel); err != nil {
		if writeOnlineDisabled(c, err) {
			return
		}
		switch {
		case errors.Is(err, selfmedia.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "记录不存在"})
		case errors.Is(err, selfmedia.ErrExecutionChannelLocked):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "execution_channel_locked"})
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "execution_channel": req.ExecutionChannel})
}

// DeleteRecord 删除一条「排队中」、「发布中」或「失败」的普通发布记录。
func (h *SelfMediaHandler) DeleteRecord(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Svc.DeleteRecord(tid, id); err != nil {
		if errors.Is(err, selfmedia.ErrAcceptanceLocked) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "acceptance_locked"})
			return
		}
		if errors.Is(err, selfmedia.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "记录不存在或已发布(排队中、发布中、失败的普通记录可删除)"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// CancelPending 批量停止本企业全部「排队中」的发布任务(可按平台过滤);返回删除条数。
func (h *SelfMediaHandler) CancelPending(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	n, err := h.Svc.CancelPending(tid, c.Query("platform_code"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "deleted": n})
}

// DeleteAllFailed 一键删除本企业全部「失败」的发布记录(可按平台过滤);返回删除条数。
func (h *SelfMediaHandler) DeleteAllFailed(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	n, err := h.Svc.DeleteAllFailed(tid, c.Query("platform_code"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "deleted": n})
}

// BatchDelete 多选批量删除/中断指定记录(排队中→移除队列;发布中→中断并删;失败→删;已发布→跳过)。
func (h *SelfMediaHandler) BatchDelete(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids 必填"})
		return
	}
	n, err := h.Svc.BatchDeleteRecords(tid, req.IDs)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "deleted": n})
}

// ── 发布设置 ──

// GetSettings 返回本企业的自媒体发布设置(文章去重模式 + 账号失败转投开关)。
func (h *SelfMediaHandler) GetSettings(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	o, err := h.Tenants.Get(tid)
	if err != nil || o == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取企业设置失败"})
		return
	}
	policy, ok := readOnlinePolicy(c, h.Svc, tid)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"online_publish_enabled": policy.Allowed, "online_publish_disabled_reason": policy.Reason,
		"dedup_mode":                selfmedia.NormalizeDedupMode(o.SelfmediaDedupMode),
		"account_failover":          o.SelfmediaAccountFailover == 1,
		"auto_publish_when_unready": o.AutoPublishWhenUnready == 1, // 配图未就绪(失败/超时)时自动·批量发布是否仍强发;默认 false=不发缺图
	})
}

// UpdateSettings 更新本企业的自媒体发布设置(客户自助)。
// 两字段都用指针 + omitempty 语义:前端可单独提交其一(部分更新),互不覆盖。
func (h *SelfMediaHandler) UpdateSettings(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	var req struct {
		DedupMode              *string `json:"dedup_mode"`
		AccountFailover        *bool   `json:"account_failover"`
		AutoPublishWhenUnready *bool   `json:"auto_publish_when_unready"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.DedupMode == nil && req.AccountFailover == nil && req.AutoPublishWhenUnready == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "dedup_mode / account_failover / auto_publish_when_unready 至少提交其一"})
		return
	}
	resp := gin.H{"ok": true}
	if req.DedupMode != nil {
		if !selfmedia.IsValidDedupMode(*req.DedupMode) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "去重模式取值不合法(none / all / per_platform)"})
			return
		}
		if err := h.Tenants.SetSelfmediaDedupMode(tid, *req.DedupMode); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		resp["dedup_mode"] = *req.DedupMode
	}
	if req.AccountFailover != nil {
		var enabled int8
		if *req.AccountFailover {
			enabled = 1
		}
		if err := h.Tenants.SetSelfmediaAccountFailover(tid, enabled); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		resp["account_failover"] = *req.AccountFailover
	}
	if req.AutoPublishWhenUnready != nil {
		var enabled int8
		if *req.AutoPublishWhenUnready {
			enabled = 1
		}
		if err := h.Tenants.SetAutoPublishWhenUnready(tid, enabled); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		resp["auto_publish_when_unready"] = *req.AutoPublishWhenUnready
	}
	c.JSON(http.StatusOK, resp)
}

// RecordViewerWS 实时发文画面 WS。
//
// 选路按「发文 page 实际在哪」判定,而非 viewer 期重跑 UsePython —— 后者每次现场探活 Healthy(),
// 与发布起点的引擎判定可能漂移(子进程瞬时不健康、或发布途中热切 browser_engine flag),一旦漂移
// 两端皆 409 黑屏。权威信号:go 发布经 recordingProvider 把 rod.Page 注册进 recordPages;python
// 发布把 page 注册进子进程 viewer_registry(session_id=记录 id)。故先看 go page,无则反代 python。
func (h *SelfMediaHandler) RecordViewerWS(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if !h.Svc.RecordBelongsTo(tid, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "记录不存在"})
		return
	}

	// 1) go 引擎:recordingProvider 已注册 rod.Page → 走内置 RunViewer(逐字不变)。
	if page := h.Svc.GetRecordPage(id); page != nil {
		conn, err := viewerWSUpgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = prober.RunViewer(context.Background(), page, conn, prober.ViewerOpts{}, h.Svc.Logger())
		return
	}

	// 2) 无 go page:发文 page 在 geo-pybrowser,反代其内部 viewer WS(就绪判定由 Python 持有)。
	//    子进程不在/不健康/page 未注册(如 go 发布起步窗口或已结束)→ DialViewer 失败或未就绪 → 落到下方
	//    409,前端静默重连覆盖窗口;go 发布起步期 page 一旦注册,下次重连即命中上面的 go 分支。
	if h.PySup != nil {
		if py, ready, derr := DialViewer(h.PySup, "publish:"+strconv.FormatInt(id, 10)); derr == nil && ready {
			conn, uerr := viewerWSUpgrader.Upgrade(c.Writer, c.Request, nil)
			if uerr != nil {
				_ = py.Close()
				return
			}
			defer conn.Close()
			admin := jwt.Role(middleware.MustClaims(c).Role) == jwt.RoleOrgAdmin
			_ = ProxyViewerDynamic(context.Background(), conn, py, func() bool {
				return !admin || !h.Svc.IsRecordViewerInteractive(id)
			}, h.Svc.Logger())
			return
		}
	}

	c.JSON(http.StatusConflict, gin.H{"error": "该发布未在进行或已结束"})
}

// PublishProgress 接收 geo-pybrowser 发文进度回调(内部端点,挂根路由不过 portal JWT/TenantGate)。
// 鉴权:Bearer = supervisor token(geo-server↔Python 共享密钥,常量时间比较防计时侧信道),
// 端点为回环地址,绝不对外。Python 每步 POST {viewer_session_id, current_step};归一到 record
// 当前步骤(复用 runPublish 注册的 sink;终态后到的迟到回调因 sink 已注销自然 no-op)。
func (h *SelfMediaHandler) PublishProgress(c *gin.Context) {
	if h.PySup == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "pybrowser 未启用"})
		return
	}
	const pfx = "Bearer "
	auth := c.GetHeader("Authorization")
	if !strings.HasPrefix(auth, pfx) ||
		subtle.ConstantTimeCompare([]byte(auth[len(pfx):]), []byte(h.PySup.Token())) != 1 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var req struct {
		ViewerSessionID    string `json:"viewer_session_id"`
		CurrentStep        string `json:"current_step"`
		SubmitState        string `json:"submit_state"`
		AttemptID          string `json:"attempt_id"`
		SohuChildIDHash    string `json:"sohu_child_id_hash"`
		SohuSubjectHash    string `json:"sohu_subject_hash"`
		ToutiaoSubjectHash string `json:"toutiao_subject_hash"`
		BaijiaSubjectHash  string `json:"baijia_subject_hash"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	recordID, _ := strconv.ParseInt(strings.TrimSpace(req.ViewerSessionID), 10, 64)
	if recordID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "viewer_session_id 非法"})
		return
	}
	if req.SubmitState != "" && req.SubmitState != "final_submit_started" &&
		req.SubmitState != "final_submit_continuation" && req.SubmitState != "final_submit_continuation_end" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "submit_state 非法"})
		return
	}
	if req.SohuSubjectHash != "" && req.SohuChildIDHash == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "搜狐绑定请求格式无效"})
		return
	}
	var found bool
	var err error
	bindings := 0
	for _, value := range []string{req.SohuChildIDHash, req.ToutiaoSubjectHash, req.BaijiaSubjectHash} {
		if value != "" {
			bindings++
		}
	}
	if bindings > 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "账号绑定请求格式无效"})
		return
	}
	if req.BaijiaSubjectHash != "" {
		if req.CurrentStep != "" || req.SubmitState != "" || req.AttemptID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "百家号绑定请求格式无效"})
			return
		}
		found, err = h.Svc.OnRecordBaijiaSubjectBinding(recordID, req.AttemptID, req.BaijiaSubjectHash)
	} else if req.ToutiaoSubjectHash != "" {
		if req.CurrentStep != "" || req.SubmitState != "" || req.AttemptID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "头条绑定请求格式无效"})
			return
		}
		found, err = h.Svc.OnRecordToutiaoSubjectBinding(recordID, req.AttemptID, req.ToutiaoSubjectHash)
	} else if req.SohuChildIDHash != "" {
		if req.CurrentStep != "" || req.SubmitState != "" || req.AttemptID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "搜狐绑定请求格式无效"})
			return
		}
		found, err = h.Svc.OnRecordSohuChildBinding(recordID, req.AttemptID, req.SohuChildIDHash, req.SohuSubjectHash)
	} else {
		found, err = h.Svc.OnRecordStep(recordID, req.AttemptID, req.CurrentStep, req.SubmitState)
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if !found {
		c.JSON(http.StatusConflict, gin.H{"error": "发布记录已不在执行中"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// CaptchaSolve 内部端点:geo-pybrowser → geo-server 请求「验证码识别」(Bearer=supervisor token,回环;
// 不过 portal JWT/TenantGate)。Python 执行器在发文中途检测到验证码后,把验证码图 POST 到此,
// 拿回结构化坐标/角度/距离,再自行点击/拖拽。**只做识别,不做执行**(过行为风控由 Python 侧负责)。
//
// vendor 未启用(h.Captcha==nil)→ 503,Python 回落人工兜底,语义与「接入前」一致。
// 识别业务失败(余额不足/识别不出/网络)→ HTTP 200 + {ok:false,error_code},Python 据此回落人工。
// ⚠ 绝不回传 token/请求体;错误串仅含 vendor 状态码与说明。
func (h *SelfMediaHandler) CaptchaSolve(c *gin.Context) {
	if h.PySup == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "pybrowser 未启用"})
		return
	}
	const pfx = "Bearer "
	auth := c.GetHeader("Authorization")
	if !strings.HasPrefix(auth, pfx) ||
		subtle.ConstantTimeCompare([]byte(auth[len(pfx):]), []byte(h.PySup.Token())) != 1 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var vend captcha.Vendor
	if h.CaptchaVendor != nil {
		vend = h.CaptchaVendor() // 读系统设置;未启用/未配 token → nil
	}
	if vend == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "打码未启用"})
		return
	}
	var req struct {
		PlatformCode string `json:"platform_code"`
		Kind         string `json:"kind"`          // click / rotate / slider / char
		ImageB64     string `json:"image_b64"`     // 主图(可带 data: 前缀)
		SubImageB64  string `json:"sub_image_b64"` // 副图(双图滑块的滑块小图),可空
		Ques         string `json:"ques"`          // 点选:要按序点的文字
		Circular     bool   `json:"circular"`      // 旋转:图内容是否圆形
		TypeCode     int    `json:"type_code"`     // 可选:显式 vendor 类型码(覆盖平台/形态映射)
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	img, err := base64.StdEncoding.DecodeString(stripDataURL(req.ImageB64))
	if err != nil || len(img) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "image_b64 非法"})
		return
	}
	var sub []byte
	if s := stripDataURL(req.SubImageB64); s != "" {
		sub, _ = base64.StdEncoding.DecodeString(s) // 副图解码失败不致命,当作未提供
	}

	res, err := vend.Solve(c.Request.Context(), captcha.SolveRequest{
		Kind: req.Kind, TypeCode: req.TypeCode, Image: img, SubImage: sub, Ques: req.Ques, Circular: req.Circular,
	})
	if err != nil {
		// 区分「余额不足」(需告警运维充值)与其它识别失败(回落人工)。均不回传 token/请求体。
		errCode := "captcha_solve_failed"
		var ce *captcha.Error
		if errors.As(err, &ce) && ce.Code == 10002 {
			errCode = "captcha_balance"
		}
		if lg := h.Svc.Logger(); lg != nil {
			lg.Warn("captcha solve failed: platform=" + req.PlatformCode + " kind=" + req.Kind + ": " + err.Error())
		}
		c.JSON(http.StatusOK, gin.H{"ok": false, "error_code": errCode, "error_detail": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "result": res})
}

// stripDataURL 去掉 base64 图串可能带的 "data:image/png;base64," 前缀,返回纯 base64(已 TrimSpace)。
func stripDataURL(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, ";base64,"); i >= 0 {
		return s[i+len(";base64,"):]
	}
	return s
}

// titlesFor 批量取文章标题(列表/详情用)。
func (h *SelfMediaHandler) titlesFor(tenantID int64, recs []publish.Record) map[int64]string {
	if h.Articles == nil || len(recs) == 0 {
		return map[int64]string{}
	}
	idset := map[int64]struct{}{}
	ids := make([]int64, 0, len(recs))
	for i := range recs {
		if _, ok := idset[recs[i].ArticleID]; !ok {
			idset[recs[i].ArticleID] = struct{}{}
			ids = append(ids, recs[i].ArticleID)
		}
	}
	titles, err := h.Articles.TitlesByIDs(tenantID, ids)
	if err != nil {
		return map[int64]string{}
	}
	return titles
}

func atoi64(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}
