package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yuanxujie/geo-system/internal/config"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/infra/nginx"
)

// 「客户自有域名 HTTPS」安装期自动化:据形态/环境自动把路径与命令写成就地可用值,
// 并尽力把本地产物(nginx 站点文件 + 证书/ACME 目录 + server_name 占位)就位,
// 免运维手改 config.yaml / 猜路径 / 中心↔节点路径打架。
//
// 能可靠探测的:安装目录(cwd)、是否 root(euid → 决定 sudo 前缀)、nginx 是否在 PATH。
// 探测不了、留给运维的(需 root / 各面板不同):include 进 nginx 主配 + reload、sudoers、DNS 靶点。

// 中心形态的自有域名默认路径(沿用既有部署/宝塔约定,与现网中心一致)。
const (
	centerCustomCertsDir    = "/www/wwwroot/geo/certs"
	centerCustomDomainsConf = "/www/wwwroot/geo/geo-customer-domains.conf"
	centerACMEWebroot       = "/www/wwwroot/java_node_ssl" // 与中心版 geo-cert-cron.sh 默认 GEO_WEBROOT 一致
)

// applyCustomDomainDefaults 据形态/运行环境把自有域名相关 config 自动写成就地可用值。
// 纯函数(不碰文件系统),供 writeConfig 在 yaml.Marshal 前调用:
//   - 路径:node 走 geo-node 目录,中心走既有约定;
//   - nginx 命令:非 root 进程自动加 sudo 前缀(www 默认无权 reload,与 docs 一致);
//   - 对账开关:非 Windows 且本机有 nginx 才自动开(否则开了也只是告警/no-op)。
func applyCustomDomainDefaults(out *config.Config) {
	if isNodeForm(out) {
		out.Site.CustomCertsDir = node.NodeCustomCertsDir
		out.Site.CustomDomainsConf = node.NodeCustomDomainsConf
	} else {
		out.Site.CustomCertsDir = centerCustomCertsDir
		out.Site.CustomDomainsConf = centerCustomDomainsConf
	}

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		out.Site.NginxTestCmd = "sudo nginx -t"
		out.Site.NginxReloadCmd = "sudo nginx -s reload"
	} else {
		out.Site.NginxTestCmd = "nginx -t"
		out.Site.NginxReloadCmd = "nginx -s reload"
	}

	// 有 nginx 才开对账:开了即便 reload 暂时无权(sudoers 还没配)也只是告警,配好后域名自动流转。
	out.Site.NginxReconcileEnabled = runtime.GOOS != "windows" && nginxOnPath()
}

// provisionCustomDomain 安装期尽力把自有域名本地产物就位(全程 best-effort,任何失败都不影响安装结果)。
// 返回给前端展示的步骤说明(含需运维手动接的尾巴)。
func provisionCustomDomain(out *config.Config) []string {
	if runtime.GOOS == "windows" {
		return []string{"开发环境(Windows):已跳过自有域名 nginx/目录预置(生产 Linux 部署时自动生成)"}
	}

	isNode := isNodeForm(out)
	varName, siteFile, acme := "center", "geo-customer-domains.site.conf", centerACMEWebroot
	if isNode {
		varName, siteFile, acme = "node", "geo-node-customer-domains.conf", node.NodeACMEWebroot
	}

	site := nginx.RenderCustomerDomainsSite(nginx.SiteParams{
		BackendAddr: localBackend(out.Server.Addr, isNode),
		CertDir:     out.Site.CustomCertsDir,
		DomainsConf: out.Site.CustomDomainsConf,
		AcmeWebroot: acme,
		Var:         varName,
	})

	var notes []string

	// 1) nginx 站点文件 → 安装目录 deploy/nginx/(安装目录可写)。路径/端口与本次 config 完全一致。
	sitePath := filepath.Join("deploy", "nginx", siteFile)
	if err := os.MkdirAll(filepath.Dir(sitePath), 0o755); err == nil {
		if err := os.WriteFile(sitePath, []byte(site), 0o644); err == nil {
			abs, _ := filepath.Abs(sitePath)
			tip := "已生成 nginx 站点文件: " + abs
			if !isNode {
				tip += "(中心若已用 geo-nginx-stock.conf 则忽略此文件,勿同时 include)"
			}
			notes = append(notes, tip)
		}
	}

	// 2) 证书目录 / ACME webroot / server_name 清单占位(best-effort;权限/路径不存在都可能失败)。
	ok := true
	for _, d := range []string{out.Site.CustomCertsDir, acme} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			ok = false
		}
	}
	if err := writeIfAbsent(out.Site.CustomDomainsConf, nginx.DomainsListPlaceholder()); err != nil {
		ok = false
	}
	if ok {
		notes = append(notes, "已创建证书/ACME 目录与 server_name 清单占位:"+out.Site.CustomCertsDir)
	} else {
		notes = append(notes, "证书目录/清单占位未能自动创建(可能需更高权限),请照 deploy/README-custom-domain.md 手动建")
	}

	// node 常以 root 部署:root + 本机有 nginx 时,直接把站点丢进标准 conf.d 自动包含目录、校验并重载,
	// 真正开箱即用(root 下也无需 sudoers)。仅在确认被 nginx 实际加载后才 reload;任何环节失败都撤销并
	// 回退到「手动 include deploy/nginx/」,绝不破坏现网 nginx。中心不自动接管(多已有既有站点,避免冲突)。
	if isNode && os.Geteuid() == 0 && nginxOnPath() {
		notes = append(notes, autoWireNginxConfD(site, "geo_"+varName+"_cust_cert"))
	}

	return notes
}

