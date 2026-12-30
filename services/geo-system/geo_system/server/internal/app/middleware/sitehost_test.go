package middleware

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/site"
)

// fakeSites 按 host 返回预置的已发布站点。
type fakeSites struct{ m map[string]*site.Site }

func (f fakeSites) GetSiteByCustomDomain(host string) (*site.Site, error) {
	if s, ok := f.m[host]; ok {
		return s, nil
	}
	return nil, errors.New("not found")
}

// TestSiteHostRedispatch 锁住核心:企业官网自定义域名根路径必须重路由到 /s/{slug} 的 storefront,
// 而不是落到原始 `/`(会跳 /portal/login)。这是「绑了 AI 官网却打到企业控制台登录页」的回归防护。
func TestSiteHostRedispatch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(SiteHost(r, SiteHostConfig{
		Sites:        fakeSites{m: map[string]*site.Site{"custom.com": {Slug: "myslug"}}},
		PrimaryHosts: []string{"www.platform.com"},
	}))
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "PORTAL") })
	r.GET("/s/:slug", func(c *gin.Context) { c.String(http.StatusOK, "STORE:"+c.Param("slug")) })
	r.GET("/s/:slug/*sub", func(c *gin.Context) { c.String(http.StatusOK, "STORE:"+c.Param("slug")+c.Param("sub")) })

	do := func(host, path string) string {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = host
		r.ServeHTTP(w, req)
		return w.Body.String()
	}

	cases := []struct{ name, host, path, want string }{
		{"自定义域名根路径→storefront", "custom.com", "/", "STORE:myslug"},
		{"自定义域名子路径→storefront子路径", "custom.com", "/about", "STORE:myslug/about"},
		{"平台主域→不改写(走 portal)", "www.platform.com", "/", "PORTAL"},
		{"未登记域名→不改写(走 portal)", "unknown.com", "/", "PORTAL"},
		{"自定义域名直访 /s 内部路径→不二次改写", "custom.com", "/s/other", "STORE:other"},
	}
	for _, tc := range cases {
		if got := do(tc.host, tc.path); got != tc.want {
			t.Errorf("%s: host=%s path=%s 得到 %q,期望 %q", tc.name, tc.host, tc.path, got, tc.want)
		}
	}
}

// TestSiteHostReservedPaths 锁住「平台保留路径在企业自有域名上不被改写、直达真实顶层路由」的修复:
// 这是「绑定自有域名后 AI 客服 /api/v1/public/.../chat/init(POST)、/widget.js、/uploads 头像返回
// 404」的回归防护。同时【反向】锁住 /_assets/ 仍须被改写成 /s/{slug}/_assets/(绝不能误豁免,
// 否则自有域名上正文配图会全挂)。
func TestSiteHostReservedPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(SiteHost(r, SiteHostConfig{
		Sites:        fakeSites{m: map[string]*site.Site{"custom.com": {Slug: "myslug"}}},
		PrimaryHosts: []string{"www.platform.com"},
	}))
	// 真实顶层路由(stub):被命中即原样返回标识,证明未被改写成 /s/{slug}/...
	r.POST("/api/v1/public/sites/:slug/chat/init", func(c *gin.Context) { c.String(http.StatusOK, "CHATINIT:"+c.Param("slug")) })
	r.POST("/api/v1/public/sites/:slug/lead", func(c *gin.Context) { c.String(http.StatusOK, "LEAD:"+c.Param("slug")) })
	r.GET("/widget.js", func(c *gin.Context) { c.String(http.StatusOK, "WIDGETJS") })
	r.GET("/uploads/*f", func(c *gin.Context) { c.String(http.StatusOK, "UPLOAD") })
	// storefront 资产:仍需被 SiteHost 改写成 /s/{slug}/_assets/ 才能命中(反向不变量,绝不豁免)。
	r.GET("/s/:slug/*sub", func(c *gin.Context) { c.String(http.StatusOK, "STORE:"+c.Param("slug")+c.Param("sub")) })

	do := func(method, host, path string) string {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		req.Host = host
		r.ServeHTTP(w, req)
		return w.Body.String()
	}

	cases := []struct{ name, method, host, path, want string }{
		{"自有域名 chat/init(POST)直达真实路由", http.MethodPost, "custom.com", "/api/v1/public/sites/t40-x/chat/init", "CHATINIT:t40-x"},
		{"自有域名 表单 lead(POST)直达真实路由", http.MethodPost, "custom.com", "/api/v1/public/sites/t40-x/lead", "LEAD:t40-x"},
		{"自有域名 /widget.js 直达顶层静态", http.MethodGet, "custom.com", "/widget.js", "WIDGETJS"},
		{"自有域名 /uploads/*(头像)直达上传静态", http.MethodGet, "custom.com", "/uploads/avatars/a.png", "UPLOAD"},
		{"自有域名 /_assets/* 仍被改写成 /s/{slug}/_assets/(反向不变量)", http.MethodGet, "custom.com", "/_assets/x.jpg", "STORE:myslug/_assets/x.jpg"},
	}
	for _, tc := range cases {
		if got := do(tc.method, tc.host, tc.path); got != tc.want {
			t.Errorf("%s: %s %s%s 得到 %q,期望 %q", tc.name, tc.method, tc.host, tc.path, got, tc.want)
		}
	}
}
