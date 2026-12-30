package imagejob

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// ErrNotFound 资源不存在,handler 用它区分 404。
var ErrNotFound = errors.New("imagejob: not found")

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// Create 落库。job.ID 会被 GORM 回填。
func (r *Repository) Create(ctx context.Context, j *Job) error {
	return r.db.WithContext(ctx).Create(j).Error
}

// Get 按 tenant + id 查。强制租户隔离。
func (r *Repository) Get(ctx context.Context, tenantID, id int64) (*Job, error) {
	var j Job
	err := r.db.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", id, tenantID).
		First(&j).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

// Patch 部分字段更新,避免 zero-value 覆盖未传字段。
func (r *Repository) Patch(ctx context.Context, id int64, patch map[string]any) error {
	if len(patch) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Model(&Job{}).
		Where("id = ?", id).
		Updates(patch).Error
}

// PatchActive applies a transition only while the job is pending/running.
// It prevents a late worker response from overwriting a concurrent cancel.
func (r *Repository) PatchActive(ctx context.Context, id int64, patch map[string]any) (bool, error) {
	if len(patch) == 0 {
		return false, nil
	}
	res := r.db.WithContext(ctx).Model(&Job{}).
		Where("id = ? AND status IN ?", id, []string{
			string(StatusPending), string(StatusRunning), string(StatusFinalizing),
		}).
		Updates(patch)
	return res.RowsAffected > 0, res.Error
}

// BeginFinalizing atomically wins the race with Cancel before the worker writes
// a generated image into the media library or article. Once claimed, the short
// final write must finish as succeeded/failed and can no longer be cancelled.
func (r *Repository) BeginFinalizing(ctx context.Context, id int64) (bool, error) {
	res := r.db.WithContext(ctx).Model(&Job{}).
		Where("id = ? AND status IN ?", id, []string{string(StatusPending), string(StatusRunning)}).
		Updates(map[string]any{"status": string(StatusFinalizing), "progress": 95})
	return res.RowsAffected > 0, res.Error
}

func (r *Repository) Cancel(ctx context.Context, tenantID, id int64) (bool, error) {
	now := time.Now()
	res := r.db.WithContext(ctx).Model(&Job{}).
		Where("id = ? AND tenant_id = ? AND status IN ?", id, tenantID,
			[]string{string(StatusPending), string(StatusRunning)}).
		Updates(map[string]any{
			"status":        string(StatusCancelled),
			"error_message": "任务已取消",
			"completed_at":  now,
		})
	return res.RowsAffected > 0, res.Error
}

// ListOpts 列表过滤器。
//
// FindRunning 用于前端"回到页面恢复进行中任务":传 Scene+RelatedID+Status=running,
// Limit=1 就能拿到那条挂着的任务继续轮询。
type ListOpts struct {
	TenantID  int64
	Scene     string
	RelatedID int64
	Status    string
	Limit     int
	Offset    int
}

// List 按过滤条件分页拉取。按 created_at desc。
func (r *Repository) List(ctx context.Context, opts ListOpts) ([]*Job, int64, error) {
	q := r.db.WithContext(ctx).Model(&Job{}).Where("tenant_id = ?", opts.TenantID)
	if opts.Scene != "" {
		q = q.Where("scene = ?", opts.Scene)
	}
	if opts.RelatedID > 0 {
		q = q.Where("related_id = ?", opts.RelatedID)
	}
	if opts.Status != "" {
		if opts.Status == string(StatusRunning) {
			q = q.Where("status IN ?", []string{string(StatusRunning), string(StatusFinalizing)})
		} else {
			q = q.Where("status = ?", opts.Status)
		}
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	limit := opts.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var rows []*Job
	err := q.Order("created_at DESC").
		Limit(limit).
		Offset(opts.Offset).
		Find(&rows).Error
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// CountUnfinishedArticleImages 统计某文章还在进行(pending/running)的封面/插图生图任务数。
// 发布硬门禁用:>0 表示配图尚未生成完,不应允许发布。强制租户隔离。
func (r *Repository) CountUnfinishedArticleImages(ctx context.Context, tenantID, articleID int64) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&Job{}).
		Where("tenant_id = ? AND related_id = ? AND scene IN ? AND status IN ?",
			tenantID, articleID,
			[]string{string(SceneArticleCover), string(SceneArticleInline)},
			[]string{string(StatusPending), string(StatusRunning), string(StatusFinalizing)}).
		Count(&n).Error
	return n, err
}

// CountUnfinishedArticleImagesBatch 批量统计多篇文章各自在进行的封面/插图任务数(related_id → count)。
// 返回 map 不含的 id 表示该文章无在进行任务(=就绪)。强制租户隔离。
func (r *Repository) CountUnfinishedArticleImagesBatch(ctx context.Context, tenantID int64, articleIDs []int64) (map[int64]int64, error) {
	out := map[int64]int64{}
	if len(articleIDs) == 0 {
		return out, nil
	}
	type row struct {
		RelatedID int64
		Cnt       int64
	}
	var rows []row
	err := r.db.WithContext(ctx).Model(&Job{}).
		Select("related_id, COUNT(*) as cnt").
		Where("tenant_id = ? AND related_id IN ? AND scene IN ? AND status IN ?",
			tenantID, articleIDs,
			[]string{string(SceneArticleCover), string(SceneArticleInline)},
			[]string{string(StatusPending), string(StatusRunning), string(StatusFinalizing)}).
		Group("related_id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r2 := range rows {
		out[r2.RelatedID] = r2.Cnt
	}
	return out, nil
}

// ArticleImageState 单篇文章的配图任务统计(R2 可见状态 + 失败感知用)。
type ArticleImageState struct {
	Pending int `json:"pending"` // 在进行(pending/running)的封面/插图任务数;>0=生成中(硬不可发)
	Failed  int `json:"failed"`  // 失败(failed)的封面/插图任务数;>0=正文仍成功，可发布或补图
	Total   int `json:"total"`   // 该文章封面/插图任务总数;0=本无配图任务(无需门禁)
}

type articleImageStateRow struct {
	RelatedID int64
	Status    string
	Cnt       int
}

func foldArticleImageStates(rows []articleImageStateRow) map[int64]ArticleImageState {
	out := make(map[int64]ArticleImageState, len(rows))
	for _, row := range rows {
		state := out[row.RelatedID]
		state.Total += row.Cnt
		switch Status(row.Status) {
		case StatusPending, StatusRunning, StatusFinalizing:
			state.Pending += row.Cnt
		case StatusFailed, StatusCancelled:
			state.Failed += row.Cnt
		}
		out[row.RelatedID] = state
	}
	return out
}

// ArticleImageStatesBatch 批量统计多篇文章的配图任务状态(related_id → {pending,failed,total})。
// 比 CountUnfinishedArticleImagesBatch 多了 failed/total 维度,供前端展示「生成中/部分失败/就绪」可见状态。
// map 不含的 id 表示该文章无任何封面/插图任务(无配图,可正常发布)。强制租户隔离。
func (r *Repository) ArticleImageStatesBatch(ctx context.Context, tenantID int64, articleIDs []int64) (map[int64]ArticleImageState, error) {
	out := map[int64]ArticleImageState{}
	if len(articleIDs) == 0 {
		return out, nil
	}
	var rows []articleImageStateRow
	err := r.db.WithContext(ctx).Model(&Job{}).
		Select("related_id, status, COUNT(*) as cnt").
		Where("tenant_id = ? AND related_id IN ? AND scene IN ?",
			tenantID, articleIDs,
			[]string{string(SceneArticleCover), string(SceneArticleInline)}).
		Group("related_id, status").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for relatedID, state := range foldArticleImageStates(rows) {
		out[relatedID] = state
	}
	return out, nil
}

// FindZombies 拉取"长时间未推进"的 running/pending 任务。
//
// 触发时机:服务启动时(进程上次崩溃留下的死任务)。
// staleAfter 建议 15 分钟,大于 imagegen 默认 10 分钟轮询上限 + 一点缓冲。
func (r *Repository) FindZombies(ctx context.Context, staleAfter time.Duration) ([]*Job, error) {
	cutoff := time.Now().Add(-staleAfter)
	var rows []*Job
	err := r.db.WithContext(ctx).
		Where("status IN ? AND updated_at < ?", []string{
			string(StatusPending), string(StatusRunning), string(StatusFinalizing),
		}, cutoff).
		Find(&rows).Error
	return rows, err
}
