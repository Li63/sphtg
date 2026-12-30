// handlers/dashboard_share.go 企业「AI 数据看板」公开分享:
//   - buildDashboardShareURL  构造公开分享链接(归属代理白标域名优先,否则平台域名)
//   - AIDashboardPublicHandler 无需登录的公开端点,按 ?code=<token> 返回看板数据 + 出品方品牌
//
// 看板不进企业自己的 portal。超管/代理逐企业开启后拿到一个分享链接,发给谁谁就能看。
// 出品方品牌按 token 归属解析:超管直客→平台品牌,代理客户→代理品牌(白标),与登录页一致。
package handlers

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/branding"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// dashboardSharePath 公开看板页的完整路径。portal-web 的 vite base 是 /portal/,
// SPA 挂在 /portal/* 下(根 / 重定向到 /portal/,登录在 /portal/login),
// 故公开看板页实际 URL 是 <host>/portal/ai-report?code=<token>。
const dashboardSharePath = "/portal/ai-report"

// buildDashboardShareURL 构造企业 AI 数据看板的公开分享链接。
//
// host 解析:企业归属某代理且该代理已验证白标自有域名 → 用代理域名(白标);否则平台 site URL。
// 公开页内的出品方品牌再按 token 归属解析一次,故即便落到平台域名,页面内容仍是代理品牌、不泄平台。
// siteBase 形如 https://geo.example.com;为空时回退相对路径(由前端补 origin)。
func buildDashboardShareURL(siteBase string, br *branding.Service, org *tenant.Organization, token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	base := strings.TrimRight(strings.TrimSpace(siteBase), "/")
	if org != nil && org.ParentAgentID > 0 && br != nil {
		if b, err := br.Get(org.ParentAgentID); err == nil && b != nil &&
			b.CustomDomain != "" && b.DomainVerifiedAt != nil {
			base = "https://" + strings.TrimRight(b.CustomDomain, "/")
		}
	}
	return base + dashboardSharePath + "?code=" + token
}

// AIDashboardPublicHandler 公开看板端点(无鉴权,按 token 取数据)。
type AIDashboardPublicHandler struct {
	Tenants  *tenant.Service
	Metric   *metric.Service
	Branding *branding.Service
	Settings *systemsettings.Service
	Fab      DashboardFabGate // 真假参半授权门禁:未授权代理的客户看板一律纯真装配(权威门禁)
}

// dashboardPublisherBrand 公开页"出品方"品牌(白标):平台默认 → 代理品牌覆盖。
type dashboardPublisherBrand struct {
	Name         string `json:"name"`
	LogoURL      string `json:"logo_url"`
	PrimaryColor string `json:"primary_color"`
	ICPNumber    string `json:"icp_number"`
	GonganBeian  string `json:"gongan_beian"`
	// 备案可点击链接(由备案号文字推导,口径同站点 SSR / 控制台页脚):
	// ICP → 工信部 beian.miit.gov.cn;公安网备 → beian.mps.gov.cn 查询页(抽号里数字)。
	ICPLink    string `json:"icp_link"`
	GonganLink string `json:"gongan_link"`
}

