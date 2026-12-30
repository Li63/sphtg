// branding.go 套牌品牌 handler:代理维护自己品牌/域名 + 公开按 host 解析 + 超管只读总览。
package handlers

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/branding"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

// ── 代理:维护自己的品牌与域名 ────────────────────────────────────────────────

type BrandingHandler struct {
	Svc            *branding.Service
	PrimaryHosts   []string // DNS 校验白名单(平台主机 + CNAME 目标)
	PrimaryDomains []string // 主域(suffix 匹配)
	CNAMETarget    string   // 给前端展示的 CNAME 目标提示(启动期快照)
	// LiveCNAMETarget 运行时读取 storefront_cname_target(可空)。让「系统状态一键配置/改靶点」零重启即对
	// 白标域名校验与提示生效——否则靶点是启动期快照,新设的靶点要重启才认。
	LiveCNAMETarget func() string
}

// liveTarget 当前生效靶点(运行时优先,回落启动期快照)。
func (h *BrandingHandler) liveTarget() string {
	if h.LiveCNAMETarget != nil {
		if t := strings.TrimSpace(h.LiveCNAMETarget()); t != "" {
			return t
		}
	}
	return h.CNAMETarget
}

// matchHosts 当前生效的精确匹配白名单(启动期主机 + 运行时靶点)。
func (h *BrandingHandler) matchHosts() []string {
	hosts := h.PrimaryHosts
	if t := h.liveTarget(); t != "" {
		hosts = append(append([]string(nil), hosts...), t)
	}
	return hosts
}

// Get GET /api/v1/agent/branding
func (h *BrandingHandler) Get(c *gin.Context) {
	cl := middleware.MustClaims(c)
	b, err := h.Svc.Get(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"branding": gin.H{
			"brand_name":         b.BrandName,
			"logo_url":           b.LogoURL,
			"primary_color":      b.PrimaryColor(),
			"subdomain":          b.Subdomain,
			"custom_domain":      b.CustomDomain,
			"domain_verified_at": b.DomainVerifiedAt,
			"icp_number":         b.ICPNumber,
			"gongan_beian":       b.GonganBeian,
		},
		"base_domain":  h.Svc.BaseDomain(),
		"cname_target": h.liveTarget(),
		// 是否已手动上传该自有域名的证书(已上传则走手动证书,cron 自动签会跳过不覆盖)。
		"custom_cert_uploaded": h.Svc.HasManualCert(cl.TenantID),
	})
}

// TLSStatus GET /api/v1/agent/branding/tls-status
//
// 返回该代理白标自有域名的「签发状态 + 预计签发时间 + 有效期」(见 customdomain.DomainTLSStatus)。
func (h *BrandingHandler) TLSStatus(c *gin.Context) {
	cl := middleware.MustClaims(c)
	st, err := h.Svc.DomainTLSStatus(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, st)
}

