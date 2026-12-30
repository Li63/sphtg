package stationgroup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/generation"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
)

const (
	publishWorkerConcurrency = 2
	publishLeaseDuration     = 35 * time.Minute
	publishPollInterval      = 2 * time.Second
	maxGenerateAttempts      = 3
	maxPublishAttempts       = 5
)

var retrySchedule = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

type PublishWorker struct {
	db       *gorm.DB
	sg       *Service
	gen      *generation.Service
	articles *article.Service
	pricing  *pricing.Service
	gate     func(int64) bool
	log      *zap.Logger
	owner    string

	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func NewPublishWorker(db *gorm.DB, sg *Service, gen *generation.Service, articles *article.Service,
	pricingSvc *pricing.Service, gate func(int64) bool, log *zap.Logger) *PublishWorker {
	host, _ := os.Hostname()
	if log == nil {
		log = zap.NewNop()
	}
	return &PublishWorker{
		db: db, sg: sg, gen: gen, articles: articles, pricing: pricingSvc, gate: gate, log: log,
		owner: fmt.Sprintf("%s-%d", host, os.Getpid()),
	}
}

func (w *PublishWorker) Start() {
	if w == nil || w.db == nil || w.sg == nil || w.gen == nil || w.articles == nil || w.pricing == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	for i := 0; i < publishWorkerConcurrency; i++ {
		w.wg.Add(1)
		go w.loop(ctx)
	}
}

func (w *PublishWorker) Stop(ctx context.Context) error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	cancel := w.cancel
	w.cancel = nil
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *PublishWorker) loop(ctx context.Context) {
	defer w.wg.Done()
	ticker := time.NewTicker(publishPollInterval)
	defer ticker.Stop()
	for {
		item, task, err := w.claim(ctx)
		if err != nil {
			w.log.Warn("stationgroup publish claim failed", zap.Error(err))
		} else if item != nil && task != nil {
			w.process(ctx, item, task)
			continue
		} else if item == nil && task == nil {
			// 正常空队列。
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *PublishWorker) claim(ctx context.Context) (*PublishItem, *PublishTask, error) {
	var candidate PublishItem
	now := time.Now()
	err := w.db.WithContext(ctx).Where(
		"(status IN ? AND (next_retry_at IS NULL OR next_retry_at <= ?)) OR (status = ? AND lease_until < ?)",
		[]string{ItemStatusPending, ItemStatusRetry}, now, ItemStatusRunning, now,
	).Order("id ASC").Limit(1).First(&candidate).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	leaseUntil := now.Add(publishLeaseDuration)
	leaseOwner := fmt.Sprintf("%s-%d", w.owner, now.UnixNano())
	res := w.db.WithContext(ctx).Model(&PublishItem{}).Where(
		"id = ? AND ((status IN ? AND (next_retry_at IS NULL OR next_retry_at <= ?)) OR (status = ? AND lease_until < ?))",
		candidate.ID, []string{ItemStatusPending, ItemStatusRetry}, now, ItemStatusRunning, now,
	).Updates(map[string]any{
		"status": ItemStatusRunning, "lease_owner": leaseOwner, "lease_until": leaseUntil,
		"started_at": gorm.Expr("COALESCE(started_at, ?)", now), "next_retry_at": nil,
	})
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, nil, res.Error
	}
	if err := w.db.WithContext(ctx).First(&candidate, candidate.ID).Error; err != nil {
		return nil, nil, err
	}
	candidate.LeaseOwner = leaseOwner
	var task PublishTask
	if err := w.db.WithContext(ctx).First(&task, candidate.TaskID).Error; err != nil {
		return nil, nil, err
	}
	_ = w.db.WithContext(ctx).Model(&PublishTask{}).
		Where("id = ? AND status = ?", task.ID, TaskStatusPending).
		Updates(map[string]any{"status": TaskStatusRunning, "started_at": gorm.Expr("COALESCE(started_at, ?)", now)}).Error
	return &candidate, &task, nil
}

func (w *PublishWorker) process(root context.Context, item *PublishItem, task *PublishTask) {
	ctx, cancel := context.WithTimeout(root, publishLeaseDuration-time.Minute)
	defer cancel()
	log := w.log.With(zap.Int64("task_id", task.ID), zap.Int64("item_id", item.ID),
		zap.Int64("tenant_id", item.TenantID), zap.Int64("account_id", item.AccountID),
		zap.Uint64("subsite_id", item.LocalSubsiteID), zap.String("stage", item.Stage))
	if err := w.execute(ctx, item, task); err != nil {
		log.Warn("stationgroup publish item failed", zap.Error(err))
	} else {
		log.Info("stationgroup publish item succeeded", zap.Int64("article_id", item.ArticleID))
	}
}

func (w *PublishWorker) execute(ctx context.Context, item *PublishItem, task *PublishTask) error {
	if task.CancelRequested && item.Stage == StageValidate {
		return w.cancelItem(item)
	}
	if w.gate != nil && !w.gate(item.TenantID) {
		return w.failItem(item, "gate_disabled", errors.New("站群功能已关闭"), true)
	}
	if err := w.revalidate(item); err != nil {
		return w.failItem(item, "target_disabled", err, true)
	}

	if item.ArticleID == 0 {
		recovered, err := w.sg.RecoverArticleByItem(item.TenantID, item.ID)
		if err != nil {
			return w.retryItem(item, "recover_article", err, false)
		}
		if recovered != nil {
			item.ArticleID = recovered.ID
			item.BillRefID = recovered.GenerationBillRefID
			item.BilledSegments = recovered.GenerationBilledSegments
			item.AttemptedSegments = recovered.GenerationAttemptedSegments
			item.Stage = StageBill
			if err := w.persistGenerated(item); err != nil {
				return err
			}
		}
	}
	if item.ArticleID == 0 {
		if err := w.generate(ctx, item, task); err != nil {
			return err
		}
	}
	if item.Stage == StageBill {
		if err := w.bill(item, task); err != nil {
			return err
		}
	}
	if task.CancelRequested && item.Stage == StageIngest {
		// 正在生成的 item 允许把文章和计费收敛完，但取消后不再外发；文章保持 approved。
		return w.cancelItem(item)
	}
	if item.Stage == StageIngest {
		if err := w.ingest(ctx, item, task); err != nil {
			return err
		}
	}
	return w.finalize(item, task)
}

func (w *PublishWorker) revalidate(item *PublishItem) error {
	subs, err := w.sg.TenantSubsitesByIDs(item.TenantID, []uint64{item.LocalSubsiteID})
	if err != nil {
		return err
	}
	if len(subs) != 1 || subs[0].Status != 1 || subs[0].AccountID != item.AccountID || subs[0].RemoteSubsiteID != item.RemoteSubsiteID {
		return errors.New("目标子站已停用或归属已变更")
	}
	acc, err := w.sg.AccountForTenant(item.TenantID, item.AccountID)
	if err != nil {
		return err
	}
	if acc == nil || acc.Status != 1 {
		return errors.New("站群账号或企业分配已停用")
	}
	return nil
}

func (w *PublishWorker) generate(ctx context.Context, item *PublishItem, task *PublishTask) error {
	estimatedUnits := generation.EstimatedBillingUnitsForWordRange(task.WordCountRange)
	if _, ok := w.pricing.CheckCreditEnoughN(task.TenantID, pricing.ActionArticle, estimatedUnits); !ok {
		return w.retryItem(item, "insufficient_credits", errors.New("算力不足"), true)
	}
	attempt := item.GenerationAttempts + 1
	billRef := pricing.NewBillRefID()
	if billRef <= 0 {
		return w.retryItem(item, "bill_ref", errors.New("生成计费标识失败"), false)
	}
	// 在站群 item 进入 generate 阶段前先取得企业文本模型租约。
	// 排队期间仍保持 validate；拿到租约后才标记开始生成。
	lease, err := w.gen.AcquireTenant(ctx, task.TenantID)
	if err != nil {
		return w.retryItem(item, "generation_queue", fmt.Errorf("等待企业生成队列: %w", err), false)
	}
	defer lease.Release()
	ctx = lease.Context(ctx)
	if err := w.db.Model(&PublishItem{}).Where("id = ? AND status = ? AND lease_owner = ?", item.ID, ItemStatusRunning, item.LeaseOwner).
		Updates(map[string]any{"stage": StageGenerate, "generation_attempts": attempt, "bill_ref_id": billRef}).Error; err != nil {
		return err
	}
	item.Stage, item.GenerationAttempts, item.BillRefID = StageGenerate, attempt, billRef

	out, err := w.gen.Generate(ctx, generation.Req{
		TenantID: task.TenantID, Title: task.Title, Keywords: []string{task.Keyword},
		PromptTemplateID: task.PromptTemplateID,
		Variables:        map[string]string{"城市": item.RegionName, "关键词": task.Keyword},
		UseRAG:           true, GenerateSummary: true, WordCountRange: task.WordCountRange,
		CreatedBy: task.CreatedBy, BillAction: pricing.ActionArticle, BillRefID: billRef,
		SuppressArticleGeneratedNotify: true, StationGroupItemID: item.ID, GenerationAttempt: attempt,
	})
	if err != nil || out == nil || out.Article == nil {
		attempted := 1
		if out != nil && out.AttemptedSegments > 0 {
			attempted = out.AttemptedSegments
		}
		w.pricing.RefundNodeServeChargeN(pricing.ActionArticle, billRef, attempted)
		if err == nil {
			err = errors.New("生成未返回文章")
		}
		return w.retryItem(item, "generate_failed", err, attempt >= maxGenerateAttempts)
	}
	if _, ok := w.pricing.CheckCreditEnoughN(task.TenantID, pricing.ActionArticle, out.BilledSegments); !ok {
		w.pricing.RefundNodeServeChargeN(pricing.ActionArticle, billRef, out.AttemptedSegments)
		_ = w.articles.MarkBillingHold(task.TenantID, out.Article.ID, "最终字数对应的算力余额不足，文章已保存为计费暂缓草稿")
		return w.retryItem(item, "insufficient_final_credits", errors.New("最终字数对应的算力不足，文章已保留为草稿"), true)
	}
	item.ArticleID, item.BilledSegments, item.AttemptedSegments = out.Article.ID, out.BilledSegments, out.AttemptedSegments
	item.Stage = StageBill
	if err := w.persistGenerated(item); err != nil {
		// 文章已带 station_group_item_id 唯一关联；即便这里崩溃，下一租约可恢复而不会重生。
		return err
	}
	return nil
}

func (w *PublishWorker) persistGenerated(item *PublishItem) error {
	return w.db.Model(&PublishItem{}).Where("id = ? AND status = ? AND lease_owner = ?", item.ID, ItemStatusRunning, item.LeaseOwner).
		Updates(map[string]any{
			"article_id": item.ArticleID, "bill_ref_id": item.BillRefID, "billed_segments": item.BilledSegments,
			"attempted_segments": item.AttemptedSegments, "stage": StageBill,
		}).Error
}

func (w *PublishWorker) bill(item *PublishItem, task *PublishTask) error {
	if item.BilledSegments <= 0 || item.BillRefID <= 0 {
		return w.failItem(item, "billing_state", errors.New("生成计费状态不完整"), true)
	}
	if err := w.sg.ChargeItemOnce(item, task, w.pricing); err != nil {
		return w.retryItem(item, "billing_failed", err, false)
	}
	item.Stage = StageIngest
	return w.db.Model(&PublishItem{}).Where("id = ? AND status = ? AND lease_owner = ? AND stage = ?",
		item.ID, ItemStatusRunning, item.LeaseOwner, StageBill).
		Updates(map[string]any{"stage": StageIngest, "last_error": "", "last_error_code": ""}).Error
}

func (w *PublishWorker) ingest(ctx context.Context, item *PublishItem, task *PublishTask) error {
	acc, err := w.sg.AccountForTenant(item.TenantID, item.AccountID)
	if err != nil || acc == nil {
		if err == nil {
			err = errors.New("站群账号不可用")
		}
		return w.failItem(item, "account_disabled", err, true)
	}
	cli, err := w.sg.ClientFor(acc)
	if err != nil {
		return w.failItem(item, "account_client", err, true)
	}
	var art article.Article
	if err := w.db.Where("tenant_id = ? AND id = ? AND station_group_item_id = ?", item.TenantID, item.ArticleID, item.ID).First(&art).Error; err != nil {
		return w.failItem(item, "article_missing", err, true)
	}
	if art.Status != article.StatusApproved && art.Status != article.StatusPublished {
		return w.failItem(item, "generation_incomplete", errors.New("正文疑似被截断，文章已保留为草稿且不会发布"), true)
	}
	attempt := item.PublishAttempts + 1
	if err := w.db.Model(&PublishItem{}).Where("id = ? AND lease_owner = ?", item.ID, item.LeaseOwner).
		Update("publish_attempts", attempt).Error; err != nil {
		return err
	}
	item.PublishAttempts = attempt
	resp, err := cli.Ingest(ctx, ClientRef(item.TenantID), IngestReq{
		SubsiteID: item.RemoteSubsiteID, SourceRef: item.SourceRef, Title: art.Title, H1: art.Title,
		Keywords: task.Keyword, Description: art.Summary, Content: art.ContentMD,
		ContentFormat: "markdown", TopicName: task.Keyword, Publish: true,
	})
	if err != nil {
		return w.retryItem(item, "ingest_failed", err, IsPermanentError(err) || attempt >= maxPublishAttempts)
	}
	item.RemotePageID, item.RemoteURLPath, item.RemotePageURL = resp.ID, resp.URLPath, resp.PageURL
	item.RenderStatus, item.Stage = resp.RenderStatus, StageFinalize
	return w.db.Model(&PublishItem{}).Where("id = ? AND status = ? AND lease_owner = ? AND stage = ?",
		item.ID, ItemStatusRunning, item.LeaseOwner, StageIngest).Updates(map[string]any{
		"stage": StageFinalize, "remote_page_id": resp.ID, "remote_url_path": resp.URLPath,
		"remote_page_url": resp.PageURL, "render_status": resp.RenderStatus,
	}).Error
}

func (w *PublishWorker) finalize(item *PublishItem, task *PublishTask) error {
	if item.Stage != StageFinalize {
		return w.failItem(item, "invalid_stage", fmt.Errorf("未知阶段 %s", item.Stage), true)
	}
	if err := w.articles.MarkPublished(item.TenantID, item.ArticleID); err != nil {
		return w.retryItem(item, "mark_published", err, false)
	}
	now := time.Now()
	return w.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&PublishItem{}).Where("id = ? AND status = ? AND lease_owner = ? AND stage = ?",
			item.ID, ItemStatusRunning, item.LeaseOwner, StageFinalize).Updates(map[string]any{
			"status": ItemStatusSucceeded, "finished_at": now, "lease_owner": "", "lease_until": nil,
			"last_error_code": "", "last_error": "",
		})
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		item.Status = ItemStatusSucceeded
		return refreshTaskTx(tx, task.ID)
	})
}

