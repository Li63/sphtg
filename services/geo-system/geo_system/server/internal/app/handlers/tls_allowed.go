// tls_allowed.go 回答"某 host 是否为本平台已登记、允许自动签发证书的自有域名"。
//
// 用途:nginx 终止 TLS 的部署里,Go 内置 autocert 用不上;自有域名的 HTTPS 由反代按需自动签
// (OpenResty lua-resty-auto-ssl 的 allow_domain,或 Caddy on-demand TLS 的 ask)。反代在为某 host
// 申请证书前先打这个接口,只给【已登记】域名签,避免被任意 host 触发签发打满 Let's Encrypt 限额/被滥用。
//
// 判定口径与 sitetls autocert HostPolicy 完全一致(单一事实来源):
//   - 企业 AI 官网自有域名:站点 status=published 且有 ICP 备案号;
//   - 代理白标自有域名:custom_domain 已通过 DNS 校验(domain_verified_at 非空)。
package handlers

import (
	"net"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/branding"
	"github.com/yuanxujie/geo-system/internal/domain/site"
)

type TLSAllowedHandler struct {
	Sites    *site.Service     // 企业 AI 官网自有域名(已发布 + ICP)
	Branding *branding.Service // 代理白标自有域名(已 DNS 校验)
}

// Check GET /api/v1/public/tls-allowed?host=<域名>
// 允许 → 200 {allowed:true};不允许 → 404 {allowed:false}。反代据 HTTP 状态码决定是否签发。
func (h *TLSAllowedHandler) Check(c *gin.Context) {
	host := normalizeTLSHost(c.Query("host"))
	if host == "" {
		host = normalizeTLSHost(c.Query("domain"))
	}
	if host == "" {
		c.JSON(http.StatusBadRequest, gin.H{"allowed": false, "error": "host required"})
		return
	}
	// 代理白标自有域名(已 DNS 校验通过)
	if h.Branding != nil && h.Branding.AllowsHost(host) {
		c.JSON(http.StatusOK, gin.H{"allowed": true})
		return
	}
	// 企业 AI 官网自有域名(已发布 + 有 ICP 备案号)
	if h.Sites != nil {
		if st, err := h.Sites.GetSiteByCustomDomain(host); err == nil && st != nil && st.ICPNumber != "" {
			c.JSON(http.StatusOK, gin.H{"allowed": true})
			return
		}
	}
	c.JSON(http.StatusNotFound, gin.H{"allowed": false})
}

// TLSPendingHandler 列出"应当持有证书"的自有域名,供本机 cron 脚本拉取后用 acme.sh 自动签。
// 用令牌保护(令牌空 → 接口关闭);脚本带 ?token= 调用。
//
// TokenFn 优先(支持「一键配置」运行时热生成令牌、零重启即生效);为 nil 时回落到启动期 Token。
type TLSPendingHandler struct {
	Sites    *site.Service
	Branding *branding.Service
	Token    string
	TokenFn  func() string
}

// token 取当前生效令牌(热值优先)。
func (h *TLSPendingHandler) token() string {
	if h.TokenFn != nil {
		if t := h.TokenFn(); t != "" {
			return t
		}
	}
	return h.Token
}

// List GET /api/v1/public/tls-pending?token=<令牌>
// 返回 {domains:[...]} —— 已 DNS 校验的代理自有域名 + 已发布且有 ICP 的企业官网域名(去重)。
// 脚本据此逐个 acme.sh 签发(脚本自行跳过已有 .manual 标记的域名,避免覆盖手动证书)。
func (h *TLSPendingHandler) List(c *gin.Context) {
	tok := h.token()
	if tok == "" || c.Query("token") != tok {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	seen := map[string]bool{}
	out := make([]string, 0, 32)
	add := func(ds []string) {
		for _, d := range ds {
			d = normalizeTLSHost(d)
			// 仅放行形态合法的域名:站点端 custom_domain 未做格式校验,这里兜底过滤,
			// 防止 ..、前导点、无点串等异常值进入 cron → acme.sh,浪费签发限额/留下垃圾目录。
			if d != "" && !seen[d] && isPlausibleDomain(d) {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	if h.Branding != nil {
		if ds, err := h.Branding.VerifiedCustomDomains(); err == nil {
			add(ds)
		}
	}
	if h.Sites != nil {
		if ds, err := h.Sites.CertEligibleDomains(); err == nil {
			add(ds)
		}
	}
	c.JSON(http.StatusOK, gin.H{"domains": out})
}

// plausibleDomainRe 合法 FQDN:至少一个点、各 label 1-63 位、不以 . 或 - 开头/结尾、无连续点。
var plausibleDomainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// isPlausibleDomain 兜底域名形态校验(下发给 cron→acme.sh 前),排除 ..、前导点、无点串等异常值。
func isPlausibleDomain(d string) bool {
	return len(d) <= 253 && plausibleDomainRe.MatchString(d)
}

// normalizeTLSHost 小写、去端口、去首尾空白(与 branding 内部口径一致)。
func normalizeTLSHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host
}
