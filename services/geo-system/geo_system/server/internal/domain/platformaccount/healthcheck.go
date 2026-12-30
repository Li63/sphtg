// healthcheck.go 平台账号活性巡检调度器。
//
// 职责:按 systemsettings 配置周期性扫"候选账号"并并发限流地跑 CheckHealth +
// 落库状态。所有运行参数(开关 / 间隔 / 候选窗口 / 单轮批量 / 并发上限)都通过
// admin /admin/settings"发布"分组热调,不需要重启 server。
//
// 与其它检测路径的关系(三条独立通道,各自负责一种触发时机):
//   - 手动:portal/admin "健康检测" 按钮 → POST .../check
//   - Save 后:handler 在 Save 成功后 detached goroutine 调 publish.CheckHealth
//   - 定时:本调度器
//
// 关键设计(为了不把 chromium 进程压垮):
//   - 每 1 分钟 reconcile 一次 systemsettings,根据 publish_health_check_minute
//     调整 / 启停 ticker;= 0 时 ticker 关闭但 reconcile loop 仍在跑(用户改回 >0
//     时下一分钟自动恢复)
//   - 候选条件:status != banned 且 last_check_at IS NULL 或 > stale_hour 小时
//     → 同账号最多 24h/次(默认窗口)
//   - 单轮 batch ≤ 50,超出留下一轮
//   - 每轮按当前 publish_max_concurrency 临时建 sem(下一轮重新建,从而支持热更)
//   - status=banned 直接跳过(不浪费 chromium)
//   - 失败仅 zap.Warn,不重试(下一轮会自然再扫到)
//
// 通过 Trigger() 也可手动催一次(admin "立即巡检" 按钮),Trigger 无视开关 —
// 即便 publish_health_check_minute=0,用户点了也会跑一轮。
package platformaccount

import (
	"context"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

const (
	// reconcileInterval settings 拉取节奏(独立于 tick 周期)。
	// 与 systemsettings 内部 5s cache 共同决定"超管改了配置多久生效"。
	reconcileInterval = 1 * time.Minute

	// perJobTimeout 单个账号 CheckHealth 上限,与 publish.Service.CheckHealth 内部 30s 对齐。
	perJobTimeout = 30 * time.Second

	// 防呆:间隔不允许 < 1min(再快没意义,1min 内 settings reconcile 都还没跑过)
	minTickInterval = 1 * time.Minute
	// 防呆:间隔不允许 > 24h(再慢用户会以为坏了)
	maxTickInterval = 24 * time.Hour
)

// HealthChecker 真正跑 CheckHealth 的接口(由 publish.Service 实现)。
//
// 抽出来避免本包反向依赖 publish 包;签名与 publish.Service.CheckHealth 一致,
// 因此 publish.Service 不需要适配器就能直接当 HealthChecker 注入。
type HealthChecker interface {
	CheckHealth(ctx context.Context, tenantID, accountID int64) (*platform.HealthReport, error)
}

// HealthScheduler 平台账号活性巡检调度器。
type HealthScheduler struct {
	svc      *Service
	checker  HealthChecker
	log      *zap.Logger
	settings *systemsettings.Service

	mu        sync.Mutex
	running   bool
	stopCh    chan struct{}
	triggerCh chan struct{}
	wg        sync.WaitGroup
}

// NewHealthScheduler 构造调度器。所有运行参数来自 systemsettings,运行时改 admin
// "发布"分组即可热生效(下一分钟 reconcile 时拿到)。
func NewHealthScheduler(svc *Service, checker HealthChecker, log *zap.Logger, settings *systemsettings.Service) *HealthScheduler {
	if log == nil {
		log = zap.NewNop()
	}
	return &HealthScheduler{
		svc:       svc,
		checker:   checker,
		log:       log,
		settings:  settings,
		triggerCh: make(chan struct{}, 1),
	}
}

// Start 启动后台 goroutine。重复调用幂等;Stop 后可再次 Start。
func (s *HealthScheduler) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return
	}
	s.running = true
	s.stopCh = make(chan struct{})
	s.wg.Add(1)
	go s.loop()
	s.log.Info("platformaccount.HealthScheduler started (config from systemsettings)")
}

// Stop 关闭。等正在跑的批次完结再返回。
func (s *HealthScheduler) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	close(s.stopCh)
	s.running = false
	s.mu.Unlock()
	s.wg.Wait()
	s.log.Info("platformaccount.HealthScheduler stopped")
}

