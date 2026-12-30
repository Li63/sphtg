package metric

import (
	"encoding/json"
	"testing"
)

func TestRegisteredDomain(t *testing.T) {
	cases := map[string]string{
		"www.zhihu.com":      "zhihu.com",
		"zhuanlan.zhihu.com": "zhihu.com",
		"baike.baidu.com":    "baidu.com",
		"example.com.cn":     "example.com.cn",
		"a.b.example.com.cn": "example.com.cn",
		"foo.com":            "foo.com",
		"":                   "",
	}
	for in, want := range cases {
		if got := registeredDomain(in); got != want {
			t.Errorf("registeredDomain(%q)=%q want %q", in, got, want)
		}
	}
}

func TestClassifyCitation(t *testing.T) {
	type want struct {
		key, site, regDom string
		ok                bool
	}
	cases := map[string]want{
		"https://baike.baidu.com/item/x":   {"baike.baidu.com", "百度百科", "baidu.com", true},
		"https://www.zhihu.com/question/1": {"zhihu.com", "知乎", "zhihu.com", true},
		"https://mp.weixin.qq.com/s/abc":   {"mp.weixin.qq.com", "微信公众号", "qq.com", true},
		"https://unknown-site.com/p":       {"unknown-site.com", "unknown-site.com", "unknown-site.com", true},
		"javascript://evil.example/p":      {"", "", "", false},
		"data://evil.example/p":            {"", "", "", false},
		"//scheme-relative.example/p":      {"", "", "", false},
		"not a url":                        {"", "", "", false},
		"":                                 {"", "", "", false},
	}
	for in, w := range cases {
		key, site, regDom, ok := classifyCitation(in)
		if ok != w.ok || key != w.key || site != w.site || regDom != w.regDom {
			t.Errorf("classifyCitation(%q)=(%q,%q,%q,%v) want (%q,%q,%q,%v)",
				in, key, site, regDom, ok, w.key, w.site, w.regDom, w.ok)
		}
	}
}

func citeRow(platform string, links ...AICitationLink) citationScanRow {
	b, _ := json.Marshal(links)
	return citationScanRow{Citations: b, PlatformCode: platform}
}

func TestAggregateCitationIntel(t *testing.T) {
	rows := []citationScanRow{
		citeRow("doubao",
			AICitationLink{Title: "知乎A", Link: "https://www.zhihu.com/a"},
			AICitationLink{Title: "知乎B", Link: "https://www.zhihu.com/b"},
			AICitationLink{Title: "百科", Link: "https://baike.baidu.com/item/x"},
		),
		citeRow("deepseek",
			AICitationLink{Title: "知乎C", Link: "https://zhuanlan.zhihu.com/p/1"}, // 仍归 zhihu.com 桶? 不——zhuanlan.zhihu.com 是特殊子站「知乎专栏」
			AICitationLink{Title: "自有", Link: "https://shop.myco.com/p"},
		),
	}
	owned := map[string]bool{"myco.com": true}
	intel := aggregateCitationIntel(rows, owned)

	if intel.Total != 5 {
		t.Fatalf("Total=%d want 5", intel.Total)
	}
	// 知乎(2,均来自豆包)应为榜首;deepseek 的 zhuanlan.zhihu.com 独立成「知乎专栏」桶,不并入 zhihu.com。
	if len(intel.Domains) == 0 || intel.Domains[0].SiteName != "知乎" || intel.Domains[0].Count != 2 {
		t.Fatalf("top domain = %+v want 知乎 count2", intel.Domains[0])
	}
	if len(intel.Domains[0].Platforms) != 1 || intel.Domains[0].Platforms[0] != "豆包" {
		t.Errorf("zhihu platforms=%v want [豆包](2 条均来自豆包)", intel.Domains[0].Platforms)
	}
	// 验证「知乎专栏」确实独立成桶(证明特殊子站细分生效)。
	var hasColumn bool
	for _, d := range intel.Domains {
		if d.SiteName == "知乎专栏" {
			hasColumn = true
		}
	}
	if !hasColumn {
		t.Errorf("zhuanlan.zhihu.com should form a separate 知乎专栏 bucket: %+v", intel.Domains)
	}
	// 自有内容 myco.com 1 条 / 总 5 = 0.2
	if intel.OwnedShare != 0.2 {
		t.Errorf("OwnedShare=%v want 0.2", intel.OwnedShare)
	}
	if intel.ThirdShare != 0.8 {
		t.Errorf("ThirdShare=%v want 0.8", intel.ThirdShare)
	}
	// is_owned 命中
	foundOwned := false
	for _, d := range intel.Domains {
		if d.Domain == "myco.com" {
			foundOwned = d.IsOwned
		}
	}
	if !foundOwned {
		t.Errorf("myco.com should be is_owned=true")
	}
}

func TestBuildCitationHintsAndSummary(t *testing.T) {
	intel := aggregateCitationIntel([]citationScanRow{
		citeRow("doubao",
			AICitationLink{Title: "知乎", Link: "https://www.zhihu.com/a"},
			AICitationLink{Title: "百科", Link: "https://baike.baidu.com/item/x"},
		),
	}, nil) // 无自有域 → ownedShare 0 < 0.1
	hints := buildCitationHints(intel.Domains, intel.OwnedShare)
	if len(hints) == 0 || hints[0].Action != "selfmedia" {
		t.Fatalf("hints[0] want selfmedia, got %+v", hints)
	}
	// 应含百科(knowledge)提示;不应再有「自有官网」(site)提示——已按"信源只做分析、不争官网"去掉。
	var hasKnowledge, hasSite bool
	for _, h := range hints {
		if h.Action == "knowledge" {
			hasKnowledge = true
		}
		if h.Action == "site" {
			hasSite = true
		}
	}
	if !hasKnowledge {
		t.Errorf("hints missing knowledge: %+v", hints)
	}
	if hasSite {
		t.Errorf("hints should NOT contain a 'site'(官网) action anymore: %+v", hints)
	}
	if s := deterministicCitationSummary(intel); s == "" {
		t.Errorf("deterministic summary should not be empty")
	}
	// 空态:无信源 → summary 空
	if s := deterministicCitationSummary(AICitationIntel{}); s != "" {
		t.Errorf("empty intel summary should be empty, got %q", s)
	}
}
