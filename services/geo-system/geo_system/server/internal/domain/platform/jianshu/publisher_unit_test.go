package jianshu

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

func TestRequireFinalSubmitCheckpointFailsClosedWhenMissing(t *testing.T) {
	err := requireFinalSubmitCheckpoint(nil)
	if !errors.Is(err, platform.ErrPlatformDown) {
		t.Fatalf("缺少 BeforeFinalSubmit 必须 fail-closed, got %v", err)
	}
}

func TestRequireFinalSubmitCheckpointRunsExactlyOnce(t *testing.T) {
	calls := 0
	err := requireFinalSubmitCheckpoint(func(step, state string) error {
		calls++
		if step != "提交简书最终发布" || state != "final_submit_started" {
			t.Fatalf("checkpoint 参数不对: %q %q", step, state)
		}
		return nil
	})
	if err != nil || calls != 1 {
		t.Fatalf("checkpoint 应恰好一次: calls=%d err=%v", calls, err)
	}
}

func TestFinalJSClickErrorIsUnknownAndNeverRetries(t *testing.T) {
	calls := 0
	err := dispatchFinalClickOnce(func() (bool, error) {
		calls++
		return false, errors.New("execution context destroyed after dispatch")
	})
	if !errors.Is(err, platform.ErrUnknown) {
		t.Fatalf("checkpoint 后 JS click 异常必须 unknown, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("最终 click 不得 fallback/重试, calls=%d", calls)
	}
}

func TestFinalJSClickWithoutReceiptIsUnknown(t *testing.T) {
	calls := 0
	err := dispatchFinalClickOnce(func() (bool, error) {
		calls++
		return false, nil
	})
	if !errors.Is(err, platform.ErrUnknown) || calls != 1 {
		t.Fatalf("无派发回执必须单次 unknown: calls=%d err=%v", calls, err)
	}
}

func TestConfirmationContinuationErrorIsUnknownAndSingleAttempt(t *testing.T) {
	calls := 0
	err := dispatchContinuationClickOnce(func() error {
		calls++
		return errors.New("mouse dispatch ambiguous")
	})
	if !errors.Is(err, platform.ErrUnknown) {
		t.Fatalf("确认 click 异常必须 unknown, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("确认 continuation 不得重试, calls=%d", calls)
	}
}

// TestSplitBodySegments 验证正文按出现顺序拆「文本段 / 图片段」:整行单图拆图片段,
// 其余连续文本行并成一个文本段(保留行内换行)。
func TestSplitBodySegments(t *testing.T) {
	md := "## 标题\n\n正文一段。\n\n![图一](/uploads/a.png)\n\n中间文字。\n![图二](https://x/b.jpg)\n结尾。"
	got := splitBodySegments(md)
	want := []bodySegment{
		{md: "## 标题\n\n正文一段。\n"},
		{isImage: true, imgURL: "/uploads/a.png"},
		{md: "\n中间文字。"},
		{isImage: true, imgURL: "https://x/b.jpg"},
		{md: "结尾。"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("splitBodySegments 不符:\n got=%#v\nwant=%#v", got, want)
	}
}

// TestSplitBodySegments_NoImage 纯文本无图片时只产生一个文本段。
func TestSplitBodySegments_NoImage(t *testing.T) {
	md := "## 标题\n\n第一段。\n第二段。"
	got := splitBodySegments(md)
	if len(got) != 1 || got[0].isImage || got[0].md != md {
		t.Fatalf("纯文本应一个文本段,got=%#v", got)
	}
}

// TestImageLineRE 整行单图才算图片行;行内图 / 带前后文字的不算。
func TestImageLineRE(t *testing.T) {
	cases := []struct {
		line string
		want bool
	}{
		{"![alt](http://x/a.png)", true},
		{"  ![](/uploads/a.png)  ", true},
		{"![图](https://upload.jianshu.io/x.png)", true},
		{"前面有字 ![alt](http://x/a.png)", false},
		{"![alt](http://x/a.png) 后面有字", false},
		{"普通一行文字", false},
		{"- 列表项不是图", false},
	}
	for _, c := range cases {
		got := imageLineRE.MatchString(c.line)
		if got != c.want {
			t.Errorf("imageLineRE(%q)=%v,want %v", c.line, got, c.want)
		}
	}
}

// TestResolveInlineLocal 先精确匹配 key,再按文件名匹配(content 里多为相对路径,
// InlineImages key 可能是绝对 URL)。
func TestResolveInlineLocal(t *testing.T) {
	inline := map[string]string{
		"https://www.yxjai.cn/uploads/1/202606/abc.png": `C:\tmp\abc_local.png`,
		"/uploads/2/def.jpg":                            `C:\tmp\def_local.jpg`,
	}
	cases := []struct {
		src  string
		want string
	}{
		{"https://www.yxjai.cn/uploads/1/202606/abc.png", `C:\tmp\abc_local.png`}, // 精确 key
		{"/uploads/1/202606/abc.png", `C:\tmp\abc_local.png`},                     // 按文件名 abc.png
		{"https://cdn.other.com/path/def.jpg?x=1", `C:\tmp\def_local.jpg`},        // 按文件名 def.jpg(去 query)
		{"/uploads/9/missing.png", ""},                                            // 无匹配
		{"", ""},                                                                  // 空
	}
	for _, c := range cases {
		if got := resolveInlineLocal(c.src, inline); got != c.want {
			t.Errorf("resolveInlineLocal(%q)=%q,want %q", c.src, got, c.want)
		}
	}
}

// TestBaseName 去 query/hash + 取末段文件名。
func TestBaseName(t *testing.T) {
	cases := map[string]string{
		"https://x/a/b/c.png":  "c.png",
		"/uploads/2/d.jpg?v=1": "d.jpg",
		"e.gif#frag":           "e.gif",
		"nodir.webp":           "nodir.webp",
		"":                     "",
	}
	for in, want := range cases {
		if got := baseName(in); got != want {
			t.Errorf("baseName(%q)=%q,want %q", in, got, want)
		}
	}
}

// TestMimeFromExt 后缀 → image MIME(默认 jpeg)。
func TestMimeFromExt(t *testing.T) {
	cases := map[string]string{
		`C:\x\a.png`:  "image/png",
		`C:\x\a.PNG`:  "image/png",
		`C:\x\a.gif`:  "image/gif",
		`C:\x\a.webp`: "image/webp",
		`C:\x\a.jpg`:  "image/jpeg",
		`C:\x\a.jpeg`: "image/jpeg",
		`C:\x\a.bin`:  "image/jpeg",
	}
	for in, want := range cases {
		if got := mimeFromExt(in); got != want {
			t.Errorf("mimeFromExt(%q)=%q,want %q", in, got, want)
		}
	}
}

// TestSlugRE 从各形态 /p/<slug> 链接抽简书文章 slug(字母数字)。
func TestSlugRE(t *testing.T) {
	cases := map[string]string{
		"https://www.jianshu.com/p/a1b2c3d4e5f6":     "a1b2c3d4e5f6",
		"/p/abcDEF123":                               "abcDEF123",
		"https://www.jianshu.com/p/xyz789?utm=share": "xyz789",
		"https://www.jianshu.com/u/123456":           "", // 用户主页不是文章
		"https://www.jianshu.com/":                   "",
	}
	for in, want := range cases {
		m := slugRE.FindStringSubmatch(in)
		got := ""
		if m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("slugRE(%q)=%q,want %q", in, got, want)
		}
	}
}

// TestPublisherIdentity Code/Name/默认字段。
func TestPublisherIdentity(t *testing.T) {
	p := New(platform.Deps{})
	if p.Code() != Code || Code != "jianshu" {
		t.Errorf("Code 不对: %q", p.Code())
	}
	if p.Name() != "简书" {
		t.Errorf("Name 不对: %q", p.Name())
	}
	if p.EditorURL != defaultEditorURL {
		t.Errorf("默认 EditorURL 不对: %q", p.EditorURL)
	}
}

// TestBuildJianshuHTML 验证 markdown → Kalamu 保留的降级 HTML:标题→<strong>加粗段、列表→
// `• `段、`**`→<strong>;绝不漏 ## / ** / ![ 字面;HTML 转义。
func TestBuildJianshuHTML(t *testing.T) {
	md := "## 一、标题\n\n正文**加粗**与普通。\n\n- 列表项一\n- 列表项**二**\n\n结尾 1 < 2 & 3。"
	got := buildJianshuHTML(md)
	// 标题降级成加粗段(无 <h2>,无 ## 字面)。
	if !strings.Contains(got, "<p><strong>一、标题</strong></p>") {
		t.Errorf("标题没降级成加粗段: %q", got)
	}
	// 正文加粗。
	if !strings.Contains(got, "正文<strong>加粗</strong>与普通") {
		t.Errorf("正文加粗没转: %q", got)
	}
	// 列表项加 `• ` 前缀,行内加粗保留。
	if !strings.Contains(got, "<p>• 列表项一</p>") || !strings.Contains(got, "<p>• 列表项<strong>二</strong></p>") {
		t.Errorf("列表项没转成 `• ` 段: %q", got)
	}
	// HTML 转义(< & 不破坏 HTML)。
	if !strings.Contains(got, "1 &lt; 2 &amp; 3") {
		t.Errorf("HTML 未转义: %q", got)
	}
	// 绝不漏 markdown 字面。
	for _, bad := range []string{"##", "**", "!["} {
		if strings.Contains(got, bad) {
			t.Errorf("降级 HTML 漏出 markdown 字面 %q: %q", bad, got)
		}
	}
}

// TestInlineBoldHTML 行内 `**x**` → <strong>,先转义。
func TestInlineBoldHTML(t *testing.T) {
	cases := map[string]string{
		"普通":                "普通",
		"**粗**":             "<strong>粗</strong>",
		"前**中**后":           "前<strong>中</strong>后",
		"两 **A** 和 **B** 段": "两 <strong>A</strong> 和 <strong>B</strong> 段",
		"a < b & c":         "a &lt; b &amp; c",
	}
	for in, want := range cases {
		if got := inlineBoldHTML(in); got != want {
			t.Errorf("inlineBoldHTML(%q)=%q,want %q", in, got, want)
		}
	}
}
