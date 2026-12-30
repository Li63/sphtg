// auth.go 持有登录/登出/获取当前用户 handlers。
package handlers

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/auth"
	"github.com/yuanxujie/geo-system/internal/domain/branding"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/wechatmp"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// AuthHandler 注册到 /api/v1/public/* 与 /api/v1/{admin,portal}/me。
type AuthHandler struct {
	ProxySvc  *proxy.Service
	Svc       *auth.Service
	Tenants   *tenant.Service         // PortalMe 需要;admin Me 不用
	Branding  *branding.Service       // portal 登录按访问 host 解析入口归属代理(可空:不做入口隔离)
	Settings  *systemsettings.Service // 读"入口隔离"开关(可空:视为关闭)
	WechatMp  *wechatmp.Service       // PortalMe 判定「运营学堂」是否对本企业开放(上级有 enabled 公众号);可空
	SiteHTTPS bool                    // SetCookie Secure 标志
	// AcademyGate 代理/节点级「运营学堂」显隐总闸(迁移0153):false=该企业的上级统一隐藏了运营学堂。
	// 与 wechatmp.OperationsAcademyEnabled(已配置且启用公众号)相与后作为 wechat_ops_enabled 下发。
	// 可空(nil 视为放行,仅剩"已配置"判定)。
	// 注:0161 的「公众号推送渠道」能力闸不在这里——它注入 wechatmp.ResolveForTenant 单点收口,
	// OperationsAcademyEnabled 已连带反映(未授权 → false → 学堂整体隐藏,表现同未配置公众号)。
	AcademyGate func(tenantID int64) bool
	// StationGroupEnabled 判定企业是否显示「站群发布」菜单 = 站群级联闸(代理能力/节点总闸)通过 ∧ 已被分配
	// 站群账号(迁移0167)。未分配/闸关时前端隐藏菜单(与 PortalSubsites 空态同口径;接口另有 Gate 兜底)。
	// 可空(nil 视为未开通,不显示)。app.go 在站群 Gate 定义后回填。
	StationGroupEnabled func(tenantID int64) bool
	B2BShopEnabled      func(tenantID int64) bool
}

// entranceIsolationOn 入口归属隔离总开关(系统设置;缺省关闭)。
func (h *AuthHandler) entranceIsolationOn() bool {
	return h.Settings != nil && h.Settings.Bool(systemsettings.CatSecurity, systemsettings.KeyPortalEntranceIsolation)
}

// entranceAgentID 按服务端观测到的访问 host 解析本次登录入口归属的代理 id。
// 命中某代理白标域名=该代理 id;平台中心域名/未命中=0。用服务端 Host(非客户端可伪造的参数)。
func (h *AuthHandler) entranceAgentID(c *gin.Context) int64 {
	if h.Branding == nil {
		return 0
	}
	if r, _ := h.Branding.ResolveByHost(c.Request.Host); r != nil {
		return r.AgentTenantID
	}
	return 0
}

// LoginReq 双渠道统一登录入参(email + password)。
type LoginReq struct {
	Email    string `json:"email" binding:"required,email"`
	Password string `json:"password" binding:"required"`
}

// AdminLogin /api/v1/public/admin/login。
func (h *AuthHandler) AdminLogin(c *gin.Context) {
	var req LoginReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	res, code, err := h.Svc.Login(auth.LoginInput{
		Channel: "admin", Email: req.Email, Password: req.Password,
		IP: c.ClientIP(),
	})
	if err != nil {
		h.respondLoginErr(c, code, err)
		return
	}
	h.setCookie(c, middleware.CookieAdmin, res.Token, res.ExpiresAt)
	c.JSON(http.StatusOK, res)
}

// PortalLogin /api/v1/public/portal/login。
func (h *AuthHandler) PortalLogin(c *gin.Context) {
	var req LoginReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	enforce := h.entranceIsolationOn()
	res, code, err := h.Svc.Login(auth.LoginInput{
		Channel: "portal", Email: req.Email, Password: req.Password,
		IP:              c.ClientIP(),
		EnforceEntrance: enforce,
		EntranceAgentID: h.entranceAgentID(c), // 入口归属隔离:按访问域名判定该企业能否在此登录
	})
	if err != nil {
		h.respondLoginErr(c, code, err)
		return
	}
	h.setCookie(c, middleware.CookiePortal, res.Token, res.ExpiresAt)
	c.JSON(http.StatusOK, res)
}

// AgentLogin /api/v1/public/agent/login。
func (h *AuthHandler) AgentLogin(c *gin.Context) {
	var req LoginReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	res, code, err := h.Svc.Login(auth.LoginInput{
		Channel: "agent", Email: req.Email, Password: req.Password,
		IP: c.ClientIP(),
	})
	if err != nil {
		h.respondLoginErr(c, code, err)
		return
	}
	h.setCookie(c, middleware.CookieAgent, res.Token, res.ExpiresAt)
	c.JSON(http.StatusOK, res)
}

