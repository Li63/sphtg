// Package customdomain 「客户自有域名 HTTPS」一键全自动装置(控制台 → 系统状态)。
//
// 运行期签发/续期/server_name 对账本来就全自动;本包补齐唯一还需人肉的「一次性装置」,
// 让超管在控制台点一下就把以下全部就位(零重启热生效):
//   - 客户域名 nginx 站点(stock 变量证书方案)写进 Web 服务器自动包含目录(宝塔 vhost / 标准 conf.d)
//     并 nginx -t && nginx -T 确认加载后 reload(失败自动撤销,绝不破坏现网);
//   - 证书目录 / ACME webroot / server_name 清单占位,权限设为 nginx worker(宝塔 www)可读;
//   - 自签兜底证书(无 SNI 老客户端不至于握手直接失败);
//   - acme.sh + Let's Encrypt 账户 + crontab(异步,见 setup.go)。
//
// 本包只负责「能在本机可靠探测/执行」的部分;config 持久化、reconciler 热构造、token 热更新、
// storefront_cname_target 写入由 app 层在 handler 里编排(见 handlers/customdomain_setup.go)。
//
// 设计取向:每一步幂等、best-effort、失败可回滚;探测全程只读。仅 Linux 生效,Windows 返回占位。
package customdomain

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/infra/nginx"
)

// baotaNginxBin / baotaVhostDir / baotaPanel 宝塔约定路径(探测用,非硬依赖)。
const (
	baotaNginxBin = "/www/server/nginx/sbin/nginx"
	baotaVhostDir = "/www/server/panel/vhost/nginx"
	baotaPanel    = "/www/server/panel"
)

// stdIncludeDirs 标准发行版里被默认 nginx.conf 的 http{} 自动 include 的目录候选。
var stdIncludeDirs = []string{"/etc/nginx/conf.d", "/etc/nginx/http.d"}

// siteFileName 站点文件名(放进自动包含目录;与 server_name 清单文件名不同,后者被本站点 include)。
const siteFileName = "geo-customer-domains.site.conf"

// IsBaota 是否宝塔面板环境(据面板目录存在判定)。
func IsBaota() bool {
	fi, err := os.Stat(baotaPanel)
	return err == nil && fi.IsDir()
}

// IsRoot 进程是否以 root 运行(非 Windows)。root 下 nginx 命令无需 sudo,且 acme/cron 写盘属主为 root。
func IsRoot() bool {
	return runtime.GOOS != "windows" && os.Geteuid() == 0
}

// NginxBin 解析 nginx 可执行绝对路径:优先宝塔固定位置(常不在 PATH),否则查 PATH;找不到返回空。
func NginxBin() string {
	if fi, err := os.Stat(baotaNginxBin); err == nil && !fi.IsDir() {
		return baotaNginxBin
	}
	if p, err := exec.LookPath("nginx"); err == nil {
		return p
	}
	return ""
}

// IncludeDir 解析「写进去就会被 nginx 主配自动 include」的目录:宝塔 vhost 优先,其次标准 conf.d。
// 找不到返回空(此时只能让运维手动 include)。
func IncludeDir() string {
	if fi, err := os.Stat(baotaVhostDir); err == nil && fi.IsDir() {
		return baotaVhostDir
	}
	for _, d := range stdIncludeDirs {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			return d
		}
	}
	return ""
}

// acmeBinCandidates 可能的 acme.sh 位置(root 部署时 HOME 通常 /root)。
func acmeBinCandidates() []string {
	var out []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		out = append(out, filepath.Join(home, ".acme.sh", "acme.sh"))
	}
	out = append(out, "/root/.acme.sh/acme.sh")
	return out
}

// acmeInstalled acme.sh 是否已安装。
func acmeInstalled() bool {
	for _, p := range acmeBinCandidates() {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return true
		}
	}
	return false
}

// cronInstalled root crontab 是否已写入 geo-cert-cron(即自动续期已挂)。
func cronInstalled() bool {
	out, err := exec.Command("crontab", "-l").CombinedOutput()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "geo-cert-cron")
}

// worldReadableDir 目录存在且 other 有 r-x(nginx worker 即便非属主也能进入/读取)。
func worldReadableDir(path string) bool {
	fi, err := os.Stat(path)
	if err != nil || !fi.IsDir() {
		return false
	}
	return fi.Mode().Perm()&0o005 == 0o005
}

