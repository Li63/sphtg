// Package batchpublish 批量生成「自动发布」的出箱(outbox)与对账。
//
// 背景:批量生成是「异步逐篇产文章 + 异步逐张配图」。需求要求「某篇正文 + 它的全部配图都完成后,
// 自动把这篇投放到媒体广场」。文章与配图都是异步、完成时刻不定,故用出箱表 + 后台对账解耦:
//
//	生成 worker:文章入库 + 提交配图后 → CreateIntent 写一条 pending 出箱记录。
//	对账 loop  :周期扫 pending → 该文章所有 image_gen_jobs 进终态 → 调 meiti.Place 投放 → 标终态。
//
// 幂等:(batch_task_id, article_id) 唯一,每篇只投一次;进程崩溃重启后 pending 记录仍在,继续对账。
package batchpublish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/customsite"
	"github.com/yuanxujie/geo-system/internal/domain/meiti"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// Config batch_tasks.publish_config 的完整形态:媒体广场字段平铺(历史 JSON 兼容,
// 结构同 meiti.AutomationExtra)+ 可选自媒体通道(selfmedia.ChannelConfig)
// + 可选自定义站点通道(customsite.ChannelConfig,迁移 0169)。三通道可任意组合。
type Config struct {
	meiti.AutomationExtra
	Selfmedia                 *selfmedia.ChannelConfig  `json:"selfmedia,omitempty"`
	SelfmediaExecutionChannel string                    `json:"selfmedia_execution_channel,omitempty"`
	CustomSites               *customsite.ChannelConfig `json:"custom_sites,omitempty"`
}

// MediaSquareActive 媒体广场通道是否真开启(开关 + 至少选一个媒体)。
func (c *Config) MediaSquareActive() bool {
	return c != nil && c.Enabled && len(c.ResourceIDs) > 0
}

const (
	StatusPending = "pending" // 待该文章配图齐
	StatusPlacing = "placing" // 已认领、正在投放(防重启/并发重投:Place 已提交但 finalize 前崩溃会停在此态,不被 ReconcileOnce 重捞)
	StatusPlaced  = "placed"  // 已投放
	StatusSkipped = "skipped" // 认证未过 / 未配置 / 无资源,主动跳过(文章已生成,不算失败)
	StatusFailed  = "failed"  // 投放报错且超过重试上限
)

const (
	// reconcileInterval 对账周期。配图齐到投放的延迟上限约一个周期,45s 体验足够实时又不空转压库。
	reconcileInterval = 45 * time.Second
	// reconcileFirstDelay 启动后首跑延迟,给生成/配图一点时间,避免刚起就空扫。
	reconcileFirstDelay = 20 * time.Second
	// reconcileBatchSize 单次对账处理多少条 pending,限量避免一次抓太多压住投放上游。
	reconcileBatchSize = 50
	// imageWaitCap 配图最久等多久:超过仍未齐(配图卡死/僵尸)就兜底强发,宁可少图也别永远 pending。
	// imagejob worker 上限 12min + 僵尸回收 15min,30min 足够覆盖正常完成,只兜底真卡死。
	imageWaitCap = 30 * time.Minute
	// maxAttempts 投放报错的重试上限(对账每轮 +1);超过标 failed,不再无限刷上游。
	maxAttempts = 3
)