func (w *PublishWorker) cancelItem(item *PublishItem) error {
	now := time.Now()
	return w.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&PublishItem{}).Where("id = ? AND status = ? AND lease_owner = ?", item.ID, ItemStatusRunning, item.LeaseOwner).
			Updates(map[string]any{"status": ItemStatusCanceled, "finished_at": now, "lease_owner": "", "lease_until": nil}).Error; err != nil {
			return err
		}
		return refreshTaskTx(tx, item.TaskID)
	})
}

func (w *PublishWorker) failItem(item *PublishItem, code string, err error, permanent bool) error {
	if err == nil {
		err = errors.New("未知错误")
	}
	return w.setFailure(item, code, err, permanent)
}

func (w *PublishWorker) retryItem(item *PublishItem, code string, err error, permanent bool) error {
	return w.setFailure(item, code, err, permanent)
}

func (w *PublishWorker) setFailure(item *PublishItem, code string, cause error, permanent bool) error {
	status := ItemStatusRetry
	var next any = time.Now().Add(retryDelay(max(item.GenerationAttempts, item.PublishAttempts)))
	var finished any
	if permanent {
		status, next, finished = ItemStatusFailed, nil, time.Now()
	}
	msg := strings.TrimSpace(cause.Error())
	if len(msg) > 1000 {
		msg = msg[:1000]
	}
	err := w.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&PublishItem{}).Where("id = ? AND status = ? AND lease_owner = ?", item.ID, ItemStatusRunning, item.LeaseOwner).
			Updates(map[string]any{
				"status": status, "next_retry_at": next, "finished_at": finished,
				"lease_owner": "", "lease_until": nil, "last_error_code": code, "last_error": msg,
			})
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		return refreshTaskTx(tx, item.TaskID)
	})
	if err != nil {
		return err
	}
	return cause
}

func retryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > len(retrySchedule) {
		attempt = len(retrySchedule)
	}
	return retrySchedule[attempt-1]
}
