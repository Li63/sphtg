package customdomain

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/infra/nginx"
)

// SiteParams 同步装置(nginx 站点 + 目录)所需参数。所有路径用绝对路径。
type SiteParams struct {
	VarName     string // center / node
	BackendAddr string // 127.0.0.1:8200(中心)/ 8300(节点)
	CertDir     string // 证书根目录
	DomainsConf string // server_name 清单文件
	AcmeWebroot string // ACME HTTP-01 webroot
	NginxBin    string // nginx 可执行绝对路径
	IncludeDir  string // 自动包含目录(宝塔 vhost / conf.d)
	Root        bool   // 进程是否 root(决定 nginx 命令是否走 sudo)
}

// nginxCmdTimeout 单条 nginx 命令超时(nginx -T 在大配置下可能略慢)。
const nginxCmdTimeout = 25 * time.Second

// runNginx 执行 nginx 子命令;非 root 时前置 sudo。带超时,返回合并输出与错误。
func (p SiteParams) runNginx(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), nginxCmdTimeout)
	defer cancel()
	name, full := p.NginxBin, args
	if !p.Root {
		name, full = "sudo", append([]string{p.NginxBin}, args...)
	}
	return exec.CommandContext(ctx, name, full...).CombinedOutput()
}

// WriteSite 渲染并写入客户域名 nginx 站点到自动包含目录,nginx -t 通过且 -T 确认已加载后 reload。
// 任一环节失败即撤销本次写入(若文件原不存在),绝不破坏现网 nginx。返回人类可读说明 + 是否已 reload。
func WriteSite(p SiteParams) (note string, reloaded bool, err error) {
	if p.NginxBin == "" {
		return "", false, fmt.Errorf("未找到 nginx 可执行")
	}
	if p.IncludeDir == "" {
		return "", false, fmt.Errorf("未发现 nginx 自动包含目录(宝塔 vhost / conf.d)")
	}
	site := nginx.RenderCustomerDomainsSite(nginx.SiteParams{
		BackendAddr: p.BackendAddr,
		CertDir:     p.CertDir,
		DomainsConf: p.DomainsConf,
		AcmeWebroot: p.AcmeWebroot,
		Var:         p.VarName,
	})
	target := filepath.Join(p.IncludeDir, siteFileName)

	// 记录原内容用于回滚:原存在 → 失败时还原;原不存在 → 失败时删除。回滚自身失败要如实上报
	// (否则会谎称"已撤销"而现网 nginx 实已被改),便于运维人工介入。
	prev, readErr := os.ReadFile(target)
	existed := readErr == nil
	rollback := func() error {
		if existed {
			return os.WriteFile(target, prev, 0o644)
		}
		return os.Remove(target)
	}
	failWithRollback := func(reason string) error {
		if rbErr := rollback(); rbErr != nil {
			return fmt.Errorf("%s;且自动回滚失败(现网 nginx 配置可能已被改动,请人工检查 %s):%v", reason, target, rbErr)
		}
		return fmt.Errorf("%s,已撤销", reason)
	}

	if err := os.WriteFile(target, []byte(site), 0o644); err != nil {
		return "", false, fmt.Errorf("写站点文件失败 %s: %w", target, err)
	}

	if out, err := p.runNginx("-t"); err != nil {
		return "", false, failWithRollback("nginx -t 校验失败: " + tail(out, err))
	}
	if !nginxConfigContains(p.NginxBin, Marker(p.VarName)) {
		return "", false, failWithRollback("站点文件未被 nginx 主配自动包含(非标准 include 结构),请手动 include " + target)
	}
	if out, err := p.runNginx("-s", "reload"); err != nil {
		// 配置已校验且确认加载,只是当前 master 未运行/信号失败:保留文件,nginx 启动即生效。
		return "已写入 " + target + " 且 nginx -t 通过、确认加载;但 reload 失败(" + tail(out, err) + "),请手动 reload nginx", false, nil
	}
	return "已写入 " + target + " 并 nginx -t && reload —— 客户域名 nginx 侧已就绪", true, nil
}

