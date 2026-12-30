// Package sitetls 为站点自定义域名提供 Let's Encrypt 自动证书。
//
// 集成位置:
//
//	main.go 启动期检查 cfg.Site.AutocertEnabled,true → 调 NewManager 装到 server.TLSConfig
//
// HostPolicy 安全:只允许 sites 表里 status=published + custom_domain != "" 的域名签发,
// 避免恶意构造任意域名让我们消耗 ACME quota。
//
// 集成示例(写到 main.go 或 app.Run):
//
//	mgr, err := sitetls.NewManager(sitetls.Config{
//	    Sites:    a.SiteService(),
//	    CacheDir: filepath.Join(storage, "certs"),
//	})
//	if err != nil { ... }
//	srv := &http.Server{
//	    Addr: ":443",
//	    Handler: a.Handler(),
//	    TLSConfig: mgr.TLSConfig(),
//	}
//	go srv.ListenAndServeTLS("", "")
//	// 80 端口同时启动 HTTP-01 challenge & 重定向
//	go http.ListenAndServe(":80", mgr.HTTPHandler(nil))
package sitetls

import (
	"context"
	"errors"
	"fmt"
	"os"

	"golang.org/x/crypto/acme/autocert"

	"github.com/yuanxujie/geo-system/internal/domain/site"
)

// ExtraHostPolicy 额外放行来源(如代理套牌自有域名)。解耦,避免 sitetls 依赖具体域。
type ExtraHostPolicy interface {
	AllowsHost(host string) bool
}

// Config 装配参数。
type Config struct {
	Sites    *site.Service   // 反查 custom_domain → site
	Extra    ExtraHostPolicy // 可选:额外放行(代理 branding 自有域名)
	CacheDir string          // 证书落盘目录,建议 storage/certs
	Email    string          // ACME 注册邮箱(可选,推荐填,过期前会发提醒)
}

// NewManager 构造 autocert.Manager。
func NewManager(cfg Config) (*autocert.Manager, error) {
	if cfg.Sites == nil {
		return nil, errors.New("sites service required")
	}
	if cfg.CacheDir == "" {
		return nil, errors.New("cache dir required")
	}
	if err := os.MkdirAll(cfg.CacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("ensure cache dir: %w", err)
	}
	mgr := &autocert.Manager{
		Prompt: autocert.AcceptTOS,
		Cache:  autocert.DirCache(cfg.CacheDir),
		Email:  cfg.Email,
		HostPolicy: func(_ context.Context, host string) error {
			// 1) 站点自定义域名(已发布 + 有 ICP)
			if st, err := cfg.Sites.GetSiteByCustomDomain(host); err == nil && st != nil && st.ICPNumber != "" {
				return nil
			}
			// 2) 代理套牌自有域名(已 DNS 校验通过)
			if cfg.Extra != nil && cfg.Extra.AllowsHost(host) {
				return nil
			}
			return fmt.Errorf("host %q not allowed for certificate issuance", host)
		},
	}
	return mgr, nil
}
