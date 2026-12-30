package prompt

import (
	"strings"
	"testing"
)

func TestValidateArticleRewritePrompt(t *testing.T) {
	for name, content := range map[string]string{
		"empty":       "   ",
		"unknown var": "请重写 {{draft}}",
		"too long":    strings.Repeat("好", articleRewriteMaxRunes+1),
	} {
		if err := ValidateArticleRewritePrompt(content); err == nil {
			t.Fatalf("%s should fail validation", name)
		}
	}
	if err := ValidateArticleRewritePrompt("忠于初稿，只输出重写后的文章。"); err != nil {
		t.Fatalf("valid prompt rejected: %v", err)
	}
	if err := ValidateArticleRewritePrompt("请重写 " + ArticleRewriteDraftVariable); err != nil {
		t.Fatalf("draft placeholder should be accepted: %v", err)
	}
}

func TestArticleRewritePromptCodeIsInternal(t *testing.T) {
	if !IsInternalCode(ArticleRewritePromptCode) {
		t.Fatal("managed rewrite prompt code must be internal")
	}
	if IsInternalCode("article_main_v1") {
		t.Fatal("normal prompt code must remain public")
	}
}

func TestArticleConversionPromptCodesAreInternal(t *testing.T) {
	defs := ArticleConversionPromptDefinitions()
	if len(defs) != 4 {
		t.Fatalf("definitions=%d want=4", len(defs))
	}
	for _, def := range defs {
		code, ok := ArticleConversionPromptCode(def.Key)
		if !ok || code != def.Code || !IsInternalCode(code) {
			t.Fatalf("invalid internal conversion prompt mapping: %+v", def)
		}
		key, ok := ArticleConversionPromptKey(code)
		if !ok || key != def.Key {
			t.Fatalf("reverse mapping code=%q key=%q ok=%v", code, key, ok)
		}
	}
}

func TestValidateArticleConversionPrompt(t *testing.T) {
	for name, content := range map[string]string{
		"empty":       "   ",
		"unknown var": "使用 {{ARTICLE}} 改写",
		"too long":    strings.Repeat("好", articleConversionPromptMaxRunes+1),
	} {
		if err := ValidateArticleConversionPrompt(content); err == nil {
			t.Fatalf("%s should fail validation", name)
		}
	}
	if err := ValidateArticleConversionPrompt("生成 {{CURRENT_YEAR}} 年的视频文案"); err != nil {
		t.Fatalf("current-year placeholder should be accepted: %v", err)
	}
}

func TestCustomArticleConversionPromptKeyAndFields(t *testing.T) {
	key := "custom_0123456789abcdef0123456789abcdef"
	code, ok := ArticleConversionPromptCode(key)
	if !ok || !IsInternalCode(code) {
		t.Fatalf("custom code not reserved: %q", code)
	}
	got, ok := ArticleConversionPromptKey(code)
	if !ok || got != key {
		t.Fatalf("custom key roundtrip: %q %v", got, ok)
	}
	for _, bad := range []string{"custom_123", "custom_0123456789ABCDEF0123456789ABCDEF", "short_video_qa_v2"} {
		if IsCustomArticleConversionKey(bad) {
			t.Fatalf("invalid custom key accepted: %q", bad)
		}
	}
	fields := ArticleConversionCustomFields{
		Name: "公众号摘要", ContentType: "公众号", Style: "简洁", WordCount: "约 500 字",
		Content: "请生成 {{CURRENT_YEAR}} 年的摘要", Enabled: true,
	}
	if err := validateArticleConversionCustomFields(&fields); err != nil {
		t.Fatalf("valid custom fields rejected: %v", err)
	}
	fields.ContentType = strings.Repeat("字", 31)
	if err := validateArticleConversionCustomFields(&fields); err == nil {
		t.Fatal("content type longer than script snapshot column accepted")
	}
}
