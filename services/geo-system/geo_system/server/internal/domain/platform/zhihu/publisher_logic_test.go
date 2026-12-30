package zhihu

import (
	"errors"
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// 纯逻辑单测(不需要浏览器,CI 必跑):正文拆段 / markdown 去标记 / z_c0 预检。

func TestSplitBodySegments(t *testing.T) {
	md := strings.Join([]string{
		"## 小标题",
		"正文一段。",
		"![图一](/uploads/a.png)",
		"正文二段 **加粗**。",
		"  ![图二](https://x.cn/b.jpg)  ", // 前后空白也算独立图片行
		"结尾。",
	}, "\n")

	segs := splitBodySegments(md)

	// 期望:文本段(标题+正文一)/图一/文本段(正文二)/图二/文本段(结尾)。
	if len(segs) != 5 {
		t.Fatalf("段数=%d,期望 5;segs=%+v", len(segs), segs)
	}
	wantImage := []bool{false, true, false, true, false}
	for i, w := range wantImage {
		if segs[i].isImage != w {
			t.Errorf("第 %d 段 isImage=%v,期望 %v", i, segs[i].isImage, w)
		}
	}
	if segs[1].imgURL != "/uploads/a.png" {
		t.Errorf("图一 URL=%q,期望 /uploads/a.png", segs[1].imgURL)
	}
	if segs[3].imgURL != "https://x.cn/b.jpg" {
		t.Errorf("图二 URL=%q,期望 https://x.cn/b.jpg", segs[3].imgURL)
	}
	// 文本段保留原始 markdown(留给 goldmark 渲染),不能把图片行混进来。
	if !strings.Contains(segs[0].md, "## 小标题") || !strings.Contains(segs[0].md, "正文一段") {
		t.Errorf("首个文本段内容不对: %q", segs[0].md)
	}
	for _, s := range segs {
		if !s.isImage && imageLineRE.MatchString(s.md) {
			t.Errorf("文本段里混进了独立图片行: %q", s.md)
		}
	}
}

func TestSplitBodySegments_NoImage(t *testing.T) {
	segs := splitBodySegments("纯文字\n第二行")
	if len(segs) != 1 || segs[0].isImage {
		t.Fatalf("无图正文应为 1 个文本段;got %+v", segs)
	}
}

func TestMarkdownToPlainText_NoLiteralLeak(t *testing.T) {
	cases := map[string]string{
		"## 二级标题":            "二级标题",
		"# 一级标题":             "一级标题",
		"普通**加粗**文字":         "普通加粗文字",
		"斜体*强调*结束":           "斜体强调结束",
		"- 列表项":              "列表项",
		"1. 有序项":             "有序项",
		"> 引用内容":             "引用内容",
		"看[元序界](https://x)":  "看元序界",
		"![配图](https://img)": "",
		"`代码`片段":             "代码片段",
		"~~删除~~线":            "删除线",
	}
	for in, want := range cases {
		got := markdownToPlainText(in)
		if got != want {
			t.Errorf("markdownToPlainText(%q)=%q,期望 %q", in, got, want)
		}
	}
}

// 关键不变量:剥完纯文本后,绝不能残留 ## / ** / ![ 这类会在自媒体正文显示成乱码的字面。
func TestMarkdownToPlainText_NoMarkdownMarkers(t *testing.T) {
	md := strings.Join([]string{
		"## GEO 是什么",
		"**第一**,品牌在被AI看见前就出局。",
		"- 要点 A",
		"![示意图](/uploads/x.png)",
		"详见[官网](https://yxjai.cn)。",
	}, "\n")
	got := markdownToPlainText(md)
	for _, bad := range []string{"##", "**", "!["} {
		if strings.Contains(got, bad) {
			t.Errorf("纯文本仍残留 markdown 字面 %q: %q", bad, got)
		}
	}
	// 实义文字要保留。
	for _, must := range []string{"GEO 是什么", "第一", "要点 A", "官网"} {
		if !strings.Contains(got, must) {
			t.Errorf("纯文本丢了实义内容 %q: %q", must, got)
		}
	}
}

func TestHasZC0(t *testing.T) {
	with := platform.CookieBundle{Cookies: []platform.Cookie{
		{Name: "_xsrf", Value: "abc"},
		{Name: "z_c0", Value: "2|1:0|token"},
	}}
	if !hasZC0(with) {
		t.Error("有非空 z_c0 应判 true")
	}
	without := platform.CookieBundle{Cookies: []platform.Cookie{{Name: "_xsrf", Value: "abc"}}}
	if hasZC0(without) {
		t.Error("无 z_c0 应判 false")
	}
	empty := platform.CookieBundle{Cookies: []platform.Cookie{{Name: "z_c0", Value: ""}}}
	if hasZC0(empty) {
		t.Error("z_c0 值为空应判 false")
	}
}

func TestResolveInlineLocal(t *testing.T) {
	inline := map[string]string{
		"https://www.yxjai.cn/uploads/1/202606/43af112c157c65ae.png": `C:\tmp\a.png`,
	}
	// 精确 URL 命中。
	if got := resolveInlineLocal("https://www.yxjai.cn/uploads/1/202606/43af112c157c65ae.png", inline); got != `C:\tmp\a.png` {
		t.Errorf("精确匹配失败: %q", got)
	}
	// 正文里是相对路径,靠 basename 命中同一张图。
	if got := resolveInlineLocal("/uploads/1/202606/43af112c157c65ae.png", inline); got != `C:\tmp\a.png` {
		t.Errorf("basename 匹配失败: %q", got)
	}
	// 不存在的图返回空(→ fillBody 跳过,不留字面)。
	if got := resolveInlineLocal("/uploads/none.png", inline); got != "" {
		t.Errorf("不该匹配: %q", got)
	}
}

// Publisher 必须满足 platform.Publisher 接口 + 正确注册。
func TestPublisherInterfaceAndRegistration(t *testing.T) {
	var _ platform.Publisher = New(platform.Deps{})
	p := New(platform.Deps{})
	if p.Code() != "zhihu" || p.Name() != "知乎" {
		t.Errorf("Code/Name 不对: %q / %q", p.Code(), p.Name())
	}
	// init() 已 Register;Build 能造出来。
	built, err := platform.Build(Code, platform.Deps{})
	if err != nil {
		t.Fatalf("platform.Build(zhihu) 失败: %v", err)
	}
	if built.Code() != Code {
		t.Errorf("Build 出来的 code=%q", built.Code())
	}
}

func TestCheckpointFinalSubmitFailsClosedWithoutCallback(t *testing.T) {
	err := checkpointFinalSubmit(platform.PublishOpts{})
	if !errors.Is(err, platform.ErrPlatformDown) {
		t.Fatalf("missing checkpoint callback error=%v, want ErrPlatformDown", err)
	}

	calls := 0
	err = checkpointFinalSubmit(platform.PublishOpts{BeforeFinalSubmit: func(step, state string) error {
		calls++
		if step != "提交知乎最终发布" || state != "final_submit_started" {
			t.Fatalf("checkpoint payload=(%q,%q)", step, state)
		}
		return nil
	}})
	if err != nil || calls != 1 {
		t.Fatalf("checkpoint error=%v calls=%d", err, calls)
	}
}

func TestFinalActionLatchAllowsEachIrreversibleStageOnce(t *testing.T) {
	var latch finalActionLatch
	if err := latch.claimContinuation(); !errors.Is(err, platform.ErrUnknown) {
		t.Fatalf("continuation before primary error=%v", err)
	}
	if err := latch.claimPrimary(); err != nil {
		t.Fatal(err)
	}
	if err := latch.claimPrimary(); !errors.Is(err, platform.ErrUnknown) {
		t.Fatalf("second primary error=%v", err)
	}
	if err := latch.claimContinuation(); err != nil {
		t.Fatal(err)
	}
	if err := latch.claimContinuation(); !errors.Is(err, platform.ErrUnknown) {
		t.Fatalf("second continuation error=%v", err)
	}
}

func TestValidateConfirmResolutionFailsClosed(t *testing.T) {
	ready, err := validateConfirmResolution("none")
	if ready || err != nil {
		t.Fatalf("none=(%v,%v)", ready, err)
	}
	ready, err = validateConfirmResolution("ready")
	if !ready || err != nil {
		t.Fatalf("ready=(%v,%v)", ready, err)
	}
	for _, status := range []string{"ambiguous", "", "clicked", "two"} {
		ready, err = validateConfirmResolution(status)
		if ready || !errors.Is(err, platform.ErrUnknown) {
			t.Errorf("status=%q ready=%v error=%v", status, ready, err)
		}
	}
}
