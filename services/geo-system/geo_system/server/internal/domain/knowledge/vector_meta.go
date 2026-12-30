// vector_meta.go 维度护栏 + 异步重建任务。
//
// 背景:chromem-go 的 collection 在首条向量写入时锁定维度。
// 后续不同维度的向量写入会报错,而错误信息对运营不友好(往往是中断的 50%
// 写一半才暴露)。这里把检测前置到 embed 之前:
//
//   - 第一次 embed 成功后,把 (tenant, provider_base, model, dim) 写表;
//   - 后续 embed 前比对当前 provider/model 与 dim,若任一不一致,直接 fail-fast 并
//     返回 ErrDimensionMismatch,提示运维触发"重建向量库"。
//
// 重建路径同时提供异步入口(StartRebuild / GetRebuildStatus):
// 同步走 HTTP 容易撞 nginx proxy_read_timeout(默认 60s),所以接口立即返回 job 状态,
// goroutine 后台跑,前端按 tenantID 轮询进度。
package knowledge

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// VectorMeta 单 tenant 的 embedding 元数据。
type VectorMeta struct {
	TenantID     int64     `gorm:"primaryKey" json:"tenant_id"`
	ProviderBase string    `gorm:"size:200;not null;default:''" json:"provider_base"`
	Model        string    `gorm:"size:100;not null;default:''" json:"model"`
	Dim          int       `gorm:"not null;default:0" json:"dim"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (VectorMeta) TableName() string { return "knowledge_vector_meta" }

// ErrDimensionMismatch 提示运维:provider/model 改了但向量库还是老维度。
var ErrDimensionMismatch = errors.New("embedding dimension mismatch with existing knowledge vectors; please rebuild this tenant's vector store")

// assertVectorDim 维度护栏。
//
// 行为:
//   - 老租户没有元数据 → 首次写入 (provider, model, dim),放行
//   - 已有元数据且 (provider+model+dim) 全一致 → 放行
//   - 已有元数据但维度不一致 → 返回 ErrDimensionMismatch,调用方应 fail-fast
//   - 已有元数据维度一致但 provider/model 改了 → 视为"同一模型族换 base URL" 允许,
//     同步更新元数据(SiliconFlow / 镜像源切换是合理场景)
func (s *Service) assertVectorDim(tenantID int64, providerBase, model string, dim int) error {
	if dim <= 0 {
		return errors.New("embedding dim must be > 0")
	}
	meta, err := s.loadVectorMeta(tenantID)
	if err != nil {
		return fmt.Errorf("load vector meta: %w", err)
	}
	if meta == nil {
		return s.upsertVectorMeta(tenantID, providerBase, model, dim)
	}
	if meta.Dim != 0 && meta.Dim != dim {
		s.log.Error("knowledge.embed: dimension mismatch with existing vectors",
			zap.Int64("tenant_id", tenantID),
			zap.Int("existing_dim", meta.Dim),
			zap.Int("new_dim", dim),
			zap.String("existing_model", meta.Model),
			zap.String("new_model", model))
		return ErrDimensionMismatch
	}
	// 同维度但 provider/model 变化:同步元数据。
	if meta.ProviderBase != providerBase || meta.Model != model || meta.Dim == 0 {
		return s.upsertVectorMeta(tenantID, providerBase, model, dim)
	}
	return nil
}

// loadVectorMeta 读当前 tenant 的元数据。
// 不存在视为"首次,允许任意维度"。
func (s *Service) loadVectorMeta(tenantID int64) (*VectorMeta, error) {
	var m VectorMeta
	err := s.db.Where("tenant_id = ?", tenantID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// upsertVectorMeta 写入/更新 tenant 元数据(upsert)。
func (s *Service) upsertVectorMeta(tenantID int64, providerBase, model string, dim int) error {
	row := VectorMeta{
		TenantID:     tenantID,
		ProviderBase: providerBase,
		Model:        model,
		Dim:          dim,
		UpdatedAt:    time.Now(),
	}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"provider_base", "model", "dim", "updated_at"}),
	}).Create(&row).Error
}

// ResetVectorStore 重置该租户的向量库:删除 chromem collection + 清 chunks 表 +
// 把所有 item 标 pending 等运维触发重新 embed。
//
// 留作未来"运维 endpoint"使用,本文件先提供方法,handler 接入再单独加。
func (s *Service) ResetVectorStore(ctx context.Context, tenantID int64) error {
	if tenantID <= 0 {
		return errors.New("tenant_id required")
	}
	if err := s.vec.DeleteCollection(tenantID); err != nil {
		s.log.Warn("knowledge.reset: delete collection failed (continuing)",
			zap.Int64("tenant_id", tenantID), zap.Error(err))
	}
	if err := s.scoped(tenantID).Where("1=1").Delete(&ChunkRow{}).Error; err != nil {
		return fmt.Errorf("delete chunks: %w", err)
	}
	if err := s.scoped(tenantID).Model(&Item{}).Where("1=1").Updates(map[string]any{
		"embedding_status": StatusPending,
		"chunk_count":      0,
		"embedding_error":  "",
		"embedded_at":      nil,
		"updated_at":       time.Now(),
	}).Error; err != nil {
		return fmt.Errorf("reset items status: %w", err)
	}
	if err := s.db.Where("tenant_id = ?", tenantID).Delete(&VectorMeta{}).Error; err != nil {
		return fmt.Errorf("delete vector meta: %w", err)
	}
	_ = ctx
	return nil
}

// RebuildJobStatus 任务生命周期状态。
type RebuildJobStatus string

const (
	RebuildStatusRunning RebuildJobStatus = "running"
	RebuildStatusDone    RebuildJobStatus = "done"
	RebuildStatusFailed  RebuildJobStatus = "failed" // 任务级失败(如 Reset 阶段挂掉);单条 item 失败仍归 done
)

// RebuildJob 单租户重建任务实时状态(进程内,不可复制——含 mu)。
//
// 字段读写都要持 mu;对外只暴露 RebuildJobSnapshot(不含 mu)。
// 任务完成后留在 sync.Map 里,1 小时后下次启动新任务时自然顶掉,避免内存膨胀。
type RebuildJob struct {
	tenantID   int64
	status     RebuildJobStatus
	total      int
	rebuilt    int
	skipped    int
	processed  int
	failed     []RebuildFailedItem
	errMsg     string
	startedAt  time.Time
	finishedAt *time.Time

	mu sync.Mutex
}

// RebuildJobSnapshot 任务状态的可外发拷贝(纯值类型,前端轮询返回这个)。
type RebuildJobSnapshot struct {
	TenantID   int64               `json:"tenant_id"`
	Status     RebuildJobStatus    `json:"status"`
	Total      int                 `json:"total"`
	Rebuilt    int                 `json:"rebuilt"`
	Skipped    int                 `json:"skipped"`
	Processed  int                 `json:"processed"` // = rebuilt + skipped + len(failed)
	Failed     []RebuildFailedItem `json:"failed"`
	Error      string              `json:"error,omitempty"`
	StartedAt  time.Time           `json:"started_at"`
	FinishedAt *time.Time          `json:"finished_at,omitempty"`
}

// snapshot 返回任务状态的可外发拷贝。
func (j *RebuildJob) snapshot() RebuildJobSnapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	cp := RebuildJobSnapshot{
		TenantID:   j.tenantID,
		Status:     j.status,
		Total:      j.total,
		Rebuilt:    j.rebuilt,
		Skipped:    j.skipped,
		Processed:  j.processed,
		Error:      j.errMsg,
		StartedAt:  j.startedAt,
		FinishedAt: j.finishedAt,
	}
	if len(j.failed) > 0 {
		cp.Failed = append([]RebuildFailedItem(nil), j.failed...)
	}
	return cp
}

// RebuildFailedItem 单条 item 重建失败的详情。
type RebuildFailedItem struct {
	ItemID int64  `json:"item_id"`
	Title  string `json:"title"`
	Error  string `json:"error"`
}

// rebuildJobs 按 tenantID 跟踪重建任务状态。
//
// 进程内内存,server 重启会丢——但任务挂在 goroutine 里也会随之停,丢状态正好对应。
// 关注点是:对外接口能告诉前端"现在在跑"还是"已结束",前端无需把状态持久化。
//
// 并发约束:同一 tenant 不允许同时跑两个 Rebuild(数据会乱套)——StartRebuild 用
// CompareAndSwap-like 语义先尝试占位,占位失败立刻返回当前 running 任务的 snapshot。
var rebuildJobs sync.Map // map[int64]*RebuildJob

// StartRebuild 启动该租户的异步重建任务并立即返回 snapshot。
//
// 行为:
//   - 已有 running 任务 → 返回 (snapshot, ErrRebuildAlreadyRunning),前端继续轮询即可
//   - 旧任务已结束 → 在同一个 RebuildJob 对象上原子重置状态后启动新任务
//   - 第一次 → 注册新 job 到 sync.Map 后启动
//
// 并发安全:同一 tenant 的并发 StartRebuild 通过 sync.Map.LoadOrStore + job.mu
// 双重保护——首次永远只有一个 store 成功;复用旧 job 时通过 job.mu 把"检查状态"
// 和"转移状态"做成原子操作,杜绝并发启动多个 runRebuild。
//
// 异步路径用 context.Background():HTTP 请求一返回 ctx 就会被 cancel,但我们要让
// 后台任务跑完。日志在 service 上,失败会归档到 job.failed。
func (s *Service) StartRebuild(tenantID int64) (RebuildJobSnapshot, error) {
	if tenantID <= 0 {
		return RebuildJobSnapshot{}, errors.New("tenant_id required")
	}
	fresh := &RebuildJob{
		tenantID:  tenantID,
		status:    RebuildStatusRunning,
		startedAt: time.Now(),
	}
	actual, loaded := rebuildJobs.LoadOrStore(tenantID, fresh)
	job := actual.(*RebuildJob)
	if !loaded {
		// 首次,fresh 就是 store 进去的对象。直接启动。
		go s.runRebuild(tenantID, job)
		return job.snapshot(), nil
	}
	// 已存在 job(running 或结束)。复用对象 + job.mu 原子检查并转移状态。
	job.mu.Lock()
	if job.status == RebuildStatusRunning {
		// 已经在跑,拒绝二次启动。这里手写 snapshot 而不调 job.snapshot() 因为
		// 后者会再 Lock,会死锁。
		snap := RebuildJobSnapshot{
			TenantID:   job.tenantID,
			Status:     job.status,
			Total:      job.total,
			Rebuilt:    job.rebuilt,
			Skipped:    job.skipped,
			Processed:  job.processed,
			Error:      job.errMsg,
			StartedAt:  job.startedAt,
			FinishedAt: job.finishedAt,
		}
		if len(job.failed) > 0 {
			snap.Failed = append([]RebuildFailedItem(nil), job.failed...)
		}
		job.mu.Unlock()
		return snap, ErrRebuildAlreadyRunning
	}
	// 已结束,重置后复用同一对象。仍持锁,确保其它并发的 StartRebuild
	// 只能在我们释放锁后才能看到 Running 状态。
	job.status = RebuildStatusRunning
	job.total = 0
	job.rebuilt = 0
	job.skipped = 0
	job.processed = 0
	job.failed = nil
	job.errMsg = ""
	job.startedAt = time.Now()
	job.finishedAt = nil
	job.mu.Unlock()

	go s.runRebuild(tenantID, job)
	return job.snapshot(), nil
}

// ErrRebuildAlreadyRunning 已有重建任务在跑,handler 据此返回 409。
var ErrRebuildAlreadyRunning = errors.New("rebuild already running for this tenant")

// GetRebuildStatus 取该租户最近一次重建任务状态;不存在返回 nil。
func (s *Service) GetRebuildStatus(tenantID int64) *RebuildJobSnapshot {
	v, ok := rebuildJobs.Load(tenantID)
	if !ok {
		return nil
	}
	j := v.(*RebuildJob)
	snap := j.snapshot()
	return &snap
}

// runRebuild 后台 goroutine 实际跑的重建逻辑。
//
// 流程:list items → Reset → 逐条 embedAndPersist;
// 单条失败 continue + 记 Failed;整体 Reset 阶段失败标 job.Status=failed。
// ctx 用 background 不接 HTTP 取消信号——一旦开始就要跑完(中途 server 重启除外)。
func (s *Service) runRebuild(tenantID int64, job *RebuildJob) {
	ctx := context.Background()
	defer func() {
		// 兜底 panic:某条 item 嵌入触发 fastembed/onnxruntime panic 时,
		// 标记 job 失败而非让进程死。注:子 goroutine panic 我们抓不到,
		// 这里只能保住主 goroutine;subprocess backend 才是终极兜底。
		if r := recover(); r != nil {
			job.mu.Lock()
			job.status = RebuildStatusFailed
			job.errMsg = fmt.Sprintf("panic: %v", r)
			t := time.Now()
			job.finishedAt = &t
			job.mu.Unlock()
			s.log.Error("knowledge.rebuild: panic",
				zap.Int64("tenant_id", tenantID),
				zap.Any("recover", r))
		}
	}()

	var items []Item
	if err := s.scoped(tenantID).Order("id ASC").Find(&items).Error; err != nil {
		s.finishJobWithError(job, fmt.Errorf("list items: %w", err))
		return
	}
	job.mu.Lock()
	job.total = len(items)
	job.mu.Unlock()

	if err := s.ResetVectorStore(ctx, tenantID); err != nil {
		s.finishJobWithError(job, fmt.Errorf("reset: %w", err))
		return
	}

	for i := range items {
		it := items[i]
		if err := s.embedAndPersist(ctx, &it); err != nil {
			s.markFailed(it.ID, err)
			job.mu.Lock()
			job.failed = append(job.failed, RebuildFailedItem{
				ItemID: it.ID,
				Title:  it.Title,
				Error:  err.Error(),
			})
			job.processed++
			job.mu.Unlock()
			s.log.Warn("knowledge.rebuild: item embed failed",
				zap.Int64("tenant_id", tenantID),
				zap.Int64("item_id", it.ID),
				zap.Error(err))
			continue
		}
		var refreshed Item
		isSkipped := false
		if err := s.scoped(tenantID).First(&refreshed, it.ID).Error; err == nil {
			if refreshed.ChunkCount == 0 {
				isSkipped = true
			}
		}
		job.mu.Lock()
		if isSkipped {
			job.skipped++
		} else {
			job.rebuilt++
		}
		job.processed++
		job.mu.Unlock()
	}

	job.mu.Lock()
	job.status = RebuildStatusDone
	t := time.Now()
	job.finishedAt = &t
	totalSnapshot, rebuiltSnapshot, skippedSnapshot, failedLen :=
		job.total, job.rebuilt, job.skipped, len(job.failed)
	job.mu.Unlock()
	s.log.Info("knowledge.rebuild: done",
		zap.Int64("tenant_id", tenantID),
		zap.Int("total", totalSnapshot),
		zap.Int("rebuilt", rebuiltSnapshot),
		zap.Int("skipped", skippedSnapshot),
		zap.Int("failed", failedLen))
}

// finishJobWithError 任务级 fatal error 收尾(reset 失败等)。
func (s *Service) finishJobWithError(job *RebuildJob, err error) {
	job.mu.Lock()
	job.status = RebuildStatusFailed
	job.errMsg = err.Error()
	t := time.Now()
	job.finishedAt = &t
	tid := job.tenantID
	job.mu.Unlock()
	s.log.Error("knowledge.rebuild: fatal",
		zap.Int64("tenant_id", tid),
		zap.Error(err))
}
