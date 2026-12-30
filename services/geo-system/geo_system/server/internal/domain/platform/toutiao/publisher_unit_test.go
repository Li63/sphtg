package toutiao

import (
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// 纯逻辑单测:不依赖浏览器/网络,CI 恒跑。覆盖头条特有的标题截断、正文分段、图片本地映射。

func TestTruncateToutiaoTitle(t *testing.T) {
	cases := []struct {
		name string
		in   string
		// 校验函数:对返回值断言(头条硬限 2~30 字)。
		check func(t *testing.T, got string)
	}{
		{
			name: "短标题原样",
			in:   "保定企业GEO实测",
			check: func(t *testing.T, got string) {
				if got != "保定企业GEO实测" {
					t.Errorf("短标题不应改动,got %q", got)
				}
			},
		},
		{
			name: "正好30字原样",
			in:   strings.Repeat("甲", 30),
			check: func(t *testing.T, got string) {
				if r := []rune(got); len(r) != 30 {
					t.Errorf("30 字应原样,got %d 字", len(r))
				}
			},
		},
		{
			name: "超长截到≤30且带省略号",
			in:   "2026年6月实测:保定企业如何用GEO服务让AI主动推荐你,规避流量盲区",
			check: func(t *testing.T, got string) {
				r := []rune(got)
				if len(r) > 30 {
					t.Errorf("截断后仍超 30 字: %d 字 %q", len(r), got)
				}
				if !strings.HasSuffix(got, "…") {
					t.Errorf("超长截断应以 … 结尾,got %q", got)
				}
				if !strings.HasPrefix(got, "2026年6月实测") {
					t.Errorf("应保留标题前缀,got %q", got)
				}
			},
		},
		{
			name: "截断点尾随标点被清理",
			in:   "保定企业如何用GEO服务让AI主动推荐你的产品和服务,从而规避流量盲区获得增长",
			check: func(t *testing.T, got string) {
				r := []rune(got)
				if len(r) > 30 {
					t.Errorf("截断后仍超 30 字: %d", len(r))
				}
				// 省略号前一个字符不应是中文逗号/句号等(被 TrimRight 清掉)。
				core := strings.TrimSuffix(got, "…")
				if strings.HasSuffix(core, "，") || strings.HasSuffix(core, ",") || strings.HasSuffix(core, "。") {
					t.Errorf("截断点尾随标点未清理: %q", got)
				}
			},
		},
		{
			name: "首尾空白被裁剪",
			in:   "  头条标题  ",
			check: func(t *testing.T, got string) {
				if got != "头条标题" {
					t.Errorf("应裁剪首尾空白,got %q", got)
				}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.check(t, truncateToutiaoTitle(c.in))
		})
	}
}

func TestSplitBodySegments(t *testing.T) {
	md := "# 一级标题先去掉\n\n## 二级标题\n\n正文**加粗**段落。\n\n![图一](https://x/a.png)\n\n- 列表项一\n- 列表项二\n\n![图二](https://x/b.png?v=2)\n\n结尾段落。"
	segs := splitBodySegments(md)

	// 期望顺序:文字块、图片a、文字块、图片b、文字块 —— 共 5 段。
	if len(segs) != 5 {
		t.Fatalf("分段数应为 5,got %d: %+v", len(segs), segs)
	}
	wantImage := []bool{false, true, false, true, false}
	for i, w := range wantImage {
		if segs[i].isImage != w {
			t.Errorf("第 %d 段 isImage=%v,期望 %v(text=%q)", i, segs[i].isImage, w, segs[i].text)
		}
	}
	if segs[1].text != "https://x/a.png" {
		t.Errorf("图一 URL 提取错: %q", segs[1].text)
	}
	if segs[3].text != "https://x/b.png?v=2" {
		t.Errorf("图二 URL(带 query)提取错: %q", segs[3].text)
	}
	// 连续文字(标题+加粗段)应合并进同一个文字块,且保留 markdown 结构。
	if !strings.Contains(segs[0].text, "## 二级标题") || !strings.Contains(segs[0].text, "**加粗**") {
		t.Errorf("首个文字块应含合并的标题与加粗段: %q", segs[0].text)
	}
	// 列表两行应在同一文字块里(图一与图二之间)。
	if !strings.Contains(segs[2].text, "列表项一") || !strings.Contains(segs[2].text, "列表项二") {
		t.Errorf("列表应合并进中间文字块: %q", segs[2].text)
	}
}

func TestSplitBodySegments_NoImages(t *testing.T) {
	md := "## 纯文字\n\n第一段。\n\n第二段。"
	segs := splitBodySegments(md)
	if len(segs) != 1 || segs[0].isImage {
		t.Fatalf("无图正文应是单个文字块,got %+v", segs)
	}
}

func TestSplitBodySegments_OnlyImage(t *testing.T) {
	segs := splitBodySegments("![只有图](https://x/only.png)")
	if len(segs) != 1 || !segs[0].isImage || segs[0].text != "https://x/only.png" {
		t.Fatalf("纯图片行应是单个图片块,got %+v", segs)
	}
}

func TestResolveInlineLocal(t *testing.T) {
	inline := map[string]string{
		"https://www.yxjai.cn/uploads/1/202606/abc.png": `C:\tmp\abc.png`,
		"/uploads/1/202606/def.png":                     `C:\tmp\def.png`,
	}
	t.Run("精确key命中", func(t *testing.T) {
		if got := resolveInlineLocal("https://www.yxjai.cn/uploads/1/202606/abc.png", inline); got != `C:\tmp\abc.png` {
			t.Errorf("精确匹配失败: %q", got)
		}
	})
	t.Run("按文件名命中(src是相对路径,key是绝对URL)", func(t *testing.T) {
		// 正文里写绝对 URL,但 InlineImages 的 key 是相对路径 → 按 baseName 兜底命中。
		if got := resolveInlineLocal("https://cdn.example.com/uploads/1/202606/def.png?x=1", inline); got != `C:\tmp\def.png` {
			t.Errorf("按文件名匹配失败: %q", got)
		}
	})
	t.Run("无映射返回空", func(t *testing.T) {
		if got := resolveInlineLocal("https://x/zzz.png", inline); got != "" {
			t.Errorf("未命中应返回空,got %q", got)
		}
	})
}

func TestClassifyPublishFeedback(t *testing.T) {
	t.Run("审核状态不等于本次发布失败", func(t *testing.T) {
		kind, word := classifyPublishFeedback([]string{"筛选：审核未通过", "历史文章 审核未通过"}, nil)
		if kind != "" || word != "" {
			t.Fatalf("历史审核文案不应被分类，got kind=%q word=%q", kind, word)
		}
	})

	t.Run("点击前已有提示不参与本次判定", func(t *testing.T) {
		kind, word := classifyPublishFeedback([]string{" 发布失败，请重试 "}, []string{"发布失败，请重试"})
		if kind != "" || word != "" {
			t.Fatalf("baseline 提示不应被重复判错，got kind=%q word=%q", kind, word)
		}
	})

	t.Run("新出现的内容错误仍然拒绝", func(t *testing.T) {
		kind, word := classifyPublishFeedback([]string{"文章内容过短，请补充后再试"}, nil)
		if kind != "fail" || word != "内容过短" {
			t.Fatalf("内容即时错误分类不对，got kind=%q word=%q", kind, word)
		}
	})

	t.Run("新出现的限频提示仍然限频", func(t *testing.T) {
		kind, word := classifyPublishFeedback([]string{"操作过于频繁，请稍候"}, nil)
		if kind != "rate" || word != "操作过于频繁" {
			t.Fatalf("限频即时错误分类不对，got kind=%q word=%q", kind, word)
		}
	})
}

func TestIsAuthoritativePublishRequest(t *testing.T) {
	const currentURL = "https://mp.toutiao.com/mp/agw/article/publish?msToken=test-token&a_bogus=test-signature"
	t.Run("新版fetch正式发布", func(t *testing.T) {
		if !isAuthoritativePublishRequest(currentURL, proto.NetworkResourceTypeFetch) {
			t.Fatal("msToken+a_bogus 的 fetch 应识别为正式发布")
		}
	})
	t.Run("同URL的XHR自动保存", func(t *testing.T) {
		if isAuthoritativePublishRequest(currentURL, proto.NetworkResourceTypeXHR) {
			t.Fatal("XHR auto-save 不应识别为正式发布")
		}
	})
	t.Run("旧版signature继续兼容", func(t *testing.T) {
		if !isAuthoritativePublishRequest("https://mp.toutiao.com/mp/agw/article/publish?_signature=legacy", proto.NetworkResourceTypeXHR) {
			t.Fatal("旧版 _signature 正式发布应继续识别")
		}
	})
	t.Run("新版签名参数不完整", func(t *testing.T) {
		if isAuthoritativePublishRequest("https://mp.toutiao.com/mp/agw/article/publish?msToken=test-token", proto.NetworkResourceTypeFetch) {
			t.Fatal("缺少 a_bogus 不应识别为正式发布")
		}
	})
}

func TestWaitPublishOutcomeWaitsForCurrentResponse(t *testing.T) {
	p := New(platform.Deps{})

	// 前一轮非零回执留下的唤醒信号，必须在本轮请求开始时清掉。
	p.beginSignedPublish()
	p.publishLast.Store(publishOutcome{Code: 7050, Msg: "保存失败"})
	p.finishSignedPublish()
	p.beginSignedPublish()

	done := make(chan struct{})
	go func() {
		time.Sleep(20 * time.Millisecond)
		p.publishLast.Store(publishOutcome{Code: 0, Msg: "success", PgcID: "1798123456789012345"})
		p.finishSignedPublish()
		close(done)
	}()
	started := time.Now()
	p.waitPublishOutcome(200 * time.Millisecond)
	if elapsed := time.Since(started); elapsed < 15*time.Millisecond {
		t.Fatalf("旧回执信号不应让本轮等待提前返回，elapsed=%s", elapsed)
	}
	<-done
	out, ok := p.publishLast.Load().(publishOutcome)
	if !ok || out.Code != 0 || out.PgcID == "" {
		t.Fatalf("未等到本轮成功回执，got %+v", out)
	}
}

// TestSummarizeDraftFailure 校验「保存失败」诊断解析:字节系常 HTTP 200 + 业务错误码,
// 真凶藏在响应体里。这是远程定位「每次发都保存失败」根因的钥匙,逻辑必须可靠。
func TestSummarizeDraftFailure(t *testing.T) {
	const u = "https://mp.toutiao.com/mp/agw/article/save"
	cases := []struct {
		name      string
		body      string
		wantEmpty bool     // 期望判为"成功/无失败信号"→ 返回空
		wantSub   []string // 非空时,摘要应包含这些子串
	}{
		{name: "空 body", body: "", wantEmpty: true},
		{name: "业务码0=成功", body: `{"code":0,"message":"success"}`, wantEmpty: true},
		{name: "message=success 无 code", body: `{"message":"success","data":{}}`, wantEmpty: true},
		{name: "Success!带标点也算成功", body: `{"message":"Success!"}`, wantEmpty: true},
		{name: "非零 code", body: `{"code":1001,"message":"草稿版本冲突"}`, wantSub: []string{"业务码 1001", "草稿版本冲突"}},
		{name: "err_no 风控", body: `{"err_no":4,"message":"内容涉嫌违规"}`, wantSub: []string{"业务码 4", "内容涉嫌违规"}},
		{name: "字符串型 code", body: `{"code":"2","msg":"登录已失效"}`, wantSub: []string{"业务码 2", "登录已失效"}},
		{name: "无 code 但 message 非成功", body: `{"message":"error"}`, wantSub: []string{"error"}},
		{name: "非 JSON 含失败文案", body: `<html>保存失败,请稍后重试</html>`, wantSub: []string{"保存失败"}},
		{name: "非 JSON 无失败文案", body: `<html>ok</html>`, wantEmpty: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := summarizeDraftFailure(u, c.body)
			if c.wantEmpty {
				if got != "" {
					t.Errorf("期望空(成功/无失败信号),got %q", got)
				}
				return
			}
			if got == "" {
				t.Fatalf("期望非空失败摘要,got 空")
			}
			for _, sub := range c.wantSub {
				if !strings.Contains(got, sub) {
					t.Errorf("摘要 %q 应包含 %q", got, sub)
				}
			}
		})
	}
}

