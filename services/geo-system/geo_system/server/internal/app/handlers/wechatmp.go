// wechatmp.go 「运营学堂」微信公众号对接 handlers。
//
// 重构后:公众号是【中心(admin)/代理(agent)配置 → 下发给企业客户(portal 运营学堂)】。
//   admin/agent:配置公众号凭据、自定义菜单、自动回复、推送规则、查看关注者(绑定企业)。
//   portal(企业客户):取「关注上级号 + 绑定本企业」带参二维码 + 配置本企业通知偏好。
//   public:微信服务器回调(验签/解密/事件/被动回复)。
//
// ⚠ 带参二维码、模板消息、自定义菜单需【微信认证服务号】+ 已备案的固定回调域名,须真号联调。
package handlers

import (
	"io"
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/wechatmp"
)

// WechatMpHandler 公众号 handler。SiteURL 用于回显回调地址给配置方填进微信后台。
type WechatMpHandler struct {
	Svc     *wechatmp.Service
	SiteURL string
}

// accountView 对外视图:不含密文,只回「是否已配置密钥」。
type accountView struct {
	*wechatmp.Account
	HasSecret   bool   `json:"has_secret"`
	HasAesKey   bool   `json:"has_aes_key"`
	CallbackURL string `json:"callback_url"`
}

func (h *WechatMpHandler) view(a *wechatmp.Account) accountView {
	v := accountView{Account: a, HasSecret: a.HasSecret(), HasAesKey: a.HasAesKey()}
	if h.SiteURL != "" {
		v.CallbackURL = h.SiteURL + "/api/v1/public/wechat/mp/callback/" + strconv.FormatInt(a.ID, 10)
	}
	return v
}

// ── 通用 Save 入参 ───────────────────────────────────────────────────────────

type wechatMpSaveReq struct {
	AppID          string `json:"app_id"`
	AppSecret      string `json:"app_secret"` // 空=不修改
	MPToken        string `json:"mp_token"`
	EncodingAESKey string `json:"encoding_aes_key"` // 空=不修改
	AccountType    string `json:"account_type"`
	Name           string `json:"name"`
	QRImageURL     string `json:"qr_image_url"`
	Enabled        int8   `json:"enabled"`
}

// ── 平台(超管 admin) ────────────────────────────────────────────────────────

// AdminGet GET /api/v1/admin/wechat-mp
func (h *WechatMpHandler) AdminGet(c *gin.Context) {
	a, err := h.Svc.GetByOwner(wechatmp.OwnerPlatform, 0)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if a == nil {
		c.JSON(http.StatusOK, gin.H{"account": nil})
		return
	}
	c.JSON(http.StatusOK, gin.H{"account": h.view(a)})
}

// AdminSave PUT /api/v1/admin/wechat-mp
func (h *WechatMpHandler) AdminSave(c *gin.Context) {
	var req wechatMpSaveReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	a, err := h.Svc.SaveAccount(wechatmp.SaveInput{
		OwnerType:      wechatmp.OwnerPlatform,
		AppID:          req.AppID,
		AppSecret:      req.AppSecret,
		MPToken:        req.MPToken,
		EncodingAESKey: req.EncodingAESKey,
		AccountType:    req.AccountType,
		Name:           req.Name,
		QRImageURL:     req.QRImageURL,
		Enabled:        req.Enabled,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"account": h.view(a)})
}

