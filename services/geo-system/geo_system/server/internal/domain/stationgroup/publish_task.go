package stationgroup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/generation"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

const (
	PublishStrategyEach       = "each"
	PublishStrategyRandom     = "random"
	PublishStrategyRoundRobin = "round_robin"

	TaskStatusPending       = "pending"
	TaskStatusRunning       = "running"
	TaskStatusCanceling     = "canceling"
	TaskStatusSucceeded     = "succeeded"
	TaskStatusPartialFailed = "partial_failed"
	TaskStatusFailed        = "failed"
	TaskStatusCanceled      = "canceled"

	ItemStatusPending   = "pending"
	ItemStatusRunning   = "running"
	ItemStatusRetry     = "retry"
	ItemStatusSucceeded = "succeeded"
	ItemStatusFailed    = "failed"
	ItemStatusCanceled  = "canceled"

	StageValidate = "validate"
	StageGenerate = "generate"
	StageBill     = "bill"
	StageIngest   = "ingest"
	StageFinalize = "finalize"
)

var (
	ErrIdempotencyConflict = errors.New("幂等键已用于不同请求")
	ErrTaskNotFound        = errors.New("站群发布任务不存在")
	ErrItemNotFound        = errors.New("站群发布任务项不存在")
	ErrTaskNotRetryable    = errors.New("任务没有可重试的失败项")
)

// PublishTask 是一个企业站群发布请求的持久状态权威。
type PublishTask struct {
	ID               int64      `gorm:"primaryKey" json:"id"`
	SeqNo            int64      `gorm:"column:seq_no;not null;default:0" json:"seq_no"`
	TenantID         int64      `gorm:"column:tenant_id;not null" json:"tenant_id"`
	IdempotencyKey   string     `gorm:"column:idempotency_key;size:120;not null" json:"-"`
	RequestHash      string     `gorm:"column:request_hash;size:64;not null" json:"-"`
	RequestSnapshot  string     `gorm:"column:request_snapshot;type:mediumtext;not null" json:"-"`
	Strategy         string     `gorm:"column:strategy;size:20;not null" json:"strategy"`
	PromptTemplateID int64      `gorm:"column:prompt_template_id;not null;default:0" json:"prompt_template_id"`
	Keyword          string     `gorm:"column:keyword;size:255;not null" json:"keyword"`
	Title            string     `gorm:"column:title;size:255;not null;default:''" json:"title"`
	WordCountRange   string     `gorm:"column:word_count_range;size:30;not null;default:''" json:"word_count_range"`
	CreatedBy        int64      `gorm:"column:created_by;not null;default:0" json:"created_by"`
	TotalCount       int        `gorm:"column:total_count;not null;default:0" json:"total_count"`
	SuccessCount     int        `gorm:"column:success_count;not null;default:0" json:"success_count"`
	FailedCount      int        `gorm:"column:failed_count;not null;default:0" json:"failed_count"`
	CanceledCount    int        `gorm:"column:canceled_count;not null;default:0" json:"canceled_count"`
	Status           string     `gorm:"column:status;size:20;not null;default:'pending'" json:"status"`
	CancelRequested  bool       `gorm:"column:cancel_requested;not null;default:0" json:"cancel_requested"`
	StartedAt        *time.Time `gorm:"column:started_at" json:"started_at,omitempty"`
	FinishedAt       *time.Time `gorm:"column:finished_at" json:"finished_at,omitempty"`
	CreatedAt        time.Time  `gorm:"column:created_at" json:"created_at"`
	UpdatedAt        time.Time  `gorm:"column:updated_at" json:"updated_at"`
}

func (PublishTask) TableName() string { return "station_group_publish_tasks" }

func (t *PublishTask) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &t.SeqNo, t.TenantID, seqno.EntityStationGroupPublishTasks)
}

