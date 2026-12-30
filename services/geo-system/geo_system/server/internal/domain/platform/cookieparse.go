// cookieparse.go 把"用户粘贴的 cookie 文本"智能规范化成 CookieBundle。
//
// 历史:platformaccount.Service.Save 早期直接 json.Unmarshal 成 CookieBundle,
// 而用户最常用的 Cookie-Editor 浏览器扩展导出的是裸数组(每条字段是 httpOnly /
// expirationDate 驼峰),导致 "cannot unmarshal array into Go value of type
// platform.CookieBundle" 报错。这里收口三种合法输入并归一,让前端只用一个 textarea
// 就能接住所有来源。
package platform

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
)

// ParseCookieInput 把用户输入解析成规范的 CookieBundle。
//
// 接受 3 种输入:
//
//  1. CookieBundle 完整对象(geo_system 原生 / Login() 输出):
//     {"domain":"...", "cookies":[{...}], "local_storage":{...}, ...}
//
//  2. Cookie-Editor / EditThisCookie 等浏览器扩展导出的数组:
//     [{"name":"sessionid","value":"...","domain":".toutiao.com",
//     "path":"/","secure":true,"httpOnly":true,
//     "expirationDate":1783585128.77,"sameSite":"no_restriction"}, ...]
//
//  3. 简化的 Cookie 数组(geo_system 内部 Cookie 结构,snake_case):
//     [{"name":"...","value":"...","domain":"...","path":"/","http_only":true}]
//
// 数组里每条都按"name 必填 + 字段两套大小写都试"的方式宽容解析,
// 不识别的元素直接跳过(而不是整段 fail),保证用户粘了一堆杂质也能用。
func ParseCookieInput(raw []byte) (CookieBundle, error) {
	return ParseCookieInputForPlatform(raw, "")
}

// ParseCookieInputForPlatform 在 ParseCookieInput 之上,额外支持「无 per-cookie 域名」的纯文本格式,
// 并用 defaultDomain(平台主域,如 "https://baijiahao.baidu.com")给缺域名的 cookie 兜底,否则注入侧
// 因拿不到 domain 会丢弃整条 → 登录态无效。
//
// 智能识别的输入(在 ParseCookieInput 的 3 种 JSON 之上新增):
//
//  4. document.cookie 字符串(浏览器控制台 `document.cookie` 复制):
//     "a=1; b=2; c=3"  —— 注意:JS 读不到 HttpOnly cookie,核心鉴权 cookie 多为 HttpOnly,
//     故此格式对头条/百家号/知乎/公众号/B站 等平台天然残缺,UI 需引导优先用 Cookie-Editor JSON。
//
//  5. Netscape cookies.txt(curl / EditThisCookie / 部分扩展导出,tab 分隔 7 列):
//     domain \t includeSub \t path \t secure \t expiry \t name \t value
//     行首 `#HttpOnly_` 前缀(curl 导出)视为有效行且标记 HttpOnly。
//
//  6. 单个关键 token(name=value,无分号):如 "BDUSS=xxxxx"。
//
// defaultDomain 仅对「缺域名的来源(4/6,以及无域名的 Netscape 行)」生效;带 per-cookie 域名的
// JSON(2/3)不受影响。
func ParseCookieInputForPlatform(raw []byte, defaultDomain string) (CookieBundle, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return CookieBundle{}, errors.New("cookie 输入为空")
	}

	var cb CookieBundle
	var err error
	switch {
	case raw[0] == '{':
		cb, err = parseCookieObject(raw)
	case raw[0] == '[':
		var items []map[string]any
		if err = json.Unmarshal(raw, &items); err != nil {
			return CookieBundle{}, fmt.Errorf("解析 cookie 数组失败: %w", err)
		}
		cb = cookieArrayToBundle(items)
	case looksNetscape(string(raw)):
		cb = parseNetscapeCookies(string(raw))
	default:
		// document.cookie 字符串 / 单 token / 多行 name=value
		cb = parseKVCookieText(string(raw))
	}
	if err != nil {
		return CookieBundle{}, err
	}

	cb = backfillCookieDomains(cb, defaultDomain)
	if len(cb.Cookies) == 0 {
		return CookieBundle{}, errors.New("未能从粘贴内容里识别出任何 cookie — 请粘贴 Cookie-Editor 导出的 JSON,或浏览器控制台 document.cookie 字符串")
	}
	return cb, nil
}