// AdminFollowers GET /api/v1/admin/wechat-mp/followers
func (h *WechatMpHandler) AdminFollowers(c *gin.Context) {
	a, err := h.Svc.GetByOwner(wechatmp.OwnerPlatform, 0)
	if err != nil || a == nil {
		c.JSON(http.StatusOK, gin.H{"items": []any{}, "total": 0})
		return
	}
	rows, total, err := h.Svc.ListFollowers(a.ID, atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// ── 代理(agent-web) ─────────────────────────────────────────────────────────

// AgentGet GET /api/v1/agent/wechat-mp
func (h *WechatMpHandler) AgentGet(c *gin.Context) {
	cl := middleware.MustClaims(c)
	a, err := h.Svc.GetByOwner(wechatmp.OwnerAgent, cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if a == nil {
		c.JSON(http.StatusOK, gin.H{"account": nil})
		return
	}
	c.JSON(http.StatusOK, gin.H{"account": h.view(a)})
}

// AgentSave PUT /api/v1/agent/wechat-mp
func (h *WechatMpHandler) AgentSave(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req wechatMpSaveReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	a, err := h.Svc.SaveAccount(wechatmp.SaveInput{
		OwnerType:      wechatmp.OwnerAgent,
		AgentTenantID:  cl.TenantID,
		AppID:          req.AppID,
		AppSecret:      req.AppSecret,
		MPToken:        req.MPToken,
		EncodingAESKey: req.EncodingAESKey,
		AccountType:    req.AccountType,
		Name:           req.Name,
		QRImageURL:     req.QRImageURL,
		Enabled:        req.Enabled,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"account": h.view(a)})
}

// AgentFollowers GET /api/v1/agent/wechat-mp/followers — 代理查看自己公众号的关注者(已绑定的企业运营者)。
func (h *WechatMpHandler) AgentFollowers(c *gin.Context) {
	cl := middleware.MustClaims(c)
	a, err := h.Svc.GetByOwner(wechatmp.OwnerAgent, cl.TenantID)
	if err != nil || a == nil {
		c.JSON(http.StatusOK, gin.H{"items": []any{}, "total": 0})
		return
	}
	rows, total, err := h.Svc.ListFollowers(a.ID, atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// ── 自定义菜单(admin/agent 复用,仅 owner 维度不同) ──────────────────────────

func (h *WechatMpHandler) getMenu(c *gin.Context, ownerType string, agentTenantID int64) {
	m, err := h.Svc.GetMenuForOwner(ownerType, agentTenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"menu": m})
}

func (h *WechatMpHandler) saveMenu(c *gin.Context, ownerType string, agentTenantID int64) {
	var req struct {
		MenuJSON string `json:"menu_json"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	m, err := h.Svc.SaveMenuForOwner(ownerType, agentTenantID, req.MenuJSON)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"menu": m})
}

func (h *WechatMpHandler) publishMenu(c *gin.Context, ownerType string, agentTenantID int64) {
	m, err := h.Svc.PublishMenuForOwner(c.Request.Context(), ownerType, agentTenantID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"menu": m})
}

func (h *WechatMpHandler) deleteMenu(c *gin.Context, ownerType string, agentTenantID int64) {
	if err := h.Svc.DeleteMenuForOwner(c.Request.Context(), ownerType, agentTenantID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// pullMenu 从微信反向拉取当前生效菜单,存为草稿;回 imported/need_fix 供前端提示。
func (h *WechatMpHandler) pullMenu(c *gin.Context, ownerType string, agentTenantID int64) {
	m, imported, needFix, err := h.Svc.PullMenuForOwner(c.Request.Context(), ownerType, agentTenantID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"menu": m, "imported": imported, "need_fix": needFix})
}

// AdminGetMenu / AdminSaveMenu / AdminPublishMenu / AdminPullMenu / AdminDeleteMenu
func (h *WechatMpHandler) AdminGetMenu(c *gin.Context)     { h.getMenu(c, wechatmp.OwnerPlatform, 0) }
func (h *WechatMpHandler) AdminSaveMenu(c *gin.Context)    { h.saveMenu(c, wechatmp.OwnerPlatform, 0) }
func (h *WechatMpHandler) AdminPublishMenu(c *gin.Context) { h.publishMenu(c, wechatmp.OwnerPlatform, 0) }
func (h *WechatMpHandler) AdminPullMenu(c *gin.Context)    { h.pullMenu(c, wechatmp.OwnerPlatform, 0) }
func (h *WechatMpHandler) AdminDeleteMenu(c *gin.Context)  { h.deleteMenu(c, wechatmp.OwnerPlatform, 0) }

// AgentGetMenu / AgentSaveMenu / AgentPublishMenu / AgentPullMenu / AgentDeleteMenu
func (h *WechatMpHandler) AgentGetMenu(c *gin.Context) {
	h.getMenu(c, wechatmp.OwnerAgent, middleware.MustClaims(c).TenantID)
}
func (h *WechatMpHandler) AgentSaveMenu(c *gin.Context) {
	h.saveMenu(c, wechatmp.OwnerAgent, middleware.MustClaims(c).TenantID)
}
func (h *WechatMpHandler) AgentPublishMenu(c *gin.Context) {
	h.publishMenu(c, wechatmp.OwnerAgent, middleware.MustClaims(c).TenantID)
}
func (h *WechatMpHandler) AgentPullMenu(c *gin.Context) {
	h.pullMenu(c, wechatmp.OwnerAgent, middleware.MustClaims(c).TenantID)
}
func (h *WechatMpHandler) AgentDeleteMenu(c *gin.Context) {
	h.deleteMenu(c, wechatmp.OwnerAgent, middleware.MustClaims(c).TenantID)
}

// ── 自动回复(admin/agent 复用) ──────────────────────────────────────────────

type autoReplySaveReq struct {
	ID        int64  `json:"id"`
	ReplyType string `json:"reply_type"`
	Keyword   string `json:"keyword"`
	MatchMode string `json:"match_mode"`
	Content   string `json:"content"`
	Priority  int    `json:"priority"`
	Enabled   int8   `json:"enabled"`
}

func (h *WechatMpHandler) listAutoReplies(c *gin.Context, ownerType string, agentTenantID int64) {
	rows, err := h.Svc.ListAutoRepliesForOwner(ownerType, agentTenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

func (h *WechatMpHandler) saveAutoReply(c *gin.Context, ownerType string, agentTenantID int64) {
	var req autoReplySaveReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	r, err := h.Svc.SaveAutoReplyForOwner(wechatmp.SaveAutoReplyInput{
		ID: req.ID, OwnerType: ownerType, AgentTenantID: agentTenantID,
		ReplyType: req.ReplyType, Keyword: req.Keyword, MatchMode: req.MatchMode,
		Content: req.Content, Priority: req.Priority, Enabled: req.Enabled,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"reply": r})
}

func (h *WechatMpHandler) deleteAutoReply(c *gin.Context, ownerType string, agentTenantID int64) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.DeleteAutoReplyForOwner(ownerType, agentTenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *WechatMpHandler) AdminListAutoReplies(c *gin.Context) {
	h.listAutoReplies(c, wechatmp.OwnerPlatform, 0)
}
func (h *WechatMpHandler) AdminSaveAutoReply(c *gin.Context) { h.saveAutoReply(c, wechatmp.OwnerPlatform, 0) }
func (h *WechatMpHandler) AdminDeleteAutoReply(c *gin.Context) {
	h.deleteAutoReply(c, wechatmp.OwnerPlatform, 0)
}
func (h *WechatMpHandler) AgentListAutoReplies(c *gin.Context) {
	h.listAutoReplies(c, wechatmp.OwnerAgent, middleware.MustClaims(c).TenantID)
}
func (h *WechatMpHandler) AgentSaveAutoReply(c *gin.Context) {
	h.saveAutoReply(c, wechatmp.OwnerAgent, middleware.MustClaims(c).TenantID)
}
func (h *WechatMpHandler) AgentDeleteAutoReply(c *gin.Context) {
	h.deleteAutoReply(c, wechatmp.OwnerAgent, middleware.MustClaims(c).TenantID)
}

// ── 推送规则(admin/agent 复用) ──────────────────────────────────────────────

type pushRuleSaveReq struct {
	EventType    string `json:"event_type"`
	Enabled      int8   `json:"enabled"`
	TemplateID   string `json:"template_id"`
	FieldMap     string `json:"field_map"` // 模板字段→内容模板JSON(含{var});空=用内置默认
	ThresholdInt int    `json:"threshold_int"`
}

func (h *WechatMpHandler) listPushRules(c *gin.Context, ownerType string, agentTenantID int64) {
	rows, err := h.Svc.ListPushRulesForOwner(ownerType, agentTenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// event_meta:每类事件的可用变量 + 默认字段(前端字段编辑器据此预填默认 + 渲染变量标签)。
	c.JSON(http.StatusOK, gin.H{"items": rows, "events": wechatmp.AllEventTypes(), "event_meta": wechatmp.EventMetaAll()})
}

func (h *WechatMpHandler) savePushRule(c *gin.Context, ownerType string, agentTenantID int64) {
	var req pushRuleSaveReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	r, err := h.Svc.SavePushRuleForOwner(wechatmp.SavePushRuleInput{
		OwnerType: ownerType, AgentTenantID: agentTenantID,
		EventType: req.EventType, Enabled: req.Enabled, TemplateID: req.TemplateID,
		FieldMap: req.FieldMap, ThresholdInt: req.ThresholdInt,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"rule": r})
}

// listTemplates 拉取该号在微信后台已申请的模板(供下拉选择,免手填 template_id)。
func (h *WechatMpHandler) listTemplates(c *gin.Context, ownerType string, agentTenantID int64) {
	rows, err := h.Svc.ListTemplatesForOwner(c.Request.Context(), ownerType, agentTenantID)
	if err != nil {
		// 非认证号/未配置/微信侧报错:回 400 带原因,前端回落手填 template_id(不阻断)。
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

func (h *WechatMpHandler) AdminListPushRules(c *gin.Context) { h.listPushRules(c, wechatmp.OwnerPlatform, 0) }
func (h *WechatMpHandler) AdminSavePushRule(c *gin.Context)  { h.savePushRule(c, wechatmp.OwnerPlatform, 0) }
func (h *WechatMpHandler) AdminListTemplates(c *gin.Context) { h.listTemplates(c, wechatmp.OwnerPlatform, 0) }
func (h *WechatMpHandler) AgentListPushRules(c *gin.Context) {
	h.listPushRules(c, wechatmp.OwnerAgent, middleware.MustClaims(c).TenantID)
}
func (h *WechatMpHandler) AgentSavePushRule(c *gin.Context) {
	h.savePushRule(c, wechatmp.OwnerAgent, middleware.MustClaims(c).TenantID)
}
func (h *WechatMpHandler) AgentListTemplates(c *gin.Context) {
	h.listTemplates(c, wechatmp.OwnerAgent, middleware.MustClaims(c).TenantID)
}

// ── 企业客户(portal · 运营学堂) ─────────────────────────────────────────────

// PortalBindQRCode GET /api/v1/portal/wechat-mp/bind-qrcode
//
// 返回「关注上级(代理/中心)公众号 + 绑定本企业」的带参二维码(scene=bind_<tenantID>)。
// 上级未配/未启用 → available:false(运营学堂隐藏关注卡)。
func (h *WechatMpHandler) PortalBindQRCode(c *gin.Context) {
	cl := middleware.MustClaims(c)
	a, img, dynamic, err := h.Svc.BindQRCodeForTenant(c.Request.Context(), cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if a == nil || img == "" {
		c.JSON(http.StatusOK, gin.H{"available": false})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"available": true,
		"name":      a.Name,
		"qr_url":    img,
		"dynamic":   dynamic, // true=带参二维码(可绑定);false=静态图(回落,无法自动绑定)
	})
}

// PortalGetPushPrefs GET /api/v1/portal/wechat-mp/push-prefs — 企业取自己的通知偏好(缺失=默认开)。
func (h *WechatMpHandler) PortalGetPushPrefs(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Svc.ListTenantPrefs(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "events": wechatmp.AllEventTypes()})
}

// PortalSavePushPref PUT /api/v1/portal/wechat-mp/push-prefs — 企业开/关某类通知(减法开关)。
func (h *WechatMpHandler) PortalSavePushPref(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		EventType string `json:"event_type"`
		Enabled   int8   `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SaveTenantPref(cl.TenantID, req.EventType, req.Enabled); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 公开回调(微信服务器) ────────────────────────────────────────────────────

// Callback GET|POST /api/v1/public/wechat/mp/callback/:bindingID
//
// GET:服务器 URL 验证(返回 echostr);POST:接收关注/取关/扫码事件,落库后回 "success"。
func (h *WechatMpHandler) Callback(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("bindingID"), 10, 64)
	account, err := h.Svc.GetByID(id)
	if err != nil || account == nil {
		// 与"签名失败"统一响应,杜绝按 404/403 状态差异枚举真实存在的绑定 ID(信息泄露面收敛)。
		c.String(http.StatusForbidden, "invalid signature")
		return
	}
	signature := c.Query("signature")
	timestamp := c.Query("timestamp")
	nonce := c.Query("nonce")
	encryptType := c.Query("encrypt_type")
	msgSignature := c.Query("msg_signature")
	// 安全模式 POST 的鉴权权威是 msg_signature(含密文,在 ParseCallbackEvent 里校验);GET 接入验证与
	// 明文模式 POST 仍用传统 signature(始终明文)。
	secureModePost := c.Request.Method == http.MethodPost && (encryptType == "aes" || msgSignature != "")
	if !secureModePost {
		if !h.Svc.VerifyCallbackSignature(account, signature, timestamp, nonce) {
			c.String(http.StatusForbidden, "invalid signature")
			return
		}
	}
	if c.Request.Method == http.MethodGet {
		// URL 验证:原样回 echostr(接入验证 echostr 始终明文)。
		c.String(http.StatusOK, c.Query("echostr"))
		return
	}
	// 事件推送:兼容明文/安全模式解析(安全模式在内部验 msg_signature)→ 落库 → 回 success(微信要求 5s 内响应)。
	body, _ := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	ev, perr := h.Svc.ParseCallbackEvent(account, body, encryptType, msgSignature, timestamp, nonce)
	if perr == nil {
		h.Svc.HandleEvent(account, ev)
		// 自动回复:据被关注/关键词/默认规则生成被动回复;有则回 XML(安全模式自动加密)。
		ts, _ := strconv.ParseInt(timestamp, 10, 64)
		if reply := h.Svc.BuildPassiveReply(account, ev, encryptType, ts, nonce); len(reply) > 0 {
			c.Data(http.StatusOK, "application/xml; charset=utf-8", reply)
			return
		}
	} else {
		// 解析/解密/验签失败:记日志便于真号联调定位(多为 EncodingAESKey/Token 配错)。仍恒回 "success"。
		log.Printf("[wechatmp] callback parse failed: binding=%d encrypt_type=%s bodyLen=%d err=%v",
			id, c.Query("encrypt_type"), len(body), perr)
	}
	c.String(http.StatusOK, "success")
}
