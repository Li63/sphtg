// ssrf.go 保留 customsite 的出站防护入口，具体实现统一收口到 pkg/safehttp。
package customsite

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/yuanxujie/geo-system/internal/pkg/safehttp"
)

var customSiteHTTPOptions = safehttp.Options{
	AllowCrossHostRedirect: true,
	MaxRedirects:           3,
}

// ValidateOutboundURL 在保存前拒绝危险 URL；DNS 结果在真正拨号时再次校验并固定。
func ValidateOutboundURL(raw string) error {
	return safehttp.ValidateURL(raw, customSiteHTTPOptions)
}

// safeDialContext 保留域内薄封装，供既有回归测试直接验证拨号层防线。
func safeDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return safehttp.NewDialContext(customSiteHTTPOptions)(ctx, network, addr)
}

// newSafeHTTPClient 构造不走系统代理、带 DNS rebinding 与重定向防护的客户端。
func newSafeHTTPClient(timeout time.Duration) *http.Client {
	opts := customSiteHTTPOptions
	opts.Timeout = timeout
	return safehttp.NewClient(opts)
}
