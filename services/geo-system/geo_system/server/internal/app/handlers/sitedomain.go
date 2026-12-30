// sitedomain.go 自定义域名校验 handlers。
//
// 路由(在 app.go 装配):
//
//	POST /api/v1/portal/sites/:id/verify-domain    校验 DNS CNAME / A 记录
//
// 实现策略:
//   - 用 net.LookupCNAME / net.LookupHost 查记录
//   - 命中平台主域中任意一个 → 视为已正确解析
//   - 命中后写 sites.domain_verified_at
package handlers

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/customdomain"
	"github.com/yuanxujie/geo-system/internal/domain/site"
)

// SiteDomainHandler 自定义域名校验。
type SiteDomainHandler struct {
	Sites          *site.Service
	PrimaryHosts   []string // 平台主域,DNS 校验时白名单
	PrimaryDomains []string // 主域(suffix 匹配)
	// LiveCNAMETarget 运行时读取 storefront_cname_target(可空)。让「系统状态一键配置/改靶点」零重启即对
	// 域名校验生效——否则靶点是启动期快照,新设的靶点要重启才认。
	LiveCNAMETarget func() string
	// CertDir 自有域名证书根目录(= cfg.Site.CustomCertsDir),用于读取「签发状态 + 有效期」。
	CertDir string
}

// matchHosts 当前生效的精确匹配白名单(启动期主机 + 运行时靶点)。
func (h *SiteDomainHandler) matchHosts() []string {
	hosts := h.PrimaryHosts
	if h.LiveCNAMETarget != nil {
		if t := strings.TrimSpace(h.LiveCNAMETarget()); t != "" {
			hosts = append(append([]string(nil), hosts...), t)
		}
	}
	return hosts
}

// Verify POST /api/v1/portal/sites/:id/verify-domain
//
// body: 无,使用 sites.custom_domain 字段
//
// 返回:
//
//	200 {ok: true,  cname: "..."}    → 校验通过,已落库 verified_at
//	200 {ok: false, error: "未指向平台,当前 CNAME = ..."}
//	400 错误
func (h *SiteDomainHandler) Verify(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	st, err := h.Sites.GetSite(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}
	domain := strings.ToLower(strings.TrimSpace(st.CustomDomain))
	if domain == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未填自定义域名"})
		return
	}
	if st.ICPNumber == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "国内合规要求:请先填写 ICP 备案号"})
		return
	}

	// 1. 查 CNAME(找不到不致命,继续看 A 记录)
	cname, _ := net.LookupCNAME(domain)
	cname = strings.TrimSuffix(strings.ToLower(cname), ".")
	// 2. 查 A 记录(兜底)
	ips, _ := net.LookupHost(domain)

	if h.hostMatchPlatform(cname) {
		// 通过:落库 verified_at(走专用方法 —— 该字段不在 UpdateSite 白名单,经它会被静默丢弃)
		now := time.Now()
		if err := h.Sites.MarkDomainVerified(cl.TenantID, id, now); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "写入校验时间失败"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true, "cname": cname, "ips": ips})
		return
	}

	// 不命中
	hint := "未指向平台。当前 CNAME = " + cname
	if cname == "" || cname == domain {
		hint = "未配置 CNAME。请在 DNS 商加一条 CNAME 指向 " + strings.Join(h.matchHosts(), " 或 ")
	}
	c.JSON(http.StatusOK, gin.H{"ok": false, "error": hint, "cname": cname, "ips": ips})
}

// TLSStatus GET /api/v1/portal/sites/:id/tls-status
//
// 返回该企业官网自有域名的「签发状态 + 预计签发时间 + 有效期」(见 customdomain.DomainTLSStatus)。
// 资格口径与 cron 自动签一致(已发布 + 有 ICP),并叠加 DNS 校验(未指向平台 acme 无法签出);
// 证书是否已签发以本机证书目录落盘为准。
func (h *SiteDomainHandler) TLSStatus(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	st, err := h.Sites.GetSite(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}
	domain := strings.ToLower(strings.TrimSpace(st.CustomDomain))
	var blockers []string
	if domain != "" {
		if st.DomainVerifiedAt == nil {
			blockers = append(blockers, "完成 DNS 校验")
		}
		if strings.TrimSpace(st.ICPNumber) == "" {
			blockers = append(blockers, "填写 ICP 备案号")
		}
		if st.Status != site.StatusPublished {
			blockers = append(blockers, "发布官网")
		}
	}
	eligible := domain != "" && len(blockers) == 0
	var eligibleSince *time.Time
	if eligible {
		// 已满足条件的时刻 = DNS 校验 / 发布两者中较晚者,作为「已等待」的起点。
		eligibleSince = laterTime(st.DomainVerifiedAt, st.PublishedAt)
	}
	status := customdomain.BuildDomainTLSStatus(customdomain.TLSStatusInput{
		Domain:        domain,
		Eligible:      eligible,
		Blockers:      blockers,
		EligibleSince: eligibleSince,
		CertDir:       h.CertDir,
		Now:           time.Now(),
	})
	c.JSON(http.StatusOK, status)
}

// laterTime 返回两个时间中较晚的非空者(都空返回 nil)。
func laterTime(a, b *time.Time) *time.Time {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	case b.After(*a):
		return b
	default:
		return a
	}
}

// hostMatchPlatform 判断 cname 是否指向平台主域(精确 OR suffix)。
func (h *SiteDomainHandler) hostMatchPlatform(cname string) bool {
	cname = strings.ToLower(strings.TrimSpace(cname))
	if cname == "" {
		return false
	}
	for _, p := range h.matchHosts() {
		if strings.EqualFold(cname, strings.TrimSpace(p)) {
			return true
		}
	}
	for _, d := range h.PrimaryDomains {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" && (cname == d || strings.HasSuffix(cname, "."+d)) {
			return true
		}
	}
	return false
}