// EnsureDirs 建好证书目录 / ACME webroot / server_name 清单占位,并把权限放到 nginx worker(宝塔 www)可读。
//
// 关键:本方案用「变量证书」(ssl_certificate $var),由 nginx worker 在每次握手现读证书文件;
// 宝塔 worker 以 www 运行,故证书根目录必须 other 可进入(0755)。worker 才能读到 acme 自动签
// (0644)与手动上传(已同步改 0644)的证书。否则客户域名 TLS 握手会失败。
func EnsureDirs(p SiteParams) (notes []string, err error) {
	for _, d := range []string{p.CertDir, p.AcmeWebroot} {
		if e := os.MkdirAll(d, 0o755); e != nil {
			return notes, fmt.Errorf("建目录 %s 失败: %w", d, e)
		}
		// MkdirAll 受 umask 影响,显式再放权一次,确保 0755(worker 可进入);失败要告警:
		// 否则目录残留 0700 会让 nginx worker 读不到证书、TLS 握手静默失败,排障无线索。
		if e := os.Chmod(d, 0o755); e != nil {
			notes = append(notes, "⚠ 放权失败(nginx worker 可能读不到证书,请手动 chmod 0755):"+d+"("+e.Error()+")")
		}
	}
	notes = append(notes, "证书目录就绪并放权(worker 可读):"+p.CertDir)

	if _, e := os.Stat(p.DomainsConf); e != nil {
		if e := os.MkdirAll(filepath.Dir(p.DomainsConf), 0o755); e != nil {
			return notes, fmt.Errorf("建清单目录失败: %w", e)
		}
		if e := os.WriteFile(p.DomainsConf, []byte(nginx.DomainsListPlaceholder()), 0o644); e != nil {
			return notes, fmt.Errorf("写 server_name 清单占位失败: %w", e)
		}
		notes = append(notes, "已放置 server_name 清单占位(之后由后端自动维护):"+p.DomainsConf)
	}

	// 自签兜底证书:无 SNI 老客户端 / 误访问时不至于直接握手失败(模板 default 指向 _fallback)。
	if n := ensureFallbackCert(p.CertDir); n != "" {
		notes = append(notes, n)
	}
	return notes, nil
}

// ensureFallbackCert best-effort 用 openssl 生成自签兜底证书到 <certDir>/_fallback/;已存在或无 openssl 则跳过。
func ensureFallbackCert(certDir string) string {
	dir := filepath.Join(certDir, "_fallback")
	crt := filepath.Join(dir, "fullchain.pem")
	key := filepath.Join(dir, "privkey.pem")
	if _, err := os.Stat(crt); err == nil {
		if _, err := os.Stat(key); err == nil {
			return "" // 已存在,不动
		}
	}
	if _, err := exec.LookPath("openssl"); err != nil {
		return "未生成自签兜底证书(无 openssl);无 SNI 老客户端访问可能握手失败(浏览器均带 SNI,通常无碍)"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	cmd := exec.Command("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
		"-keyout", key, "-out", crt, "-days", "3650", "-subj", "/CN=geo-fallback")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "自签兜底证书生成失败(可忽略): " + tail(out, err)
	}
	_ = os.Chmod(dir, 0o755)
	_ = os.Chmod(crt, 0o644)
	_ = os.Chmod(key, 0o644) // 变量证书由 worker(www)现读,须 worker 可读;自签兜底无敏感价值
	return "已生成自签兜底证书:" + dir
}

// tail 取命令输出尾部 + 错误,拼成单行简短说明(避免把整段 nginx 输出怼给前端)。
func tail(out []byte, err error) string {
	s := strings.TrimSpace(string(out))
	if len(s) > 400 {
		s = s[len(s)-400:]
	}
	s = strings.ReplaceAll(s, "\n", " ")
	if s == "" {
		if err != nil {
			return err.Error()
		}
		return ""
	}
	return s
}