// PublishItem 是一个确定目标子站的可恢复状态机。
type PublishItem struct {
	ID                 int64      `gorm:"primaryKey" json:"id"`
	TaskID             int64      `gorm:"column:task_id;not null" json:"task_id"`
	TenantID           int64      `gorm:"column:tenant_id;not null" json:"tenant_id"`
	AccountID          int64      `gorm:"column:account_id;not null" json:"account_id"`
	LocalSubsiteID     uint64     `gorm:"column:local_subsite_id;not null" json:"local_subsite_id"`
	RemoteSubsiteID    uint64     `gorm:"column:remote_subsite_id;not null" json:"remote_subsite_id"`
	SubsiteURL         string     `gorm:"column:subsite_url;size:255;not null;default:''" json:"subsite_url"`
	RegionName         string     `gorm:"column:region_name;size:80;not null;default:''" json:"region_name"`
	Position           int        `gorm:"column:position;not null;default:0" json:"position"`
	Status             string     `gorm:"column:status;size:20;not null;default:'pending'" json:"status"`
	Stage              string     `gorm:"column:stage;size:20;not null;default:'validate'" json:"stage"`
	GenerationAttempts int        `gorm:"column:generation_attempts;not null;default:0" json:"generation_attempts"`
	PublishAttempts    int        `gorm:"column:publish_attempts;not null;default:0" json:"publish_attempts"`
	NextRetryAt        *time.Time `gorm:"column:next_retry_at" json:"next_retry_at,omitempty"`
	LeaseOwner         string     `gorm:"column:lease_owner;size:80;not null;default:''" json:"-"`
	LeaseUntil         *time.Time `gorm:"column:lease_until" json:"-"`
	BillRefID          int64      `gorm:"column:bill_ref_id;not null;default:0" json:"-"`
	ArticleID          int64      `gorm:"column:article_id;not null;default:0" json:"article_id,omitempty"`
	AttemptedSegments  int        `gorm:"column:attempted_segments;not null;default:0" json:"-"`
	BilledSegments     int        `gorm:"column:billed_segments;not null;default:0" json:"-"`
	SourceRef          string     `gorm:"column:source_ref;size:150;not null" json:"-"`
	RemotePageID       uint64     `gorm:"column:remote_page_id;not null;default:0" json:"remote_page_id,omitempty"`
	RemoteURLPath      string     `gorm:"column:remote_url_path;size:255;not null;default:''" json:"remote_url_path,omitempty"`
	RemotePageURL      string     `gorm:"column:remote_page_url;size:500;not null;default:''" json:"remote_page_url,omitempty"`
	RenderStatus       string     `gorm:"column:render_status;size:30;not null;default:''" json:"render_status,omitempty"`
	LastErrorCode      string     `gorm:"column:last_error_code;size:60;not null;default:''" json:"error_code,omitempty"`
	LastError          string     `gorm:"column:last_error;size:1000;not null;default:''" json:"error,omitempty"`
	StartedAt          *time.Time `gorm:"column:started_at" json:"started_at,omitempty"`
	FinishedAt         *time.Time `gorm:"column:finished_at" json:"finished_at,omitempty"`
	CreatedAt          time.Time  `gorm:"column:created_at" json:"created_at"`
	UpdatedAt          time.Time  `gorm:"column:updated_at" json:"updated_at"`
}

func (PublishItem) TableName() string { return "station_group_publish_items" }

