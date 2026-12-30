// customdomain_setup.go 超管「自有域名 HTTPS 一键全自动装置」(控制台 → 系统状态)。
//
// 路由(app.go 装配,super_admin 鉴权):
//
//	GET  /api/v1/admin/sys/customdomain/preflight          只读体检(逐项状态)
//	POST /api/v1/admin/sys/customdomain/provision          一键配置(同步装置 + 热启用对账 + 异步装 acme)
//	GET  /api/v1/admin/sys/customdomain/provision/progress acme 安装进度(轮询)
//	POST /api/v1/admin/sys/customdomain/cname-target       写入 storefront_cname_target(DNS 靶点)
//	POST /api/v1/admin/sys/customdomain/acme-email         写入 ACME 注册邮箱
//
// 整套零重启热生效:nginx 站点/目录/权限/acme 即时就位,reconciler 现场构造、tls 令牌热换发。
// 令牌只在服务端生成、从不下发前端。仅 Linux(宝塔/标准 nginx)生效,Windows 返回不可用。
package handlers

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/customdomain"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

// acmeEmailRe ACME 注册邮箱基础格式(防把非法值传给 acme.sh / Let's Encrypt 浪费签发限额)。
var acmeEmailRe = regexp.MustCompile(`^[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}$`)

// safeNginxPath nginx 可执行路径安全字符集(仅字母数字与 _ . / -);防经 sh -c 的 reconciler 命令注入。
var safeNginxPath = regexp.MustCompile(`^[A-Za-z0-9_./\-]+$`)

// CustomDomainOps 一键装置需要的 app 能力(由 *app.App 实现;接口放这里以免 handlers→app 成环)。
type CustomDomainOps interface {
	ReconcilerRunning() bool
	EnableReconcile(confPath, testCmd, reloadCmd string) error
	CurrentTLSToken() string
	SetTLSToken(string)
	ACMEEmail() string   // 当前生效 ACME 邮箱热值(零重启反映改动)
	SetACMEEmail(string) // 设置热值(与持久化到 config 配合)
	PersistSite(mutate func(*config.SiteConfig)) error
	ConfigPath() string
}

// CustomDomainSetupHandler 自有域名 HTTPS 一键装置。
type CustomDomainSetupHandler struct {
	Ops      CustomDomainOps
	Cfg      *config.Config
	Settings *systemsettings.Service
	Setup    *customdomain.Setup
	IsNode   bool
}

// varName nginx map 变量前缀(node / center)。
func (h *CustomDomainSetupHandler) varName() string {
	if h.IsNode {
		return "node"
	}
	return "center"
}

// acmeWebroot ACME HTTP-01 webroot(随形态)。
func (h *CustomDomainSetupHandler) acmeWebroot() string {
	if h.IsNode {
		return node.NodeACMEWebroot
	}
	return "/www/wwwroot/java_node_ssl"
}

// backendAddr 本机后端地址(127.0.0.1:<port>),据监听地址推导。
func (h *CustomDomainSetupHandler) backendAddr() string {
	port := "8200"
	if h.IsNode {
		port = "8300"
	}
	if addr := strings.TrimSpace(h.Cfg.Server.Addr); addr != "" {
		if i := strings.LastIndex(addr, ":"); i >= 0 && i+1 < len(addr) {
			port = addr[i+1:]
		}
	}
	return "127.0.0.1:" + port
}

// siteParams 据当前 config / 形态 / 环境组装同步装置参数。
func (h *CustomDomainSetupHandler) siteParams() customdomain.SiteParams {
	return customdomain.SiteParams{
		VarName:     h.varName(),
		BackendAddr: h.backendAddr(),
		CertDir:     h.Cfg.Site.CustomCertsDir,
		DomainsConf: h.Cfg.Site.CustomDomainsConf,
		AcmeWebroot: h.acmeWebroot(),
		NginxBin:    customdomain.NginxBin(),
		IncludeDir:  customdomain.IncludeDir(),
		Root:        customdomain.IsRoot(),
	}
}

func (h *CustomDomainSetupHandler) cnameTarget() string {
	if h.Settings == nil {
		return ""
	}
	return strings.TrimSpace(h.Settings.String(systemsettings.CatGeneral, systemsettings.KeyStorefrontCNAMETarget))
}