// Logout 把当前 token 加黑名单并清 cookie。
//
// channel 区分前后台:不同 cookie 名 + 不同清除目标。
func (h *AuthHandler) Logout(channel string) gin.HandlerFunc {
	return func(c *gin.Context) {
		cookieName := middleware.CookieAdmin
		switch channel {
		case "portal":
			cookieName = middleware.CookiePortal
		case "agent":
			cookieName = middleware.CookieAgent
		}
		token, _ := c.Cookie(cookieName)
		if token == "" {
			token = strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
		}
		if token != "" {
			_ = h.Svc.Logout(c.Request.Context(), token)
		}
		h.clearCookie(c, cookieName)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

// Me 返回当前 claims(给 admin 端用,简洁返回)。
func (h *AuthHandler) Me(c *gin.Context) {
	claims := middleware.MustClaims(c)
	c.JSON(http.StatusOK, gin.H{
		"user_id":    claims.UserID,
		"tenant_id":  claims.TenantID,
		"role":       claims.Role,
		"expires_at": claims.ExpiresAt.Time,
	})
}

// PortalMe 给 portal 端用:在 Me 基础上附带当前企业的服务期信息,前端用于顶部 banner 与到期提醒。
//
// 若 token 是超管 impersonation 签发(claims.Impersonator > 0),响应里带 `impersonator` 段,
// 前端用它显示"以 XX 身份浏览中 · 退出模拟"提示条。
func (h *AuthHandler) PortalMe(c *gin.Context) {
	claims := middleware.MustClaims(c)
	readOnly := jwt.Role(claims.Role) == jwt.RoleOrgUser
	resp := gin.H{
		"user_id":    claims.UserID,
		"tenant_id":  claims.TenantID,
		"role":       claims.Role,
		"expires_at": claims.ExpiresAt.Time,
		"permissions": gin.H{
			"read_only":         readOnly,
			"manage_members":    !readOnly,
			"bind_selfmedia":    true,
			"view_finance":      !readOnly,
			"view_media_square": !readOnly,
		},
	}
	if claims.Impersonator > 0 {
		resp["impersonator"] = gin.H{
			"user_id": claims.Impersonator,
		}
	}
	if h.Tenants != nil && claims.TenantID > 0 {
		if o, err := h.Tenants.Get(claims.TenantID); err == nil {
			b2bEnabled := 0
			if h.B2BShopEnabled != nil && h.B2BShopEnabled(o.ID) {
				b2bEnabled = 1
			}
			resp["tenant"] = gin.H{
				"b2b_shop_enabled":   b2bEnabled,
				"id":                 o.ID,
				"name":               o.Name,
				"display_name":       o.DisplayName,
				"service_plan":       o.ServicePlan,
				"service_started_at": o.ServiceStartedAt,
				"service_expires_at": o.ServiceExpiresAt,
				"days_left":          o.DaysLeft(),
				// cert_status 供门户顶部"认证未通过/审核中"提示栏使用(未通过时发布/投放被门禁拦截)。
				"cert_status": o.CertStatus,
				// storefront_enabled 供「05 立门面」菜单/页面前置门控:关停时菜单隐藏 + 子页展示"未开通"空态,
				// 不再因访问受 StorefrontGate 拦截的接口拿到 403 而触发全页崩溃。
				"storefront_enabled": o.StorefrontEnabled,
				// metric_enabled 供测评页前置判断:关停时直接展示"未开通"空态而非进去再报错。
				"metric_enabled": o.MetricEnabled,
				// selfmedia_enabled 供「自媒体账号管理」菜单/页面前置门控:关停时菜单隐藏 + 接口 403。
				"selfmedia_enabled": o.SelfmediaEnabled,
				// custom_site_enabled / custom_site_limit 供「自定义站点」菜单/页面前置门控与配额提示(迁移0169)。
				"custom_site_enabled": o.CustomSiteEnabled,
				"custom_site_limit":   o.CustomSiteLimit,
				// article_review_required 供投放页文案区分"需审核/免审即发"。
				"article_review_required": o.ArticleReviewRequired,
				// llm_provider_id 供门户「模型切换器」回显当前选用模型;0=平台默认。
				"llm_provider_id": o.LLMProviderID,
				// image_auto_annotate 供图库「上传后自动标注」开关回显;1=自动(默认) 0=手动。
				"image_auto_annotate": o.ImageAutoAnnotate,
				// image_gen_enabled 供门户「AI 生图」前置门控:关闭(0,默认)时隐藏图库 AI 生成、
				// 封面/插图「AI 生成」选项与详情页生图按钮;后端生图接口另有 403 门禁兜底。
				"image_gen_enabled": o.ImageGenEnabled,
				// wechat_ops_enabled 供「运营学堂」菜单/路由前置门控 = 代理/节点总闸(agent_academy_enabled /
				// node_academy_off,迁移0153) ∧ 上级(代理/中心)已配置且启用公众号。任一不满足则其下企业客户
				// 完全不显示运营学堂(菜单隐藏 + 路由 redirect 兜底 + 学堂接口 403)。
				// 0161 的公众号能力闸已收口在 OperationsAcademyEnabled 内(未授权=同未配置,连带隐藏学堂)。
				"wechat_ops_enabled": h.WechatMp != nil &&
					(h.AcademyGate == nil || h.AcademyGate(o.ID)) &&
					h.WechatMp.OperationsAcademyEnabled(o.ID),
				// station_group_enabled 供「站群发布」菜单前置门控:企业未被分配站群(或级联闸关)时隐藏菜单
				// (接口另有 Gate 兜底,迁移0167)。判定=站群级联闸 ∧ 有账号分配,由 app.go 注入的闭包现算。
				"station_group_enabled": h.StationGroupEnabled != nil && h.StationGroupEnabled(o.ID),
			}
		}
	}
	c.JSON(http.StatusOK, resp)
}

// AgentMe 代理端当前用户 + 代理租户信息(名称/Logo 供前端展示)。
func (h *AuthHandler) AgentMe(c *gin.Context) {
	claims := middleware.MustClaims(c)
	resp := gin.H{
		"user_id":    claims.UserID,
		"tenant_id":  claims.TenantID,
		"role":       claims.Role,
		"expires_at": claims.ExpiresAt.Time,
	}
	// 超管"代入代理端"(中心托管)时 token 带 impersonator,透出供前端显示代入横幅 + 退出入口。
	if claims.Impersonator > 0 {
		resp["impersonator"] = gin.H{
			"user_id": claims.Impersonator,
		}
	}
	if h.Tenants != nil && claims.TenantID > 0 {
		if o, err := h.Tenants.Get(claims.TenantID); err == nil {
			var counts map[int64]int64
			if h.ProxySvc != nil {
				counts, _ = h.ProxySvc.AgentAssignedProxyCounts([]int64{o.ID})
			}
			resp["tenant"] = gin.H{
				"proxy_pool_enabled":   o.ProxyPoolEnabled,
				"assigned_proxy_count": counts[o.ID],
				"id":                   o.ID,
				"name":                 o.Name,
				"display_name":         o.DisplayName,
				"logo_url":             o.LogoURL,
				"org_type":             o.OrgType,
				// node_deploy_enabled 供代理端条件渲染「独立部署」菜单/路由(后端接口另有独立门禁,前端隐藏仅为体验)。
				"node_deploy_enabled": o.NodeDeployEnabled,
				// selfmedia_agent_enabled 供代理端条件渲染「为客户开自媒体发文」开关(后端接口另有独立门禁)。
				"selfmedia_agent_enabled": o.SelfmediaAgentEnabled,
				// geo_checkup_enabled 供代理端条件渲染「GEO体检报告」菜单/页面(后端接口另有独立门禁,迁移0158)。
				"geo_checkup_enabled": o.GeoCheckupEnabled,
				// wechat_mp_agent_enabled 供代理端条件渲染商学院「推送渠道(微信公众号)」配置标签
				// (后端 /agent/wechat-mp* 整组另有独立门禁,迁移0161;默认不开放,超管逐代理授权)。
				"wechat_mp_agent_enabled": o.WechatMpAgentEnabled,
				// station_group_agent_enabled 供代理端条件渲染「站群」菜单/页面(后端 /agent/station-group* 另有独立门禁,迁移0166;默认不开放,超管逐代理授权,关闭即完全隐藏)。
				"station_group_agent_enabled": o.StationGroupAgentEnabled,
			}
		}
	}
	c.JSON(http.StatusOK, resp)
}

func (h *AuthHandler) respondLoginErr(c *gin.Context, code string, err error) {
	status := http.StatusUnauthorized
	if code == auth.ErrCodeRoleMismatch || code == auth.ErrCodeWrongEntrance {
		status = http.StatusForbidden
	}
	if code == "" {
		status = http.StatusBadRequest
	}
	c.JSON(status, gin.H{"error": err.Error(), "code": code})
}

func (h *AuthHandler) setCookie(c *gin.Context, name, token string, exp time.Time) {
	maxAge := int(time.Until(exp).Seconds())
	if maxAge <= 0 {
		maxAge = 1
	}
	// path "/" 让所有路由都拿得到;HttpOnly 防 XSS;Secure 仅 HTTPS 站点。
	// 显式 SameSite=Lax:跨站请求不带登录 Cookie,防 CSRF 触发破坏性写操作(如节点更新);
	// 不再依赖浏览器默认、也防未来回归(评审 #7)。绝不可设 None。
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(name, token, maxAge, "/", "", h.SiteHTTPS, true)
}

func (h *AuthHandler) clearCookie(c *gin.Context, name string) {
	c.SetCookie(name, "", -1, "/", "", h.SiteHTTPS, true)
}
