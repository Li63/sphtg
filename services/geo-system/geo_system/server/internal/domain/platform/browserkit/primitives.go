// primitives.go go-rod 通用发文原语(**非 DSL**)。
//
// 设计取向:旧体系A 把这些做成 DB 里的 JSON 步骤(browserpub DSL),
// 通用引擎再翻译执行 —— 通用 DSL 啃不动各家复杂编辑器,已下线。本包改回
// 「每平台手写 Go publisher(仿旧 Python publishers/*.py)」,这里只沉淀
// **平台无关**的低层动作,供各平台 publisher 直接按需调用。平台特有的奇技
// (百家号 ClipboardEvent 合成、头条 SVG 指纹、sxz Vue vm)各自写在平台子包里。
package browserkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// ApplyCookies 把 CookieBundle 注入当前 page 的 cookie jar(发文前还原登录态)。
//
// 自媒体平台普遍把 auth 放 cookie;SPA(少数)还需 localStorage,那部分由各
// 平台 publisher 在 Navigate 后用 EvalScript 注入,这里只管 cookie。
func ApplyCookies(page *rod.Page, bundle platform.CookieBundle) error {
	if len(bundle.Cookies) == 0 {
		return nil
	}
	params := make([]*proto.NetworkCookieParam, 0, len(bundle.Cookies))
	for _, c := range bundle.Cookies {
		param := &proto.NetworkCookieParam{
			Name: c.Name, Value: c.Value,
			Domain: c.Domain, Path: c.Path,
			Secure: c.Secure, HTTPOnly: c.HttpOnly,
		}
		switch c.SameSite {
		case string(proto.NetworkCookieSameSiteStrict), string(proto.NetworkCookieSameSiteLax), string(proto.NetworkCookieSameSiteNone):
			param.SameSite = proto.NetworkCookieSameSite(c.SameSite)
		}
		if c.Expires > 0 {
			param.Expires = proto.TimeSinceEpoch(c.Expires)
		}
		params = append(params, param)
	}
	return page.SetCookies(params)
}

// InjectStorageOnNewDocument 在目标 origin 的首个文档脚本运行前还原 local/session storage。
// SPA 往往在首屏初始化时只读取一次 token,所以不能等 Navigate 完成后才注入。origin 守卫
// 避免平台跳转到第三方页面时把登录态 storage 泄露给其它站点。调用方应在首次导航完成后
// 调用返回的 remove，保证后续站内跳转不会再次覆盖用户刚产生的新登录态。
func InjectStorageOnNewDocument(page *rod.Page, origin string, bundle platform.CookieBundle) (remove func() error, err error) {
	originJSON, err := json.Marshal(strings.TrimRight(origin, "/"))
	if err != nil {
		return nil, err
	}
	localStorage, sessionStorage := bundle.StorageForOrigin(origin)
	localJSON, err := json.Marshal(localStorage)
	if err != nil {
		return nil, err
	}
	sessionJSON, err := json.Marshal(sessionStorage)
	if err != nil {
		return nil, err
	}
	script := fmt.Sprintf(`(() => {
		try {
			if (window.location.origin !== %s) return;
			const ls = %s, ss = %s;
			localStorage.clear();
			sessionStorage.clear();
			for (const k of Object.keys(ls)) localStorage.setItem(k, ls[k]);
			for (const k of Object.keys(ss)) sessionStorage.setItem(k, ss[k]);
		} catch (_) {}
	})()`, string(originJSON), string(localJSON), string(sessionJSON))
	return page.EvalOnNewDocument(script)
}

// ReplaceCurrentStorage 在当前 origin 清空并恢复一份明确快照。手动会话不保存关闭时使用。
func ReplaceCurrentStorage(page *rod.Page, bundle platform.CookieBundle) error {
	localStorage, sessionStorage := bundle.StorageForOrigin("")
	localJSON, err := json.Marshal(localStorage)
	if err != nil {
		return err
	}
	sessionJSON, err := json.Marshal(sessionStorage)
	if err != nil {
		return err
	}
	script := fmt.Sprintf(`() => {
		try {
			const ls = %s, ss = %s;
			localStorage.clear();
			sessionStorage.clear();
			for (const k of Object.keys(ls)) localStorage.setItem(k, ls[k]);
			for (const k of Object.keys(ss)) sessionStorage.setItem(k, ss[k]);
			return true;
		} catch (_) { return false; }
	}`, string(localJSON), string(sessionJSON))
	_, err = page.Eval(script)
	return err
}

// EvalScript 在 page 里执行任意 JS,自动剥 IIFE 外壳。
//
// rod 的 page.Eval 会把脚本包成 `function(){return (JS).apply(this, arguments)}`,
// 若 JS 本身是 IIFE `(function(){...})()` 求值为返回值(无 .apply 方法)会抛
// "Cannot read properties of undefined (reading 'apply')"。这里检测 `)()` 结尾
// 的 IIFE 剥成裸函数表达式,旧 Python 照搬来的 IIFE 脚本与新写的裸函数都能跑。
// (同款逻辑在 metric/prober evalIIFE,独立复制避免跨包依赖。)
func EvalScript(page *rod.Page, script string) (*proto.RuntimeRemoteObject, error) {
	s := strings.TrimRight(strings.TrimSpace(script), " \t\n;")
	if strings.HasSuffix(s, ")()") {
		inner := strings.TrimSuffix(s, "()")
		if len(inner) >= 2 && inner[0] == '(' && inner[len(inner)-1] == ')' {
			candidate := inner[1 : len(inner)-1]
			cs := strings.TrimSpace(candidate)
			if strings.HasPrefix(cs, "function") ||
				strings.HasPrefix(cs, "async function") ||
				strings.HasPrefix(cs, "(") {
				s = candidate
			}
		}
	}
	return page.Eval(s)
}