// Job 出箱记录(表 batch_publish_jobs)。
type Job struct {
	ID           int64      `gorm:"primaryKey" json:"id"`
	TenantID     int64      `gorm:"not null" json:"tenant_id"`
	BatchTaskID  int64      `gorm:"not null" json:"batch_task_id"`
	ArticleID    int64      `gorm:"not null" json:"article_id"`
	Status       string     `gorm:"size:20;not null;default:'pending'" json:"status"`
	Attempts     int        `gorm:"not null;default:0" json:"attempts"`
	ErrorMessage string     `gorm:"size:500;not null;default:''" json:"error_message"`
	PlacedAt     *time.Time `json:"placed_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

func (Job) TableName() string { return "batch_publish_jobs" }

// Service 批量自动发布域服务(出箱 + 对账 loop)。
type Service struct {
	db         *gorm.DB
	media      *meiti.Service      // 投放下单(内部含 certGuard:未认证企业返回 ErrCertUnverified)
	tenants    *tenant.Service     // 读 article_review_required 决定 AutoApprove
	selfmedia  *selfmedia.Service  // 自媒体通道:派发自有账号发布记录(免审免费,可 nil=通道不可用)
	customsite *customsite.Service // 自定义站点通道:派发客户自有网站发布记录(免审免费,可 nil=通道不可用)
	log        *zap.Logger

	// 微信公众号推送钩子(需求3):整批自动发布完成后推送运营关注者。app.go 注入 wechatmp.Service;nil=不推送。
	wechat WechatNotifier
	// batch_task_id → 已推送(进程内幂等:同批只推一次,避免并发 finalize 重复)。
	// 仅进程内有效:单实例部署(原生 geo-server-py.exe)下足够;若将来多实例,需改 batch_tasks 持久标志做跨实例幂等。
	// 只增不删,但 key 是「整批」粒度且仅 int64,年量级 MB,重启清零,可忽略。
	notifiedBatches sync.Map

	rootCtx context.Context
	cancel  context.CancelFunc
}

// WechatNotifier 整批自动发布完成的微信推送钩子(需求3)。由 app.go 注入 wechatmp.Service。
type WechatNotifier interface {
	NotifyBatchPublishDone(ctx context.Context, tenantID int64, total, success, failed int, listPath string)
}

// SetWechatNotifier 注入微信公众号推送钩子(需求3:整批发布完成推送运营关注者)。
func (s *Service) SetWechatNotifier(n WechatNotifier) { s.wechat = n }

// NewService 装配。media / tenants 任一为 nil 时对账 loop 不投放(只把 pending 标 skipped 或留存),
// 但 CreateIntent 仍可用(不丢意图,配齐依赖后重启即可补投)。
func NewService(db *gorm.DB, media *meiti.Service, tenants *tenant.Service, log *zap.Logger) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	rootCtx, cancel := context.WithCancel(context.Background())
	return &Service{db: db, media: media, tenants: tenants, log: log, rootCtx: rootCtx, cancel: cancel}
}

// SetSelfmedia 注入自媒体发文服务(app 装配顺序上 selfmedia 晚于本服务构造,故用 setter)。
func (s *Service) SetSelfmedia(sm *selfmedia.Service) { s.selfmedia = sm }

// SetCustomsite 注入自定义站点发布服务(可选通道;迁移 0169)。
func (s *Service) SetCustomsite(cs *customsite.Service) { s.customsite = cs }

// Summary 某批量任务的自动发布出箱汇总,供批量列表/详情展示发布进度。
type Summary struct {
	Total   int `json:"total"`   // 出箱总数(=已生成且开了自动发布的文章数)
	Pending int `json:"pending"` // 待配图齐 / 待投放
	Placed  int `json:"placed"`  // 已投放
	Skipped int `json:"skipped"` // 未认证/未配/取消等跳过
	Failed  int `json:"failed"`  // 投放失败(超重试上限)
}

// SummaryByBatchTasks 聚合若干批量任务的出箱状态(强租户隔离),返回 batch_task_id→汇总。
// 仅用于展示,前端据此画「发布:已投 x / 待发 y / 跳过 z / 失败 w」。
func (s *Service) SummaryByBatchTasks(tenantID int64, ids []int64) (map[int64]*Summary, error) {
	out := make(map[int64]*Summary, len(ids))
	if tenantID <= 0 || len(ids) == 0 {
		return out, nil
	}
	type row struct {
		BatchTaskID int64
		Status      string
		C           int
	}
	var rows []row
	if err := s.db.Table("batch_publish_jobs").
		Select("batch_task_id, status, COUNT(*) AS c").
		Where("tenant_id = ? AND batch_task_id IN ?", tenantID, ids).
		Group("batch_task_id, status").Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		sm := out[r.BatchTaskID]
		if sm == nil {
			sm = &Summary{}
			out[r.BatchTaskID] = sm
		}
		sm.Total += r.C
		switch r.Status {
		case StatusPending:
			sm.Pending += r.C
		case StatusPlaced:
			sm.Placed += r.C
		case StatusSkipped:
			sm.Skipped += r.C
		case StatusFailed:
			sm.Failed += r.C
		}
	}
	return out, nil
}

// ListJobsByBatch 列出某批量任务的全部出箱意图(强租户隔离),供发布明细展示。
func (s *Service) ListJobsByBatch(tenantID, batchTaskID int64) ([]Job, error) {
	if tenantID <= 0 || batchTaskID <= 0 {
		return nil, errors.New("tenantID/batchTaskID required")
	}
	var jobs []Job
	err := s.db.Where("tenant_id = ? AND batch_task_id = ?", tenantID, batchTaskID).
		Order("id ASC").Find(&jobs).Error
	return jobs, err
}

// CreateIntent 为某篇文章写一条 pending 投放意图(幂等:同 batch+article 已存在则不动)。
// 由生成 worker 在「文章入库 + 提交配图」之后调用 —— 保证意图存在时配图任务已入库,
// 对账据 image_gen_jobs 判断「是否还有未完成配图」才准确,不会在配图入库前抢跑空投。
func (s *Service) CreateIntent(ctx context.Context, tenantID, batchTaskID, articleID int64) error {
	if tenantID <= 0 || batchTaskID <= 0 || articleID <= 0 {
		return errors.New("tenantID/batchTaskID/articleID required")
	}
	job := &Job{
		TenantID:    tenantID,
		BatchTaskID: batchTaskID,
		ArticleID:   articleID,
		Status:      StatusPending,
	}
	// ON CONFLICT DO NOTHING:并发/重投下同 (batch,article) 只留一条。
	return s.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "batch_task_id"}, {Name: "article_id"}},
			DoNothing: true,
		}).Create(job).Error
}

// Start 启动后台对账 loop。app 在装配完成后调用一次。
func (s *Service) Start() {
	go s.loop()
	s.log.Info("batch publish reconciler started")
}

// Shutdown 停止对账 loop(app.Shutdown 调用)。
func (s *Service) Shutdown() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}

func (s *Service) loop() {
	t := time.NewTimer(reconcileFirstDelay)
	defer t.Stop()
	for {
		select {
		case <-s.rootCtx.Done():
			return
		case <-t.C:
			s.safeReconcileOnce()
			t.Reset(reconcileInterval)
		}
	}
}

// safeReconcileOnce 单轮对账的 panic 隔离:常驻 loop 跑在自己的 goroutine 上,不经过 HTTP
// Recovery 中间件,任一单据处理 panic 会掀翻整个多租户进程。按 tick recover=坏单据只毁当轮,
// 下轮照常(与 scheduler.safeReload 同哲学)。
func (s *Service) safeReconcileOnce() {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("batch publish reconcile panicked (recovered)", zap.Any("panic", r))
		}
	}()
	s.ReconcileOnce(s.rootCtx)
}

// ReconcileOnce 处理一批 pending 投放意图。
func (s *Service) ReconcileOnce(ctx context.Context) {
	var jobs []Job
	if err := s.db.WithContext(ctx).
		Where("status = ?", StatusPending).
		Order("updated_at ASC").
		Limit(reconcileBatchSize).
		Find(&jobs).Error; err != nil {
		s.log.Warn("batch publish reconcile: load pending failed", zap.Error(err))
		return
	}
	for i := range jobs {
		if ctx.Err() != nil {
			return
		}
		s.processOne(ctx, &jobs[i])
	}
}

// autoPublishWhenUnready 读企业「配图未就绪是否仍强发」开关(organizations.auto_publish_when_unready)。
// 读不到/未装配按默认 false(=不强发,跳过不发缺图)。
func (s *Service) autoPublishWhenUnready(tenantID int64) bool {
	if s.tenants == nil {
		return false
	}
	o, err := s.tenants.Get(tenantID)
	if err != nil || o == nil {
		return false
	}
	return o.AutoPublishWhenUnready == 1
}

// articleHasUnresolvedInline 文章正文是否残留未替换的 inline:// 占位符(某张插图生成失败的特征:
// worker 只在成功时替换占位符,失败则留坏图)。查询出错保守按「无残留」(返回 false,不因 DB 抖动
// 误拦正常发布;"生成中"的硬门禁已由 unfinished 计数兜住)。
func (s *Service) articleHasUnresolvedInline(ctx context.Context, tenantID, articleID int64) bool {
	var row struct {
		Content   string
		ContentMd string `gorm:"column:content_md"`
	}
	if err := s.db.WithContext(ctx).Table("articles").
		Select("content, content_md").
		Where("id = ? AND tenant_id = ?", articleID, tenantID).
		Take(&row).Error; err != nil {
		return false
	}
	return strings.Contains(row.Content, "inline://") || strings.Contains(row.ContentMd, "inline://")
}

// processOne 处理单条意图:配图门禁(R2)→ 取配置 → 投放 → 标终态。
//
// 配图门禁(R2「未完成不允许发布」):
//   - 生成中(pending/running):硬不可发。未超时继续等;即便超 imageWaitCap 也绝不发「还在生成」的半成品
//     —— 按企业「配图未就绪是否强发」开关,默认跳过(改掉旧的「超时无脑强发」)。
//   - 配图失败(正文残留 inline:// 未替换占位符):给 cap 重试窗口后,默认跳过不发坏图;企业显式开启才强发。
//   - 企业开 auto_publish_when_unready=1 时维持老行为(超时强发,接受可能少图)。
func (s *Service) processOne(ctx context.Context, j *Job) {
	// 1) 生成中(pending/running):任何情况都不发还在生成的稿子。
	var unfinished int64
	if err := s.db.WithContext(ctx).Table("image_gen_jobs").
		Where("tenant_id = ? AND related_id = ? AND scene IN ? AND status IN ?",
			j.TenantID, j.ArticleID,
			[]string{"article_cover", "article_inline"},
			[]string{"pending", "running"}).
		Count(&unfinished).Error; err != nil {
		s.log.Warn("batch publish: count unfinished image jobs failed",
			zap.Int64("article_id", j.ArticleID), zap.Error(err))
		return // 本轮跳过,下轮再试
	}
	// 以 j.CreatedAt 作超时基准是准确的:意图由生成 worker 在「提交配图任务之后」才创建
	// (见 worker.process),故 j.CreatedAt ≥ 配图任务入库时刻,二者仅差毫秒级,不会提前误触兜底。
	timedOut := time.Since(j.CreatedAt) >= imageWaitCap
	if unfinished > 0 {
		if !timedOut {
			return // 配图还在生成且未超时:继续等
		}
		// 超时仍在生成:生成中=硬不变量,绝不发"还在生成"的稿(忽略开关,改掉旧的无脑强发)。
		s.finalize(j, StatusSkipped, "配图生成超时仍未完成,已跳过自动投放(避免发出无图稿)")
		return
	} else if s.articleHasUnresolvedInline(ctx, j.TenantID, j.ArticleID) {
		// 无在生成任务,但正文残留 inline:// 占位符(某张插图生成失败未被替换)=配图失败。
		if !timedOut {
			return // 给失败任务一点重试/替换窗口
		}
		if !s.autoPublishWhenUnready(j.TenantID) {
			s.finalize(j, StatusSkipped, "部分配图生成失败(正文残留未替换占位符),已跳过自动投放(如需仍强发可在「自媒体·发布设置」开启)")
			return
		}
	}

	// 2) 取 batch_task 的发布配置与状态。
	var bt struct {
		Status        string
		AutoPublish   int8
		PublishConfig json.RawMessage `gorm:"column:publish_config"`
		CreatedBy     int64
	}
	if err := s.db.WithContext(ctx).Table("batch_tasks").
		Select("status, auto_publish, publish_config, created_by").
		Where("id = ?", j.BatchTaskID).Scan(&bt).Error; err != nil {
		s.log.Warn("batch publish: load batch task failed",
			zap.Int64("batch_task_id", j.BatchTaskID), zap.Error(err))
		return
	}
	// 用户已取消该批 → 尊重取消,不再投放余下未发的文章(已生成的文章本身仍保留)。
	if bt.Status == "canceled" {
		s.finalize(j, StatusSkipped, "批量任务已取消,跳过自动投放")
		return
	}
	if bt.AutoPublish != 1 || len(bt.PublishConfig) == 0 {
		s.finalize(j, StatusSkipped, "该批未配置自动发布")
		return
	}
	var cfg Config
	if err := json.Unmarshal(bt.PublishConfig, &cfg); err != nil {
		s.finalize(j, StatusSkipped, "发布配置解析失败")
		return
	}
	msEnabled := cfg.MediaSquareActive()
	smEnabled := cfg.Selfmedia.Active()
	csEnabled := cfg.CustomSites.Active()
	if !msEnabled && !smEnabled && !csEnabled {
		s.finalize(j, StatusSkipped, "未配置任何发布渠道(媒体广场媒体 / 自媒体账号 / 自定义站点)")
		return
	}

	// 3) 通道依赖未注入(异常装配):留 pending,等修复重启后再投,不丢意图。
	// 多通道但缺免费通道服务时只降级跳过该通道,不让其余通道陪等。
	if msEnabled && (s.media == nil || s.tenants == nil) {
		return
	}
	if smEnabled && s.selfmedia == nil {
		if !msEnabled && !csEnabled {
			return
		}
		s.log.Warn("batch publish: selfmedia service not wired, skip selfmedia channel", zap.Int64("job_id", j.ID))
		smEnabled = false
	}
	if csEnabled && s.customsite == nil {
		if !msEnabled && !smEnabled {
			return
		}
		s.log.Warn("batch publish: customsite service not wired, skip customsite channel", zap.Int64("job_id", j.ID))
		csEnabled = false
	}

	// 4) 认领后投放(防重投双扣 F7):Place 会建单+扣费(单条已各自提交)。若 Place 提交后、finalize 前
	// 进程崩溃,job 仍是 pending 就会被重启后的 ReconcileOnce 重新捞起 → 二次 Place = 双建单双扣费。
	// 故先原子认领 pending→placing(只有抢到的执行体继续);崩溃则停在 placing(ReconcileOnce 只捞 pending,
	// 不再自动重投,杜绝双扣;滞留 placing 可由运维识别人工处理)。失败/全跳过分支由 retryOrFail 还原 pending 重试。
	// 自媒体通道免费且 Dispatch 幂等(进行中/已成功均前置跳过),放在认领后跑同样安全。
	claim := s.db.Model(&Job{}).Where("id = ? AND status = ?", j.ID, StatusPending).Update("status", StatusPlacing)
	if claim.Error != nil {
		s.log.Warn("batch publish: claim job failed", zap.Int64("job_id", j.ID), zap.Error(claim.Error))
		return
	}
	if claim.RowsAffected == 0 {
		return // 已被其它执行体认领/处理(并发/重复巡检),跳过
	}

	// 5) 免费通道:自媒体 + 自定义站点(免审免费;真正发文由各自对账循环执行)。
	smCreated, smNote, smErr := 0, "", error(nil)
	if smEnabled {
		smCreated, smNote, smErr = s.dispatchSelfmedia(j, bt.CreatedBy, cfg)
	}
	csCreated, csNote, csErr := 0, "", error(nil)
	if csEnabled {
		csCreated, csNote, csErr = s.dispatchCustomsite(j, bt.CreatedBy, cfg.CustomSites.SiteIDs)
	}
	if !msEnabled {
		// 纯免费通道:派发结果即 job 终态。任一通道有新建 → Placed;
		// 有瞬时错误(非「未开通」门禁)→ 重试;否则确定性跳过,透出各通道原因。
		freeCreated := smCreated + csCreated
		smRetryable := selfmediaRetryable(smErr)
		csRetryable := csErr != nil && !errors.Is(csErr, customsite.ErrFeatureDisabled)
		switch {
		case freeCreated > 0:
			s.finalize(j, StatusPlaced, strings.Join(freeChannelNotes(smEnabled, smCreated, smNote, smErr, csEnabled, csCreated, csNote, csErr), "; "))
		case smRetryable || csRetryable:
			rerr := smErr
			if !smRetryable {
				rerr = csErr
			}
			s.retryOrFail(j, rerr)
		default:
			// 全部通道被「确定性」跳过(未开通/去重/已存在/每日上限),重试无意义,收尾 Skipped(文章已生成)。
			reason := strings.Join(freeChannelNotes(smEnabled, smCreated, smNote, smErr, csEnabled, csCreated, csNote, csErr), "; ")
			if reason == "" {
				reason = "未新建任何发布任务(所选账号/站点均被跳过)"
			}
			s.finalize(j, StatusSkipped, reason)
		}
		return
	}
	// 多通道:媒体广场(计费通道)结果决定 job 终态;免费通道结果不单独承载 job 状态,但【不静默吞掉】——
	// 失败/未派发原因会随终态一并写进 job.error_message(见末尾 finalize),便于用户/对账看清各通道到底发没发。
	if selfmediaRetryable(smErr) {
		s.log.Warn("batch publish: selfmedia dispatch failed (media square continues)",
			zap.Int64("job_id", j.ID), zap.Error(smErr))
	}
	if csErr != nil && !errors.Is(csErr, customsite.ErrFeatureDisabled) {
		s.log.Warn("batch publish: customsite dispatch failed (media square continues)",
			zap.Int64("job_id", j.ID), zap.Error(csErr))
	}

	// 6) 选投媒体 + 媒体类型兜底。
	resourceIDs := pickResources(cfg.ResourceIDs, cfg.Strategy, cfg.PickCount)
	modelID := cfg.ModelID
	if !meiti.IsSupportedModel(modelID) {
		modelID = meiti.ModelNews
	}

	// 7) 免审授权:企业 article_review_required=0 → 投放即放行(AutoApprove);否则挂 pending 待超管审核。
	autoApprove := false
	if org, err := s.tenants.Get(j.TenantID); err == nil && org != nil && org.ArticleReviewRequired == 0 {
		autoApprove = true
	}

	// 8) 下单。Place 内部 certGuard 会拦未认证企业 → 跳过(文章已生成,不算失败)。
	res, err := s.media.Place(ctx, meiti.PlaceOrderInput{
		TenantID:    j.TenantID,
		ArticleID:   j.ArticleID,
		ProviderID:  cfg.ProviderID,
		UserID:      bt.CreatedBy,
		ModelID:     modelID,
		ResourceIDs: resourceIDs,
		PriceType:   cfg.PriceType,
		Remark:      "批量生成自动投放",
		AutoApprove: autoApprove,
	})
	if err != nil {
		if errors.Is(err, tenant.ErrCertUnverified) {
			// 媒体广场被认证门禁拦下;自媒体免认证,本轮已派发成功则按已发布收口。
			if smCreated > 0 {
				s.finalize(j, StatusPlaced, "媒体广场因企业未认证跳过,自媒体已派发")
				return
			}
			s.finalize(j, StatusSkipped, "企业未认证,跳过自动投放(文章已生成)")
			return
		}
		s.retryOrFail(j, err)
		return
	}
	// Place 对「余额不足/资源已下架」等单条失败【不返回 error】,而是塞进 res.Skipped(err==nil)。
	// 若一条都没真正建单投放,绝不能标 StatusPlaced —— 否则批次显示「已投放」却零扣费、零真投放
	// (正是节点零余额客户被误判已发媒体的现象之一)。按可恢复失败处理:重试,达上限标 failed 并带原因。
	if res == nil || len(res.Created) == 0 {
		reason := "投放未成功(无可投放结果)"
		if res != nil && len(res.Skipped) > 0 {
			reason = res.Skipped[0].Reason
		}
		s.retryOrFail(j, errors.New(reason))
		return
	}
	// 多通道终态(媒体广场已建单成功 → Placed)。把原本被单一 job 状态吞掉的信息如实写进 error_message:
	//   ⑩ 免费通道(自媒体/自定义站点)派发失败——媒体广场成功即 Placed、免费通道不会再被重试,至少让用户可见;
	//   L5 媒体广场部分资源未投出(余额不足/资源下架被塞进 res.Skipped,整单仍 Placed)——避免"显示已投放"掩盖欠投。
	notes := freeChannelNotes(smEnabled, smCreated, smNote, smErr, csEnabled, csCreated, csNote, csErr)
	if len(res.Skipped) > 0 {
		notes = append(notes, fmt.Sprintf("媒体广场 %d 个媒体未投出(如余额不足/资源下架): %s",
			len(res.Skipped), truncate(res.Skipped[0].Reason, 160)))
	}
	s.finalize(j, StatusPlaced, strings.Join(notes, "; "))
}

// freeChannelNotes 汇总免费通道(自媒体/自定义站点)本轮值得透出的信息:
// 派发失败、被门禁拦下(未开通)、零新建(全被跳过)各给一条;成功新建不加噪音。
func freeChannelNotes(smEnabled bool, smCreated int, smNote string, smErr error,
	csEnabled bool, csCreated int, csNote string, csErr error) []string {
	var notes []string
	if smEnabled {
		switch {
		case errors.Is(smErr, selfmedia.ErrOnlinePublishNotAllowed):
			notes = append(notes, "自媒体跳过: "+smErr.Error())
		case errors.Is(smErr, selfmedia.ErrFeatureDisabled):
			notes = append(notes, "自媒体:企业未开通,已跳过")
		case smErr != nil:
			notes = append(notes, "自媒体派发失败(未发出): "+truncate(smErr.Error(), 200))
		case smCreated == 0:
			n := "自媒体未新建任务(所选账号均被跳过)"
			if smNote != "" {
				n = "自媒体未新建任务: " + truncate(smNote, 200)
			}
			notes = append(notes, n)
		}
	}
	if csEnabled {
		switch {
		case errors.Is(csErr, customsite.ErrFeatureDisabled):
			notes = append(notes, "自定义站点:企业未开通,已跳过")
		case csErr != nil:
			notes = append(notes, "自定义站点派发失败(未发出): "+truncate(csErr.Error(), 200))
		case csCreated == 0:
			n := "自定义站点未新建任务(所选站点均被跳过)"
			if csNote != "" {
				n = "自定义站点未新建任务: " + truncate(csNote, 200)
			}
			notes = append(notes, n)
		}
	}
	return notes
}

// truncate 截断到 n 个 rune(防 error_message 列溢出 / 日志噪音)。
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// dispatchSelfmedia 把该文章派发到所选自媒体账号。返回 (新建任务数, 首条跳过原因, 错误)。
// Dispatch 内部逐账号校验平台规则/账号状态,不达标的归 skipped 不报错;
// 「进行中/已成功」也归 skipped(幂等),故重试轮重复调用不会产生重复发布。
func (s *Service) dispatchSelfmedia(j *Job, userID int64, cfg Config) (int, string, error) {
	res, err := s.selfmedia.Dispatch(cfg.selfmediaInput(j, userID))
	if err != nil {
		return 0, "", err
	}
	note := ""
	if len(res.Skipped) > 0 {
		sk := res.Skipped[0]
		note = strings.Join(sk.Reasons, ";")
		if sk.Platform != "" {
			note = sk.Platform + ": " + note
		}
	}
	s.log.Info("batch publish: selfmedia dispatched",
		zap.Int64("batch_task_id", j.BatchTaskID),
		zap.Int64("article_id", j.ArticleID),
		zap.Int("created", len(res.Created)),
		zap.Int("skipped", len(res.Skipped)))
	return len(res.Created), note, nil
}

func selfmediaRetryable(err error) bool {
	return err != nil && !errors.Is(err, selfmedia.ErrFeatureDisabled) && !errors.Is(err, selfmedia.ErrOnlinePublishNotAllowed)
}

func (cfg Config) selfmediaInput(job *Job, userID int64) selfmedia.DispatchInput {
	return selfmedia.DispatchInput{TenantID: job.TenantID, UserID: userID, ArticleID: job.ArticleID,
		AccountIDs: cfg.Selfmedia.AccountIDs, DeclareAIGenerated: cfg.Selfmedia.DeclareAIGenerated,
		ExecutionChannel: strings.TrimSpace(cfg.SelfmediaExecutionChannel)}
}

// dispatchCustomsite 把该文章派发到所选自定义站点。返回 (新建任务数, 首条跳过原因, 错误)。
// Dispatch 内部逐站点校验启用态/幂等/每日上限,不达标的归 skipped 不报错,重试轮重复调用不产生重复发布。
func (s *Service) dispatchCustomsite(j *Job, userID int64, siteIDs []int64) (int, string, error) {
	res, err := s.customsite.Dispatch(customsite.DispatchInput{
		TenantID:  j.TenantID,
		UserID:    userID,
		ArticleID: j.ArticleID,
		SiteIDs:   siteIDs,
	})
	if err != nil {
		return 0, "", err
	}
	note := ""
	if len(res.Skipped) > 0 {
		sk := res.Skipped[0]
		note = strings.Join(sk.Reasons, ";")
		if sk.SiteName != "" {
			note = sk.SiteName + ": " + note
		}
	}
	s.log.Info("batch publish: customsite dispatched",
		zap.Int64("batch_task_id", j.BatchTaskID),
		zap.Int64("article_id", j.ArticleID),
		zap.Int("created", len(res.Created)),
		zap.Int("skipped", len(res.Skipped)))
	return len(res.Created), note, nil
}

// finalize 把意图置为终态(条件更新 WHERE status=pending,避免与并发重复处理打架)。
func (s *Service) finalize(j *Job, status, msg string) {
	updates := map[string]any{"status": status, "error_message": msg, "updated_at": time.Now()}
	if status == StatusPlaced {
		now := time.Now()
		updates["placed_at"] = &now
	}
	// status IN (pending, placing):早期主动跳过分支在认领前调用(pending);投放成功/失败收口在认领后调用(placing)。
	if err := s.db.Model(&Job{}).
		Where("id = ? AND status IN ?", j.ID, []string{StatusPending, StatusPlacing}).
		Updates(updates).Error; err != nil {
		s.log.Warn("batch publish: finalize failed", zap.Int64("job_id", j.ID), zap.Error(err))
		return
	}
	s.log.Info("batch publish reconciled",
		zap.Int64("batch_task_id", j.BatchTaskID),
		zap.Int64("article_id", j.ArticleID),
		zap.String("status", status))

	// 整批完成检测 → 微信推送(需求3)。终态写完后,若本批已无 pending/placing 任务,即整批完成。
	s.maybeNotifyBatchDone(j.TenantID, j.BatchTaskID)
}

// maybeNotifyBatchDone 整批自动发布完成时推送一次运营关注者(进程内幂等;best-effort)。
// 「完成」= 该批无 pending/placing 在途任务;summary 取 placed=成功、skipped+failed=失败。
func (s *Service) maybeNotifyBatchDone(tenantID, batchTaskID int64) {
	if s.wechat == nil || tenantID <= 0 || batchTaskID <= 0 {
		return
	}
	// 还有在途(pending/placing)→ 未完成,等最后一个 finalize 再判。
	var inflight int64
	if err := s.db.Model(&Job{}).
		Where("batch_task_id = ? AND status IN ?", batchTaskID, []string{StatusPending, StatusPlacing}).
		Count(&inflight).Error; err != nil || inflight > 0 {
		return
	}
	if _, loaded := s.notifiedBatches.LoadOrStore(batchTaskID, true); loaded {
		return // 本批已推过(并发 finalize 竞争时只第一个通过)
	}
	sums, err := s.SummaryByBatchTasks(tenantID, []int64{batchTaskID})
	if err != nil {
		return
	}
	sm := sums[batchTaskID]
	if sm == nil || sm.Total == 0 {
		return
	}
	total, success, failed := sm.Total, sm.Placed, sm.Skipped+sm.Failed
	go func() {
		// 后台 goroutine 必须 recover:best-effort 推送的 panic 不能掀翻整个进程(项目硬不变量)。
		defer func() {
			if r := recover(); r != nil {
				s.log.Error("batch publish notify panic recovered", zap.Int64("batch_task", batchTaskID), zap.Any("panic", r))
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s.wechat.NotifyBatchPublishDone(ctx, tenantID, total, success, failed, "/articles")
	}()
}

// retryOrFail 投放报错:attempts 原子自增,未达上限留 pending 下轮重试,达上限标 failed。
//
// attempts 用 SQL `attempts + 1` 原子自增(而非内存 j.Attempts+1 回写):对账 loop 虽是单 goroutine、
// 当前无并发,但原子自增对未来多实例/并发演进更稳,也避免读到陈旧 j.Attempts 把计数写小。
// 终态判定用本轮已知的 j.Attempts+1(单 goroutine 下与库内值一致),WHERE status=pending 兜底竞态。
func (s *Service) retryOrFail(j *Job, cause error) {
	status := StatusPending
	if j.Attempts+1 >= maxAttempts {
		status = StatusFailed
	}
	msg := cause.Error()
	if len([]rune(msg)) > 480 {
		msg = string([]rune(msg)[:480])
	}
	// 认领后(placing)失败:Place 报 error 或全跳过均未真正扣费(Place 的 error 发生在建单前;
	// 全跳过是单条未建单),故还原 pending 重试是安全的(不会双扣)。兼容早期 pending 态兜底竞态。
	if err := s.db.Model(&Job{}).
		Where("id = ? AND status IN ?", j.ID, []string{StatusPending, StatusPlacing}).
		Updates(map[string]any{
			"attempts":      gorm.Expr("attempts + 1"),
			"status":        status,
			"error_message": msg,
			"updated_at":    time.Now(),
		}).Error; err != nil {
		s.log.Warn("batch publish: retryOrFail update failed", zap.Int64("job_id", j.ID), zap.Error(err))
	}
	s.log.Warn("batch publish place failed",
		zap.Int64("batch_task_id", j.BatchTaskID), zap.Int64("article_id", j.ArticleID),
		zap.Int("attempts", j.Attempts+1), zap.String("final_status", status), zap.Error(cause))
}

// pickResources 按策略从所选媒体里挑本次投放的若干个。
//
//   - all / 空:全投。
//   - random / rotate:随机 N 个(一次性批量无定时轮转语义,rotate 等同 random,让每篇文章各得一组)。
//   - N<=0 或 N>=所选数:等价全投。
func pickResources(ids []int64, strategy string, n int) []int64 {
	if len(ids) == 0 {
		return ids
	}
	switch strategy {
	case "random", "rotate":
		if n <= 0 || n >= len(ids) {
			return ids
		}
		out := make([]int64, 0, n)
		for _, i := range rand.Perm(len(ids))[:n] {
			out = append(out, ids[i])
		}
		return out
	default: // all
		return ids
	}
}