// Preflight GET /preflight 只读体检。
func (h *CustomDomainSetupHandler) Preflight(c *gin.Context) {
	pf := customdomain.RunPreflight(customdomain.PreflightInput{
		VarName:          h.varName(),
		CertDir:          h.Cfg.Site.CustomCertsDir,
		DomainsConf:      h.Cfg.Site.CustomDomainsConf,
		AcmeWebroot:      h.acmeWebroot(),
		CNAMETarget:      h.cnameTarget(),
		ACMEEmail:        strings.TrimSpace(h.Ops.ACMEEmail()),
		ReconcileRunning: h.Ops.ReconcilerRunning(),
		TokenConfigured:  h.Ops.CurrentTLSToken() != "",
	})
	c.JSON(http.StatusOK, pf)
}

// Provision POST /provision 一键配置。
//
// body(可选):{acme_email, cname_target} —— 若带则先落库,再装置。
func (h *CustomDomainSetupHandler) Provision(c *gin.Context) {
	var req struct {
		ACMEEmail   string `json:"acme_email"`
		CNAMETarget string `json:"cname_target"`
	}
	_ = c.ShouldBindJSON(&req) // body 可空

	// 0. 入参先落库(幂等):邮箱 → config;靶点 → settings。
	// email:本次有效邮箱(req 优先,回落当前热值)。用本地变量贯穿全程。
	email := strings.TrimSpace(h.Ops.ACMEEmail())
	if e := strings.TrimSpace(req.ACMEEmail); e != "" {
		if !acmeEmailRe.MatchString(e) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "邮箱格式不正确"})
			return
		}
		email = e
		h.Ops.SetACMEEmail(e) // 热值即时生效
		if err := h.Ops.PersistSite(func(s *config.SiteConfig) { s.AutocertEmail = e }); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "保存 ACME 邮箱失败: " + err.Error()})
			return
		}
	}
	if t := strings.TrimSpace(req.CNAMETarget); t != "" && h.Settings != nil {
		if !isPlausibleDomain(strings.ToLower(t)) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "CNAME 靶点不是合法域名"})
			return
		}
		if err := h.Settings.Set(systemsettings.CatGeneral, systemsettings.KeyStorefrontCNAMETarget, t); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "保存 CNAME 靶点失败: " + err.Error()})
			return
		}
	}

	p := h.siteParams()
	if p.NginxBin == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未找到 nginx 可执行(宝塔默认 /www/server/nginx/sbin/nginx);无法自动接管"})
		return
	}
	if p.IncludeDir == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未发现 nginx 自动包含目录(宝塔 vhost / 标准 conf.d);请手动 include 站点"})
		return
	}
	// nginx 路径会进 config 的 NginxTestCmd/ReloadCmd,经 reconciler 的 sh -c 执行;含 shell 元字符则拒绝。
	if !safeNginxPath.MatchString(p.NginxBin) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "nginx 路径含非法字符,拒绝自动配置:" + p.NginxBin})
		return
	}

	var notes []string

	// 1. 证书目录 / ACME webroot / server_name 占位 + 权限 + 自签兜底证书。
	dirNotes, err := customdomain.EnsureDirs(p)
	notes = append(notes, dirNotes...)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "notes": notes})
		return
	}

	// 2. 写 nginx 站点并 reload(失败自动回滚,不破坏现网)。
	siteNote, reloaded, err := customdomain.WriteSite(p)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "notes": notes})
		return
	}
	notes = append(notes, siteNote)
	// 配置已写且校验通过、但 reload 未成功(如 master 未运行):明确标记,前端要醒目提示,
	// 不能让用户以为已生效(站点要等 nginx 真正 reload/重启后才服务客户域名)。
	if !reloaded {
		notes = append(notes, "⚠ nginx 站点已写入并通过校验,但自动 reload 未成功,请手动 reload/启动 nginx 使其生效")
	}

	// 3. 令牌:无则服务端生成(从不下发);热换发 + 持久化到 config(cron 经 config 读取)。
	token := h.Ops.CurrentTLSToken()
	if token == "" {
		t, err := randomToken()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "生成签发令牌失败(系统随机源异常):" + err.Error(), "notes": notes})
			return
		}
		token = t
		h.Ops.SetTLSToken(token)
	}

	// 4. nginx 命令用绝对路径(宝塔 nginx 常不在进程 PATH);路径单引号包裹(防 sh -c 元字符);非 root 前缀 sudo。
	testCmd := "'" + p.NginxBin + "' -t"
	reloadCmd := "'" + p.NginxBin + "' -s reload"
	if !p.Root {
		testCmd = "sudo " + testCmd
		reloadCmd = "sudo " + reloadCmd
	}

	// 5. 持久化 config(重启后仍生效)。
	if err := h.Ops.PersistSite(func(s *config.SiteConfig) {
		s.NginxReconcileEnabled = true
		s.CustomCertsDir = p.CertDir
		s.CustomDomainsConf = p.DomainsConf
		s.NginxTestCmd = testCmd
		s.NginxReloadCmd = reloadCmd
		s.TLSCronToken = token
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "持久化配置失败: " + err.Error(), "notes": notes})
		return
	}

	// 6. 热构造并启动对账(零重启)。
	if err := h.Ops.EnableReconcile(p.DomainsConf, testCmd, reloadCmd); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "启用对账失败: " + err.Error(), "notes": notes})
		return
	}
	notes = append(notes, "域名对账已即时启用(无需重启)")

	// 7. 异步装 acme.sh + 账户 + crontab(慢,进度轮询)。需要邮箱(用第 0 步算好的有效值)。
	acmeStarted := false
	if email == "" {
		notes = append(notes, "未填 ACME 邮箱,已跳过 acme 自动安装;填邮箱后重跑「一键配置」即可")
	} else if script := customdomain.ResolveSetupScript(); script == "" {
		notes = append(notes, "未找到 geo-cert-setup.sh(发布包 deploy/scripts/);请手动跑该脚本装 acme")
	} else if err := h.Setup.Run(script, email, h.Ops.ConfigPath(), "http://"+h.backendAddr(), h.acmeWebroot()); err != nil {
		notes = append(notes, "acme 安装未启动:"+err.Error())
	} else {
		acmeStarted = true
		notes = append(notes, "正在后台安装 acme.sh 并写自动续期任务,进度见下方")
	}

	c.JSON(http.StatusOK, gin.H{
		"ok":                 true,
		"notes":              notes,
		"reconcile_running":  h.Ops.ReconcilerRunning(),
		"acme_setup_started": acmeStarted,
		"cname_target":       h.cnameTarget(),
	})
}

