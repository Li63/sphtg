package nginx

import (
	"strings"
	"testing"
)

// newTestReconciler 构造一个仅用于测试纯函数(collect/render)的 reconciler,Sources 由参数注入。
func newTestReconciler(srcs ...DomainSource) *Reconciler {
	return New(Config{ConfPath: "test.conf", Sources: srcs})
}

// TestCollect_FilterDedupSortNormalize 校验 collect 的核心契约:
// 归一化(小写去端口)、去重、排序、FQDN 白名单过滤(挡注入/异常值)。
func TestCollect_FilterDedupSortNormalize(t *testing.T) {
	r := newTestReconciler(
		func() ([]string, error) {
			return []string{
				"B.com",                           // 大写 → 归一化为 b.com
				"a.com",                           // 正常
				"a.com",                           // 重复 → 去重
				"  ai.X.com ",                     // 带空白 + 大写 → ai.x.com
				"geo.customer.cn:443",             // 带端口 → 去端口
				"evil.com; return 444",            // 含 ; 与空格 → 注入尝试,必须被挡
				"has space.com",                   // 含空格 → 挡
				"bad_underscore.com",              // 下划线非法 → 挡
				"nodot",                           // 无点 → 挡
				"-lead.com",                       // label 以 - 开头 → 挡
				strings.Repeat("a", 250) + ".com", // 总长 > 253 → 挡
				"",                                // 空 → 挡
			}, nil
		},
		func() ([]string, error) { return []string{"c.cn"}, nil },
		func() ([]string, error) { return nil, errTest }, // 来源报错:本轮跳过,不影响其它来源
	)
	got := r.collect()
	want := []string{"a.com", "ai.x.com", "b.com", "c.cn", "geo.customer.cn"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("collect() = %v, want %v", got, want)
	}
}

// TestRender_Empty 无域名时渲染占位,且 render(nil) 与 render([]) 完全一致(幂等判定依赖此)。
func TestRender_Empty(t *testing.T) {
	r := newTestReconciler()
	a := r.render(nil)
	b := r.render([]string{})
	if a != b {
		t.Fatalf("render(nil) != render([]):\n%q\n%q", a, b)
	}
	if !strings.Contains(a, "server_name "+noCustomerPlaceholder+";") {
		t.Fatalf("render(nil) 缺少占位 server_name: %q", a)
	}
	if !strings.HasSuffix(a, ";\n") {
		t.Fatalf("render 应以 \";\\n\" 结尾: %q", a)
	}
}

// TestRender_Domains 多域名渲染成单条 server_name,保持传入顺序(collect 已排序),无注入。
func TestRender_Domains(t *testing.T) {
	out := newTestReconciler().render([]string{"a.com", "b.cn", "c.org"})
	if !strings.Contains(out, "server_name a.com b.cn c.org;") {
		t.Fatalf("render domains 输出异常: %q", out)
	}
	// 渲染结果只有注释行 + 一条 server_name 行,不含分号注入出的额外指令。
	lines := 0
	for ln := range strings.SplitSeq(strings.TrimRight(out, "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "server_name") {
			lines++
		}
	}
	if lines != 1 {
		t.Fatalf("应恰好一条 server_name 指令,实际 %d 条: %q", lines, out)
	}
}

// TestNormalizeHost 端口/大小写/空白归一。
func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"  A.COM ":     "a.com",
		"x.com:8443":   "x.com",
		"Geo.Yxjai.CN": "geo.yxjai.cn",
		"":             "",
	}
	for in, want := range cases {
		if got := normalizeHost(in); got != want {
			t.Errorf("normalizeHost(%q) = %q, want %q", in, got, want)
		}
	}
}

var errTest = &testErr{}

type testErr struct{}

func (*testErr) Error() string { return "test source error" }