// resolvePublisherBrand 解析某租户应展示的出品方品牌,严格按归属套牌:
//   - 归属某代理 → 只认该代理的品牌;代理未配 → 回落中性词「AI 测评报告」,绝不回落平台真名(白标命门)。
//   - 超管直客 → 用平台 systemsettings 品牌;未配 → 回落中性词。
//
// 修正点:原实现把平台 site_name/备案 在代理品牌之前无条件套上,代理未配品牌的客户看板会泄露
// 平台真名。改为按归属分流后,平台品牌只兜底直属客户,代理客户与平台彻底隔离。
func (h *AIDashboardPublicHandler) resolvePublisherBrand(tenantID int64) dashboardPublisherBrand {
	b := dashboardPublisherBrand{Name: metric.NeutralPublisher}

	belongsToAgent := false
	if h.Branding != nil {
		r, agent, err := h.Branding.ResolvePublisher(tenantID)
		if err != nil {
			// DB 故障无法判断归属:安全起见直接返回中性词,绝不冒险回落平台真名(白标命门)。
			return b
		}
		belongsToAgent = agent
		if r != nil {
			if r.BrandName != "" {
				b.Name = r.BrandName
			}
			b.LogoURL = r.LogoURL
			b.PrimaryColor = r.PrimaryColor
			b.ICPNumber = r.ICPNumber
			b.GonganBeian = r.GonganBeian
		}
	}
	// 仅直属客户回落平台品牌;代理客户(含代理未配品牌)保持上面的代理品牌或中性词,不泄露平台。
	if !belongsToAgent && h.Settings != nil {
		if v := strings.TrimSpace(h.Settings.String(systemsettings.CatGeneral, systemsettings.KeySiteName)); v != "" {
			b.Name = v
		}
		b.LogoURL = strings.TrimSpace(h.Settings.String(systemsettings.CatGeneral, systemsettings.KeySiteLogoURL))
		b.ICPNumber = strings.TrimSpace(h.Settings.String(systemsettings.CatGeneral, systemsettings.KeyICPNumber))
		b.GonganBeian = strings.TrimSpace(h.Settings.String(systemsettings.CatGeneral, systemsettings.KeyGonganBeian))
	}
	// 备案可点击链接:由备案号文字推导(空号 → 空链接),与 filing.go / 站点页脚同口径。
	b.ICPLink = icpFilingLink(b.ICPNumber)
	b.GonganLink = gonganFilingLink(b.GonganBeian)
	return b
}

// Get GET /api/v1/public/ai-dashboard?code=<token>
//
// 公开免登录:按 token 找企业 → 校验看板已开启 → 按企业 fake_ratio 装配看板 → 附出品方品牌。
// 找不到 / 未开启一律 404(不区分,避免 token 探测)。绝不返回真假比例等内部字段。
func (h *AIDashboardPublicHandler) Get(c *gin.Context) {
	if h.Tenants == nil || h.Metric == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "看板服务未就绪"})
		return
	}
	code := strings.TrimSpace(c.Query("code"))
	if code == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少分享码"})
		return
	}
	org, err := h.Tenants.GetByDashboardToken(code)
	// 未开启 / 企业被停用(status!=1) / 已迁出到 node(migrated:中心侧为只读归档,数据可能陈旧、
	// 与 node 实时看板分叉)一律 404(不区分,避免 token 探测)。org==nil 短路保护 Migrated()。
	if err != nil || org == nil || org.DashboardEnabled != 1 || org.Status != 1 || org.Migrated() {
		c.JSON(http.StatusNotFound, gin.H{"error": "看板不存在或已关闭"})
		return
	}

	// 真假参半授权门禁(权威):未授权代理的客户一律按 0(纯真)装配,无论库里存的比例为多少,
	// 也无论是否被绕过设置接口/前端直接改库。保护出品方声誉。
	// 走带短 TTL 缓存的版本:公开免登录端点削掉重复命中/被刷 token 时落在 DB 的重聚合压力。
	data, err := h.Metric.BuildAIDashboardCached(c.Request.Context(), org.ID, h.Fab.EffectiveRatio(org))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "看板生成失败"})
		return
	}

	subject := strings.TrimSpace(org.DisplayName)
	if subject == "" {
		subject = org.Name
	}

	// 看板数据可能随 ratio/真实数据变化,且确定性按 tenant 播种,缓存 5 分钟即可。
	c.Header("Cache-Control", "public, max-age=300")
	c.JSON(http.StatusOK, gin.H{
		"subject_name": subject,
		// 企业客户(被测主体)自己在前端设置的 logo;与出品方(代理/中心)品牌相互独立,各显各的。
		"subject_logo": strings.TrimSpace(org.LogoURL),
		"brand":        h.resolvePublisherBrand(org.ID),
		"dashboard":    data,
		"generated_at": time.Now(),
	})
}
