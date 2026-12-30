package selfmedia

import (
	"encoding/json"
	"strings"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// collectBundle 从 rod 页面抓取完整登录态:cookies + localStorage + sessionStorage。
//
// SPA 平台(知乎/CSDN 等)把 JWT/refresh_token 放 localStorage,只复制 cookies 不够 →
// 注入后 SPA 仍判未登录。故全量抓三存储,落 platform_accounts 后发布器注入可复用。
//
// cookie 取「当前页可见 ∪ 整个浏览器上下文」的并集:page.Cookies(nil) 只回「会随当前
// URL 发送」的 cookie,登录流程蹦过别的域(passport/SSO 子站)时会漏;Network.getAllCookies
// 回该页所属 storage partition(登录会话独占的 incognito context)的全量 jar,补齐跨域部分。
// 登录上下文按 -sessID 隔离,jar 里只有本次登录产生的 cookie,不会串入其它账号。
func collectBundle(page *rod.Page, domain string) (platform.CookieBundle, error) {
	bundle := platform.CookieBundle{
		Domain:         domain,
		LocalStorage:   map[string]string{},
		SessionStorage: map[string]string{},
	}
	cookies, err := page.Cookies(nil)
	if err != nil {
		return bundle, err
	}
	seen := map[string]struct{}{}
	add := func(name, value, dom, path string, secure, httpOnly bool) {
		key := name + "\x00" + dom + "\x00" + path
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		bundle.Cookies = append(bundle.Cookies, platform.Cookie{
			Name:     name,
			Value:    value,
			Domain:   dom,
			Path:     path,
			Secure:   secure,
			HttpOnly: httpOnly,
		})
	}
	for _, c := range cookies {
		if c == nil {
			continue
		}
		add(c.Name, c.Value, c.Domain, c.Path, c.Secure, c.HTTPOnly)
	}
	// 上下文全量 jar 兜底(失败不致命,已有页面级 cookie)。
	if all, err := (proto.NetworkGetAllCookies{}).Call(page); err == nil && all != nil {
		for _, c := range all.Cookies {
			if c == nil {
				continue
			}
			add(c.Name, c.Value, c.Domain, c.Path, c.Secure, c.HTTPOnly)
		}
	}
	bundle.LocalStorage = readStorage(page, "localStorage")
	bundle.SessionStorage = readStorage(page, "sessionStorage")
	return bundle, nil
}

// bundleMissingCookies 返回 names 中 bundle 里缺失(或值为空)的 cookie 名;空切片=全齐。
func bundleMissingCookies(bundle platform.CookieBundle, names []string) []string {
	if len(names) == 0 {
		return nil
	}
	have := make(map[string]struct{}, len(bundle.Cookies))
	for _, c := range bundle.Cookies {
		if strings.TrimSpace(c.Value) != "" {
			have[c.Name] = struct{}{}
		}
	}
	var missing []string
	for _, n := range names {
		if _, ok := have[n]; !ok {
			missing = append(missing, n)
		}
	}
	return missing
}

// readStorage 读 window.<storage> 全量键值;失败(跨域/未就绪)返回空 map,不致命。
func readStorage(page *rod.Page, storage string) map[string]string {
	out := map[string]string{}
	js := `() => { try { const s = window.` + storage + `; const o = {}; for (let i=0;i<s.length;i++){ const k=s.key(i); o[k]=s.getItem(k); } return JSON.stringify(o); } catch(e){ return "{}"; } }`
	res, err := page.Eval(js)
	if err != nil || res == nil {
		return out
	}
	raw := res.Value.Str()
	if raw == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

// hasAnyCookie 页面是否已置上任意一个非空 auth cookie(登录态判定)。
func hasAnyCookie(page *rod.Page, names []string) bool {
	if len(names) == 0 {
		return false
	}
	cookies, err := page.Cookies(nil)
	if err != nil {
		return false
	}
	present := make(map[string]struct{}, len(cookies))
	for _, c := range cookies {
		if c != nil && c.Value != "" {
			present[c.Name] = struct{}{}
		}
	}
	for _, n := range names {
		if _, ok := present[n]; ok {
			return true
		}
	}
	return false
}