// nginxConfigContains 用 <bin> -T 转储完整生效配置(含所有 include),确认 marker 是否真被加载。
func nginxConfigContains(bin, marker string) bool {
	if bin == "" {
		return false
	}
	out, err := exec.Command(bin, "-T").CombinedOutput()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), marker)
}

// Marker 站点在 nginx -T 转储里的唯一标识(= 模板里的 map 变量名 $geo_<var>_cust_cert)。
func Marker(varName string) string {
	return "geo_" + nginx.SanitizeVar(varName) + "_cust_cert"
}

// Check 单项检测结果。Fixable=true 表示「一键配置」能自动修这项。
type Check struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	OK      bool   `json:"ok"`
	Detail  string `json:"detail"`
	Fixable bool   `json:"fixable"`
}

// PreflightInput 体检所需的「期望值」(由 handler 据 config/settings/运行态算好传入)。
type PreflightInput struct {
	VarName          string // nginx map 变量前缀(center / node)
	CertDir          string // 证书根目录(= config.custom_certs_dir)
	DomainsConf      string // server_name 清单文件(= config.custom_domains_conf)
	AcmeWebroot      string // ACME HTTP-01 webroot
	CNAMETarget      string // storefront_cname_target(live)
	ACMEEmail        string // ACME 注册邮箱(live)
	ReconcileRunning bool   // 运行时 reconciler 是否已构造并在跑
	TokenConfigured  bool   // tls-pending 令牌是否已配
}

// Preflight 只读体检:逐项检测当前装置状态。不修改任何东西。
type Preflight struct {
	OS          string  `json:"os"`
	Baota       bool    `json:"baota"`
	Root        bool    `json:"root"`
	NginxBin    string  `json:"nginx_bin"`
	IncludeDir  string  `json:"include_dir"`
	ACMEEmail   string  `json:"acme_email"`   // 当前已配邮箱(前端回填输入框)
	CNAMETarget string  `json:"cname_target"` // 当前已配靶点(前端回填输入框)
	Checks      []Check `json:"checks"`
	AllReady    bool    `json:"all_ready"`
	CheckedAt   string  `json:"checked_at"`
}

