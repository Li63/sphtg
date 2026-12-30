package keywordgroup

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestMechanicalExpandExplicitModes(t *testing.T) {
	d := Dimensions{
		Region:   []string{"苏州"},
		Core:     []string{"洗地机"},
		Industry: []string{"厂家"},
		Suffix:   []string{"哪家好", "推荐"},
	}
	// 两组:region+core+industry、core+suffix。各自笛卡尔并集去重。
	modes := [][]string{
		{"region", "core", "industry"},
		{"core", "suffix"},
	}
	total, words := mechanicalExpand(d, modes, 100)
	// 组1: 1*1*1=1; 组2: 1*2=2 → total=3
	if total != 3 {
		t.Errorf("total=%d want 3", total)
	}
	want := []string{"苏州洗地机厂家", "洗地机哪家好", "洗地机推荐"}
	if !reflect.DeepEqual(words, want) {
		t.Errorf("words=%v want %v", words, want)
	}
}

func TestMechanicalExpandExplicitNaturalFiveDimensionOrder(t *testing.T) {
	d := Dimensions{
		Region:   []string{"苏州"},
		Prefix:   []string{"专业的"},
		Core:     []string{"洗地机"},
		Industry: []string{"厂家"},
		Suffix:   []string{"有哪些"},
	}
	_, words := mechanicalExpand(d, [][]string{{"region", "prefix", "core", "industry", "suffix"}}, 100)
	want := []string{"苏州专业的洗地机厂家有哪些"}
	if !reflect.DeepEqual(words, want) {
		t.Errorf("words=%v want %v", words, want)
	}
}

func TestMechanicalExpandDedup(t *testing.T) {
	d := Dimensions{Core: []string{"GEO优化"}, Industry: []string{"制造业"}}
	// 两组都产出 "GEO优化制造业" → 去重后只剩 1 个,total 仍按各组组合数累加(2)。
	modes := [][]string{{"core", "industry"}, {"core", "industry"}}
	total, words := mechanicalExpand(d, modes, 100)
	if len(words) != 1 || words[0] != "GEO优化制造业" {
		t.Errorf("words=%v want [GEO优化制造业]", words)
	}
	_ = total
}

func TestMechanicalExpandDefaultModesNoFullFiveStuffing(t *testing.T) {
	// 默认组合(空 modes)应以产品/服务词为中心产出自然词,且【不】把 5 维全拼成一长串。
	d := Dimensions{
		Region:   []string{"苏州"},
		Prefix:   []string{"专业的"},
		Core:     []string{"洗地机"},
		Industry: []string{"厂家"},
		Suffix:   []string{"有哪些"},
	}
	_, words := mechanicalExpand(d, nil, 100)
	if len(words) == 0 {
		t.Fatal("默认组合不应为空")
	}
	// 默认组合仍避免把五维全部塞进每个结果;完整五维顺序另由显式组合测试覆盖。
	fullFive := "苏州专业的洗地机厂家有哪些"
	for _, w := range words {
		if w == fullFive {
			t.Errorf("默认组合不应产出五维全拼串 %q", fullFive)
		}
	}
	// 应包含产品/服务词单独 + 产品/服务×商家类型等自然组合。
	if !contains(words, "洗地机") {
		t.Errorf("默认组合应含产品/服务词单独,实际=%v", words)
	}
	if !contains(words, "洗地机厂家") {
		t.Errorf("默认组合应含产品/服务词×商家类型词,实际=%v", words)
	}
}

func TestMechanicalExpandCoreOnlyMatrix(t *testing.T) {
	// 只有 core+industry(无地区/前缀/后缀)也必须能展开,不能因默认模式引用空维度而为 0。
	d := Dimensions{Core: []string{"洗地机"}, Industry: []string{"厂家"}}
	_, words := mechanicalExpand(d, nil, 100)
	if !contains(words, "洗地机") || !contains(words, "洗地机厂家") {
		t.Errorf("core+industry 最小矩阵展开异常=%v", words)
	}
}

func TestMechanicalExpandExplicitModesAllEmptyDimsFallback(t *testing.T) {
	// 用户配置的组合全引用空维度(region/suffix 都没填)→ 应回落默认组合,不能返回空。
	d := Dimensions{Core: []string{"洗地机"}, Industry: []string{"厂家"}}
	modes := [][]string{{"region", "core"}, {"core", "suffix"}}
	_, words := mechanicalExpand(d, modes, 100)
	if len(words) == 0 {
		t.Fatal("空维度组合应回落默认组合,不应返回空")
	}
	if !contains(words, "洗地机") || !contains(words, "洗地机厂家") {
		t.Errorf("回落默认后应含产品/服务词与产品/服务词×商家类型词,实际=%v", words)
	}
}