// Trigger 提示调度器立刻跑一轮,不等下个 tick;无视 publish_health_check_minute
// 开关(应急级控制,等价 admin "立即巡检" 按钮)。
// 通道满(已有未消费的 trigger)时静默丢弃,避免 admin 手抖连点放大压力。
func (s *HealthScheduler) Trigger() {
	select {
	case s.triggerCh <- struct{}{}:
	default:
	}
}

// loop 主循环:每分钟 reconcile 一次 settings,按当前 publish_health_check_minute
// 维护 tick channel。settings 改了下个 reconcile 周期自动应用。
func (s *HealthScheduler) loop() {
	defer s.wg.Done()

	var (
		tick            *time.Ticker
		currentInterval time.Duration
	)
	defer func() {
		if tick != nil {
			tick.Stop()
		}
	}()

	// 读 settings,按需创建 / 重置 / 关闭 ticker。
	reconcile := func() {
		minute := s.settings.Int(systemsettings.CatPublish, systemsettings.KeyPublishHealthCheckCron)
		var want time.Duration
		if minute > 0 {
			want = time.Duration(minute) * time.Minute
			if want < minTickInterval {
				want = minTickInterval
			}
			if want > maxTickInterval {
				want = maxTickInterval
			}
		}
		if want == currentInterval {
			return
		}
		if tick != nil {
			tick.Stop()
			tick = nil
		}
		currentInterval = want
		if want > 0 {
			tick = time.NewTicker(want)
			s.log.Info("HealthScheduler interval updated",
				zap.Duration("interval", want))
		} else {
			s.log.Info("HealthScheduler tick disabled (publish_health_check_minute=0)")
		}
	}

	reconcile()
	// 启动后立即跑一轮(如果开关开着),让首次部署 / 重启后立刻能看到 status。
	if currentInterval > 0 {
		s.runOnce()
	}

	reconcileT := time.NewTicker(reconcileInterval)
	defer reconcileT.Stop()

	for {
		// 把 tick 通道动态绑定;nil channel 在 select 里永远不会被选中,自然实现"关闭"。
		var tickCh <-chan time.Time
		if tick != nil {
			tickCh = tick.C
		}
		select {
		case <-s.stopCh:
			return
		case <-tickCh:
			s.runOnce()
		case <-s.triggerCh:
			// 手动 trigger 无视开关,总是跑一次
			s.runOnce()
		case <-reconcileT.C:
			reconcile()
		}
	}
}

// runOnce 跑一轮:扫候选 → 按当前 publish_max_concurrency 并发限流地跑 CheckHealth。
func (s *HealthScheduler) runOnce() {
	if s.checker == nil {
		return
	}

	staleHour := s.settings.Int(systemsettings.CatPublish, systemsettings.KeyPublishHealthCheckStaleHour)
	if staleHour <= 0 {
		staleHour = 24
	}
	batch := s.settings.Int(systemsettings.CatPublish, systemsettings.KeyPublishHealthCheckBatch)
	if batch <= 0 {
		batch = 50
	}
	concurrency := s.settings.Int(systemsettings.CatPublish, systemsettings.KeyPublishMaxConcurrency)
	if concurrency <= 0 {
		concurrency = 2
	}

	cands, err := s.svc.ListStaleForHealthCheck(time.Duration(staleHour)*time.Hour, batch)
	if err != nil {
		s.log.Warn("HealthScheduler list candidates failed", zap.Error(err))
		return
	}
	if len(cands) == 0 {
		return
	}
	s.log.Info("HealthScheduler tick",
		zap.Int("candidates", len(cands)),
		zap.Int("stale_hour", staleHour),
		zap.Int("concurrency", concurrency))

	// sem 每轮临时创建 → 下一轮的 concurrency 改了自动生效(不必重启进程)。
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for _, c := range cands {
		select {
		case <-s.stopCh:
			return
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(tenantID, accountID int64) {
			defer wg.Done()
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(context.Background(), perJobTimeout)
			defer cancel()
			if _, err := s.checker.CheckHealth(ctx, tenantID, accountID); err != nil {
				s.log.Debug("HealthScheduler CheckHealth error",
					zap.Int64("tenant", tenantID), zap.Int64("account", accountID),
					zap.Error(err))
			}
		}(c.TenantID, c.ID)
	}
	wg.Wait()
}