// parseCookieObject 解析 '{' 开头的对象。
//
// 用 "cookies"/"local_storage" 键探测意图:带这些键 = 本就想当 CookieBundle,解析失败如实报错
// (不静默误当扁平 map);否则视为扁平 {name:value}(document.cookie 复制成 JSON 的形态)。
func parseCookieObject(raw []byte) (CookieBundle, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return CookieBundle{}, fmt.Errorf("解析 cookie 对象失败: %w", err)
	}
	_, isBundle := probe["cookies"]
	if !isBundle {
		_, isBundle = probe["local_storage"]
	}
	if !isBundle {
		_, isBundle = probe["origins"]
	}
	if isBundle {
		var cb CookieBundle
		if err := json.Unmarshal(raw, &cb); err != nil {
			return CookieBundle{}, fmt.Errorf("解析 CookieBundle 对象失败: %w", err)
		}
		return cb, nil
	}
	// 扁平 {name:value} = document.cookie 的 JSON 形态
	out := CookieBundle{}
	for k, rawV := range probe {
		if k == "" {
			continue
		}
		var sv string
		if json.Unmarshal(rawV, &sv) == nil {
			out.Cookies = append(out.Cookies, Cookie{Name: k, Value: sv, Secure: true})
		}
	}
	return out, nil
}

// looksNetscape 判断是否 Netscape cookies.txt:带官方头注释,或存在 tab 分隔 ≥7 列的有效行。
func looksNetscape(s string) bool {
	if strings.Contains(s, "Netscape HTTP Cookie File") || strings.Contains(s, "# HTTP Cookie File") {
		return true
	}
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || (strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "#HttpOnly_")) {
			continue
		}
		if len(strings.Split(strings.TrimPrefix(t, "#HttpOnly_"), "\t")) >= 7 {
			return true
		}
	}
	return false
}

// parseNetscapeCookies 解析 Netscape cookies.txt(tab 7 列;#HttpOnly_ 前缀=有效且 HttpOnly)。
func parseNetscapeCookies(s string) CookieBundle {
	out := CookieBundle{}
	domainCount := map[string]int{}
	var maxExp int64
	for _, raw := range strings.Split(s, "\n") {
		line := strings.TrimRight(raw, "\r")
		t := strings.TrimSpace(line)
		httpOnly := strings.HasPrefix(t, "#HttpOnly_")
		if t == "" || (strings.HasPrefix(t, "#") && !httpOnly) {
			continue
		}
		fields := strings.Split(strings.TrimPrefix(t, "#HttpOnly_"), "\t")
		if len(fields) < 7 {
			continue
		}
		name := strings.TrimSpace(fields[5])
		if name == "" {
			continue
		}
		dom := strings.TrimSpace(fields[0])
		path := strings.TrimSpace(fields[2])
		if path == "" {
			path = "/"
		}
		out.Cookies = append(out.Cookies, Cookie{
			Name:     name,
			Value:    strings.TrimSpace(fields[6]),
			Domain:   dom,
			Path:     path,
			Secure:   strings.EqualFold(strings.TrimSpace(fields[3]), "TRUE"),
			HttpOnly: httpOnly,
		})
		if dom != "" {
			domainCount[dom]++
		}
		if exp, e := strconv.ParseInt(strings.TrimSpace(fields[4]), 10, 64); e == nil && exp > maxExp {
			maxExp = exp
		}
	}
	out.Domain = mostCommonDomain(domainCount)
	if maxExp > 0 {
		out.ExpiresAt = time.Unix(maxExp, 0)
	}
	return out
}

// parseKVCookieText 解析 document.cookie 字符串("a=1; b=2")、多行 name=value、或单个 token。
// 按 ';' 与换行切分;每段取第一个 '=' 前为名、后为值(值去包裹引号);同名取首次出现。
// 无域名信息 → 由 backfillCookieDomains 用平台主域兜底;secure 默认 true(目标平台均 https)。
func parseKVCookieText(s string) CookieBundle {
	out := CookieBundle{}
	seen := map[string]struct{}{}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == '\n' || r == '\r' })
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		eq := strings.IndexByte(p, '=')
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(p[:eq])
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		val := strings.TrimSpace(p[eq+1:])
		val = strings.Trim(val, `"`)
		out.Cookies = append(out.Cookies, Cookie{Name: name, Value: val, Secure: true})
	}
	return out
}

