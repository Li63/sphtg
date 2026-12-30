package csdn

import (
	"errors"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// 纯逻辑单测:不依赖浏览器/网络,CI 直接跑。

func TestResolveTags(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"空→默认", nil, defaultTags},
		{"全空白→默认", []string{"", "  ", "\t"}, defaultTags},
		{"去空白去重", []string{"GEO", " GEO ", "AI", "AI"}, []string{"GEO", "AI"}},
		{"封顶5个", []string{"a", "b", "c", "d", "e", "f", "g"}, []string{"a", "b", "c", "d", "e"}},
		{"保序", []string{"丙", "甲", "乙"}, []string{"丙", "甲", "乙"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := resolveTags(c.in)
			if len(got) != len(c.want) {
				t.Fatalf("len=%d want %d (got=%v)", len(got), len(c.want), got)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Errorf("[%d]=%q want %q", i, got[i], c.want[i])
				}
			}
		})
	}
}

func TestResolveTags_DefaultIsCopy(t *testing.T) {
	// 返回默认时必须是副本,改返回值不能污染全局 defaultTags。
	got := resolveTags(nil)
	if len(got) == 0 {
		t.Fatal("默认标签不应为空")
	}
	got[0] = "MUTATED"
	if defaultTags[0] == "MUTATED" {
		t.Fatal("resolveTags 返回了 defaultTags 的引用,改返回值污染了全局")
	}
}

func TestResolveArticleHref(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"https://blog.csdn.net/u/article/details/123", "https://blog.csdn.net/u/article/details/123"},
		{"http://blog.csdn.net/u/article/details/123", "http://blog.csdn.net/u/article/details/123"},
		{"/u/article/details/456", "https://blog.csdn.net/u/article/details/456"},
		{"article/details/789", "https://blog.csdn.net/article/details/789"},
		{"  /x/article/details/1  ", "https://blog.csdn.net/x/article/details/1"},
		{"", ""},
		{"javascript:void(0)", ""},
	}
	for _, c := range cases {
		if got := resolveArticleHref(c.in); got != c.want {
			t.Errorf("resolveArticleHref(%q)=%q want %q", c.in, got, c.want)
		}
	}
}

func TestResolveInlineLocal(t *testing.T) {
	inline := map[string]string{
		"https://www.yxjai.cn/uploads/1/202606/abc.png": `C:\tmp\abc.png`,
	}
	// 精确匹配 key。
	if got := resolveInlineLocal("https://www.yxjai.cn/uploads/1/202606/abc.png", inline); got != `C:\tmp\abc.png` {
		t.Errorf("精确匹配失败: %q", got)
	}
	// 按文件名匹配(content 里是相对路径 / 带 query)。
	if got := resolveInlineLocal("/uploads/1/202606/abc.png?x=1", inline); got != `C:\tmp\abc.png` {
		t.Errorf("文件名匹配失败: %q", got)
	}
	// 找不到。
	if got := resolveInlineLocal("https://other.com/zzz.png", inline); got != "" {
		t.Errorf("不该匹配到: %q", got)
	}
}

func TestEscapeHTML(t *testing.T) {
	got := escapeHTML(`a&b<c>"d'e`)
	want := "a&amp;b&lt;c&gt;&quot;d&#39;e"
	if got != want {
		t.Errorf("escapeHTML=%q want %q", got, want)
	}
}

func TestMimeFromExt(t *testing.T) {
	cases := map[string]string{
		`x.png`: "image/png", `x.PNG`: "image/png",
		`x.gif`: "image/gif", `x.webp`: "image/webp",
		`x.jpg`: "image/jpeg", `x.jpeg`: "image/jpeg", `x`: "image/jpeg",
	}
	for in, want := range cases {
		if got := mimeFromExt(in); got != want {
			t.Errorf("mimeFromExt(%q)=%q want %q", in, got, want)
		}
	}
}

func TestDispatchIrreversibleClickMissingCheckpointFailsClosed(t *testing.T) {
	clicks := 0
	err := dispatchIrreversibleClick(nil, "step", "final_submit_started", "CSDN 最终发布", func() (bool, error) {
		clicks++
		return true, nil
	})
	if !errors.Is(err, platform.ErrPlatformDown) {
		t.Fatalf("err=%v, want ErrPlatformDown", err)
	}
	if clicks != 0 {
		t.Fatalf("缺少 checkpoint 仍点击 %d 次", clicks)
	}
}

func TestDispatchIrreversibleClickErrorIsUnknownWithoutRetry(t *testing.T) {
	checkpoints, clicks := 0, 0
	err := dispatchIrreversibleClick(
		func(step, state string) error {
			checkpoints++
			if step != "提交 CSDN 最终发布" || state != "final_submit_started" {
				t.Fatalf("checkpoint=(%q,%q)", step, state)
			}
			return nil
		},
		"提交 CSDN 最终发布",
		"final_submit_started",
		"CSDN 最终发布",
		func() (bool, error) {
			clicks++
			return false, errors.New("browser channel closed")
		},
	)
	if !errors.Is(err, platform.ErrUnknown) {
		t.Fatalf("err=%v, want ErrUnknown", err)
	}
	if checkpoints != 1 || clicks != 1 {
		t.Fatalf("checkpoints=%d clicks=%d, want 1/1", checkpoints, clicks)
	}
}

func TestDispatchIrreversibleContinuationUsesSingleLatch(t *testing.T) {
	checkpoints, clicks := 0, 0
	err := dispatchIrreversibleClick(
		func(step, state string) error {
			checkpoints++
			if step != "确认 CSDN 最终发布" || state != "final_submit_continuation" {
				t.Fatalf("continuation=(%q,%q)", step, state)
			}
			return nil
		},
		"确认 CSDN 最终发布",
		"final_submit_continuation",
		"CSDN 最终发布确认",
		func() (bool, error) {
			clicks++
			return false, nil
		},
	)
	if !errors.Is(err, platform.ErrUnknown) {
		t.Fatalf("err=%v, want ErrUnknown", err)
	}
	if checkpoints != 1 || clicks != 1 {
		t.Fatalf("continuation checkpoints=%d clicks=%d, want 1/1", checkpoints, clicks)
	}
}

func TestBuildTestContent_NoMarkdownLeakAfterRenderInputs(t *testing.T) {
	// buildTestContent 应内嵌指定数量的图片引用与 ## / ** 结构(供集成测试断言依赖)。
	c := buildTestContent([]string{"u1", "u2", "u3"})
	if n := strings.Count(c, "!["); n != 3 {
		t.Errorf("图片引用数=%d want 3", n)
	}
	if !strings.Contains(c, "## ") || !strings.Contains(c, "**") {
		t.Error("应含 ## 标题与 ** 加粗")
	}
}