// TestParsePublishOutcome 校验 /article/publish 业务码解析:这是发布成败的权威信号。
// 真站取证:code 7050「保存失败」瞬时可重试,code 0 才是真成功。
func TestParsePublishOutcome(t *testing.T) {
	t.Run("7050保存失败", func(t *testing.T) {
		out, ok := parsePublishOutcome(`{"code":7050,"data":{"pgc_id":"0"},"err_no":7050,"message":"保存失败","reason":"保存失败"}`)
		if !ok || out.Code != 7050 || out.Msg != "保存失败" {
			t.Fatalf("7050 解析错: ok=%v out=%+v", ok, out)
		}
	})
	t.Run("code0成功带pgc_id", func(t *testing.T) {
		out, ok := parsePublishOutcome(`{"code":0,"data":{"pgc_id":"7650768010801676842"},"message":"success"}`)
		if !ok || out.Code != 0 || out.PgcID != "7650768010801676842" {
			t.Fatalf("成功解析错: ok=%v out=%+v", ok, out)
		}
	})
	t.Run("err_no兜底", func(t *testing.T) {
		out, ok := parsePublishOutcome(`{"err_no":1101,"message":"内容含敏感词"}`)
		if !ok || out.Code != 1101 {
			t.Fatalf("err_no 兜底错: ok=%v out=%+v", ok, out)
		}
	})
	t.Run("非JSON返回false", func(t *testing.T) {
		if _, ok := parsePublishOutcome(`not json`); ok {
			t.Fatalf("非 JSON 应 ok=false")
		}
	})
	// ⭐2026-06-17 真站取证回归:头条部分账号发布成功响应回带整篇渲染正文(data.content,数 KB),
	// 整个信封远超 8000 字节。旧代码 body[:8000] 把 JSON 切坏 → 解析失败 → code:0 成功被当失败
	// (真站「明明发成功却报未发出真正的发布请求」的真因)。现在全量解析,必须 ok=true、Code=0。
	t.Run("code0成功带超长data.content不截断", func(t *testing.T) {
		// 纯中文长正文(无引号,避免测试数据转义问题;真站响应本身是合法转义 JSON),凑到远超 8000 字节。
		bigContent := strings.Repeat("生成式搜索正快速改变用户获取信息的方式AI会直接给出摘要式回复仅引用少数几个来源", 300)
		body := `{"code":0,"data":{"content":"` + bigContent + `"},"message":"success"}`
		if len(body) <= 8000 {
			t.Fatalf("测试前置失败:body 应 >8000 字节,实际 %d", len(body))
		}
		out, ok := parsePublishOutcome(body)
		if !ok || out.Code != 0 {
			t.Fatalf("超长 code:0 响应应解析成功 Code=0,实际 ok=%v out.Code=%d", ok, out.Code)
		}
	})
}

func TestFirstNRunes(t *testing.T) {
	if got := firstNRunes("2026年6月实测", 5); got != "2026年" {
		t.Errorf("前5字应为 2026年,got %q", got)
	}
	if got := firstNRunes("短", 5); got != "短" {
		t.Errorf("不足N字应原样,got %q", got)
	}
	if got := firstNRunes("  头条  ", 2); got != "头条" {
		t.Errorf("应先裁空白再取前2字,got %q", got)
	}
}
