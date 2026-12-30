// Package batchtask 管理批量文章生成任务。
//
// 状态机:
//
//	pending  →  running  →  done
//	                    ↘
//	                      failed / canceled
//
// 计数:
//
//	total      入队时确定(由 keyword_group 组合数 + prompt 模板数算出)
//	succeeded  每篇生成成功 +1
//	failed     每篇生成失败 +1
//	succeeded + failed == total 时 → 终态 done(若 failed>0 仍记 done,运维去看具体记录)
package batchtask

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

const (
	StatusPending  = "pending"
	StatusRunning  = "running"
	StatusDone     = "done"
	StatusFailed   = "failed"
	StatusCanceled = "canceled"
)

var (
	ErrConfirmNotFound        = errors.New("待确认文章不存在")
	ErrConfirmNotBatchArticle = errors.New("仅批量生成文章支持人工确认")
	ErrConfirmTaskNotTerminal = errors.New("批量任务尚未结束，请稍后再确认")
	ErrConfirmBillingHold     = errors.New("该文章尚未完成算力结算，不能人工放行")
	ErrConfirmNotReviewable   = errors.New("该文章当前不需要人工确认")
	ErrConfirmCounterMismatch = errors.New("批次失败统计不一致，请刷新后重试")
)

// 任务种类:区分真正的批量任务与「单篇后台生成」(后者复用同一套队列/worker/状态机,total=1)。
const (
	KindBatch  = "batch"
	KindSingle = "single"
)

// IsTerminal 判断状态是否为终态(不再被 worker 推进)。
// worker 消费到一条迟到 job 时,先看任务是否已终态:已 done/failed/canceled 的任务
// 不再对其计数(计数语义只对 running 有效),避免被僵尸回收标 failed 后又被残留 job
// 反复 IncFailed / 重新生成文章。
func IsTerminal(status string) bool {
	switch status {
	case StatusDone, StatusFailed, StatusCanceled:
		return true
	}
	return false
}