// nginxIncludeDirs 标准发行版里被默认 nginx.conf 的 http{} 自动 include 的目录候选。
var nginxIncludeDirs = []string{"/etc/nginx/conf.d", "/etc/nginx/http.d"}

// autoWireNginxConfD 把站点文件写进标准 conf.d 自动包含目录,nginx -t 通过且 nginx -T 确认已加载后 reload。
// 返回一句结果说明。任何失败都撤销写入并回退手动方案,保证不破坏现网 nginx。仅应在 root 下调用。
func autoWireNginxConfD(site, marker string) string {
	dir := ""
	for _, d := range nginxIncludeDirs {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			dir = d
			break
		}
	}
	if dir == "" {
		return "未发现 nginx 标准 conf.d 自动包含目录,站点文件已留在 deploy/nginx/,请手动 include 后 reload"
	}
	target := filepath.Join(dir, "geo-customer-domains.conf")
	if err := os.WriteFile(target, []byte(site), 0o644); err != nil {
		return "无法写入 " + target + "(" + err.Error() + "),请手动 include deploy/nginx/ 下站点文件"
	}
	if err := exec.Command("nginx", "-t").Run(); err != nil {
		_ = os.Remove(target)
		return "自动接入 nginx 失败(nginx -t 不通过),已撤销;请手动 include deploy/nginx/ 下站点文件"
	}
	if !nginxConfigContains(marker) {
		_ = os.Remove(target)
		return "站点文件未被 nginx 主配自动包含(非标准 include 结构),已撤销;请手动 include deploy/nginx/ 下站点文件"
	}
	if err := exec.Command("nginx", "-s", "reload").Run(); err != nil {
		// 配置已校验且确认加载,只是当前 master 未运行/信号失败:保留文件,nginx 启动即生效。
		return "已写入 " + target + " 且 nginx -t 通过;但 reload 失败(" + err.Error() + "),请手动启动/重载 nginx"
	}
	return "已自动写入 " + target + " 并 nginx -t && reload —— 客户域名 nginx 侧已就绪,无需手动 include"
}

// nginxConfigContains 用 nginx -T(转储完整生效配置含所有 include)确认 marker 是否真被加载。
func nginxConfigContains(marker string) bool {
	out, err := exec.Command("nginx", "-T").CombinedOutput()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), marker)
}

func isNodeForm(out *config.Config) bool {
	return node.IsNode() || strings.TrimSpace(out.Node.Mode) == "node"
}

func nginxOnPath() bool {
	_, err := exec.LookPath("nginx")
	return err == nil
}

// writeIfAbsent 仅在目标文件不存在时写入(不覆盖 geo-server reconciler 已在维护的清单)。
func writeIfAbsent(path, content string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		return nil // 已存在,不动
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

// localBackend 由监听地址推导本机后端(127.0.0.1:<port>);取不到端口时按形态兜默认。
func localBackend(addr string, isNode bool) string {
	port := ""
	if i := strings.LastIndex(strings.TrimSpace(addr), ":"); i >= 0 {
		port = strings.TrimSpace(addr)[i+1:]
	}
	if port == "" {
		if isNode {
			port = "8300"
		} else {
			port = "8200"
		}
	}
	return "127.0.0.1:" + port
}
