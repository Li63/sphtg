package prompt

import (
	"errors"
	"os"
	"testing"

	"gorm.io/gorm"
)

func TestArticleConversionPromptPersistenceIntegration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run article conversion prompt integration test")
	}
	db := openRewritePromptTestDB(t, adminDSN, "geo_article_conversion_prompt_test")
	if err := db.AutoMigrate(&Template{}, &Category{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	svc := NewService(db)
	seeds := make([]ArticleConversionPromptSeed, 0, len(ArticleConversionPromptDefinitions()))
	for _, def := range ArticleConversionPromptDefinitions() {
		seeds = append(seeds, ArticleConversionPromptSeed{
			Key: def.Key, Name: def.Key, ContentType: "short_video",
			Style: "style", WordCount: "100 字", Content: "生成 {{CURRENT_YEAR}} 年文案",
		})
	}
	if err := svc.EnsureArticleConversionPrompts(seeds); err != nil {
		t.Fatalf("ensure defaults: %v", err)
	}
	// Re-registering defaults must not overwrite or duplicate platform rows.
	if err := svc.EnsureArticleConversionPrompts(seeds); err != nil {
		t.Fatalf("idempotent ensure: %v", err)
	}
	rows, err := svc.GetArticleConversionPrompts()
	if err != nil || len(rows) != len(seeds) {
		t.Fatalf("managed rows=%d err=%v", len(rows), err)
	}

	zero := int64(0)
	visible, total, err := svc.List(ListOpts{TenantID: &zero, Page: 1, PageSize: 20})
	if err != nil || total != 0 || len(visible) != 0 {
		t.Fatalf("internal prompts leaked: total=%d rows=%d err=%v", total, len(visible), err)
	}

	saved, err := svc.SaveArticleConversionPrompt("short_video_qa", "new managed prompt", false, 7)
	if err != nil {
		t.Fatalf("save managed prompt: %v", err)
	}
	if saved.Version != 2 || saved.Enabled != 0 || saved.Content != "new managed prompt" {
		t.Fatalf("saved row=%+v", saved)
	}
	if _, err := svc.GetArticleConversionPrompt("short_video_qa", true); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("disabled prompt unexpectedly active: %v", err)
	}
	if err := svc.Update(&Template{ID: saved.ID, Name: "bypass", Content: "bypass"}); err == nil {
		t.Fatal("generic update should reject managed conversion prompt")
	}
	if _, err := svc.CopyToTenant(saved.ID, 10, 20, 0); err == nil {
		t.Fatal("tenant copy should reject managed conversion prompt")
	}
	custom, err := svc.CreateCustomArticleConversionPrompt(ArticleConversionCustomFields{
		Name: "公众号摘要", ContentType: "公众号", Style: "简洁", WordCount: "约 500 字",
		Content: "生成 {{CURRENT_YEAR}} 年摘要", Enabled: true,
	}, 7)
	if err != nil {
		t.Fatalf("create custom prompt: %v", err)
	}
	customKey, ok := ArticleConversionPromptKey(custom.Code)
	if !ok || !IsCustomArticleConversionKey(customKey) {
		t.Fatalf("created custom key=%q valid=%v", customKey, ok)
	}
	all, err := svc.GetArticleConversionPrompts()
	if err != nil || len(all) != len(seeds)+1 {
		t.Fatalf("custom prompt not listed: count=%d err=%v", len(all), err)
	}
	visible, total, err = svc.List(ListOpts{TenantID: &zero, Page: 1, PageSize: 20})
	if err != nil || total != 0 || len(visible) != 0 {
		t.Fatalf("custom internal prompt leaked: total=%d err=%v", total, err)
	}
	updated, err := svc.UpdateCustomArticleConversionPrompt(customKey, ArticleConversionCustomFields{
		Name: "公众号导语", ContentType: "公众号", Style: "活泼", WordCount: "约 300 字",
		Content: "新的提示词", Enabled: false,
	})
	if err != nil || updated.Version != 2 || updated.Enabled != 0 || updated.Name != "公众号导语" {
		t.Fatalf("update custom prompt: row=%+v err=%v", updated, err)
	}
	if err := svc.DeleteCustomArticleConversionPrompt("short_video_qa"); err == nil {
		t.Fatal("built-in prompt deletion accepted")
	}
	if err := svc.DeleteCustomArticleConversionPrompt(customKey); err != nil {
		t.Fatalf("delete custom prompt: %v", err)
	}
	if _, err := svc.GetArticleConversionPrompt(customKey, false); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("deleted custom prompt still available: %v", err)
	}

	if err := svc.PrepareNodeArticleConversionPromptCache(); err != nil {
		t.Fatalf("prepare node cache: %v", err)
	}
	code, _ := ArticleConversionPromptCode("short_video_qa")
	imported, err := svc.ImportArticleConversionPrompt(Template{
		ID: 99, Code: code, Name: "managed", Content: "synced prompt",
		ArticleType: "short_video", Enabled: 1, Version: 8,
	})
	if err != nil {
		t.Fatalf("node import: %v", err)
	}
	if imported.SourceSystemID != 99 || imported.ContentLocked != 1 || imported.Version != 8 {
		t.Fatalf("node audit fields=%+v", imported)
	}
	active, err := svc.GetArticleConversionPrompt("short_video_qa", true)
	if err != nil || active.Content != "synced prompt" || active.Version != 8 {
		t.Fatalf("active node cache=%+v err=%v", active, err)
	}
}
