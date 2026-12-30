package origin

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Parse validates an enterprise API origin. Production builds always require
// HTTPS; the explicit desktopdev build tag enables loopback HTTP for local work.
func Parse(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("企业地址不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("企业地址格式错误: %w", err)
	}
	if !u.IsAbs() || u.Host == "" {
		return nil, errors.New("企业地址必须是完整 HTTPS origin")
	}
	if u.User != nil {
		return nil, errors.New("企业地址不得包含用户名或密码")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("企业地址不得包含查询参数或片段")
	}
	if u.Path != "" && u.Path != "/" {
		return nil, errors.New("企业地址只能包含 origin，不能包含路径")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return nil, errors.New("企业地址缺少主机名")
	}
	loopback := host == "localhost"
	if ip := net.ParseIP(host); ip != nil {
		loopback = ip.IsLoopback()
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(scheme == "http" && loopback && allowInsecureLoopback) {
		return nil, errors.New("企业地址必须使用 HTTPS")
	}
	if scheme != "http" && scheme != "https" {
		return nil, errors.New("企业地址协议不受支持")
	}
	u.Scheme = scheme
	u.Host = strings.ToLower(u.Host)
	u.Path = ""
	u.RawPath = ""
	return u, nil
}

func Same(a, b *url.URL) bool {
	return a != nil && b != nil && strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}