type dispatchCursor struct {
	TenantID  int64     `gorm:"column:tenant_id;primaryKey"`
	Cursor    uint64    `gorm:"column:cursor;not null;default:0"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (dispatchCursor) TableName() string { return "station_group_dispatch_cursors" }

// CreatePublishTaskInput 是经过 handler 初步解析、仍会在事务内重新校验的数据。
type CreatePublishTaskInput struct {
	TenantID         int64    `json:"tenant_id"`
	IdempotencyKey   string   `json:"-"`
	AccountID        int64    `json:"account_id,omitempty"`
	SubsiteIDs       []uint64 `json:"subsite_ids"`
	Strategy         string   `json:"strategy"`
	PromptTemplateID int64    `json:"prompt_template_id"`
	Keyword          string   `json:"keyword"`
	Title            string   `json:"title"`
	WordCountRange   string   `json:"word_count_range"`
	CreatedBy        int64    `json:"-"`
}

func normalizeCreateInput(in *CreatePublishTaskInput) error {
	if in == nil || in.TenantID <= 0 {
		return errors.New("tenant_id 必填")
	}
	in.IdempotencyKey = strings.TrimSpace(in.IdempotencyKey)
	if in.IdempotencyKey == "" || len(in.IdempotencyKey) > 120 {
		return errors.New("Idempotency-Key 必填且不能超过120字节")
	}
	in.Keyword = strings.TrimSpace(in.Keyword)
	in.Title = strings.TrimSpace(in.Title)
	in.WordCountRange = strings.TrimSpace(in.WordCountRange)
	if in.Keyword == "" || len(in.SubsiteIDs) == 0 {
		return errors.New("subsite_ids / keyword 必填")
	}
	if in.Strategy == "" {
		in.Strategy = PublishStrategyEach
	}
	switch in.Strategy {
	case PublishStrategyEach, PublishStrategyRandom, PublishStrategyRoundRobin:
	default:
		return errors.New("strategy 仅支持 each/random/round_robin")
	}
	seen := make(map[uint64]struct{}, len(in.SubsiteIDs))
	for _, id := range in.SubsiteIDs {
		if id == 0 {
			return errors.New("subsite_ids 包含无效ID")
		}
		if _, ok := seen[id]; ok {
			return errors.New("subsite_ids 不能重复")
		}
		seen[id] = struct{}{}
	}
	sort.Slice(in.SubsiteIDs, func(i, j int) bool { return in.SubsiteIDs[i] < in.SubsiteIDs[j] })
	return nil
}

func requestHash(in CreatePublishTaskInput) (string, string, error) {
	copyIn := in
	copyIn.IdempotencyKey = ""
	copyIn.CreatedBy = 0
	raw, err := json.Marshal(copyIn)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), string(raw), nil
}

// CreatePublishTask 精确校验目标并在单事务内创建父任务、目标项和 round-robin 游标。
func (s *Service) CreatePublishTask(in CreatePublishTaskInput) (*PublishTask, bool, error) {
	if err := normalizeCreateInput(&in); err != nil {
		return nil, false, err
	}
	hash, snapshot, err := requestHash(in)
	if err != nil {
		return nil, false, err
	}
	var existing PublishTask
	if err := s.db.Where("tenant_id = ? AND idempotency_key = ?", in.TenantID, in.IdempotencyKey).First(&existing).Error; err == nil {
		if existing.RequestHash != hash {
			return nil, false, ErrIdempotencyConflict
		}
		return &existing, true, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}

	var created PublishTask
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var subs []TenantSubsite
		q := tx.Model(&TenantSubsite{}).
			Joins("JOIN tenant_station_group AS tsg ON tsg.tenant_id = tenant_station_subsites.tenant_id AND tsg.account_id = tenant_station_subsites.account_id AND tsg.status = 1 AND tsg.sync_status = ?", AssignActive).
			Joins("JOIN station_group_accounts AS sga ON sga.id = tenant_station_subsites.account_id AND sga.status = 1 AND sga.deleted_at IS NULL").
			Where("tenant_station_subsites.tenant_id = ? AND tenant_station_subsites.status = 1 AND tenant_station_subsites.id IN ?", in.TenantID, in.SubsiteIDs).
			Order("tenant_station_subsites.id ASC")
		if in.AccountID > 0 {
			q = q.Where("tenant_station_subsites.account_id = ?", in.AccountID)
		}
		if err := q.Find(&subs).Error; err != nil {
			return err
		}
		if len(subs) != len(in.SubsiteIDs) {
			return errors.New("子站ID包含停用、跨企业或账号不匹配项")
		}
		accountIDs := make([]int64, 0, len(subs))
		seenAccounts := make(map[int64]struct{})
		for _, sub := range subs {
			if _, ok := seenAccounts[sub.AccountID]; !ok {
				seenAccounts[sub.AccountID] = struct{}{}
				accountIDs = append(accountIDs, sub.AccountID)
			}
		}
		var activeCount int64
		if err := tx.Model(&TenantAssign{}).
			Where("tenant_id = ? AND account_id IN ? AND status = 1 AND sync_status = ?", in.TenantID, accountIDs, AssignActive).Count(&activeCount).Error; err != nil {
			return err
		}
		if activeCount != int64(len(accountIDs)) {
			return errors.New("部分站群账号分配已停用")
		}
		if err := tx.Model(&Account{}).
			Where("id IN ? AND status = 1", accountIDs).Count(&activeCount).Error; err != nil {
			return err
		}
		if activeCount != int64(len(accountIDs)) {
			return errors.New("部分站群账号已停用")
		}

		targets, err := selectPublishTargetsTx(tx, in.TenantID, subs, in.Strategy, hash)
		if err != nil {
			return err
		}
		if s.pricing != nil {
			perArticle := generation.EstimatedBillingUnitsForWordRange(in.WordCountRange)
			if err := s.pricing.EnsureCreditEnough(in.TenantID, pricing.ActionArticle, int64(perArticle)*int64(len(targets))); err != nil {
				return err
			}
		}
		created = PublishTask{
			TenantID: in.TenantID, IdempotencyKey: in.IdempotencyKey, RequestHash: hash,
			RequestSnapshot: snapshot, Strategy: in.Strategy, PromptTemplateID: in.PromptTemplateID,
			Keyword: in.Keyword, Title: in.Title, WordCountRange: in.WordCountRange,
			CreatedBy: in.CreatedBy, TotalCount: len(targets), Status: TaskStatusPending,
		}
		if err := tx.Create(&created).Error; err != nil {
			if isDuplicateKey(err) {
				var row PublishTask
				if e := tx.Where("tenant_id = ? AND idempotency_key = ?", in.TenantID, in.IdempotencyKey).First(&row).Error; e == nil && row.RequestHash == hash {
					created = row
					return nil
				}
				return ErrIdempotencyConflict
			}
			return err
		}
		items := make([]PublishItem, 0, len(targets))
		for i, sub := range targets {
			items = append(items, PublishItem{
				TaskID: created.ID, TenantID: in.TenantID, AccountID: sub.AccountID,
				LocalSubsiteID: sub.ID, RemoteSubsiteID: sub.RemoteSubsiteID,
				SubsiteURL: sub.SubsiteURL, RegionName: sub.RegionName, Position: i + 1,
				Status: ItemStatusPending, Stage: StageValidate,
				SourceRef: fmt.Sprintf("station-task:%d:item:%d", created.ID, sub.ID),
			})
		}
		return tx.Create(&items).Error
	})
	if err != nil {
		return nil, false, err
	}
	return &created, false, nil
}

func selectPublishTargetsTx(tx *gorm.DB, tenantID int64, subs []TenantSubsite, strategy, hash string) ([]TenantSubsite, error) {
	if len(subs) <= 1 || strategy == PublishStrategyEach {
		return subs, nil
	}
	switch strategy {
	case PublishStrategyRandom:
		hashBytes, _ := hex.DecodeString(hash[:16])
		var n uint64
		for _, b := range hashBytes {
			n = n<<8 | uint64(b)
		}
		return []TenantSubsite{subs[n%uint64(len(subs))]}, nil
	case PublishStrategyRoundRobin:
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&dispatchCursor{TenantID: tenantID}).Error; err != nil {
			return nil, err
		}
		var cur dispatchCursor
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", tenantID).First(&cur).Error; err != nil {
			return nil, err
		}
		idx := cur.Cursor % uint64(len(subs))
		if err := tx.Model(&dispatchCursor{}).Where("tenant_id = ?", tenantID).Update("cursor", cur.Cursor+1).Error; err != nil {
			return nil, err
		}
		return []TenantSubsite{subs[idx]}, nil
	default:
		return nil, errors.New("strategy 仅支持 each/random/round_robin")
	}
}

func isDuplicateKey(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "duplicate")
}

type PublishTaskListOpts struct {
	TenantID int64
	Status   string
	Page     int
	PageSize int
}

func (s *Service) ListPublishTasks(opts PublishTaskListOpts) ([]PublishTask, int64, error) {
	if opts.TenantID <= 0 {
		return nil, 0, errors.New("tenant_id 必填")
	}
	if opts.Page < 1 {
		opts.Page = 1
	}
	if opts.PageSize < 1 || opts.PageSize > 100 {
		opts.PageSize = 20
	}
	q := s.db.Model(&PublishTask{}).Where("tenant_id = ?", opts.TenantID)
	if opts.Status != "" {
		q = q.Where("status = ?", opts.Status)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []PublishTask
	err := q.Order("id DESC").Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}

func (s *Service) GetPublishTask(tenantID, taskID int64, page, pageSize int) (*PublishTask, []PublishItem, int64, error) {
	var task PublishTask
	if err := s.db.Where("tenant_id = ? AND id = ?", tenantID, taskID).First(&task).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, 0, ErrTaskNotFound
		}
		return nil, nil, 0, err
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	q := s.db.Model(&PublishItem{}).Where("tenant_id = ? AND task_id = ?", tenantID, taskID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, nil, 0, err
	}
	var items []PublishItem
	if err := q.Order("position ASC, id ASC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, nil, 0, err
	}
	return &task, items, total, nil
}

func (s *Service) CancelPublishTask(tenantID, taskID int64) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		var task PublishTask
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND id = ?", tenantID, taskID).First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTaskNotFound
			}
			return err
		}
		if isTaskTerminal(task.Status) {
			return nil
		}
		now := time.Now()
		if err := tx.Model(&PublishTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"cancel_requested": true, "status": TaskStatusCanceling,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&PublishItem{}).
			Where("task_id = ? AND status IN ?", task.ID, []string{ItemStatusPending, ItemStatusRetry}).
			Updates(map[string]any{"status": ItemStatusCanceled, "finished_at": now, "next_retry_at": nil}).Error; err != nil {
			return err
		}
		return refreshTaskTx(tx, task.ID)
	})
}

func (s *Service) RetryPublishTask(tenantID, taskID int64) error {
	return s.retryPublishItems(tenantID, taskID, 0)
}

func (s *Service) RetryPublishItem(tenantID, taskID, itemID int64) error {
	return s.retryPublishItems(tenantID, taskID, itemID)
}

func (s *Service) retryPublishItems(tenantID, taskID, itemID int64) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		var task PublishTask
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ? AND id = ?", tenantID, taskID).First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTaskNotFound
			}
			return err
		}
		q := tx.Model(&PublishItem{}).Where("tenant_id = ? AND task_id = ? AND status = ?", tenantID, taskID, ItemStatusFailed)
		if itemID > 0 {
			q = q.Where("id = ?", itemID)
		}
		if s.pricing != nil {
			var billable int64
			billableQ := tx.Model(&PublishItem{}).Where("tenant_id = ? AND task_id = ? AND status = ? AND stage <> ?", tenantID, taskID, ItemStatusFailed, StageIngest)
			if itemID > 0 {
				billableQ = billableQ.Where("id = ?", itemID)
			}
			if err := billableQ.Count(&billable).Error; err != nil {
				return err
			}
			if billable > 0 {
				perArticle := generation.EstimatedBillingUnitsForWordRange(task.WordCountRange)
				if err := s.pricing.EnsureCreditEnough(tenantID, pricing.ActionArticle, int64(perArticle)*billable); err != nil {
					return err
				}
			}
		}
		res := q.Updates(map[string]any{
			"status": ItemStatusRetry, "next_retry_at": time.Now(), "lease_owner": "", "lease_until": nil,
			"last_error_code": "", "last_error": "", "finished_at": nil,
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			if itemID > 0 {
				var n int64
				if err := tx.Model(&PublishItem{}).Where("tenant_id = ? AND task_id = ? AND id = ?", tenantID, taskID, itemID).Count(&n).Error; err != nil {
					return err
				}
				if n == 0 {
					return ErrItemNotFound
				}
			}
			return ErrTaskNotRetryable
		}
		return tx.Model(&PublishTask{}).Where("id = ?", taskID).Updates(map[string]any{
			"status": TaskStatusPending, "cancel_requested": false, "finished_at": nil,
		}).Error
	})
}

func isTaskTerminal(status string) bool {
	switch status {
	case TaskStatusSucceeded, TaskStatusPartialFailed, TaskStatusFailed, TaskStatusCanceled:
		return true
	default:
		return false
	}
}

func refreshTaskTx(tx *gorm.DB, taskID int64) error {
	var task PublishTask
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", taskID).First(&task).Error; err != nil {
		return err
	}
	var counts []struct {
		Status string
		Count  int
	}
	if err := tx.Model(&PublishItem{}).Select("status, COUNT(*) AS count").Where("task_id = ?", taskID).Group("status").Scan(&counts).Error; err != nil {
		return err
	}
	var running, pending, success, failed, canceled int
	for _, c := range counts {
		switch c.Status {
		case ItemStatusSucceeded:
			success += c.Count
		case ItemStatusFailed:
			failed += c.Count
		case ItemStatusCanceled:
			canceled += c.Count
		case ItemStatusRunning:
			running += c.Count
		case ItemStatusPending, ItemStatusRetry:
			pending += c.Count
		}
	}
	status := TaskStatusRunning
	var finishedAt any
	if pending+running == 0 {
		finishedAt = time.Now()
		switch {
		case success == task.TotalCount:
			status = TaskStatusSucceeded
		case canceled == task.TotalCount:
			status = TaskStatusCanceled
		case success > 0:
			status = TaskStatusPartialFailed
		default:
			status = TaskStatusFailed
		}
	} else if task.CancelRequested {
		status = TaskStatusCanceling
	}
	updates := map[string]any{
		"success_count": success, "failed_count": failed, "canceled_count": canceled, "status": status,
	}
	if finishedAt != nil {
		updates["finished_at"] = finishedAt
	}
	return tx.Model(&PublishTask{}).Where("id = ?", taskID).Updates(updates).Error
}

// PublishStats 是企业真实任务进度聚合，不暴露账号密钥或生成技术细节。
type PublishStats struct {
	TotalTasks     int64 `json:"total_tasks"`
	ActiveTasks    int64 `json:"active_tasks"`
	SucceededTasks int64 `json:"succeeded_tasks"`
	FailedTasks    int64 `json:"failed_tasks"`
	PendingItems   int64 `json:"pending_items"`
	RunningItems   int64 `json:"running_items"`
	SucceededItems int64 `json:"succeeded_items"`
	FailedItems    int64 `json:"failed_items"`
}

func (s *Service) PublishStats(tenantID int64) (PublishStats, error) {
	var out PublishStats
	q := s.db.Model(&PublishTask{}).Where("tenant_id = ?", tenantID)
	if err := q.Count(&out.TotalTasks).Error; err != nil {
		return out, err
	}
	if err := s.db.Model(&PublishTask{}).Where("tenant_id = ? AND status IN ?", tenantID,
		[]string{TaskStatusPending, TaskStatusRunning, TaskStatusCanceling}).Count(&out.ActiveTasks).Error; err != nil {
		return out, err
	}
	if err := s.db.Model(&PublishTask{}).Where("tenant_id = ? AND status = ?", tenantID, TaskStatusSucceeded).Count(&out.SucceededTasks).Error; err != nil {
		return out, err
	}
	if err := s.db.Model(&PublishTask{}).Where("tenant_id = ? AND status IN ?", tenantID,
		[]string{TaskStatusFailed, TaskStatusPartialFailed}).Count(&out.FailedTasks).Error; err != nil {
		return out, err
	}
	var rows []struct {
		Status string
		Count  int64
	}
	if err := s.db.Model(&PublishItem{}).Select("status, COUNT(*) AS count").Where("tenant_id = ?", tenantID).Group("status").Scan(&rows).Error; err != nil {
		return out, err
	}
	for _, row := range rows {
		switch row.Status {
		case ItemStatusPending, ItemStatusRetry:
			out.PendingItems += row.Count
		case ItemStatusRunning:
			out.RunningItems += row.Count
		case ItemStatusSucceeded:
			out.SucceededItems += row.Count
		case ItemStatusFailed:
			out.FailedItems += row.Count
		}
	}
	return out, nil
}

// RecoverArticleByItem 供 worker 在 item 回写前崩溃后按唯一关联恢复已有文章。
func (s *Service) RecoverArticleByItem(tenantID, itemID int64) (*article.Article, error) {
	var row article.Article
	if err := s.db.Where("tenant_id = ? AND station_group_item_id = ?", tenantID, itemID).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &row, nil
}

// ChargeItemOnce 先查有效扣费再执行扣费；item 单租约 + stage CAS 让中心模式不会重复进入本方法。
func (s *Service) ChargeItemOnce(item *PublishItem, task *PublishTask, pricingSvc *pricing.Service) error {
	if item == nil || task == nil || pricingSvc == nil {
		return errors.New("计费依赖未就绪")
	}
	for i := 0; i < item.BilledSegments; i++ {
		refID := item.BillRefID + int64(i)
		active, err := pricingSvc.HasActiveCharge("article", refID)
		if err != nil {
			return err
		}
		if active {
			continue
		}
		if err := pricingSvc.ChargeCreditConsumeOnce(task.TenantID, pricing.ActionArticle, "article", refID, task.CreatedBy); err != nil {
			return err
		}
	}
	return nil
}
