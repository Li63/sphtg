package metric

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/metric/template"
)

func TestTemplateRunLeaseFencesQuestionsCoverageAndEnqueueMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	ctx := context.Background()
	tenantID := int64(99001)
	future := time.Now().Add(time.Minute)
	run := &template.Run{TemplateID: 991, TenantID: tenantID, ScheduledSlot: "202611160100",
		ScheduledAt: time.Now(), Status: template.RunWorking, LeaseOwner: "first", LeaseUntil: &future}
	if err := db.Create(run).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO metric_tasks
  (tenant_id, name, platforms, question_count, status, stage, progress, created_by, created_at, updated_at, template_run_id)
  VALUES (?, 'fence', 'doubao', 1, 'pending', 'questions', 0, 0, NOW(), NOW(), ?)`, tenantID, run.ID).Error; err != nil {
		t.Fatal(err)
	}
	var taskID int64
	if err := db.Raw("SELECT id FROM metric_tasks WHERE template_run_id = ?", run.ID).Scan(&taskID).Error; err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(db)
	first := withTemplateRunLease(ctx, run.ID, "first")
	question := &Question{TaskID: taskID, TenantID: tenantID, Dimension: "测试", Question: "首次提问", SourceWords: []byte(`["测试词"]`)}
	if err := repo.ReplaceQuestions(first, taskID, []*Question{question}); err != nil {
		t.Fatal(err)
	}
	assertCoverage := func(want int64) {
		t.Helper()
		var count int64
		if err := db.Table("metric_keyword_coverage").Where("tenant_id = ?", tenantID).Select("COALESCE(SUM(times), 0)").Scan(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != want {
			t.Fatalf("coverage times=%d want=%d", count, want)
		}
	}
	assertCoverage(1)
	// A late LLM response from the old owner must not replace questions.
	if err := db.Model(&template.Run{}).Where("id = ?", run.ID).
		Updates(map[string]any{"lease_owner": "second", "lease_until": time.Now().Add(time.Minute)}).Error; err != nil {
		t.Fatal(err)
	}
	stale := &Question{TaskID: taskID, TenantID: tenantID, Dimension: "测试", Question: "过期工作者的问题", SourceWords: []byte(`["重复词"]`)}
	if err := repo.ReplaceQuestions(first, taskID, []*Question{stale}); !errors.Is(err, ErrTemplateRunLeaseLost) {
		t.Fatalf("stale question write error=%v", err)
	}
	if err := repo.EnqueueQueuedWithQueries(first, tenantID, taskID, nil); !errors.Is(err, ErrTemplateRunLeaseLost) {
		t.Fatalf("stale enqueue error=%v", err)
	}
	stored, err := repo.ListQuestions(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].Question != "首次提问" {
		t.Fatalf("questions changed: %+v", stored)
	}
	assertCoverage(1)
	// If a replacement replays the same durable question commit, the coverage
	// event is unique per run and cannot charge the aggregate twice.
	second := withTemplateRunLease(ctx, run.ID, "second")
	if err := repo.ReplaceQuestions(second, taskID, []*Question{question}); err != nil {
		t.Fatal(err)
	}
	assertCoverage(1)
	var events int64
	if err := db.Table("metric_template_run_word_coverage").Where("run_id = ?", run.ID).Count(&events).Error; err != nil {
		t.Fatal(err)
	}
	if events != 1 {
		t.Fatalf("coverage events=%d want=1", events)
	}
}
