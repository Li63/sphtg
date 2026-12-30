// Package safehttp 提供服务端访问客户配置 URL 时的 SSRF 防护。
package safehttp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultTimeout      = 15 * time.Second
	defaultDialTimeout  = 10 * time.Second
	defaultMaxRedirects = 3
)

// Resolver 是 DNS 解析器的最小接口，便于在测试中注入固定解析结果。
type Resolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

// DialContextFunc 是底层拨号函数。安全拨号器只会传入已校验并固定的 IP 地址。
type DialContextFunc func(context.Context, string, string) (net.Conn, error)

// Options 控制 URL 策略和可注入的网络依赖。
// AllowedHosts 只用于显式开发白名单：白名单主机可使用 HTTP，也可解析到本机/内网。
type Options struct {
	RequireHTTPS           bool
	AllowedHosts           []string
	AllowCrossHostRedirect bool
	Timeout                time.Duration
	MaxRedirects           int
	Resolver               Resolver
	DialContext            DialContextFunc
}

// ErrForbiddenTarget 表示目标主机或其解析地址不允许作为出站目标。
var ErrForbiddenTarget = errors.New("目标地址解析到本机/内网/保留网段，已拒绝访问")

var forbiddenNets = mustParseCIDRs(
	"0.0.0.0/8",
	"10.0.0.0/8",
	"100.64.0.0/10",
	"127.0.0.0/8",
	"169.254.0.0/16",
	"172.16.0.0/12",
	"192.0.0.0/24",
	"192.0.2.0/24",
	"192.168.0.0/16",
	"198.18.0.0/15",
	"198.51.100.0/24",
	"203.0.113.0/24",
	"224.0.0.0/4",
	"240.0.0.0/4",
	"::/128",
	"::1/128",
	"100::/64",
	"2001:db8::/32",
	"fc00::/7",
	"fe80::/10",
	"ff00::/8",
)

func mustParseCIDRs(cidrs ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			panic("safehttp: invalid builtin CIDR " + cidr)
		}
		out = append(out, network)
	}
	return out
}

// ValidateURL 做不依赖 DNS 的第一道校验。DNS 结果在真正拨号时再次校验并固定。
func ValidateURL(raw string, opts Options) error {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("地址格式无效")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("地址仅支持 http/https")
	}
	host := normalizeHost(u.Hostname())
	if host == "" {
		return errors.New("地址缺少主机名")
	}
	allowed := hostAllowed(host, opts.AllowedHosts)
	if opts.RequireHTTPS && u.Scheme != "https" && !allowed {
		return errors.New("地址必须使用 https")
	}
	if u.User != nil {
		return errors.New("地址不允许包含用户凭据")
	}
	if u.RawQuery != "" || u.ForceQuery {
		return errors.New("地址不允许包含查询参数")
	}
	if strings.Contains(raw, "#") {
		return errors.New("地址不允许包含片段")
	}
	if allowed {
		return nil
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ErrForbiddenTarget
	}
	if ip := net.ParseIP(host); ip != nil && ipForbidden(ip) {
		return ErrForbiddenTarget
	}
	return nil
}

// NewClient 构造不使用系统代理、限制重定向且在拨号期固定已校验 IP 的 HTTP 客户端。
func NewClient(opts Options) *http.Client {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	maxRedirects := opts.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = defaultMaxRedirects
	}

	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:           NewDialContext(opts),
			ForceAttemptHTTP2:     true,
			TLSHandshakeTimeout:   defaultDialTimeout,
			ResponseHeaderTimeout: timeout,
			MaxIdleConns:          10,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errors.New("重定向次数过多")
			}
			if len(via) == 0 {
				return errors.New("重定向来源缺失")
			}
			if !opts.AllowCrossHostRedirect {
				original := via[0].URL
				if normalizeHost(req.URL.Hostname()) != normalizeHost(original.Hostname()) || redirectPort(req.URL) != redirectPort(original) {
					return errors.New("不允许跨主机或端口重定向")
				}
			}
			if err := ValidateURL(req.URL.String(), opts); err != nil {
				return fmt.Errorf("重定向目标不安全: %w", err)
			}
			return nil
		},
	}
}

// NewDialContext 返回安全拨号函数：解析全部地址、剔除禁用地址，并只拨已校验的 IP 字面量。
func NewDialContext(opts Options) DialContextFunc {
	resolver := opts.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	dial := opts.DialContext
	if dial == nil {
		dial = (&net.Dialer{Timeout: defaultDialTimeout}).DialContext
	}

	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("目标地址无效: %w", err)
		}
		host = normalizeHost(host)
		allowed := hostAllowed(host, opts.AllowedHosts)
		if !allowed && (host == "localhost" || strings.HasSuffix(host, ".localhost")) {
			return nil, ErrForbiddenTarget
		}

		ips, err := lookupIPs(ctx, resolver, host)
		if err != nil {
			return nil, fmt.Errorf("域名解析失败: %w", err)
		}

		var lastErr error
		for _, ip := range ips {
			if !allowed && ipForbidden(ip) {
				continue
			}
			conn, dialErr := dial(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, ErrForbiddenTarget
	}
}

func lookupIPs(ctx context.Context, resolver Resolver, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	rows, err := resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(rows))
	for _, row := range rows {
		if row.IP != nil {
			ips = append(ips, row.IP)
		}
	}
	if len(ips) == 0 {
		return nil, errors.New("未返回 IP 地址")
	}
	return ips, nil
}

func ipForbidden(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return true
	}
	for _, network := range forbiddenNets {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func normalizeHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

func redirectPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func hostAllowed(host string, allowedHosts []string) bool {
	for _, allowed := range allowedHosts {
		if host == normalizeHost(allowed) {
			return true
		}
	}
	return false
}