// BatchTask 批量任务模型。
type BatchTask struct {
	ID       int64  `gorm:"primaryKey" json:"id"`
	SeqNo    int64  `gorm:"column:seq_no;not null;default:0" json:"seq_no"` // 每租户展示序号(装饰用,业务仍用 id)
	TenantID int64  `gorm:"not null" json:"tenant_id"`
	Name     string `gorm:"size:200;not null" json:"name"`
	// Kind:batch=批量任务;single=单篇后台生成(total=1)。默认 batch(兼容存量行)。
	Kind              string          `gorm:"size:16;not null;default:'batch'" json:"kind"`
	KeywordGroupID    int64           `gorm:"not null;default:0" json:"keyword_group_id"`
	PromptTemplateIDs json.RawMessage `gorm:"type:json" json:"prompt_template_ids,omitempty"`
	ProviderID        int64           `gorm:"not null;default:0" json:"-"`           // 内部:不外泄 provider
	Model             string          `gorm:"size:120;not null;default:''" json:"-"` // 内部:不外泄模型名
	// OptimizeForLLM / RewritePromptVersion 可用于批次审计；提示词正文只供 worker
	// 使用，绝不通过批量任务接口返回给企业端。
	OptimizeForLLM       int8   `gorm:"not null;default:0" json:"optimize_for_llm"`
	RewritePromptVersion int    `gorm:"not null;default:0" json:"rewrite_prompt_version,omitempty"`
	RewritePromptContent string `gorm:"type:mediumtext" json:"-"`
	Total                int    `gorm:"not null;default:0" json:"total"`
	Succeeded            int    `gorm:"not null;default:0" json:"succeeded"`
	Failed               int    `gorm:"not null;default:0" json:"failed"`
	Status               string `gorm:"size:20;not null;default:'pending'" json:"status"`
	// AutoPublish 1=生成+配图完成后自动投放媒体广场(每篇独立触发)。
	AutoPublish int8 `gorm:"not null;default:0" json:"auto_publish"`
	// PublishConfig 媒体广场投放配置快照(meiti.AutomationExtra);AutoPublish=1 时由对账 loop 消费。
	PublishConfig json.RawMessage `gorm:"type:json" json:"publish_config,omitempty"`
	StartedAt     *time.Time      `json:"started_at,omitempty"`
	FinishedAt    *time.Time      `json:"finished_at,omitempty"`
	CreatedBy     int64           `gorm:"not null;default:0" json:"created_by"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

func (BatchTask) TableName() string { return "batch_tasks" }

// BeforeCreate 为新任务分配每租户展示序号 seq_no(并发安全,见 pkg/seqno)。
func (t *BatchTask) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &t.SeqNo, t.TenantID, seqno.EntityBatchTasks)
}

// ListOpts 列表查询参数。
type ListOpts struct {
	TenantID int64
	Status   string
	Keyword  string
	// Kind 任务种类过滤(batch/single);空=不过滤(列全部)。批量任务列表传 batch 以隐藏单篇后台任务。
	Kind     string
	Page     int
	PageSize int
}

// Service 批量任务域服务。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

func (s *Service) scoped(tenantID int64) *gorm.DB {
	return s.db.Where("tenant_id = ?", tenantID)
}

// CreateInput 新建批量任务入参。
type CreateInput struct {
	TenantID int64
	Name     string
	// Kind 任务种类(batch/single);空=batch(兼容既有批量调用方,无需逐处补传)。
	Kind                 string
	KeywordGroupID       int64
	PromptTemplateIDs    json.RawMessage
	ProviderID           int64
	Model                string
	OptimizeForLLM       bool
	RewritePromptVersion int
	RewritePromptContent string
	Total                int
	AutoPublish          bool
	PublishConfig        json.RawMessage
	CreatedBy            int64
}

// Create 新建任务,初始 status=pending。
func (s *Service) Create(in CreateInput) (*BatchTask, error) {
	if in.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, errors.New("name required")
	}
	if in.Total <= 0 {
		return nil, errors.New("total must be > 0")
	}
	autoPublish := int8(0)
	if in.AutoPublish {
		autoPublish = 1
	}
	optimizeForLLM := int8(0)
	if in.OptimizeForLLM {
		optimizeForLLM = 1
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = KindBatch // 不传默认批量,兼容既有调用方
	}
	t := &BatchTask{
		TenantID:             in.TenantID,
		Name:                 in.Name,
		Kind:                 kind,
		KeywordGroupID:       in.KeywordGroupID,
		PromptTemplateIDs:    in.PromptTemplateIDs,
		ProviderID:           in.ProviderID,
		Model:                in.Model,
		OptimizeForLLM:       optimizeForLLM,
		RewritePromptVersion: in.RewritePromptVersion,
		RewritePromptContent: in.RewritePromptContent,
		Total:                in.Total,
		Status:               StatusPending,
		AutoPublish:          autoPublish,
		PublishConfig:        in.PublishConfig,
		CreatedBy:            in.CreatedBy,
	}
	if err := s.db.Create(t).Error; err != nil {
		return nil, err
	}
	return t, nil
}

// MarkRunning 在 worker 真正开始消费第一条任务时调用。
func (s *Service) MarkRunning(id int64) error {
	now := time.Now()
	res := s.db.Model(&BatchTask{}).
		Where("id = ? AND status = ?", id, StatusPending).
		Updates(map[string]any{
			"status":     StatusRunning,
			"started_at": now,
			"updated_at": now,
		})
	return res.Error
}

// TouchPending keeps a legitimately queued task distinguishable from a lost
// Redis job while a worker is waiting for this tenant's FIFO lease. A batch
// may already be running because an earlier article finished, so both active
// states are refreshed.
func (s *Service) TouchPending(id int64) error {
	return s.db.Model(&BatchTask{}).
		Where("id = ? AND status IN ?", id, []string{StatusPending, StatusRunning}).
		UpdateColumn("updated_at", time.Now()).Error
}

// IncSucceeded 单条生成成功后调用,原子 +1。
func (s *Service) IncSucceeded(id int64) error {
	return s.db.Exec(`UPDATE batch_tasks SET succeeded = succeeded + 1, updated_at = NOW() WHERE id = ?`, id).Error
}

// IncFailed 单条生成失败后调用,原子 +1。
func (s *Service) IncFailed(id int64) error {
	return s.db.Exec(`UPDATE batch_tasks SET failed = failed + 1, updated_at = NOW() WHERE id = ?`, id).Error
}

// MarkDoneIfComplete 若 succeeded+failed >= total 则标 done。
//
// 用 SQL 原子判断避免并发 worker 同时调时多次 finish。
func (s *Service) MarkDoneIfComplete(id int64) error {
	res := s.db.Exec(`UPDATE batch_tasks
		SET status = ?, finished_at = NOW(), updated_at = NOW()
		WHERE id = ? AND status IN (?, ?) AND succeeded + failed >= total`,
		StatusDone, id, StatusPending, StatusRunning)
	return res.Error
}

// MarkFailed 系统侧无法继续时把任务标 failed(handler 入队失败时用)。
//
// 与 Cancel 区别:Cancel 是用户主动停;MarkFailed 是入队/调度失败,业务无法推进。
func (s *Service) MarkFailed(id int64) error {
	res := s.db.Model(&BatchTask{}).
		Where("id = ? AND status IN ?", id, []string{StatusPending, StatusRunning}).
		Updates(map[string]any{
			"status":      StatusFailed,
			"finished_at": time.Now(),
			"updated_at":  time.Now(),
		})
	return res.Error
}

// ReconcileStuckRunning 把"卡死在 running 但计数长时间无推进"的批量任务标 failed,返回处理条数。
//
// 触发场景:进程在消费批量任务途中崩溃/被部署重启,已 BRPOP 出 Redis 的 job 随内存丢失,
// 这些 job 既不会 IncSucceeded 也不会 IncFailed → succeeded+failed 永远 < total →
// MarkDoneIfComplete 永不触发 → 任务永久停在 running。这里按"updated_at 长时间无推进"识别:
// 正常消费中每完成一篇都会刷新 updated_at(IncSucceeded/IncFailed),停滞即僵尸。
//
// 只动 succeeded+failed < total 的 running 任务;已凑齐计数但还没翻 done 的留给
// MarkDoneIfComplete,不在此误杀。
func (s *Service) ReconcileStuckRunning(staleAfter time.Duration) (int64, error) {
	now := time.Now()
	res := s.db.Model(&BatchTask{}).
		Where("status = ? AND succeeded + failed < total AND updated_at < ?", StatusRunning, now.Add(-staleAfter)).
		Updates(map[string]any{
			"status":      StatusFailed,
			"finished_at": now,
			"updated_at":  now,
		})
	return res.RowsAffected, res.Error
}

// FailStalePending 把"长时间停在 pending"的批量任务标 failed,返回处理条数。
//
// 仅在调用方确认 generate 队列已空时调用(worker 会先查队列长度):队列空却仍有 pending,
// 说明该任务的 job 从未入队成功、或已随 Redis 重启/逐出丢失,永远不会被消费。
// olderThan 给一个保守窗口,避开"刚创建、job 正在 LPUSH"的竞态。
func (s *Service) FailStalePending(olderThan time.Duration) (int64, error) {
	now := time.Now()
	res := s.db.Model(&BatchTask{}).
		Where("status = ? AND updated_at < ?", StatusPending, now.Add(-olderThan)).
		Updates(map[string]any{
			"status":      StatusFailed,
			"finished_at": now,
			"updated_at":  now,
		})
	return res.RowsAffected, res.Error
}

// Cancel 手动取消(只允许 pending/running)。
func (s *Service) Cancel(tenantID, id int64) error {
	res := s.scoped(tenantID).Model(&BatchTask{}).
		Where("id = ? AND status IN ?", id, []string{StatusPending, StatusRunning}).
		Updates(map[string]any{
			"status":      StatusCanceled,
			"finished_at": time.Now(),
			"updated_at":  time.Now(),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("not cancelable (not pending/running)")
	}
	return nil
}

// Get 单查(强 tenant 隔离)。
func (s *Service) Get(tenantID, id int64) (*BatchTask, error) {
	var t BatchTask
	if err := s.scoped(tenantID).First(&t, id).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// GetSystem 不带 tenant 限制(给 worker 内部用,worker 已通过 payload 信任 tenant_id)。
func (s *Service) GetSystem(id int64) (*BatchTask, error) {
	var t BatchTask
	if err := s.db.First(&t, id).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// ConfirmGenerationResult 在同一事务内把一篇质量检查误判稿放行为可发布文章，
// 并同步把所属批次的 failed 计数转移到 succeeded。它刻意不创建配图任务或自动发布意图。
//
// 仅允许终态 batch 任务，避免 worker 在“文章已落库但尚未来得及 IncFailed”的极短窗口内
// 与人工确认竞争，导致把另一篇失败的计数减掉。文章行锁也保证双击只会成功一次。
func (s *Service) ConfirmGenerationResult(tenantID, articleID, byUser int64) (*article.Article, *BatchTask, error) {
	if tenantID <= 0 || articleID <= 0 || byUser <= 0 {
		return nil, nil, ErrConfirmNotFound
	}
	var confirmed article.Article
	var task BatchTask
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("tenant_id = ? AND id = ?", tenantID, articleID).
			First(&confirmed).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrConfirmNotFound
			}
			return err
		}
		if confirmed.BatchTaskID <= 0 {
			return ErrConfirmNotBatchArticle
		}
		if confirmed.GenerationStatus == article.GenerationStatusBillingHold {
			return ErrConfirmBillingHold
		}
		if confirmed.Status != article.StatusDraft || confirmed.GenerationStatus != article.GenerationStatusNeedsReview {
			return ErrConfirmNotReviewable
		}

		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("tenant_id = ? AND id = ?", tenantID, confirmed.BatchTaskID).
			First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrConfirmNotFound
			}
			return err
		}
		if task.Kind != KindBatch {
			return ErrConfirmNotBatchArticle
		}
		if !IsTerminal(task.Status) {
			return ErrConfirmTaskNotTerminal
		}
		if task.Failed <= 0 {
			return ErrConfirmCounterMismatch
		}

		now := time.Now()
		note := confirmationAuditNote(confirmed.ReviewNote)
		res := tx.Model(&article.Article{}).
			Where("tenant_id = ? AND id = ? AND status = ? AND generation_status = ?",
				tenantID, confirmed.ID, article.StatusDraft, article.GenerationStatusNeedsReview).
			Updates(map[string]any{
				"status":            article.StatusApproved,
				"generation_status": article.GenerationStatusSucceeded,
				"reviewed_by":       byUser,
				"reviewed_at":       now,
				"review_note":       note,
				"updated_at":        now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrConfirmNotReviewable
		}

		res = tx.Model(&BatchTask{}).
			Where("tenant_id = ? AND id = ? AND failed > 0", tenantID, task.ID).
			Updates(map[string]any{
				"succeeded":  gorm.Expr("succeeded + 1"),
				"failed":     gorm.Expr("failed - 1"),
				"updated_at": now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrConfirmCounterMismatch
		}

		confirmed.Status = article.StatusApproved
		confirmed.GenerationStatus = article.GenerationStatusSucceeded
		confirmed.ReviewedBy = byUser
		confirmed.ReviewedAt = &now
		confirmed.ReviewNote = note
		task.Succeeded++
		task.Failed--
		task.UpdatedAt = now
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return &confirmed, &task, nil
}

func confirmationAuditNote(previous string) string {
	note := "人工确认生成成功"
	if previous = strings.TrimSpace(previous); previous != "" {
		note = fmt.Sprintf("人工确认生成成功；原系统判定：%s", previous)
	}
	runes := []rune(note)
	if len(runes) > 500 {
		note = string(runes[:500])
	}
	return note
}

// List 分页。
func (s *Service) List(opts ListOpts) ([]BatchTask, int64, error) {
	if opts.TenantID <= 0 {
		return nil, 0, errors.New("tenant_id required")
	}
	q := s.scoped(opts.TenantID).Model(&BatchTask{})
	if opts.Status != "" {
		q = q.Where("status = ?", opts.Status)
	}
	if opts.Kind != "" {
		q = q.Where("kind = ?", opts.Kind)
	}
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		q = q.Where("name LIKE ?", "%"+k+"%")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 || opts.PageSize > 200 {
		opts.PageSize = 20
	}
	var rows []BatchTask
	err := q.Order("id DESC").Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}
