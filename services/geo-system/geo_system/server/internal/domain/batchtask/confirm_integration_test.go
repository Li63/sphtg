package batchtask

import (
	"errors"
	"os"
	"sync"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/domain/article"
)

// TestConfirmGenerationResultIntegration 使用独立测试库验证真实 MySQL 的事务与 FOR UPDATE 语义。
// 调用方必须给 GEO_TEST_MYSQL_DSN 指向可清空的专用数据库。
func TestConfirmGenerationResultIntegration(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("未设 GEO_TEST_MYSQL_DSN，跳过真实 MySQL 人工确认集成测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("连接测试 MySQL: %v", err)
	}
	_ = db.Migrator().DropTable(&article.Article{}, &BatchTask{})
	if err := db.AutoMigrate(&BatchTask{}, &article.Article{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	createTask := func(id int64, status string) BatchTask {
		task := BatchTask{ID: id, TenantID: 10, Name: "人工确认测试", Kind: KindBatch, Total: 1, Failed: 1, Status: status}
		if err := db.Session(&gorm.Session{SkipHooks: true}).Create(&task).Error; err != nil {
			t.Fatalf("创建批次: %v", err)
		}
		return task
	}
	createArticle := func(id, taskID int64, generationStatus string) article.Article {
		row := article.Article{
			ID: id, TenantID: 10, BatchTaskID: taskID, Title: "保留稿", Content: "正文。",
			ContentMD: "正文。", Status: article.StatusDraft, GenerationStatus: generationStatus,
			ModelSnapshot: "model-a", ReviewNote: "模型输出容量不足，已保留结果；请人工检查补全后再发布",
		}
		if err := db.Session(&gorm.Session{SkipHooks: true}).Create(&row).Error; err != nil {
			t.Fatalf("创建文章: %v", err)
		}
		return row
	}

	svc := NewService(db)
	t.Run("quality draft confirms once and fixes counters", func(t *testing.T) {
		task := createTask(1, StatusDone)
		row := createArticle(1, task.ID, article.GenerationStatusNeedsReview)
		confirmed, updatedTask, err := svc.ConfirmGenerationResult(10, row.ID, 99)
		if err != nil {
			t.Fatalf("ConfirmGenerationResult: %v", err)
		}
		if confirmed.Status != article.StatusApproved || confirmed.GenerationStatus != article.GenerationStatusSucceeded {
			t.Fatalf("article status = %s/%s", confirmed.Status, confirmed.GenerationStatus)
		}
		if updatedTask.Succeeded != 1 || updatedTask.Failed != 0 || updatedTask.Status != StatusDone {
			t.Fatalf("task = succeeded:%d failed:%d status:%s", updatedTask.Succeeded, updatedTask.Failed, updatedTask.Status)
		}
		if _, _, err := svc.ConfirmGenerationResult(10, row.ID, 99); !errors.Is(err, ErrConfirmNotReviewable) {
			t.Fatalf("second confirm err = %v", err)
		}
	})

	t.Run("billing hold and running task are blocked", func(t *testing.T) {
		billingTask := createTask(2, StatusDone)
		billing := createArticle(2, billingTask.ID, article.GenerationStatusBillingHold)
		if _, _, err := svc.ConfirmGenerationResult(10, billing.ID, 99); !errors.Is(err, ErrConfirmBillingHold) {
			t.Fatalf("billing hold err = %v", err)
		}
		runningTask := createTask(3, StatusRunning)
		running := createArticle(3, runningTask.ID, article.GenerationStatusNeedsReview)
		if _, _, err := svc.ConfirmGenerationResult(10, running.ID, 99); !errors.Is(err, ErrConfirmTaskNotTerminal) {
			t.Fatalf("running task err = %v", err)
		}
		if _, _, err := svc.ConfirmGenerationResult(11, running.ID, 99); !errors.Is(err, ErrConfirmNotFound) {
			t.Fatalf("cross tenant err = %v", err)
		}
	})

	t.Run("concurrent requests only adjust once", func(t *testing.T) {
		task := createTask(4, StatusDone)
		row := createArticle(4, task.ID, article.GenerationStatusNeedsReview)
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _, err := svc.ConfirmGenerationResult(10, row.ID, 99)
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		succeeded := 0
		blocked := 0
		for err := range errs {
			if err == nil {
				succeeded++
			} else if errors.Is(err, ErrConfirmNotReviewable) {
				blocked++
			} else {
				t.Fatalf("unexpected concurrent err: %v", err)
			}
		}
		if succeeded != 1 || blocked != 1 {
			t.Fatalf("concurrent results: succeeded=%d blocked=%d", succeeded, blocked)
		}
		var persisted BatchTask
		if err := db.First(&persisted, task.ID).Error; err != nil {
			t.Fatal(err)
		}
		if persisted.Succeeded != 1 || persisted.Failed != 0 {
			t.Fatalf("persisted counters: succeeded=%d failed=%d", persisted.Succeeded, persisted.Failed)
		}
	})
}
