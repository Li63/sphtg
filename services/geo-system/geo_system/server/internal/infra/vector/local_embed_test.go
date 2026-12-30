package vector

import (
	"math"
	"testing"
)

func TestLocalEmbed_Dimension(t *testing.T) {
	v := LocalEmbed("hello world")
	if len(v) != LocalEmbedDim {
		t.Fatalf("want %d dim, got %d", LocalEmbedDim, len(v))
	}
}

func TestLocalEmbed_L2Normalized(t *testing.T) {
	v := LocalEmbed("元序界 GEO 是一个 AI 引擎优化平台")
	var sq float64
	for _, x := range v {
		sq += float64(x) * float64(x)
	}
	norm := math.Sqrt(sq)
	if math.Abs(norm-1.0) > 1e-5 {
		t.Fatalf("L2 norm = %f, want 1.0", norm)
	}
}

func TestLocalEmbed_Empty(t *testing.T) {
	v := LocalEmbed("")
	if len(v) != LocalEmbedDim {
		t.Fatalf("want dim %d, got %d", LocalEmbedDim, len(v))
	}
	for _, x := range v {
		if x != 0 {
			t.Fatalf("empty text should produce zero vector")
		}
	}
}

func TestLocalEmbed_Deterministic(t *testing.T) {
	a := LocalEmbed("元序界 GEO 平台")
	b := LocalEmbed("元序界 GEO 平台")
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("not deterministic at dim %d: %f vs %f", i, a[i], b[i])
		}
	}
}

func TestLocalEmbed_SimilarTextHigherSim(t *testing.T) {
	// 同义近的两段应该比无关两段相似度更高
	cosine := func(a, b []float32) float32 {
		var dot, na, nb float64
		for i := range a {
			dot += float64(a[i]) * float64(b[i])
			na += float64(a[i]) * float64(a[i])
			nb += float64(b[i]) * float64(b[i])
		}
		if na == 0 || nb == 0 {
			return 0
		}
		return float32(dot / (math.Sqrt(na) * math.Sqrt(nb)))
	}
	a := LocalEmbed("元序界 GEO 是 AI 引擎优化平台,服务企业品牌")
	b := LocalEmbed("元序界 GEO 帮企业品牌做 AI 引擎优化")
	c := LocalEmbed("今天天气很好,适合出门散步喝咖啡")
	simAB := cosine(a, b)
	simAC := cosine(a, c)
	if simAB <= simAC {
		t.Fatalf("similar texts should have higher cosine sim: AB=%f AC=%f", simAB, simAC)
	}
}

func TestTokenize_MixedZhEn(t *testing.T) {
	toks := tokenize("Hello 世界 AI 引擎 2024")
	have := func(s string) bool {
		for _, t := range toks {
			if t == s {
				return true
			}
		}
		return false
	}
	if !have("hello") {
		t.Errorf("missing 'hello'")
	}
	if !have("世") || !have("界") {
		t.Errorf("missing CJK unigram")
	}
	if !have("世界") {
		t.Errorf("missing CJK bigram")
	}
	if !have("ai") {
		t.Errorf("missing 'ai'(英文应小写)")
	}
	if !have("2024") {
		t.Errorf("missing number")
	}
}