func TestMechanicalExpandCap(t *testing.T) {
	d := Dimensions{Core: []string{"a", "b", "c"}, Suffix: []string{"1", "2", "3"}}
	_, words := mechanicalExpand(d, [][]string{{"core", "suffix"}}, 4)
	if len(words) != 4 {
		t.Errorf("cap=4 但得到 %d 个", len(words))
	}
}

func TestMechanicalExpandFiveThousandLimit(t *testing.T) {
	core := make([]string, 100)
	industry := make([]string, 60)
	for i := range core {
		core[i] = "产品" + strconv.Itoa(i) + "-"
	}
	for i := range industry {
		industry[i] = "厂家" + strconv.Itoa(i)
	}
	_, words := mechanicalExpand(Dimensions{Core: core, Industry: industry}, [][]string{{"core", "industry"}}, MaxExpandLimit)
	if len(words) != 5000 {
		t.Fatalf("机械展开=%d, want 5000", len(words))
	}
	if words[4999] != "产品83-厂家19" {
		t.Fatalf("第 5000 词=%q, want 产品83-厂家19", words[4999])
	}
}

func BenchmarkMechanicalExpandFiveThousand(b *testing.B) {
	core := make([]string, 100)
	industry := make([]string, 60)
	for i := range core {
		core[i] = "产品" + strconv.Itoa(i) + "-"
	}
	for i := range industry {
		industry[i] = "厂家" + strconv.Itoa(i)
	}
	dims := Dimensions{Core: core, Industry: industry}
	modes := [][]string{{"core", "industry"}}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, words := mechanicalExpand(dims, modes, MaxExpandLimit)
		if len(words) != 5000 {
			b.Fatalf("机械展开=%d, want 5000", len(words))
		}
	}
}

func TestCleanCombineModes(t *testing.T) {
	in := [][]string{
		{"core", "industry"},
		{"core", "industry"},    // 与上重复 → 去掉
		{"core", "core", "bad"}, // 重复 key 折叠 + 非法 key 去掉 → {"core"}
		{"xxx"},                 // 全非法 → 整组去掉
		{},                      // 空组 → 去掉
		{"region", "core"},
	}
	got := cleanCombineModes(in)
	want := [][]string{{"core", "industry"}, {"core"}, {"region", "core"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cleanCombineModes=%v want %v", got, want)
	}
}

func TestAutoKeywordCap(t *testing.T) {
	// 各非空维度词数相乘,夹到 [20, 500]。
	cases := []struct {
		name string
		d    Dimensions
		want int
	}{
		{"core+industry小(2×3=6→下限20)", Dimensions{Core: []string{"a", "b"}, Industry: []string{"x", "y", "z"}}, 20},
		{"乘出中等(3×4×5=60)", Dimensions{Core: []string{"a", "b", "c"}, Industry: []string{"1", "2", "3", "4"}, Region: []string{"i", "ii", "iii", "iv", "v"}}, 60},
		{"乘爆(10×10×10=1000→上限500)", Dimensions{
			Core:     []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"},
			Industry: []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"},
			Region:   []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"},
		}, 500},
		{"空矩阵=0", Dimensions{}, 0},
		{"仅核心(1→下限20)", Dimensions{Core: []string{"a"}}, 20},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := AutoKeywordCap(c.d); got != c.want {
				t.Errorf("AutoKeywordCap=%d want %d", got, c.want)
			}
		})
	}
}

func TestNormalizeExpandMode(t *testing.T) {
	if normalizeExpandMode("mechanical") != ExpandModeMechanical {
		t.Error("mechanical 应保留")
	}
	if normalizeExpandMode("manual") != ExpandModeManual {
		t.Error("manual 应保留")
	}
	for _, m := range []string{"", "ai", "AI", "garbage"} {
		if normalizeExpandMode(m) != ExpandModeAI {
			t.Errorf("%q 应规整为 ai", m)
		}
	}
}

func TestCleanManualKeywords(t *testing.T) {
	// trim、去空、去重(保序),与 cleanWords 同口径。
	got := cleanManualKeywords([]string{" 注塑加工 ", "注塑加工", "", "  ", "模具开模多少钱"})
	want := []string{"注塑加工", "模具开模多少钱"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cleanManualKeywords=%v want %v", got, want)
	}

	// 手动清单独立截到 1000,防超大 JSON 落库。
	big := make([]string, MaxManualKeywords+50)
	for i := range big {
		big[i] = "词" + strconv.Itoa(i)
	}
	if n := len(cleanManualKeywords(big)); n != MaxManualKeywords {
		t.Errorf("cleanManualKeywords 截断后=%d want %d", n, MaxManualKeywords)
	}
}

func contains(ss []string, target string) bool {
	for _, s := range ss {
		if strings.TrimSpace(s) == target {
			return true
		}
	}
	return false
}