// ProvisionProgress GET /provision/progress acme 安装进度。
func (h *CustomDomainSetupHandler) ProvisionProgress(c *gin.Context) {
	c.JSON(http.StatusOK, h.Setup.Progress())
}

// SetCNAMETarget POST /cname-target body:{target}
func (h *CustomDomainSetupHandler) SetCNAMETarget(c *gin.Context) {
	if h.Settings == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "settings service 未初始化"})
		return
	}
	var req struct {
		Target string `json:"target"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	target := strings.TrimSpace(req.Target)
	if target != "" && !isPlausibleDomain(strings.ToLower(target)) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "CNAME 靶点不是合法域名"})
		return
	}
	if err := h.Settings.Set(systemsettings.CatGeneral, systemsettings.KeyStorefrontCNAMETarget, target); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "target": target})
}

// SetACMEEmail POST /acme-email body:{email}
func (h *CustomDomainSetupHandler) SetACMEEmail(c *gin.Context) {
	var req struct {
		Email string `json:"email"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	email := strings.TrimSpace(req.Email)
	if email != "" && !acmeEmailRe.MatchString(email) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "邮箱格式不正确"})
		return
	}
	h.Ops.SetACMEEmail(email) // 热值即时生效
	if err := h.Ops.PersistSite(func(s *config.SiteConfig) { s.AutocertEmail = email }); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "email": email})
}

// randomToken 生成 48 hex(24 字节)随机令牌。crypto/rand 失败则返回错误(绝不退化到可预测令牌
// ——该令牌守护 tls-pending 签发清单;零字节兜底会得到固定可猜串,反成安全隐患)。
func randomToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