// RunPreflight 执行体检。Linux 实测;Windows(开发)直接返回不可用占位。
func RunPreflight(in PreflightInput) Preflight {
	pf := Preflight{
		OS:        runtime.GOOS,
		CheckedAt: time.Now().Format(time.RFC3339),
	}
	if runtime.GOOS == "windows" {
		pf.Checks = []Check{{
			Key: "platform", Label: "运行平台", OK: false, Fixable: false,
			Detail: "开发环境(Windows)不支持本机自动装置;生产 Linux(宝塔)部署时本卡片可一键配置。",
		}}
		return pf
	}

	bin := NginxBin()
	dir := IncludeDir()
	pf.Baota = IsBaota()
	pf.Root = IsRoot()
	pf.NginxBin = bin
	pf.IncludeDir = dir
	pf.ACMEEmail = strings.TrimSpace(in.ACMEEmail)
	pf.CNAMETarget = strings.TrimSpace(in.CNAMETarget)

	marker := Marker(in.VarName)
	add := func(key, label string, ok, fixable bool, detail string) {
		pf.Checks = append(pf.Checks, Check{Key: key, Label: label, OK: ok, Fixable: fixable, Detail: detail})
	}

	// 1. nginx 可执行
	if bin != "" {
		add("nginx_bin", "nginx 可执行", true, false, bin)
	} else {
		add("nginx_bin", "nginx 可执行", false, false, "未找到 nginx(宝塔默认 "+baotaNginxBin+");无法自动接管 nginx")
	}

	// 2. 自动包含目录(宝塔 vhost / 标准 conf.d)
	if dir != "" {
		label := "标准 conf.d 自动包含目录"
		if dir == baotaVhostDir {
			label = "宝塔 vhost 自动包含目录"
		}
		add("include_dir", label, true, false, dir)
	} else {
		add("include_dir", "nginx 自动包含目录", false, false, "未发现宝塔 vhost / 标准 conf.d;站点需手动 include")
	}

	// 3. 运行身份(影响证书权限策略;非阻断项)
	if pf.Root {
		add("run_user", "进程运行身份", true, false, "root(nginx 命令无需 sudo;证书目录将设为 worker 可读)")
	} else {
		add("run_user", "进程运行身份", true, false, fmt.Sprintf("uid=%d(非 root,nginx 命令将走 sudo;需配 NOPASSWD)", os.Geteuid()))
	}

	// 4. 客户域名站点是否已被 nginx 加载
	if bin != "" {
		loaded := nginxConfigContains(bin, marker)
		if loaded {
			add("site_loaded", "nginx 客户域名站点", true, true, "已写入并被 nginx 加载("+filepath.Join(orDash(dir), siteFileName)+")")
		} else {
			add("site_loaded", "nginx 客户域名站点", false, true, "尚未写入/未被加载;一键配置会生成并 reload")
		}
	} else {
		add("site_loaded", "nginx 客户域名站点", false, false, "缺 nginx 可执行,无法校验/接管")
	}

	// 5. 证书目录(存在 + worker 可读)
	if worldReadableDir(in.CertDir) {
		add("cert_dir", "证书目录(worker 可读)", true, true, in.CertDir)
	} else {
		add("cert_dir", "证书目录(worker 可读)", false, true, in.CertDir+"(不存在或 nginx worker 不可读;一键配置会建好并放权)")
	}

	// 6. ACME webroot(HTTP-01 验证目录)
	if worldReadableDir(in.AcmeWebroot) {
		add("acme_webroot", "ACME 验证目录", true, true, in.AcmeWebroot)
	} else {
		add("acme_webroot", "ACME 验证目录", false, true, in.AcmeWebroot+"(不存在;一键配置会创建)")
	}

	// 7. server_name 清单占位
	if _, err := os.Stat(in.DomainsConf); err == nil {
		add("domains_conf", "server_name 清单文件", true, true, in.DomainsConf)
	} else {
		add("domains_conf", "server_name 清单文件", false, true, in.DomainsConf+"(不存在;一键配置会放占位,之后由后端自动维护)")
	}

	// 8. acme.sh
	if acmeInstalled() {
		add("acme_sh", "acme.sh 已安装", true, true, "已安装(自动签发引擎)")
	} else {
		add("acme_sh", "acme.sh 已安装", false, true, "未安装;一键配置会自动安装并注册 Let's Encrypt 账户")
	}

	// 9. crontab 自动续期
	if cronInstalled() {
		add("cron", "自动签发/续期任务", true, true, "crontab 已挂 geo-cert-cron(每 10 分钟)")
	} else {
		add("cron", "自动签发/续期任务", false, true, "未挂;一键配置会写入 crontab")
	}

	// 10. 对账已启用并运行
	if in.ReconcileRunning {
		add("reconcile", "域名对账(reconciler)", true, true, "已运行(域名增删自动 reload nginx)")
	} else {
		add("reconcile", "域名对账(reconciler)", false, true, "未运行;一键配置会即时启用(无需重启)")
	}

	// 11. tls-pending 令牌
	if in.TokenConfigured {
		add("tls_token", "签发清单令牌", true, true, "已配置(令牌不展示)")
	} else {
		add("tls_token", "签发清单令牌", false, true, "未配置;一键配置会自动生成(不展示)")
	}

	// 12. ACME 邮箱(Let's Encrypt 注册要)
	if strings.TrimSpace(in.ACMEEmail) != "" {
		add("acme_email", "ACME 注册邮箱", true, true, in.ACMEEmail)
	} else {
		add("acme_email", "ACME 注册邮箱", false, true, "未填;请在上方填一个邮箱(Let's Encrypt 过期提醒用)")
	}

	// 13. storefront_cname_target(DNS 靶点)
	target := strings.TrimSpace(in.CNAMETarget)
	if target != "" {
		add("cname_target", "CNAME 靶点设置", true, true, target+"(客户把自有域名 CNAME 指向它)")
	} else {
		add("cname_target", "CNAME 靶点设置", false, true, "未设;请在上方填靶点(如 cname.你的主域)并写入")
	}

	// 14. DNS:靶点是否已解析(检测+指引,无法本机自动建 A 记录)
	if target != "" {
		ips, _ := net.LookupHost(target)
		if len(ips) > 0 {
			add("dns", "靶点 DNS 解析", true, false, target+" → "+strings.Join(ips, ", ")+"(请确认是本机公网 IP)")
		} else {
			add("dns", "靶点 DNS 解析", false, false, target+" 暂无解析;请在 DNS 商把它的 A 记录指向本机公网 IP")
		}
	} else {
		add("dns", "靶点 DNS 解析", false, false, "先设置 CNAME 靶点再检测")
	}

	// 总就绪:所有「可修复」项都 OK,且关键不可修复项(nginx/include 目录)就绪。
	allReady := bin != "" && dir != ""
	for _, c := range pf.Checks {
		if c.Fixable && !c.OK {
			allReady = false
		}
	}
	pf.AllReady = allReady
	return pf
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
