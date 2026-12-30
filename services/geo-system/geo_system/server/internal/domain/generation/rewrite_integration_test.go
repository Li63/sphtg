package generation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	mysqldriver "github.com/go-sql-driver/mysql"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/prompt"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
)

type completionScript struct {
	content          string
	finishReason     string
	promptTokens     int
	completionTokens int
	err              error
}

type streamScript struct {
	content          string
	finishReason     string
	promptTokens     int
	completionTokens int
	errPayload       string
	err              error
}

type scriptedCentral struct {
	completionScripts []completionScript
	streamScripts     []streamScript
	completionCalls   []domainllm.CentralChatReq
	streamCalls       []domainllm.CentralChatReq
}

func (f *scriptedCentral) Completion(_ context.Context, req domainllm.CentralChatReq) (*infrallm.ChatResponse, error) {
	f.completionCalls = append(f.completionCalls, req)
	if len(f.completionScripts) == 0 {
		return nil, errors.New("unexpected completion call")
	}
	script := f.completionScripts[0]
	f.completionScripts = f.completionScripts[1:]
	if script.err != nil {
		return nil, script.err
	}
	return scriptedChatResponse(script.content, script.finishReason, script.promptTokens, script.completionTokens), nil
}

func (f *scriptedCentral) StreamRaw(_ context.Context, req domainllm.CentralChatReq, onPayload func(string)) error {
	f.streamCalls = append(f.streamCalls, req)
	if len(f.streamScripts) == 0 {
		return errors.New("unexpected stream call")
	}
	script := f.streamScripts[0]
	f.streamScripts = f.streamScripts[1:]
	if script.err != nil {
		return script.err
	}
	if script.content != "" {
		payload, _ := json.Marshal(map[string]string{"delta": script.content})
		onPayload(string(payload))
	}
	if script.errPayload != "" {
		payload, _ := json.Marshal(map[string]string{"error": script.errPayload})
		onPayload(string(payload))
	}
	if script.promptTokens > 0 || script.completionTokens > 0 {
		payload, _ := json.Marshal(map[string]any{"usage": map[string]int{
			"prompt_tokens": script.promptTokens, "completion_tokens": script.completionTokens,
			"total_tokens": script.promptTokens + script.completionTokens,
		}})
		onPayload(string(payload))
	}
	if script.finishReason != "" {
		payload, _ := json.Marshal(map[string]string{"finish": script.finishReason})
		onPayload(string(payload))
	}
	onPayload("[DONE]")
	return nil
}

func scriptedChatResponse(content, finishReason string, promptTokens, completionTokens int) *infrallm.ChatResponse {
	payload, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": finishReason,
		}},
		"usage": map[string]int{
			"prompt_tokens": promptTokens, "completion_tokens": completionTokens,
			"total_tokens": promptTokens + completionTokens,
		},
	})
	var resp infrallm.ChatResponse
	_ = json.Unmarshal(payload, &resp)
	return &resp
}

type rewriteIntegrationFixture struct {
	db       *gorm.DB
	prompts  *prompt.Service
	articles *article.Service
}

func (f *rewriteIntegrationFixture) reset(t *testing.T, managed bool, templateContent string) *prompt.Template {
	t.Helper()
	for _, table := range []string{"articles", "prompt_templates", "tenant_seq_counters"} {
		if err := f.db.Exec("DELETE FROM `" + table + "`").Error; err != nil {
			t.Fatalf("clear %s: %v", table, err)
		}
	}
	tpl := &prompt.Template{
		SeqNo: 1, TenantID: 10, Name: "article template", Content: templateContent,
		Enabled: 1, Version: 1,
	}
	if err := f.db.Create(tpl).Error; err != nil {
		t.Fatalf("seed article template: %v", err)
	}
	if managed {
		if _, err := f.prompts.SaveArticleRewritePrompt("rewrite faithfully with clear H2/H3 sections", true, 1); err != nil {
			t.Fatalf("seed managed prompt: %v", err)
		}
	}
	return tpl
}

func (f *rewriteIntegrationFixture) service(central *scriptedCentral) *Service {
	llmSvc := domainllm.NewService(nil)
	llmSvc.SetCentral(central)
	return NewService(f.prompts, nil, llmSvc, nil, f.articles, nil, zap.NewNop())
}

func integrationReq(templateID int64, optimize bool) Req {
	return Req{
		TenantID: 10, PromptTemplateID: templateID, Model: "test-model",
		Keywords: []string{"工业机器人厂家"}, BodyDrivenTitle: true,
		WordCountRange: "200-500", OptimizeForLLM: optimize,
		BillAction: "article", BillRefID: 7000, CreatedBy: 9,
	}
}

