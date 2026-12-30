package safehttp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type resolverFunc func(context.Context, string) ([]net.IPAddr, error)

func (f resolverFunc) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	return f(ctx, host)
}

func TestValidateURL(t *testing.T) {
	t.Parallel()

	bad := []string{
		"http://example.com",
		"https://user:pass@example.com",
		"https://example.com?token=x",
		"https://example.com/#section",
		"https://localhost",
		"https://127.0.0.1",
		"https://10.1.2.3",
		"https://100.100.100.200",
		"https://169.254.169.254",
		"https://[::1]",
	}
	for _, raw := range bad {
		raw := raw
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			if err := ValidateURL(raw, Options{RequireHTTPS: true}); err == nil {
				t.Fatalf("ValidateURL(%q) 应拒绝", raw)
			}
		})
	}

	if err := ValidateURL("https://api.example.com:8443/base", Options{RequireHTTPS: true}); err != nil {
		t.Fatalf("合法 HTTPS 地址被拒绝: %v", err)
	}
	if err := ValidateURL("http://127.0.0.1:8400", Options{
		RequireHTTPS: true,
		AllowedHosts: []string{"127.0.0.1"},
	}); err != nil {
		t.Fatalf("显式开发 allowlist 应放行 HTTP 内网地址: %v", err)
	}
}

func TestDialContextPinsValidatedIP(t *testing.T) {
	t.Parallel()

	resolver := resolverFunc(func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host != "api.example.com" {
			t.Fatalf("解析了意外主机: %s", host)
		}
		return []net.IPAddr{{IP: net.ParseIP("10.0.0.8")}, {IP: net.ParseIP("8.8.8.8")}}, nil
	})
	var dialed string
	dialErr := errors.New("test dial stop")
	dial := func(_ context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" {
			t.Fatalf("network = %q", network)
		}
		dialed = addr
		return nil, dialErr
	}

	_, err := NewDialContext(Options{Resolver: resolver, DialContext: dial})(context.Background(), "tcp", "api.example.com:443")
	if !errors.Is(err, dialErr) {
		t.Fatalf("拨号错误 = %v, want %v", err, dialErr)
	}
	if dialed != "8.8.8.8:443" {
		t.Fatalf("必须固定到已校验 IP，实际拨号 %q", dialed)
	}
}

func TestDialContextAllowsPublicIPv6AndPinsIt(t *testing.T) {
	t.Parallel()

	resolver := resolverFunc(func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("2606:4700:4700::1111")}}, nil
	})
	var dialed string
	dialErr := errors.New("test dial stop")
	dial := func(_ context.Context, _ string, addr string) (net.Conn, error) {
		dialed = addr
		return nil, dialErr
	}

	_, err := NewDialContext(Options{Resolver: resolver, DialContext: dial})(context.Background(), "tcp", "api.example.com:443")
	if !errors.Is(err, dialErr) || dialed != "[2606:4700:4700::1111]:443" {
		t.Fatalf("公网 IPv6 应被固定拨号，实际 %q, err=%v", dialed, err)
	}
}

func TestDialContextRejectsForbiddenDNSResults(t *testing.T) {
	t.Parallel()

	resolver := resolverFunc(func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{
			{IP: net.ParseIP("127.0.0.1")},
			{IP: net.ParseIP("100.100.100.200")},
			{IP: net.ParseIP("fe80::1")},
		}, nil
	})
	dialed := false
	dial := func(context.Context, string, string) (net.Conn, error) {
		dialed = true
		return nil, errors.New("不应拨号")
	}

	_, err := NewDialContext(Options{Resolver: resolver, DialContext: dial})(context.Background(), "tcp", "rebind.example:443")
	if !errors.Is(err, ErrForbiddenTarget) {
		t.Fatalf("错误 = %v, want ErrForbiddenTarget", err)
	}
	if dialed {
		t.Fatal("禁用 DNS 结果不应进入底层拨号")
	}
}

func TestDialContextRejectsLocalhostWithoutDNS(t *testing.T) {
	t.Parallel()

	resolved := false
	resolver := resolverFunc(func(context.Context, string) ([]net.IPAddr, error) {
		resolved = true
		return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, nil
	})
	_, err := NewDialContext(Options{Resolver: resolver})(context.Background(), "tcp", "localhost:443")
	if !errors.Is(err, ErrForbiddenTarget) {
		t.Fatalf("localhost 错误 = %v, want ErrForbiddenTarget", err)
	}
	if resolved {
		t.Fatal("localhost 不应依赖 DNS 结果决定是否放行")
	}
}

func TestDialContextAllowsExplicitDevelopmentHost(t *testing.T) {
	t.Parallel()

	resolver := resolverFunc(func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
	})
	var dialed string
	dialErr := errors.New("test dial stop")
	dial := func(_ context.Context, _ string, addr string) (net.Conn, error) {
		dialed = addr
		return nil, dialErr
	}

	_, err := NewDialContext(Options{
		AllowedHosts: []string{"DEV.LOCAL."},
		Resolver:     resolver,
		DialContext:  dial,
	})(context.Background(), "tcp", "dev.local:8400")
	if !errors.Is(err, dialErr) || dialed != "127.0.0.1:8400" {
		t.Fatalf("allowlist 拨号 = %q, err = %v", dialed, err)
	}
}

func TestRedirectPolicy(t *testing.T) {
	t.Parallel()

	client := NewClient(Options{RequireHTTPS: true, MaxRedirects: 3})
	original := mustRequest(t, "https://api.example.com/start")
	via := []*http.Request{original}

	if err := client.CheckRedirect(mustRequest(t, "https://api.example.com/next"), via); err != nil {
		t.Fatalf("同主机重定向被拒绝: %v", err)
	}
	if err := client.CheckRedirect(mustRequest(t, "https://evil.example/next"), via); err == nil || !strings.Contains(err.Error(), "跨主机") {
		t.Fatalf("跨主机重定向应拒绝，实际 %v", err)
	}
	if err := client.CheckRedirect(mustRequest(t, "https://api.example.com:8443/next"), via); err == nil {
		t.Fatal("同主机换端口重定向应拒绝")
	}
	if err := client.CheckRedirect(mustRequest(t, "http://api.example.com/next"), via); err == nil {
		t.Fatal("HTTPS 降级重定向应拒绝")
	}

	three := []*http.Request{original, mustRequest(t, "https://api.example.com/1"), mustRequest(t, "https://api.example.com/2")}
	if err := client.CheckRedirect(mustRequest(t, "https://api.example.com/3"), three); err != nil {
		t.Fatalf("第 3 次重定向应允许: %v", err)
	}
	four := append(three, mustRequest(t, "https://api.example.com/3"))
	if err := client.CheckRedirect(mustRequest(t, "https://api.example.com/4"), four); err == nil {
		t.Fatal("第 4 次重定向应拒绝")
	}
}

func mustRequest(t *testing.T, raw string) *http.Request {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Request{URL: u}
}