// UploadCustomCert POST /api/v1/agent/branding/custom-domain/cert
// body: {fullchain, key}  —— 代理为自己的自有域名手动上传证书(与自动签二选一,上传优先)。
func (h *BrandingHandler) UploadCustomCert(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Fullchain string `json:"fullchain" binding:"required"`
		Key       string `json:"key" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SaveCustomCert(cl.TenantID, req.Fullchain, req.Key); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// DeleteCustomCert DELETE /api/v1/agent/branding/custom-domain/cert
// 移除手动上传的证书,改回平台自动签(cron 下次重新签发)。
func (h *BrandingHandler) DeleteCustomCert(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if err := h.Svc.DeleteCustomCert(cl.TenantID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Save PUT /api/v1/agent/branding  body: {brand_name, logo_url, primary_color}
func (h *BrandingHandler) Save(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		BrandName    string `json:"brand_name"`
		LogoURL      string `json:"logo_url"`
		PrimaryColor string `json:"primary_color"`
		ICPNumber    string `json:"icp_number"`
		GonganBeian  string `json:"gongan_beian"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.Save(cl.TenantID, req.BrandName, req.LogoURL, req.PrimaryColor, req.ICPNumber, req.GonganBeian); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SavePortalNav PUT /api/v1/agent/branding/portal-nav
// 已废弃：企业控制台导航现由平台统一配置。保留端点用于给旧版 agent-web 明确提示。
func (h *BrandingHandler) SavePortalNav(c *gin.Context) {
	c.JSON(http.StatusGone, gin.H{"error": "企业控制台导航已改为平台统一配置，请联系平台管理员在系统设置中修改"})
}

// SetSubdomain PUT /api/v1/agent/branding/subdomain  body: {subdomain}
func (h *BrandingHandler) SetSubdomain(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Subdomain string `json:"subdomain"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SetSubdomain(cl.TenantID, req.Subdomain); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCustomDomain PUT /api/v1/agent/branding/custom-domain  body: {custom_domain}
func (h *BrandingHandler) SetCustomDomain(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		CustomDomain string `json:"custom_domain"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SetCustomDomain(cl.TenantID, req.CustomDomain); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// VerifyCustomDomain POST /api/v1/agent/branding/custom-domain/verify
func (h *BrandingHandler) VerifyCustomDomain(c *gin.Context) {
	cl := middleware.MustClaims(c)
	ok, cname, ips, err := h.Svc.VerifyCustomDomain(cl.TenantID, h.matchHosts(), h.PrimaryDomains)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if ok {
		c.JSON(http.StatusOK, gin.H{"ok": true, "cname": cname, "ips": ips})
		return
	}
	hint := "未指向平台。当前 CNAME = " + cname
	if cname == "" {
		hint = "未检测到 CNAME。请在 DNS 服务商添加一条 CNAME 指向 " + h.cnameHint()
	}
	c.JSON(http.StatusOK, gin.H{"ok": false, "error": hint, "cname": cname, "ips": ips})
}

func (h *BrandingHandler) cnameHint() string {
	if t := h.liveTarget(); t != "" {
		return t
	}
	return strings.Join(h.PrimaryHosts, " 或 ")
}

// ── 公开:按 host 解析品牌(无需登录) ─────────────────────────────────────────

type BrandingPublicHandler struct {
	Svc      *branding.Service
	Settings *systemsettings.Service // 未命中代理品牌时回落平台默认(site_name/logo)
}

// Resolve GET /api/v1/public/branding?host=<域名>
// 命中代理品牌 → {matched:true, ...};未命中 → {matched:false}(前端回落平台默认)。
func (h *BrandingPublicHandler) Resolve(c *gin.Context) {
	host := c.Query("host")
	if host == "" {
		host = c.Request.Host
	}
	r, err := h.Svc.ResolveByHost(host)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 备案与品牌口径刻意不同:品牌在代理二级域名上也套代理品牌;但备案按"自有域名归属"——
	// 仅当 host 命中代理【自有已验证域名】才用代理备案(命中后即便为空也不回落,平台号不上代理域名);
	// 二级域名 / 平台主域 / 未命中 → 平台默认备案。
	icp, gongan, matchedFiling := h.Svc.FilingByCustomDomain(host)
	if !matchedFiling && h.Settings != nil {
		icp = h.Settings.String(systemsettings.CatGeneral, systemsettings.KeyICPNumber)
		gongan = h.Settings.String(systemsettings.CatGeneral, systemsettings.KeyGonganBeian)
	}
	icp = strings.TrimSpace(icp)
	gongan = strings.TrimSpace(gongan)
	resp := gin.H{
		"icp_number":   icp,
		"icp_link":     icpFilingLink(icp),
		"gongan_beian": gongan,
		"gongan_link":  gonganFilingLink(gongan),
	}
	// 平台配置对直营网点与所有代理下属企业强制一致，不依赖当前 host。
	if h.Settings != nil {
		resp["portal_nav"] = h.Settings.PortalNav()
	}

	if r != nil {
		resp["matched"] = true
		resp["brand_name"] = r.BrandName
		resp["logo_url"] = r.LogoURL
		resp["primary_color"] = r.PrimaryColor
		resp["theme_tokens"] = r.ThemeTokens
		c.JSON(http.StatusOK, resp)
		return
	}
	// 未命中代理品牌 → 回落平台默认(超管 systemsettings;独立节点=节点自己的设置)。
	// 始终返回 brand_name/logo_url,使前端兜底来自后端单一可配置源,而非硬编码。
	var siteName, logoURL string
	if h.Settings != nil {
		siteName = strings.TrimSpace(h.Settings.String(systemsettings.CatGeneral, systemsettings.KeySiteName))
		logoURL = strings.TrimSpace(h.Settings.String(systemsettings.CatGeneral, systemsettings.KeySiteLogoURL))
	}
	resp["matched"] = false
	resp["brand_name"] = siteName
	resp["logo_url"] = logoURL
	resp["primary_color"] = ""
	c.JSON(http.StatusOK, resp)
}

// ── 超管:全部代理品牌只读总览 ───────────────────────────────────────────────

type BrandingAdminHandler struct {
	Svc *branding.Service
}

// List GET /api/v1/admin/brandings
func (h *BrandingAdminHandler) List(c *gin.Context) {
	rows, err := h.Svc.List()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}