// backfillCookieDomains 给缺 domain/path 的 cookie 用平台主域兜底(否则注入侧丢弃整条);
// bundle.Domain 为空时也补成平台主域。对已带 domain 的 cookie(JSON 来源)不动。
func backfillCookieDomains(cb CookieBundle, defaultDomain string) CookieBundle {
	dd := RegistrableCookieDomain(defaultDomain)
	if cb.Domain == "" {
		cb.Domain = dd
	}
	for i := range cb.Cookies {
		if cb.Cookies[i].Domain == "" {
			cb.Cookies[i].Domain = dd
		}
		if cb.Cookies[i].Path == "" {
			cb.Cookies[i].Path = "/"
		}
	}
	return cb
}

// RegistrableCookieDomain 从平台 URL / 主机名解析出可作 cookie 域的【注册域】(eTLD+1),
// 带前导点以覆盖子域(如 "https://baijiahao.baidu.com" → ".baidu.com")。
// 解析失败回退原始 host;空输入返回空串。
func RegistrableCookieDomain(rawURLOrHost string) string {
	s := strings.TrimSpace(rawURLOrHost)
	if s == "" {
		return ""
	}
	host := s
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			host = u.Hostname()
		}
	}
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return ""
	}
	if etld1, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil && etld1 != "" {
		return "." + etld1
	}
	return "." + host
}

// cookieArrayToBundle 把"宽松的 cookie 字典数组"打包成 CookieBundle。
//
//   - domain 取数组里出现最多的那个(过滤掉 ".www.x.com" / "www.x.com" 同时存在时的歧义)
//   - expires_at 取数组里 expirationDate 最大值对应的时刻(Unix 秒,可带小数)
//   - 字段名两套大小写都接(Cookie-Editor 用 httpOnly,snake_case 用 http_only)
func cookieArrayToBundle(items []map[string]any) CookieBundle {
	out := CookieBundle{
		Cookies: make([]Cookie, 0, len(items)),
	}
	domainCount := map[string]int{}
	var maxExp float64

	for _, it := range items {
		name := pickStr(it, "name", "Name")
		if name == "" {
			continue
		}
		c := Cookie{
			Name:         name,
			Value:        pickStr(it, "value", "Value"),
			Domain:       pickStr(it, "domain", "Domain"),
			Path:         pickStrDefault(it, "/", "path", "Path"),
			Secure:       pickBool(it, "secure", "Secure"),
			HttpOnly:     pickBool(it, "httpOnly", "http_only", "HttpOnly"),
			SameSite:     pickStr(it, "sameSite", "same_site", "SameSite"),
			Expires:      pickFloat(it, "expirationDate", "expires", "Expires"),
			PartitionKey: pickStr(it, "partitionKey", "partition_key", "PartitionKey"),
		}
		out.Cookies = append(out.Cookies, c)
		if c.Domain != "" {
			domainCount[c.Domain]++
		}
		if c.Expires > maxExp {
			maxExp = c.Expires
		}
	}

	out.Domain = mostCommonDomain(domainCount)
	if maxExp > 0 {
		out.ExpiresAt = time.Unix(int64(maxExp), 0)
	}
	return out
}

func pickStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func pickStrDefault(m map[string]any, def string, keys ...string) string {
	if s := pickStr(m, keys...); s != "" {
		return s
	}
	return def
}

func pickBool(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := m[k].(bool); ok {
			return v
		}
	}
	return false
}

func pickFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[k].(float64); ok {
			return v
		}
	}
	return 0
}

// mostCommonDomain 取出现次数最多的 domain。
//
// 平局时取字典序最小(行为可复现,便于测试),全空返回 ""。
func mostCommonDomain(counts map[string]int) string {
	best := ""
	bestN := 0
	for d, n := range counts {
		if n > bestN || (n == bestN && (best == "" || d < best)) {
			best, bestN = d, n
		}
	}
	return best
}