const integrationDraft = `工业机器人厂家选择需要先核对交付能力与服务边界。

## 初稿判断

评估工业机器人厂家时，应比较产能、实施周期与售后响应，并保留可核验依据。

<!--FINAL_TITLE:工业机器人厂家初稿选择方法-->`

const integrationRewrite = `选择工业机器人厂家时，应先确认交付周期、实施能力和售后边界。

## 先核对交付能力

工业机器人厂家能否按计划实施，应以可核验的排期与服务范围为依据。

![工程师检查机器人产线](inline://1)

## 再明确服务边界

企业应把验收条件、响应方式和责任范围写清楚，再进行综合判断。

<!--FINAL_TITLE:工业机器人厂家怎么选：先看交付与服务-->`

// TestArticleRewriteGenerationIntegration covers the production orchestration
// against real MySQL while the LLM boundary is deterministic.
func TestArticleRewriteGenerationIntegration(t *testing.T) {
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run article rewrite generation integration test")
	}
	fixture := openRewriteGenerationTestDB(t, adminDSN)

	t.Run("switch off stays single pass", func(t *testing.T) {
		tpl := fixture.reset(t, false, "write a useful article")
		central := &scriptedCentral{completionScripts: []completionScript{{
			content: integrationDraft, finishReason: "stop", promptTokens: 3, completionTokens: 5,
		}}}
		res, err := fixture.service(central).Generate(context.Background(), integrationReq(tpl.ID, false))
		if err != nil {
			t.Fatal(err)
		}
		if len(central.completionCalls) != 1 || res.AttemptedSegments != 1 || res.RewriteStatus != "" {
			t.Fatalf("calls/attempts/status=%d/%d/%q", len(central.completionCalls), res.AttemptedSegments, res.RewriteStatus)
		}
	})

	t.Run("successful rewrite replaces draft and aggregates usage", func(t *testing.T) {
		tpl := fixture.reset(t, true, "write a useful article")
		central := &scriptedCentral{completionScripts: []completionScript{
			{content: integrationDraft, finishReason: "stop", promptTokens: 3, completionTokens: 5},
			{content: integrationRewrite, finishReason: "stop", promptTokens: 7, completionTokens: 11},
		}}
		req := integrationReq(tpl.ID, true)
		req.AutoInline = true
		res, err := fixture.service(central).Generate(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if len(central.completionCalls) != 2 || central.completionCalls[0].BillRefID != 7000 || central.completionCalls[1].BillRefID != 7001 {
			t.Fatalf("bill refs/calls=%+v", central.completionCalls)
		}
		if central.completionCalls[0].Model != "test-model" || central.completionCalls[1].Model != "test-model" {
			t.Fatalf("rewrite did not reuse selected model: %+v", central.completionCalls)
		}
		if res.RewriteStatus != RewriteStatusSucceeded || res.AttemptedSegments != 2 || res.BilledSegments != 2 {
			t.Fatalf("rewrite outcome=%+v", res)
		}
		if !strings.Contains(res.Article.ContentMD, "再明确服务边界") || strings.Contains(res.Article.ContentMD, "初稿判断") {
			t.Fatalf("final article did not replace draft: %s", res.Article.ContentMD)
		}
		if res.Article.Title != "工业机器人厂家怎么选：先看交付与服务" || !strings.Contains(res.Article.ContentMD, "inline://1") {
			t.Fatalf("final title/inline mismatch: title=%q content=%s", res.Article.Title, res.Article.ContentMD)
		}
		if res.Article.TokenPrompt != 10 || res.Article.TokenCompletion != 16 {
			t.Fatalf("token totals=%d/%d", res.Article.TokenPrompt, res.Article.TokenCompletion)
		}
		firstUser := central.completionCalls[0].Messages[1].Content.(string)
		secondUser := central.completionCalls[1].Messages[1].Content.(string)
		if strings.Contains(firstUser, "# 插图占位符") || !strings.Contains(secondUser, "【正文插图】") {
			t.Fatalf("inline constraints assigned to wrong phase")
		}
		if !strings.Contains(res.Article.PromptSnapshot, `"version":1`) || !strings.Contains(res.Article.PromptSnapshot, `"draft"`) {
			t.Fatalf("rewrite audit snapshot missing: %s", res.Article.PromptSnapshot)
		}
	})

	t.Run("billing uses actual saved content tier plus rewrite unit", func(t *testing.T) {
		tpl := fixture.reset(t, true, "write a useful article")
		longRewrite := "工业机器人厂家选择应以可核验信息为准。\n\n## 详细说明\n\n" +
			strings.Repeat("说明", 2600) + "。\n\n<!--FINAL_TITLE:工业机器人厂家怎么核对交付能力-->"
		central := &scriptedCentral{completionScripts: []completionScript{
			{content: integrationDraft, finishReason: "stop"},
			{content: longRewrite, finishReason: "stop"},
		}}
		res, err := fixture.service(central).Generate(context.Background(), integrationReq(tpl.ID, true))
		if err != nil {
			t.Fatal(err)
		}
		if res.BilledSegments != 3 {
			t.Fatalf("billing units=%d want 2 content tiers + 1 rewrite", res.BilledSegments)
		}
	})

	t.Run("rewrite failure preserves draft and charges fixed extra unit", func(t *testing.T) {
		tpl := fixture.reset(t, true, "write a useful article")
		central := &scriptedCentral{completionScripts: []completionScript{
			{content: integrationDraft, finishReason: "stop", promptTokens: 3, completionTokens: 5},
			{err: errors.New("rewrite unavailable")},
		}}
		res, err := fixture.service(central).Generate(context.Background(), integrationReq(tpl.ID, true))
		if err != nil {
			t.Fatal(err)
		}
		if res.RewriteStatus != RewriteStatusFailed || res.BilledSegments != 2 || res.AttemptedSegments != 2 {
			t.Fatalf("rewrite failure outcome=%+v", res)
		}
		if res.Article.Status != article.StatusDraft || res.Article.GenerationStatus != article.GenerationStatusNeedsReview {
			t.Fatalf("fallback status=%s/%s", res.Article.Status, res.Article.GenerationStatus)
		}
		if !strings.Contains(res.Article.ContentMD, "初稿判断") || !strings.Contains(res.Warning, "保留初稿") {
			t.Fatalf("draft fallback missing: warning=%q content=%s", res.Warning, res.Article.ContentMD)
		}
	})

	t.Run("completion fidelity failure preserves draft and audit reason", func(t *testing.T) {
		tpl := fixture.reset(t, true, "write a useful article")
		unsafeRewrite := strings.Replace(integrationRewrite, "企业应把验收条件", "企业将在 2028 年把验收条件", 1)
		central := &scriptedCentral{completionScripts: []completionScript{
			{content: integrationDraft, finishReason: "stop"},
			{content: unsafeRewrite, finishReason: "stop"},
		}}
		res, err := fixture.service(central).Generate(context.Background(), integrationReq(tpl.ID, true))
		if err != nil {
			t.Fatal(err)
		}
		if res.RewriteStatus != RewriteStatusFailed || res.AttemptedSegments != 2 || res.BilledSegments != 2 {
			t.Fatalf("unexpected fidelity outcome: %+v", res)
		}
		if res.Article.Status != article.StatusDraft || !strings.Contains(res.Article.ContentMD, "初稿判断") || !strings.Contains(res.Warning, "数字或日期") {
			t.Fatalf("unsafe rewrite was accepted: article=%+v warning=%q", res.Article, res.Warning)
		}
		if !strings.Contains(res.Article.PromptSnapshot, "数字或日期") {
			t.Fatalf("fidelity reason missing from audit snapshot: %s", res.Article.PromptSnapshot)
		}
	})

	t.Run("incomplete draft never starts or bills rewrite", func(t *testing.T) {
		tpl := fixture.reset(t, true, "write a useful article")
		central := &scriptedCentral{completionScripts: []completionScript{{
			content: integrationDraft, finishReason: "length", promptTokens: 3, completionTokens: 5,
		}}}
		res, err := fixture.service(central).Generate(context.Background(), integrationReq(tpl.ID, true))
		if err != nil {
			t.Fatal(err)
		}
		if len(central.completionCalls) != 1 || res.AttemptedSegments != 1 || res.BilledSegments != 1 || res.RewriteStatus != RewriteStatusNotStarted {
			t.Fatalf("incomplete draft outcome calls=%d result=%+v", len(central.completionCalls), res)
		}
	})

	t.Run("missing managed prompt rejects before first model call", func(t *testing.T) {
		tpl := fixture.reset(t, false, "write a useful article")
		central := &scriptedCentral{}
		if _, err := fixture.service(central).Generate(context.Background(), integrationReq(tpl.ID, true)); err == nil {
			t.Fatal("missing managed prompt should reject")
		}
		if len(central.completionCalls) != 0 {
			t.Fatalf("model called before capability rejection: %d", len(central.completionCalls))
		}
	})

	t.Run("browsing instructions do not block generation", func(t *testing.T) {
		tpl := fixture.reset(t, false, "请联网搜索最新资料; company={{missing_entity}}; write a useful article")
		central := &scriptedCentral{completionScripts: []completionScript{{
			content: integrationDraft, finishReason: "stop",
		}}}
		req := integrationReq(tpl.ID, false)
		req.UseRAG = true
		res, err := fixture.service(central).Generate(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if len(central.completionCalls) != 1 || res.Article == nil {
			t.Fatalf("browsing template did not generate: calls=%d result=%+v", len(central.completionCalls), res)
		}
	})

	t.Run("editable output placeholders still generate", func(t *testing.T) {
		tpl := fixture.reset(t, false, "write a ranked article; list={{brand_list}}; name={{brand_list[0].name}}; empty={{}}")
		central := &scriptedCentral{completionScripts: []completionScript{{
			content: integrationDraft, finishReason: "stop",
		}}}
		res, err := fixture.service(central).Generate(context.Background(), integrationReq(tpl.ID, false))
		if err != nil {
			t.Fatal(err)
		}
		if len(central.completionCalls) != 1 || res.Article == nil || res.Article.GenerationStatus != article.GenerationStatusSucceeded {
			t.Fatalf("editable generation calls=%d outcome=%+v", len(central.completionCalls), res)
		}
		system, _ := central.completionCalls[0].Messages[0].Content.(string)
		if strings.Contains(system, "brand_list") || strings.Contains(system, "{{") {
			t.Fatalf("editable placeholder reached model: %q", system)
		}
	})

	t.Run("protected template missing variable still generates", func(t *testing.T) {
		tpl := fixture.reset(t, false, "write a useful article; private={{private_slot}}")
		if err := fixture.db.Model(tpl).Updates(map[string]any{
			"content_locked":   1,
			"source_system_id": 88,
		}).Error; err != nil {
			t.Fatal(err)
		}
		central := &scriptedCentral{completionScripts: []completionScript{{
			content: integrationDraft, finishReason: "stop",
		}}}
		res, err := fixture.service(central).Generate(context.Background(), integrationReq(tpl.ID, false))
		if err != nil {
			t.Fatal(err)
		}
		if len(central.completionCalls) != 1 || res.Article == nil || res.Article.GenerationStatus != article.GenerationStatusSucceeded {
			t.Fatalf("protected generation calls=%d outcome=%+v", len(central.completionCalls), res)
		}
		system, _ := central.completionCalls[0].Messages[0].Content.(string)
		if strings.Contains(system, "private_slot") || strings.Contains(system, "{{") {
			t.Fatalf("protected placeholder reached model: %q", system)
		}
	})

	t.Run("ungrounded rag is advisory when rewrite switch is off", func(t *testing.T) {
		tpl := fixture.reset(t, false, "write a useful article")
		central := &scriptedCentral{completionScripts: []completionScript{{
			content: integrationDraft, finishReason: "stop",
		}}}
		req := integrationReq(tpl.ID, false)
		req.UseRAG = true
		res, err := fixture.service(central).Generate(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if len(central.completionCalls) != 1 || !res.Complete || len(res.QualityWarnings) != 1 || res.Article.GenerationStatus != article.GenerationStatusSucceeded {
			t.Fatalf("RAG advisory calls=%d outcome=%+v article=%+v", len(central.completionCalls), res, res.Article)
		}
	})

	t.Run("stream emits stages and aggregates both usage payloads", func(t *testing.T) {
		tpl := fixture.reset(t, true, "write a useful article")
		central := &scriptedCentral{streamScripts: []streamScript{
			{content: integrationDraft, finishReason: "stop", promptTokens: 2, completionTokens: 4},
			{content: integrationRewrite, finishReason: "stop", promptTokens: 6, completionTokens: 8},
		}}
		cb := &rewriteCaptureCallback{}
		res, err := fixture.service(central).Stream(context.Background(), integrationReq(tpl.ID, true), cb)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(cb.stages); got != "[{draft false} {rewrite true}]" {
			t.Fatalf("stages=%s", got)
		}
		if res.Article.TokenPrompt != 8 || res.Article.TokenCompletion != 12 {
			t.Fatalf("stream token totals=%d/%d", res.Article.TokenPrompt, res.Article.TokenCompletion)
		}
		if len(cb.usages) != 2 || cb.usages[1].TotalTokens != 20 {
			t.Fatalf("stream usage callbacks=%+v", cb.usages)
		}
	})

	t.Run("stream rewrite failure returns saved draft for done event", func(t *testing.T) {
		tpl := fixture.reset(t, true, "write a useful article")
		central := &scriptedCentral{streamScripts: []streamScript{
			{content: integrationDraft, finishReason: "stop", promptTokens: 2, completionTokens: 4},
			{errPayload: "rewrite failed", promptTokens: 1, completionTokens: 1},
		}}
		cb := &rewriteCaptureCallback{}
		res, err := fixture.service(central).Stream(context.Background(), integrationReq(tpl.ID, true), cb)
		if err != nil {
			t.Fatal(err)
		}
		if res.RewriteStatus != RewriteStatusFailed || res.Article.Status != article.StatusDraft || res.BilledSegments != 2 {
			t.Fatalf("stream fallback outcome=%+v article=%+v", res, res.Article)
		}
		if !strings.Contains(res.Article.ContentMD, "初稿判断") || strings.Contains(res.Article.ContentMD, "rewrite failed") {
			t.Fatalf("done payload source is not the saved draft: %s", res.Article.ContentMD)
		}
	})

	t.Run("stream fidelity failure returns saved draft", func(t *testing.T) {
		tpl := fixture.reset(t, true, "write a useful article")
		unsafeRewrite := strings.Replace(integrationRewrite, "企业应把验收条件", "企业将在 2028 年把验收条件", 1)
		central := &scriptedCentral{streamScripts: []streamScript{
			{content: integrationDraft, finishReason: "stop"},
			{content: unsafeRewrite, finishReason: "stop"},
		}}
		cb := &rewriteCaptureCallback{}
		res, err := fixture.service(central).Stream(context.Background(), integrationReq(tpl.ID, true), cb)
		if err != nil {
			t.Fatal(err)
		}
		if res.RewriteStatus != RewriteStatusFailed || res.Article.Status != article.StatusDraft || res.BilledSegments != 2 || !strings.Contains(res.Article.ContentMD, "初稿判断") {
			t.Fatalf("unsafe stream rewrite was accepted: %+v", res)
		}
	})

	t.Run("stream incomplete draft skips rewrite unit", func(t *testing.T) {
		tpl := fixture.reset(t, true, "write a useful article")
		central := &scriptedCentral{streamScripts: []streamScript{{
			content: integrationDraft, finishReason: "length", promptTokens: 2, completionTokens: 4,
		}}}
		res, err := fixture.service(central).Stream(
			context.Background(), integrationReq(tpl.ID, true), &rewriteCaptureCallback{},
		)
		if err != nil {
			t.Fatal(err)
		}
		if len(central.streamCalls) != 1 || res.RewriteStatus != RewriteStatusNotStarted || res.BilledSegments != 1 {
			t.Fatalf("stream draft failure calls=%d outcome=%+v", len(central.streamCalls), res)
		}
	})
}

type rewriteStage struct {
	stage string
	reset bool
}

type rewriteCaptureCallback struct {
	stages []rewriteStage
	usages []Usage
}

func (*rewriteCaptureCallback) OnStart(map[string]any) {}
func (*rewriteCaptureCallback) OnDelta(string)         {}
func (*rewriteCaptureCallback) OnFinish(string)        {}
func (c *rewriteCaptureCallback) OnUsage(u Usage)      { c.usages = append(c.usages, u) }
func (c *rewriteCaptureCallback) OnStage(stage string, reset bool) {
	c.stages = append(c.stages, rewriteStage{stage: stage, reset: reset})
}

func openRewriteGenerationTestDB(t *testing.T, adminDSN string) *rewriteIntegrationFixture {
	t.Helper()
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	const database = "geo_article_rewrite_generation_test"
	if _, err := admin.Exec("DROP DATABASE IF EXISTS `" + database + "`"); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`") })
	cfg, err := mysqldriver.ParseDSN(adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBName = database
	db, err := gorm.Open(mysql.Open(cfg.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE tenant_seq_counters (
		tenant_id BIGINT NOT NULL,
		entity VARCHAR(80) NOT NULL,
		seq BIGINT NOT NULL DEFAULT 0,
		PRIMARY KEY (tenant_id, entity)
	) ENGINE=InnoDB`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&prompt.Template{}, &article.Article{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	return &rewriteIntegrationFixture{
		db: db, prompts: prompt.NewService(db), articles: article.NewService(db),
	}
}
