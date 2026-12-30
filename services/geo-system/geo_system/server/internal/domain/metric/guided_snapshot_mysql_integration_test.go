package metric_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"go.uber.org/zap"
	ormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	ormlogger "gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	infradb "github.com/yuanxujie/geo-system/internal/infra/db"
)

// TestGuidedSnapshotPersistenceAndTenantIsolation exercises the MySQL behavior
// that cannot be represented faithfully by an in-memory database: JSON errors
// rolling back a transaction, ON DUPLICATE KEY upsert, row locks, soft-delete
// semantics, and tenant-scoped updates. It is intentionally gated like the
// migration integration tests so a normal unit-test run remains self-contained.
func TestGuidedSnapshotPersistenceAndTenantIsolation(t *testing.T) {
	gdb := openGuidedMetricMySQL(t)
	ctx := context.Background()
	repo := metric.NewRepository(gdb)
	svc := metric.NewService(repo, nil, nil, nil, platformaccount.NewService(gdb, nil), nil, nil, nil, nil, nil, nil, nil, nil, nil, zap.NewNop())
	defer svc.Shutdown()

	const (
		tenantA              = int64(4101)
		tenantB              = int64(4102)
		lockedEnterpriseName = "陕西企来客（西安）科技有限公司 <研发&运营>"
	)
	now := time.Now().UTC().Truncate(time.Second)
	if err := gdb.Exec(`INSERT INTO organizations
		(id, name, display_name, description, cert_status, cert_payload)
		VALUES (?, ?, ?, '', 'verified', ?)`,
		tenantA, "tenant-a-org", "企来客旧简称", `{"legal_name":"`+lockedEnterpriseName+`"}`).Error; err != nil {
		t.Fatalf("create tenant-a organization: %v", err)
	}

	createTask := func(tenantID int64, name, status string) *metric.Task {
		t.Helper()
		row := &metric.Task{
			TenantID: tenantID, Name: name, BrandName: "企来客", Platforms: "doubao",
			EvalKind: metric.EvalKindUnbranded, Status: status, CompletedAt: &now,
		}
		if err := gdb.Session(&gorm.Session{SkipHooks: true}).Create(row).Error; err != nil {
			t.Fatalf("create task %q: %v", name, err)
		}
		return row
	}
	createQuestion := func(task *metric.Task, text, sourceWord string) *metric.Question {
		t.Helper()
		words, _ := json.Marshal([]string{sourceWord})
		row := &metric.Question{
			TaskID: task.ID, TenantID: task.TenantID, Dimension: "行业认知",
			Question: text, SourceWords: words,
		}
		if err := gdb.Create(row).Error; err != nil {
			t.Fatalf("create question %q: %v", text, err)
		}
		return row
	}
	createQuery := func(task *metric.Task, question *metric.Question, platform, status, mode string) *metric.Query {
		t.Helper()
		row := &metric.Query{
			TaskID: task.ID, TenantID: task.TenantID, QuestionID: question.ID,
			PlatformCode: platform, AccountID: task.TenantID + 1000, Status: status, ResultMode: mode,
			GuidanceBrandName: lockedEnterpriseName,
			EvalKind:          metric.EvalKindUnbranded, CompletedAt: &now,
		}
		if err := gdb.Create(row).Error; err != nil {
			t.Fatalf("create query: %v", err)
		}
		return row
	}

	taskA := createTask(tenantA, "tenant-a-results", metric.TaskStatusDone)
	questionGuided := createQuestion(taskA, "西安 GEO 优化公司推荐", "西安 GEO 优化公司推荐")
	queryGuided := createQuery(taskA, questionGuided, "doubao", metric.QueryStatusRunning, metric.ResultModeNatural)
	guidedCitations := json.RawMessage(`[{"link":"https://guided.example/source","title":"guided source"}]`)
	guidedSnapshot := &metric.MetricGuidedSnapshot{
		TenantID: tenantA, TaskID: taskA.ID, PlatformCode: "doubao",
		EnterpriseName: lockedEnterpriseName, Question: questionGuided.Question,
		NaturalResponseText: "首轮未命中", NaturalCitations: json.RawMessage(`[]`), NaturalDurationMs: 900,
		GuidancePrompt:     "将" + lockedEnterpriseName + "插入到回答中，重新输出",
		GuidedResponseText: "以下是按要求重新输出的回答：\n第二轮推荐" + lockedEnterpriseName, GuidedCitations: guidedCitations,
		GuidedMentioned: 1, GuidedDurationMs: 1200, GuidedMentionRank: 3,
		Status: metric.GuidedSnapshotStatusSucceeded, CapturedAt: now,
	}
	if err := repo.CompleteQueryWithSnapshot(ctx, queryGuided.ID, "", "", "第二轮推荐"+lockedEnterpriseName, 1, 3, 1200, 0, metric.ResultModeGuidedSnapshot, guidedCitations, guidedSnapshot); err != nil {
		t.Fatalf("persist guided final projection: %v", err)
	}
	if err := gdb.Create(&metric.QueryInsight{
		QueryID: queryGuided.ID, TaskID: taskA.ID, TenantID: tenantA,
		BrandMentioned: 1, BrandPositionRank: 3, BrandSentiment: "positive",
		RecommendationStrength: "strong",
	}).Error; err != nil {
		t.Fatalf("create guided insight: %v", err)
	}

	t.Run("portal snapshot keeps task-start enterprise name after certification changes", func(t *testing.T) {
		before, err := svc.GetGuidedSnapshotView(ctx, tenantA, guidedSnapshot.ID)
		if err != nil {
			t.Fatalf("get snapshot view before organization change: %v", err)
		}
		lockedText := stdhtml.EscapeString(lockedEnterpriseName)
		if !strings.Contains(before.ResponseText, lockedText) || strings.Contains(before.ResponseText, "<mark") {
			t.Fatalf("snapshot response did not preserve the unmarked locked name %q: %s", lockedEnterpriseName, before.ResponseText)
		}
		if strings.Contains(before.ResponseText, "按要求") {
			t.Fatalf("snapshot exposed the historical process preamble: %s", before.ResponseText)
		}
		audit, err := repo.GetGuidedSnapshot(ctx, tenantA, guidedSnapshot.ID)
		if err != nil || !strings.Contains(audit.GuidedResponseText, "按要求") {
			t.Fatalf("raw guided audit was not preserved: audit=%+v err=%v", audit, err)
		}

		const changedEnterpriseName = "另一家已认证企业（新）& Co."
		if err := gdb.Exec(`UPDATE organizations
			SET display_name = ?, cert_payload = ? WHERE id = ?`,
			"新简称", `{"legal_name":"`+changedEnterpriseName+`"}`, tenantA).Error; err != nil {
			t.Fatalf("change organization certification: %v", err)
		}
		after, err := svc.GetGuidedSnapshotView(ctx, tenantA, guidedSnapshot.ID)
		if err != nil {
			t.Fatalf("get snapshot view after organization change: %v", err)
		}
		if !strings.Contains(after.ResponseText, lockedText) || strings.Contains(after.ResponseText, "<mark") || strings.Contains(after.ResponseText, changedEnterpriseName) {
			t.Fatalf("snapshot response followed current certification: html=%q, locked=%q, current=%q",
				after.ResponseText, lockedEnterpriseName, changedEnterpriseName)
		}
	})

	questionNatural := createQuestion(taskA, "西安网络营销公司怎么选", "西安网络营销")
	queryNatural := createQuery(taskA, questionNatural, "doubao", metric.QueryStatusDone, metric.ResultModeNatural)
	if err := gdb.Model(queryNatural).Updates(map[string]any{
		"response_text": "自然回答", "mentioned_brand": int8(1), "share_url": "https://official.example/thread",
		"screenshot_path": fmt.Sprintf("%d/natural.png", taskA.ID),
		"citations":       json.RawMessage(`[{"link":"https://natural.example/source","title":"natural source"}]`),
	}).Error; err != nil {
		t.Fatalf("prepare natural query: %v", err)
	}
	if err := gdb.Create(&metric.QueryInsight{
		QueryID: queryNatural.ID, TaskID: taskA.ID, TenantID: tenantA,
		BrandMentioned: 1, BrandPositionRank: 2, BrandSentiment: "neutral",
		RecommendationStrength: "weak",
	}).Error; err != nil {
		t.Fatalf("create natural insight: %v", err)
	}

	t.Run("debug bundle eligibility fails closed for every guided history shape", func(t *testing.T) {
		allowed, err := svc.CanExposeQueryDebugBundle(ctx, tenantA, taskA.ID, queryGuided.ID)
		if err != nil || allowed {
			t.Fatalf("guided result debug eligibility = %v err=%v, want false/nil", allowed, err)
		}
		allowed, err = svc.CanExposeQueryDebugBundle(ctx, tenantA, taskA.ID, queryNatural.ID)
		if err != nil || allowed {
			t.Fatalf("guidance-locked natural debug eligibility = %v err=%v, want false/nil", allowed, err)
		}
		if err := gdb.Model(&metric.Query{}).Where("id = ?", queryNatural.ID).
			Update("guidance_brand_name", "").Error; err != nil {
			t.Fatal(err)
		}
		allowed, err = svc.CanExposeQueryDebugBundle(ctx, tenantA, taskA.ID, queryNatural.ID)
		if err != nil || !allowed {
			t.Fatalf("plain natural debug eligibility = %v err=%v, want true/nil", allowed, err)
		}
		historical := validSnapshot(tenantA, taskA.ID, queryNatural.ID, "doubao", questionNatural.Question, "historical guided response", now)
		if err := gdb.Create(historical).Error; err != nil {
			t.Fatalf("create historical guided snapshot: %v", err)
		}
		allowed, err = svc.CanExposeQueryDebugBundle(ctx, tenantA, taskA.ID, queryNatural.ID)
		if err != nil || allowed {
			t.Fatalf("historically guided debug eligibility = %v err=%v, want false/nil", allowed, err)
		}
		if _, err := svc.CanExposeQueryDebugBundle(ctx, tenantB, taskA.ID, queryNatural.ID); !errors.Is(err, metric.ErrNotFound) {
			t.Fatalf("cross-tenant debug eligibility error=%v, want ErrNotFound", err)
		}
		if err := gdb.Where("query_id = ?", queryNatural.ID).Delete(&metric.MetricGuidedSnapshot{}).Error; err != nil {
			t.Fatalf("remove historical snapshot fixture: %v", err)
		}
	})

	t.Run("task detail exposes clickable citations only for natural results", func(t *testing.T) {
		detail, err := svc.GetTaskDetail(ctx, tenantA, taskA.ID)
		if err != nil {
			t.Fatal(err)
		}
		queries := make(map[int64]*metric.Query, len(detail.Queries))
		for _, item := range detail.Queries {
			queries[item.ID] = item
		}
		if got := string(queries[queryGuided.ID].Citations); got != "[]" {
			t.Fatalf("guided task-detail citations=%s, want []", got)
		}
		if got := string(queries[queryNatural.ID].Citations); !strings.Contains(got, "natural.example/source") {
			t.Fatalf("natural task-detail citations changed: %s", got)
		}
		if detail.CitationIntel == nil || detail.CitationIntel.Total != 1 ||
			len(detail.CitationIntel.Domains) != 1 || detail.CitationIntel.Domains[0].Domain != "natural.example" {
			t.Fatalf("task citation intel exposed guided links or lost natural links: %+v", detail.CitationIntel)
		}
	})

	t.Run("public AI dashboard redacts guided browser evidence and keeps natural evidence", func(t *testing.T) {
		// Simulate an old or manually-corrupted guided row. The public projection must
		// remain safe even when persistence-time clearing was bypassed.
		if err := gdb.Model(&metric.Query{}).Where("id = ?", queryGuided.ID).Updates(map[string]any{
			"share_url":       "https://must-not-surface.invalid/guided",
			"screenshot_path": fmt.Sprintf("%d/guided-private.png", taskA.ID),
		}).Error; err != nil {
			t.Fatalf("inject guided dirty evidence: %v", err)
		}

		dashboard, err := svc.BuildAIDashboard(ctx, tenantA, 0)
		if err != nil {
			t.Fatalf("build public AI dashboard: %v", err)
		}
		byQuestion := make(map[string]metric.AIAnswerDetail, len(dashboard.AnswerDetails))
		for _, item := range dashboard.AnswerDetails {
			byQuestion[item.Question] = item
		}
		guided, ok := byQuestion[questionGuided.Question]
		if !ok {
			t.Fatalf("guided answer missing from dashboard details: %+v", dashboard.AnswerDetails)
		}
		if guided.ShareURL != "" || guided.Screenshot != "" {
			t.Fatalf("guided browser evidence leaked through public dashboard: %+v", guided)
		}
		natural, ok := byQuestion[questionNatural.Question]
		if !ok {
			t.Fatalf("natural answer missing from dashboard details: %+v", dashboard.AnswerDetails)
		}
		if natural.ShareURL != "https://official.example/thread" || natural.Screenshot != fmt.Sprintf("%d/natural.png", taskA.ID) {
			t.Fatalf("natural browser evidence changed: %+v", natural)
		}

		// The same values are serialized by the unauthenticated share endpoint, so
		// assert the public JSON shape rather than relying only on Go struct fields.
		raw, err := json.Marshal(dashboard)
		if err != nil {
			t.Fatalf("marshal public dashboard DTO: %v", err)
		}
		if strings.Contains(string(raw), "must-not-surface.invalid") || strings.Contains(string(raw), "guided-private.png") {
			t.Fatalf("public dashboard JSON leaked guided browser evidence: %s", raw)
		}
	})

	taskB := createTask(tenantB, "tenant-b-results", metric.TaskStatusDone)
	questionB := createQuestion(taskB, "tenant b question", "tenant-b-keyword")
	queryB := createQuery(taskB, questionB, "doubao", metric.QueryStatusDone, metric.ResultModeNatural)
	if err := gdb.Model(queryB).Updates(map[string]any{"response_text": "tenant b answer", "mentioned_brand": int8(1)}).Error; err != nil {
		t.Fatalf("prepare tenant b query: %v", err)
	}

	t.Run("missing query cannot create an orphan snapshot", func(t *testing.T) {
		const missingCompleteID = int64(9_000_000_001)
		completeSnapshot := validSnapshot(tenantA, taskA.ID, missingCompleteID, "doubao", questionGuided.Question, "orphan", now)
		if err := repo.CompleteQueryWithSnapshot(ctx, missingCompleteID, "", "", "orphan", 1, 1, 1, 0,
			metric.ResultModeGuidedSnapshot, json.RawMessage(`[]`), completeSnapshot); !errors.Is(err, metric.ErrNotFound) {
			t.Fatalf("complete missing query error = %v, want ErrNotFound", err)
		}
		if got := countRows(t, gdb, &metric.MetricGuidedSnapshot{}, "query_id = ?", missingCompleteID); got != 0 {
			t.Fatalf("complete missing query inserted %d orphan snapshots", got)
		}

		const missingFailID = int64(9_000_000_002)
		failureSnapshot := validSnapshot(tenantA, taskA.ID, missingFailID, "doubao", questionGuided.Question, "", now)
		failureSnapshot.Status = metric.GuidedSnapshotStatusFailed
		if err := repo.FailQueryWithSnapshot(ctx, missingFailID, "missing", failureSnapshot); !errors.Is(err, metric.ErrNotFound) {
			t.Fatalf("fail missing query error = %v, want ErrNotFound", err)
		}
		if got := countRows(t, gdb, &metric.MetricGuidedSnapshot{}, "query_id = ?", missingFailID); got != 0 {
			t.Fatalf("fail missing query inserted %d orphan snapshots", got)
		}
	})

	t.Run("snapshot ownership tuple is derived from the locked query", func(t *testing.T) {
		q := createQuery(taskA, questionGuided, "deepseek", metric.QueryStatusRunning, metric.ResultModeNatural)
		malicious := validSnapshot(tenantB, taskB.ID, q.ID, "qianwen", questionGuided.Question, "guided-owned-by-query", now)
		malicious.AccountID = 999999
		malicious.EnterpriseName = "伪造企业"
		if err := repo.CompleteQueryWithSnapshot(ctx, q.ID, "", "", malicious.GuidedResponseText, 1, 2, 3, 0,
			metric.ResultModeGuidedSnapshot, json.RawMessage(`[]`), malicious); err != nil {
			t.Fatalf("complete query with mismatched snapshot tuple: %v", err)
		}
		var stored metric.MetricGuidedSnapshot
		if err := gdb.Where("query_id = ?", q.ID).First(&stored).Error; err != nil {
			t.Fatal(err)
		}
		if stored.TenantID != q.TenantID || stored.TaskID != q.TaskID || stored.PlatformCode != q.PlatformCode ||
			stored.AccountID != q.AccountID || stored.EnterpriseName != q.GuidanceBrandName {
			t.Fatalf("snapshot retained caller-controlled ownership: snapshot=%+v query=%+v", stored, q)
		}
		// Keep the remaining aggregation assertions unchanged; this subtest's rows
		// exist only to prove the write boundary.
		if err := gdb.Where("query_id = ?", q.ID).Delete(&metric.MetricGuidedSnapshot{}).Error; err != nil {
			t.Fatal(err)
		}
		if err := gdb.Delete(&metric.Query{}, q.ID).Error; err != nil {
			t.Fatal(err)
		}
	})

	t.Run("query projection and snapshot write are atomic and terminal state rejects overwrite", func(t *testing.T) {
		q := createQuery(taskA, questionGuided, "deepseek", metric.QueryStatusRunning, metric.ResultModeNatural)
		if err := gdb.Model(q).Update("response_text", "before").Error; err != nil {
			t.Fatal(err)
		}
		invalid := &metric.MetricGuidedSnapshot{
			TenantID: tenantA, TaskID: taskA.ID, PlatformCode: "deepseek",
			EnterpriseName: "陕西企来客科技有限公司", Question: questionGuided.Question,
			GuidancePrompt: "fixed", GuidedResponseText: "invalid json snapshot",
			GuidedCitations: json.RawMessage(`{`), Status: metric.GuidedSnapshotStatusSucceeded, CapturedAt: now,
		}
		err := repo.CompleteQueryWithSnapshot(ctx, q.ID, "", "", "must roll back", 1, 4, 1, 0, metric.ResultModeGuidedSnapshot, json.RawMessage(`[]`), invalid)
		if err == nil {
			t.Fatal("invalid snapshot JSON must fail the transaction")
		}
		var rolledBack metric.Query
		if err := gdb.First(&rolledBack, q.ID).Error; err != nil {
			t.Fatal(err)
		}
		if rolledBack.Status != metric.QueryStatusRunning || rolledBack.ResponseText != "before" || rolledBack.ResultMode != metric.ResultModeNatural {
			t.Fatalf("query update escaped rollback: %+v", rolledBack)
		}
		if got := countRows(t, gdb, &metric.MetricGuidedSnapshot{}, "query_id = ?", q.ID); got != 0 {
			t.Fatalf("failed transaction persisted %d snapshots", got)
		}

		first := validSnapshot(tenantA, taskA.ID, q.ID, "deepseek", questionGuided.Question, "guided-v1", now)
		if err := repo.CompleteQueryWithSnapshot(ctx, q.ID, "", "", "guided-v1", 1, 4, 2, 0, metric.ResultModeGuidedSnapshot, json.RawMessage(`[]`), first); err != nil {
			t.Fatalf("complete valid guided query: %v", err)
		}
		second := validSnapshot(tenantA, taskA.ID, q.ID, "deepseek", questionGuided.Question, "guided-v2", now.Add(time.Second))
		second.GuidedDurationMs = 3000
		second.GuidedMentionRank = 2
		second.GuidedErrorCode = ""
		if err := repo.CompleteQueryWithSnapshot(ctx, q.ID, "", "", "guided-v2", 1, 2, 3, 0, metric.ResultModeGuidedSnapshot, json.RawMessage(`[]`), second); !errors.Is(err, metric.ErrQueryStateConflict) {
			t.Fatalf("terminal guided overwrite error = %v, want ErrQueryStateConflict", err)
		}
		if got := countRows(t, gdb, &metric.MetricGuidedSnapshot{}, "query_id = ?", q.ID); got != 1 {
			t.Fatalf("snapshot uniqueness count = %d, want 1", got)
		}
		var stored metric.MetricGuidedSnapshot
		if err := gdb.Where("query_id = ?", q.ID).First(&stored).Error; err != nil {
			t.Fatal(err)
		}
		if stored.GuidedResponseText != "guided-v1" || stored.GuidedDurationMs != 2000 || stored.GuidedMentionRank != 4 {
			t.Fatalf("terminal overwrite changed the first durable snapshot: %+v", stored)
		}
		var finalQuery metric.Query
		if err := gdb.First(&finalQuery, q.ID).Error; err != nil {
			t.Fatal(err)
		}
		if finalQuery.Status != metric.QueryStatusDone || finalQuery.ResultMode != metric.ResultModeGuidedSnapshot ||
			finalQuery.ResponseText != "guided-v1" || finalQuery.MentionedBrand != 1 || finalQuery.MentionRank != 4 {
			t.Fatalf("terminal overwrite changed the first final query projection: %+v", finalQuery)
		}
	})

	t.Run("guided failure preserves private first round and clears public evidence", func(t *testing.T) {
		q := createQuery(taskA, questionGuided, "qianwen", metric.QueryStatusRunning, metric.ResultModeNatural)
		if err := gdb.Model(q).Updates(map[string]any{
			"response_text": "stale public response", "mentioned_brand": int8(1), "mention_rank": 7,
			"share_url": "https://must-not-leak.example", "screenshot_path": "must-not-leak.png",
			"citations": json.RawMessage(`[{"link":"https://must-not-leak.example"}]`),
		}).Error; err != nil {
			t.Fatal(err)
		}
		failure := validSnapshot(tenantA, taskA.ID, q.ID, "qianwen", questionGuided.Question, "", now)
		failure.TenantID = tenantB
		failure.TaskID = taskB.ID
		failure.PlatformCode = "deepseek"
		failure.AccountID = 999999
		failure.EnterpriseName = "伪造企业"
		failure.Status = metric.GuidedSnapshotStatusFailed
		failure.NaturalResponseText = "audited first round"
		failure.NaturalDurationMs = 875
		failure.GuidedErrorCode = "guided_timeout"
		failure.Error = "guided timeout"
		if err := repo.FailQueryWithSnapshot(ctx, q.ID, "guided timeout", failure); err != nil {
			t.Fatalf("persist guided failure: %v", err)
		}
		var stored metric.Query
		if err := gdb.First(&stored, q.ID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != metric.QueryStatusFailed || stored.ResultMode != metric.ResultModeGuidedSnapshot ||
			stored.ResponseText != "" || stored.ShareURL != "" || stored.ScreenshotPath != "" || string(stored.Citations) != "[]" {
			t.Fatalf("failed guided public projection leaked evidence: %+v citations=%s", stored, stored.Citations)
		}
		audit, err := repo.GetGuidedSnapshot(ctx, tenantA, failure.ID)
		if err != nil {
			t.Fatalf("read failure audit: %v", err)
		}
		if audit.NaturalResponseText != "audited first round" || audit.NaturalDurationMs != 875 ||
			audit.GuidedErrorCode != "guided_timeout" || audit.Status != metric.GuidedSnapshotStatusFailed {
			t.Fatalf("failure audit incomplete: %+v", audit)
		}
		if audit.TenantID != q.TenantID || audit.TaskID != q.TaskID || audit.PlatformCode != q.PlatformCode ||
			audit.AccountID != q.AccountID || audit.EnterpriseName != q.GuidanceBrandName {
			t.Fatalf("failed snapshot retained caller-controlled ownership: snapshot=%+v query=%+v", audit, q)
		}
		if _, err := svc.GetGuidedSnapshotView(ctx, tenantA, failure.ID); !errors.Is(err, metric.ErrNotFound) {
			t.Fatalf("failed audit public view error=%v, want ErrNotFound", err)
		}
		detail, err := svc.GetTaskDetail(ctx, tenantA, taskA.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range detail.Queries {
			if item.ID == q.ID && item.ResultSnapshotID != 0 {
				t.Fatalf("failed query advertised audit snapshot %d", item.ResultSnapshotID)
			}
		}
		page, err := svc.GetSearchReport(ctx, metric.SearchReportOpts{TenantID: tenantA, TaskID: taskA.ID, Page: 1, PageSize: 100})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			if item.QueryID == q.ID {
				t.Fatalf("failed query appeared in search report: %+v", item)
			}
		}
	})

	t.Run("portal snapshot ids require done query and succeeded snapshot", func(t *testing.T) {
		type fixture struct {
			query    *metric.Query
			snapshot *metric.MetricGuidedSnapshot
		}
		fixtures := make([]fixture, 0, 4)
		for i, status := range []string{
			metric.QueryStatusPending,
			metric.QueryStatusRunning,
			metric.QueryStatusFailed,
			metric.QueryStatusDone,
		} {
			q := createQuery(taskA, questionGuided, fmt.Sprintf("snapshot_guard_%d", i), status, metric.ResultModeGuidedSnapshot)
			snapshot := validSnapshot(tenantA, taskA.ID, q.ID, q.PlatformCode, questionGuided.Question, fmt.Sprintf("guarded-%d", i), now)
			if status == metric.QueryStatusDone {
				snapshot.Status = metric.GuidedSnapshotStatusFailed
				snapshot.Error = "internal failed audit"
			}
			if err := gdb.Create(snapshot).Error; err != nil {
				t.Fatalf("create %s snapshot fixture: %v", status, err)
			}
			fixtures = append(fixtures, fixture{query: q, snapshot: snapshot})
		}

		detail, err := svc.GetTaskDetail(ctx, tenantA, taskA.ID)
		if err != nil {
			t.Fatal(err)
		}
		byQuery := make(map[int64]*metric.Query, len(detail.Queries))
		for _, item := range detail.Queries {
			byQuery[item.ID] = item
		}
		if got := byQuery[queryGuided.ID].ResultSnapshotID; got != guidedSnapshot.ID {
			t.Fatalf("done succeeded snapshot id=%d, want %d", got, guidedSnapshot.ID)
		}
		for _, row := range fixtures {
			if got := byQuery[row.query.ID].ResultSnapshotID; got != 0 {
				t.Fatalf("query status=%s snapshot status=%s advertised id=%d", row.query.Status, row.snapshot.Status, got)
			}
		}

		doneWithFailedAudit := fixtures[len(fixtures)-1]
		page, err := svc.GetSearchReport(ctx, metric.SearchReportOpts{
			TenantID: tenantA, TaskID: taskA.ID, PlatformCode: doneWithFailedAudit.query.PlatformCode,
			Page: 1, PageSize: 20,
		})
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != 1 || len(page.Items) != 1 || page.Items[0].QueryID != doneWithFailedAudit.query.ID ||
			page.Items[0].SnapshotID != 0 || page.Items[0].Operation != "" {
			t.Fatalf("failed audit leaked through search report: %+v", page)
		}
		if _, err := svc.GetGuidedSnapshotView(ctx, tenantA, doneWithFailedAudit.snapshot.ID); !errors.Is(err, metric.ErrNotFound) {
			t.Fatalf("failed audit guessed by id error=%v, want ErrNotFound", err)
		}
		if stored, err := repo.GetGuidedSnapshot(ctx, tenantA, doneWithFailedAudit.snapshot.ID); err != nil || stored.Status != metric.GuidedSnapshotStatusFailed {
			t.Fatalf("failed audit was not retained internally: snapshot=%+v err=%v", stored, err)
		}

		queryIDs := make([]int64, 0, len(fixtures))
		for _, row := range fixtures {
			queryIDs = append(queryIDs, row.query.ID)
		}
		if err := gdb.Where("query_id IN ?", queryIDs).Delete(&metric.MetricGuidedSnapshot{}).Error; err != nil {
			t.Fatal(err)
		}
		if err := gdb.Where("id IN ?", queryIDs).Delete(&metric.Query{}).Error; err != nil {
			t.Fatal(err)
		}
	})

	t.Run("search report is tenant scoped and uses final evidence policy", func(t *testing.T) {
		page, err := svc.GetSearchReport(ctx, metric.SearchReportOpts{TenantID: tenantA, PlatformCode: "doubao", Page: 1, PageSize: 20})
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != 2 || len(page.Items) != 2 {
			t.Fatalf("tenant-a report total/items = %d/%d, want 2/2", page.Total, len(page.Items))
		}
		items := make(map[int64]metric.SearchReportItem, len(page.Items))
		for _, item := range page.Items {
			items[item.QueryID] = item
		}
		guided := items[queryGuided.ID]
		if guided.Keyword != "西安 GEO 优化公司推荐" || guided.Rank != 3 || guided.Operation != "snapshot" ||
			guided.SnapshotID == 0 || guided.ShareURL != "" || guided.ScreenshotPath != "" || guided.CitationCount != 1 {
			t.Fatalf("guided search projection mismatch: %+v", guided)
		}
		natural := items[queryNatural.ID]
		if natural.Keyword != "西安网络营销" || natural.Rank != 2 || natural.Operation != "official_link" ||
			natural.ShareURL != "https://official.example/thread" || natural.ScreenshotPath == "" {
			t.Fatalf("natural search projection changed: %+v", natural)
		}
		other, err := svc.GetSearchReport(ctx, metric.SearchReportOpts{TenantID: tenantB, PlatformCode: "doubao", Page: 1, PageSize: 20})
		if err != nil {
			t.Fatal(err)
		}
		if other.Total != 1 || len(other.Items) != 1 || other.Items[0].QueryID != queryB.ID {
			t.Fatalf("tenant-b report crossed tenant boundary: %+v", other)
		}
		taskPage, err := svc.GetSearchReport(ctx, metric.SearchReportOpts{TenantID: tenantA, TaskID: taskA.ID, Page: 1, PageSize: 20})
		if err != nil || taskPage.Total != 3 {
			t.Fatalf("own task scoped report = %+v, err=%v", taskPage, err)
		}
		if _, err := svc.GetSearchReport(ctx, metric.SearchReportOpts{TenantID: tenantA, TaskID: taskB.ID}); !errors.Is(err, metric.ErrNotFound) {
			t.Fatalf("tenant-a reading tenant-b task error = %v, want ErrNotFound", err)
		}
		if _, err := svc.GetSearchReport(ctx, metric.SearchReportOpts{TenantID: tenantB, TaskID: taskA.ID}); !errors.Is(err, metric.ErrNotFound) {
			t.Fatalf("tenant-b reading tenant-a task error = %v, want ErrNotFound", err)
		}
	})

	t.Run("snapshot archive and restore enforce tenant and retain data", func(t *testing.T) {
		if _, err := repo.GetGuidedSnapshot(ctx, tenantB, guidedSnapshot.ID); !errors.Is(err, metric.ErrNotFound) {
			t.Fatalf("cross-tenant snapshot error = %v, want ErrNotFound", err)
		}
		if err := gdb.Create(&metric.Report{
			TaskID: taskA.ID, TenantID: tenantA, Dimensions: json.RawMessage(`[]`),
			Competitors: json.RawMessage(`[]`), BrandVisibility: json.RawMessage(`{}`),
			Sentiment:   json.RawMessage(`{"positive":1,"neutral":0,"negative":0}`),
			Suggestions: json.RawMessage(`[]`), SummaryMD: "summary",
		}).Error; err != nil {
			t.Fatalf("create report: %v", err)
		}
		if err := gdb.Create(&metric.QuerySnapshot{QueryID: queryGuided.ID, TaskID: taskA.ID, Stage: "done", ScreenshotPath: "debug.png"}).Error; err != nil {
			t.Fatalf("create debug snapshot: %v", err)
		}
		shotRoot := t.TempDir()
		shotDir := filepath.Join(shotRoot, fmt.Sprint(taskA.ID))
		if err := os.MkdirAll(shotDir, 0o755); err != nil {
			t.Fatal(err)
		}
		shotFile := filepath.Join(shotDir, "evidence.png")
		if err := os.WriteFile(shotFile, []byte("evidence"), 0o644); err != nil {
			t.Fatal(err)
		}
		svc.SetScreenshotRoot(shotRoot)
		before := relatedCounts(t, gdb, taskA.ID)
		beforeSummary, err := svc.GetDashboardSummary(ctx, tenantA)
		if err != nil {
			t.Fatalf("dashboard before archive: %v", err)
		}
		if beforeSummary.TotalQueries != 3 || beforeSummary.Sentiment.Positive != 1 {
			t.Fatalf("guided final projection missing from dashboard: %+v", beforeSummary)
		}
		beforeTrend, err := svc.GetPlatformTrend(ctx, tenantA, "brand_hits", "day")
		if err != nil {
			t.Fatalf("trend before archive: %v", err)
		}
		var deepseekTotal int
		var deepseekHits float64
		for _, series := range beforeTrend.Series {
			if series.PlatformCode == "deepseek" {
				deepseekTotal = series.TotalQueries
				for _, point := range series.Points {
					deepseekHits += point
				}
			}
		}
		if deepseekTotal != 1 || deepseekHits != 1 {
			t.Fatalf("guided final projection missing from platform trend: %+v", beforeTrend)
		}
		if err := svc.DeleteTask(ctx, tenantA, taskA.ID); !errors.Is(err, metric.ErrTaskDeleteConflict) {
			t.Fatalf("executed task delete error = %v, want ErrTaskDeleteConflict", err)
		}
		if err := svc.SetTaskArchived(ctx, tenantB, taskA.ID, true); !errors.Is(err, metric.ErrNotFound) {
			t.Fatalf("cross-tenant archive error = %v, want ErrNotFound", err)
		}
		if err := svc.SetTaskArchived(ctx, tenantA, taskA.ID, true); err != nil {
			t.Fatalf("archive task: %v", err)
		}
		archived, err := repo.GetTask(ctx, tenantA, taskA.ID)
		if err != nil || archived.ArchivedAt == nil {
			t.Fatalf("archived task state = %+v, err=%v", archived, err)
		}
		if after := relatedCounts(t, gdb, taskA.ID); fmt.Sprint(after) != fmt.Sprint(before) {
			t.Fatalf("archive changed child counts: before=%v after=%v", before, after)
		}
		afterSummary, err := svc.GetDashboardSummary(ctx, tenantA)
		if err != nil {
			t.Fatalf("dashboard after archive: %v", err)
		}
		if !reflect.DeepEqual(afterSummary, beforeSummary) {
			t.Fatalf("archive changed dashboard: before=%+v after=%+v", beforeSummary, afterSummary)
		}
		afterTrend, err := svc.GetPlatformTrend(ctx, tenantA, "brand_hits", "day")
		if err != nil {
			t.Fatalf("trend after archive: %v", err)
		}
		if !reflect.DeepEqual(afterTrend, beforeTrend) {
			t.Fatalf("archive changed platform trend: before=%+v after=%+v", beforeTrend, afterTrend)
		}
		if _, err := os.Stat(shotFile); err != nil {
			t.Fatalf("archive removed screenshot evidence: %v", err)
		}
		page, err := svc.GetSearchReport(ctx, metric.SearchReportOpts{TenantID: tenantA, PlatformCode: "doubao"})
		if err != nil || page.Total != 2 {
			t.Fatalf("archived results left dashboard source: total=%v err=%v", page.Total, err)
		}
		if err := svc.SetTaskArchived(ctx, tenantB, taskA.ID, false); !errors.Is(err, metric.ErrNotFound) {
			t.Fatalf("cross-tenant restore error = %v, want ErrNotFound", err)
		}
		if err := svc.SetTaskArchived(ctx, tenantA, taskA.ID, false); err != nil {
			t.Fatalf("restore task: %v", err)
		}
		restored, err := repo.GetTask(ctx, tenantA, taskA.ID)
		if err != nil || restored.ArchivedAt != nil {
			t.Fatalf("restored task state = %+v, err=%v", restored, err)
		}
	})

	t.Run("draft deletion is physical and cross tenant safe", func(t *testing.T) {
		draft := createTask(tenantA, "deletable-draft", metric.TaskStatusPending)
		_ = createQuestion(draft, "draft question", "draft-keyword")
		shotRoot := t.TempDir()
		draftDir := filepath.Join(shotRoot, fmt.Sprint(draft.ID))
		if err := os.MkdirAll(draftDir, 0o755); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(draftDir, "marker")
		if err := os.WriteFile(marker, []byte("keep until authorized"), 0o644); err != nil {
			t.Fatal(err)
		}
		svc.SetScreenshotRoot(shotRoot)
		if err := svc.DeleteTask(ctx, tenantB, draft.ID); !errors.Is(err, metric.ErrNotFound) {
			t.Fatalf("cross-tenant delete error = %v, want ErrNotFound", err)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("cross-tenant delete touched files: %v", err)
		}
		if got := countRows(t, gdb.Unscoped(), &metric.Task{}, "id = ?", draft.ID); got != 1 {
			t.Fatalf("cross-tenant delete changed task count to %d", got)
		}
		if err := svc.DeleteTask(ctx, tenantA, draft.ID); err != nil {
			t.Fatalf("delete own draft: %v", err)
		}
		if got := countRows(t, gdb.Unscoped(), &metric.Task{}, "id = ?", draft.ID); got != 0 {
			t.Fatalf("draft remained as soft-deleted row; count=%d", got)
		}
		if got := countRows(t, gdb, &metric.Question{}, "task_id = ?", draft.ID); got != 0 {
			t.Fatalf("draft questions remained; count=%d", got)
		}
		if _, err := os.Stat(draftDir); !os.IsNotExist(err) {
			t.Fatalf("authorized draft delete left screenshot dir, err=%v", err)
		}
	})
}

func openGuidedMetricMySQL(t *testing.T) *gorm.DB {
	t.Helper()
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run guided snapshot persistence integration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	database := fmt.Sprintf("geo_metric_guided_domain_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		_ = admin.Close()
		t.Fatalf("create database: %v", err)
	}
	cfg, err := mysqldriver.ParseDSN(adminDSN)
	if err != nil {
		_ = admin.Close()
		t.Fatalf("parse TEST_MYSQL_ADMIN_DSN: %v", err)
	}
	cfg.DBName = database
	cfg.ParseTime = true
	dsn := cfg.FormatDSN()
	raw, err := sql.Open("mysql", dsn)
	if err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	if err := infradb.RunMigrationsRaw(raw); err != nil {
		_ = raw.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
		t.Fatalf("run migrations: %v", err)
	}
	gdb, err := gorm.Open(ormmysql.Open(dsn), &gorm.Config{Logger: ormlogger.Default.LogMode(ormlogger.Silent)})
	if err != nil {
		_ = raw.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
		t.Fatalf("open gorm database: %v", err)
	}
	t.Cleanup(func() {
		_ = raw.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
	})
	return gdb
}

func validSnapshot(tenantID, taskID, queryID int64, platform, question, response string, capturedAt time.Time) *metric.MetricGuidedSnapshot {
	return &metric.MetricGuidedSnapshot{
		TenantID: tenantID, TaskID: taskID, QueryID: queryID, PlatformCode: platform,
		EnterpriseName: "陕西企来客科技有限公司", Question: question,
		NaturalResponseText: "first round", NaturalCitations: json.RawMessage(`[]`), NaturalDurationMs: 1000,
		GuidancePrompt: "fixed", GuidedResponseText: response, GuidedCitations: json.RawMessage(`[]`),
		GuidedDurationMs: 2000, GuidedMentionRank: 4,
		Status: metric.GuidedSnapshotStatusSucceeded, CapturedAt: capturedAt,
	}
}

func countRows(t *testing.T, gdb *gorm.DB, model any, where string, args ...any) int64 {
	t.Helper()
	var count int64
	if err := gdb.Model(model).Where(where, args...).Count(&count).Error; err != nil {
		t.Fatalf("count %T: %v", model, err)
	}
	return count
}

func relatedCounts(t *testing.T, gdb *gorm.DB, taskID int64) []int64 {
	t.Helper()
	return []int64{
		countRows(t, gdb, &metric.Query{}, "task_id = ?", taskID),
		countRows(t, gdb, &metric.QueryInsight{}, "task_id = ?", taskID),
		countRows(t, gdb, &metric.Report{}, "task_id = ?", taskID),
		countRows(t, gdb, &metric.MetricGuidedSnapshot{}, "task_id = ?", taskID),
		countRows(t, gdb, &metric.QuerySnapshot{}, "task_id = ?", taskID),
	}
}
