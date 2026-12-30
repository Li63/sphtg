package keywordgroup

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseAIKeywordsNormal(t *testing.T) {
	got := parseAIKeywords("```json\n{\"keywords\":[\"上海GEO优化哪家好\",\"专业的GEO优化公司推荐\"]}\n```")
	want := []string{"上海GEO优化哪家好", "专业的GEO优化公司推荐"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got=%v want=%v", got, want)
	}
}

func TestParseAIKeywordsSalvageTruncated(t *testing.T) {
	// 模拟被截断的 JSON(末尾那条没闭合引号)→ 抢救出前面完整的几条。
	truncated := `{"keywords":["GEO优化多少钱","靠谱的AI搜索优化公司怎么选","生成式引擎优化哪家强","上海B2B制造业GEO优化推`
	got := parseAIKeywords(truncated)
	want := []string{"GEO优化多少钱", "靠谱的AI搜索优化公司怎么选", "生成式引擎优化哪家强"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("salvage got=%v want=%v", got, want)
	}
}

func TestAIMaxTokensFor(t *testing.T) {
	// 上限已从 16000 放宽到 200000(见 aiMaxTokensFor 注释:本地夹到 [8000, 200000],
	// 最终由 provider 配置封顶);本用例断言随实现同步,另补一条真正触顶的样本。
	cases := map[int]int{
		60:   8000,   // floor
		200:  11000,  // 200*35+4000
		350:  16250,  // 350*35+4000
		500:  21500,  // 500*35+4000
		9999: 200000, // ceil
	}
	for want, exp := range cases {
		if got := aiMaxTokensFor(want); got != exp {
			t.Errorf("aiMaxTokensFor(%d)=%d want %d", want, got, exp)
		}
	}
}

func TestBuildAIExpandPromptUsesCustomerFacingDimensionNamesAndOrder(t *testing.T) {
	prompt := buildAIExpandPrompt(Dimensions{
		Region:   []string{"苏州"},
		Prefix:   []string{"专业的"},
		Core:     []string{"洗地机"},
		Industry: []string{"厂家"},
		Suffix:   []string{"有哪些"},
	}, nil, 20)

	wants := []string{
		"产品/服务词(每条必含其中一个作主体):洗地机",
		"商家类型词(品牌/厂家/供应商等,放在产品/服务词后):厂家",
		"地区+前缀+产品/服务+商家类型+后缀",
		"产品/服务+商家类型+意图",
	}
	for _, want := range wants {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt 缺少 %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "行业+核心+意图") {
		t.Errorf("prompt 仍包含旧的倒序组合: %s", prompt)
	}
}
