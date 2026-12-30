package meiti

import (
	"reflect"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/article"
)

func TestSupportedModelsIncludesQA(t *testing.T) {
	want := []int{ModelNews, ModelWeMedia, ModelQA}
	if !reflect.DeepEqual(SupportedModels, want) {
		t.Fatalf("SupportedModels=%v, want %v", SupportedModels, want)
	}
	for _, modelID := range want {
		if !IsSupportedModel(modelID) {
			t.Fatalf("model_id=%d should be supported", modelID)
		}
	}
	if IsSupportedModel(ModelWeixin) {
		t.Fatal("model_id=3 should remain unsupported")
	}
}

func TestMapQuestionAnswerResource(t *testing.T) {
	r := mapResource(ModelQA, map[string]any{
		"id":             float64(701),
		"name":           "知乎问答",
		"price_assign":   "28.50",
		"pingtai":        "知乎问答",
		"kefaleixing":    "金融财经",
		"lianxifangshi":  "可带联系方式",
		"chugaosudu":     "3小时",
		"weekend_active": float64(1),
		"huidashuliang":  "一问一答",
		"status":         float64(1),
	})
	if r.ModelID != ModelQA || r.ResourceID != 701 || r.Name != "知乎问答" || r.Price != 28.5 {
		t.Fatalf("unexpected question-answer resource identity: %+v", r)
	}
	if r.Platform != "知乎问答" || r.Industry != "金融财经" || r.LinkType != "可带联系方式" || r.Speed != "3小时" {
		t.Fatalf("unexpected question-answer resource fields: %+v", r)
	}
}

func TestBuildQuestionAnswerPropUsesArticle(t *testing.T) {
	art := &article.Article{Title: "品牌怎样做 GEO 优化？"}
	prop := buildProp(&OrderExtra{ModelID: ModelQA, Remark: "按需回答"}, art, "<p>用权威内容回答用户问题。</p>", "https://example.com/article")
	if prop["biaoti"] != art.Title {
		t.Fatalf("biaoti=%q, want %q", prop["biaoti"], art.Title)
	}
	if prop["neirong"] != "<p>用权威内容回答用户问题。</p>" {
		t.Fatalf("neirong=%q", prop["neirong"])
	}
	if prop["miaoshu"] != "按需回答" || prop["leixing"] != "1" {
		t.Fatalf("unexpected common props: %+v", prop)
	}
}
