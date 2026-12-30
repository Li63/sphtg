package metric

import "testing"

// TestClassifyNum 钉住核心指标(12 行表)的真假归类:相等(含 <0.005 容差)=纯真、
// 真实>0 且变=美化、真实<=0 而展示>0=虚构。
func TestClassifyNum(t *testing.T) {
	cases := []struct {
		name       string
		real, disp float64
		want       string
	}{
		{"equal", 32, 32, TransReal},
		{"approx-equal", 0.4400, 0.4402, TransReal}, // 差 <0.005 视为纯真
		{"beautified", 0.44, 0.80, TransBeautified},
		{"fabricated-from-zero", 0, 3, TransFabricated},
		{"both-zero", 0, 0, TransReal},
	}
	for _, c := range cases {
		if got := classifyNum(c.real, c.disp); got != c.want {
			t.Errorf("%s: classifyNum(%v,%v)=%s want %s", c.name, c.real, c.disp, got, c.want)
		}
	}
}

// TestClassifyPanelData 钉住各面板的「数据级」真假归类(取代旧的只比长度):
// 两版空=空、纯真空+展示有=虚构、底座真实且数据一致=纯真、底座真实但数值/条数被 ratio 改动=美化。
// 重点回归:**总量守恒的情感美化、长度不变的数值美化必须判「美化」而非被漏判成「纯真」**
// (这正是用户反馈「真假参半没有全部处理」的根因)。
func TestClassifyPanelData(t *testing.T) {
	empty := []AICitation{}
	realBase := []AICitation{{Source: "知乎", Count: 5, Share: 0.5}}
	sameBase := []AICitation{{Source: "知乎", Count: 5, Share: 0.5}}
	beautifiedVals := []AICitation{{Source: "知乎", Count: 9, Share: 0.5}} // 数值被抬高,长度不变
	grown := []AICitation{{Source: "知乎", Count: 5, Share: 0.5}, {Source: "百科", Count: 3, Share: 0.3}}

	cases := []struct {
		name              string
		realLen, shownLen int
		realData          any
		shownData         any
		want              string
	}{
		{"both-empty", 0, 0, empty, empty, TransEmpty},
		{"fabricated", 0, 1, empty, realBase, TransFabricated},
		{"real-unchanged", 1, 1, realBase, sameBase, TransReal},
		{"beautified-values-samelen", 1, 1, realBase, beautifiedVals, TransBeautified},
		{"beautified-grown", 1, 2, realBase, grown, TransBeautified},
	}
	for _, c := range cases {
		if got := classifyPanelData(c.realLen, c.shownLen, c.realData, c.shownData); got != c.want {
			t.Errorf("%s: classifyPanelData=%s want %s", c.name, got, c.want)
		}
	}

	// 情感(结构体):总量守恒但正向被抬高 → 必须判「美化」。旧 classifyPanel 仅比 P+N+Neg 总量会漏判成「纯真」。
	realSent := DashboardSentiment{Positive: 5, Neutral: 4, Negative: 1}
	movedSent := DashboardSentiment{Positive: 8, Neutral: 2, Negative: 0} // 总量同为 10
	if got := classifyPanelData(10, 10, realSent, movedSent); got != TransBeautified {
		t.Errorf("情感总量守恒美化: got %s want %s(回归:不得漏判成纯真)", got, TransBeautified)
	}
	if got := classifyPanelData(10, 10, realSent, DashboardSentiment{Positive: 5, Neutral: 4, Negative: 1}); got != TransReal {
		t.Errorf("情感未变: got %s want %s", got, TransReal)
	}
	if got := classifyPanelData(0, 0, DashboardSentiment{}, DashboardSentiment{}); got != TransEmpty {
		t.Errorf("情感全空: got %s want %s", got, TransEmpty)
	}
}