// WaitVisibleBy 按 kind 在 timeout 内等元素出现且可见,返回元素(已绑回 page 原 ctx)。
//
// kind: ""/"css" → CSS;"xpath" → XPath;"text"/"regex" → 在 selector(空="*")
// 范围内挑 innerText 匹配 matchText(JS 正则字面)的元素。等价旧 DSL 的
// selector_kind 切换器,中文按钮文案大多无需转义。
func WaitVisibleBy(page *rod.Page, kind, selector, matchText string, timeout time.Duration) (*rod.Element, error) {
	if selector == "" && matchText == "" {
		return nil, errors.New("browserkit: empty selector")
	}
	ctx, cancel := context.WithTimeout(page.GetContext(), timeout)
	defer cancel()
	p := page.Context(ctx)

	var (
		el  *rod.Element
		err error
	)
	switch kind {
	case "", "css":
		el, err = p.Element(selector)
	case "xpath":
		el, err = p.ElementX(selector)
	case "text", "regex":
		needle, root := matchText, selector
		if needle == "" {
			needle, root = selector, "*"
		}
		el, err = p.ElementR(root, needle)
	default:
		return nil, fmt.Errorf("browserkit: unknown selector_kind %q (want css/xpath/text/regex)", kind)
	}
	if err != nil {
		return nil, err
	}
	if err := el.WaitVisible(); err != nil {
		return nil, err
	}
	return el.Context(page.GetContext()), nil
}

// HasElementBy 在 timeout 内只判定元素是否存在,不抛错(找不到返 false,nil)。
func HasElementBy(page *rod.Page, kind, selector, matchText string, timeout time.Duration) (bool, error) {
	if selector == "" && matchText == "" {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(page.GetContext(), timeout)
	defer cancel()
	p := page.Context(ctx)

	switch kind {
	case "", "css":
		has, _, err := p.Has(selector)
		return has, err
	case "xpath":
		has, _, err := p.HasX(selector)
		return has, err
	case "text", "regex":
		needle, root := matchText, selector
		if needle == "" {
			needle, root = selector, "*"
		}
		has, _, err := p.HasR(root, needle)
		return has, err
	default:
		return false, fmt.Errorf("browserkit: unknown selector_kind %q", kind)
	}
}

// SetFilesOnInput 给(通常隐藏的)<input type=file> 喂本地绝对路径。
//
// 命门:rod 的 Element.SetFiles 底层走 CDP DOM.setFileInputFiles,对**隐藏 input
// 同样有效**——绝不要先去"点击触发系统文件框"(那在 headless 里根本没有)。
// 各平台的封面/插图上传主力都是这一条。selector 用 page.Element 拿到即可(只要
// 在 DOM 里,不要求 visible)。
func SetFilesOnInput(page *rod.Page, selector string, paths ...string) error {
	if len(paths) == 0 {
		return errors.New("browserkit: SetFilesOnInput no paths")
	}
	el, err := page.Element(selector)
	if err != nil {
		return fmt.Errorf("browserkit: file input %q not found: %w", selector, err)
	}
	if err := el.SetFiles(paths); err != nil {
		return fmt.Errorf("browserkit: set files on %q: %w", selector, err)
	}
	return nil
}

// WaitImagePreview 轮询 imgSelector 命中的 <img>,直到 src 是真实图(http/data:image
// 且 naturalWidth>minW,排除占位)或超时,返回该 src。
//
// 这是"判图床上传完成"的通用做法 —— 旧 Python 对百家号封面(naturalWidth>50)、
// 头条插图(src 命中 CDN 白名单)都用轮询预览信号,**绝不用固定 sleep**。需要按
// CDN host 白名单判定的平台,自行在 publisher 里对返回的 src 再做 host 校验。
func WaitImagePreview(page *rod.Page, imgSelector string, minW int, timeout time.Duration) (string, error) {
	deadlineCtx, cancel := context.WithTimeout(page.GetContext(), timeout)
	defer cancel()
	const interval = 600 * time.Millisecond
	js := `(sel, minW) => {
		const im = document.querySelector(sel);
		if (!im) return "";
		const s = im.getAttribute('src') || im.src || "";
		if (!s) return "";
		const ok = (s.startsWith('http') || s.startsWith('data:image')) && (im.naturalWidth||0) > minW;
		return ok ? s : "";
	}`
	for {
		select {
		case <-deadlineCtx.Done():
			return "", fmt.Errorf("browserkit: image preview %q not ready in %s", imgSelector, timeout)
		default:
		}
		res, err := page.Eval(js, imgSelector, minW)
		if err == nil && res != nil {
			if s := res.Value.Str(); s != "" {
				return s, nil
			}
		}
		select {
		case <-deadlineCtx.Done():
			return "", fmt.Errorf("browserkit: image preview %q not ready in %s", imgSelector, timeout)
		case <-time.After(interval):
		}
	}
}
