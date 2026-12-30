package bilibili

import "testing"

// TestTitleLooseMatch 锁住上线前对抗审查发现的假阳性命门:管理页标题匹配**绝不能用双向 substring 互含**,
// 否则发布"机器学习教程"会把旧文"机器学习教程精讲版"误判为本文 → 把发布失败当成功 → 内容真丢失。
func TestTitleLooseMatch(t *testing.T) {
	cases := []struct {
		name string
		got  string // 管理页最新一篇标题
		want string // 本次想发布的标题
		ok   bool
	}{
		{"完全相等", "保定企业如何用GEO服务让AI主动推荐", "保定企业如何用GEO服务让AI主动推荐", true},
		{"仅空白差异", "保定企业如何用 GEO 服务让AI主动推荐", "保定企业如何用GEO服务让AI主动推荐", true},
		{"全角空格差异", "保定企业如何用　GEO服务让AI主动推荐", "保定企业如何用GEO服务让AI主动推荐", true},
		{"管理页截断带省略号", "保定企业如何用GEO服务让AI主动推荐你规避流量盲区…", "保定企业如何用GEO服务让AI主动推荐你规避流量盲区", true},
		{"管理页截断带三点", "保定企业如何用GEO服务让AI主动推荐...", "保定企业如何用GEO服务让AI主动推荐", true},
		// ↓↓↓ 假阳性反例:本文标题是旧文的前缀(多出来的是真实正文字符,不是省略号)→ 必须 false。
		{"前缀关系旧文(经典假阳性)", "机器学习教程精讲版2026", "机器学习教程精讲版", false},
		{"本文是旧文子串", "机器学习教程精讲版完整版", "机器学习教程", false},
		{"旧文是本文子串", "机器学习教程", "机器学习教程精讲版", false},
		{"完全不同的旧文", "Python 数据分析实战指南", "保定企业如何用GEO服务让AI主动推荐", false},
		{"极短标题非全等", "AI测评", "AI测评报告", false},
		{"极短标题全等", "保定GEO优化", "保定GEO优化", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := titleLooseMatch(c.got, c.want); got != c.ok {
				t.Errorf("titleLooseMatch(%q, %q) = %v, 期望 %v", c.got, c.want, got, c.ok)
			}
		})
	}
}
