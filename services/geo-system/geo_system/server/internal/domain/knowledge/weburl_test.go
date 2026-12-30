package knowledge

import (
	"net"
	"strings"
	"testing"
)

func TestExtractReadable(t *testing.T) {
	htmlDoc := `<!doctype html><html><head><title>测试标题</title>
<style>.x{color:red}</style><script>var a=1;</script></head>
<body>
<nav>首页 关于 联系</nav>
<header>站点头</header>
<article>
<h1>主标题</h1>
<p>第一段正文内容。</p>
<p>第二段正文内容。</p>
</article>
<footer>版权所有</footer>
</body></html>`
	title, content := extractReadable([]byte(htmlDoc))
	if title != "测试标题" {
		t.Errorf("title = %q, want 测试标题", title)
	}
	if !strings.Contains(content, "第一段正文内容") || !strings.Contains(content, "第二段正文内容") {
		t.Errorf("正文丢失: %q", content)
	}
	// 噪声(script/style/nav/header/footer)应被剥离。
	for _, noise := range []string{"var a=1", "color:red", "首页 关于", "站点头", "版权所有"} {
		if strings.Contains(content, noise) {
			t.Errorf("噪声未剥离 %q: %q", noise, content)
		}
	}
}

func TestExtractReadable_FallbackBody(t *testing.T) {
	// 无 article/main → 回落到 body 文本。
	_, content := extractReadable([]byte(`<html><body><div>纯 body 内容</div></body></html>`))
	if !strings.Contains(content, "纯 body 内容") {
		t.Errorf("body 回落失败: %q", content)
	}
}

func TestIsBlockedIP(t *testing.T) {
	blocked := []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "::1", "fc00::1", "0.0.0.0"}
	for _, s := range blocked {
		if !isBlockedIP(net.ParseIP(s)) {
			t.Errorf("%s 应被拦截", s)
		}
	}
	allowed := []string{"8.8.8.8", "1.1.1.1", "114.114.114.114", "2400:3200::1"}
	for _, s := range allowed {
		if isBlockedIP(net.ParseIP(s)) {
			t.Errorf("%s 应放行(公网)", s)
		}
	}
}

func TestNormalizeWhitespace(t *testing.T) {
	got := normalizeWhitespace("  行一   多  空格 \n\n\n\n 行二 \n   \n  ")
	want := "行一 多 空格\n\n行二"
	if got != want {
		t.Errorf("normalizeWhitespace = %q, want %q", got, want)
	}
}
