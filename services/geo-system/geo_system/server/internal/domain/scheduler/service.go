// Package scheduler 自动任务调度器。
//
// 启动期扫所有 enabled + approved + 非空 schedule_cron 的 automation_templates,
// 用 robfig/cron/v3 注册;到点触发 automationexec.Run。
//
// 热加载:
//   - 模板新建/编辑/审核/启停时,handler 可主动调 Reload() 让 scheduler
//     重读全表重新挂 cron。
//   - 没有 Reload 调用时也会每 60s 自动 sync,捕获被遗漏的状态变化。
//
// Stop 时优雅等待正在运行的任务完成(robfig/cron 自带 ctx 等待)。
package scheduler

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/automation"
	"github.com/yuanxujie/geo-system/internal/domain/automationexec"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
)

// Service 调度域服务。
type Service struct {
	autos   *automation.Service
	exec    *automationexec.Service
	proxies *proxy.Service // 可 nil:无代理池时不挂代理巡检
	log     *zap.Logger

	cron     *cron.Cron
	entries  map[int64]cron.EntryID // template_id → cron entry id
	versions map[int64]uint64       // template_id → 注册时的"指纹"(cron+updated_at hash)
	mu       sync.Mutex

	stopCh chan struct{}
}

// beijingLocation 返回北京时区(Asia/Shanghai);宿主无 tzdata 时回落固定 +8 偏移。
func beijingLocation() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}

// NewService 构造调度器。proxies / log 可为 nil。
func NewService(autos *automation.Service, exec *automationexec.Service, proxies *proxy.Service, log *zap.Logger) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	// 锁时区为北京时间:前端可视化调度器产出的是北京时间 cron(如「每天 09:00」=「0 9 * * *」),
	// 若调度器走进程 time.Local,UTC 宿主机会把 09:00 漂成 17:00(见记忆 media-sync-cron-timezone)。
	// LoadLocation 失败(容器无 tzdata)回落 FixedZone(+8)。
	// cron.Recover 给每个 job 套 panic 兜底:robfig/cron/v3 默认不 recover,任一定时任务 panic
	// 会掀翻整个多租户进程。挂上后 panic 被 recover 并记日志,进程存活、其它任务不受影响。
	// cron.SkipIfStillRunning:同一 entry 上一轮没跑完时跳过本轮 —— 一分钟一次的模板单轮超过
	// 一分钟不再并发重入(进程内第一道闸;跨实例由 automation_runs 计划槽唯一键兜底)。
	c := cron.New(
		cron.WithLogger(cron.PrintfLogger(zapPrintf{log})),
		cron.WithLocation(beijingLocation()),
		cron.WithChain(
			cron.Recover(cron.PrintfLogger(zapPrintf{log})),
			cron.SkipIfStillRunning(cron.PrintfLogger(zapPrintf{log})),
		),
	)
	return &Service{
		autos:    autos,
		exec:     exec,
		proxies:  proxies,
		log:      log,
		cron:     c,
		entries:  make(map[int64]cron.EntryID),
		versions: make(map[int64]uint64),
		stopCh:   make(chan struct{}),
	}
}

// Start 启动调度器:先 sync 一次,然后开启 60s 后台心跳兜底。
// 同时挂上"代理池健康巡检"(每 10 分钟)。
func (s *Service) Start() {
	if err := s.Reload(); err != nil {
		s.log.Warn("scheduler initial load failed", zap.Error(err))
	}
	// 代理池巡检:每 10 分钟扫一次,连续失败 3 次自动 disabled。
	// 不参与 entries map(它是平台级固定任务,不需要重载)
	if s.proxies != nil {
		if _, err := s.cron.AddFunc("*/10 * * * *", s.runProxySweep); err != nil {
			s.log.Warn("scheduler: register proxy sweep failed", zap.Error(err))
		} else {
			s.log.Info("scheduler: proxy sweep registered (every 10 min)")
		}
		// 代理↔企业绑定清理:每 30 分钟扫一次,删除"代理已失效"或"企业已失效"的 assignments,
		// 避免过期代理 / 已删企业长期占用绑定记录。
		if _, err := s.cron.AddFunc("*/30 * * * *", s.runAssignmentSweep); err != nil {
			s.log.Warn("scheduler: register assignment sweep failed", zap.Error(err))
		} else {
			s.log.Info("scheduler: assignment sweep registered (every 30 min)")
		}
	}
	s.cron.Start()
	s.log.Info("scheduler started", zap.Int("templates", len(s.entries)))

	go s.heartbeat()
}

// RegisterCron 注册一个平台级固定 cron 任务(不参与 templates 热重载;Start 前后调用均可)。
// 供 app 启动时挂载如"媒体广场夜间全量同步"等周期任务。spec 为空或 fn 为 nil 时静默忽略。
func (s *Service) RegisterCron(name, spec string, fn func()) {
	if fn == nil || spec == "" {
		return
	}
	if _, err := s.cron.AddFunc(spec, fn); err != nil {
		s.log.Warn("scheduler: register cron failed",
			zap.String("name", name), zap.String("spec", spec), zap.Error(err))
		return
	}
	s.log.Info("scheduler: cron registered", zap.String("name", name), zap.String("spec", spec))
}

// runProxySweep 跑一次代理池健康巡检。
func (s *Service) runProxySweep() {
	if s.proxies == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ok, fail, errs := s.proxies.HealthSweep(ctx)
	s.log.Info("proxy sweep done",
		zap.Int("healthy", ok),
		zap.Int("failed", fail),
		zap.Int("err_lines", len(errs)))
	for _, e := range errs {
		s.log.Debug("proxy sweep error", zap.String("err", e))
	}
}

// runAssignmentSweep 清理代理↔企业绑定中两侧已失效的记录。
func (s *Service) runAssignmentSweep() {
	if s.proxies == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Minute)
	defer cancel()
	deleted, err := s.proxies.SweepStaleAssignments(ctx)
	if err != nil {
		s.log.Warn("assignment sweep failed", zap.Error(err))
		return
	}
	s.log.Info("assignment sweep done", zap.Int64("deleted", deleted))
}

// Stop 优雅停止。等待正在运行的任务返回,最长等 30s。
func (s *Service) Stop() {
	close(s.stopCh)
	ctx := s.cron.Stop()
	select {
	case <-ctx.Done():
	case <-time.After(30 * time.Second):
		s.log.Warn("scheduler stop timeout, some jobs may be cut off")
	}
}

// Reload 全量重读 templates,新增/更新/删除对应 cron entry。
//
// 不删全表重新注册的原因:cron 每次 Schedule 都会重新计算 next_run,频繁全删
// 会让某些任务在错过 next 后到下一周期才跑。增量更新更稳。
func (s *Service) Reload() error {
	rows, err := s.autos.ListEnabledApproved()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	seen := make(map[int64]bool, len(rows))
	for _, t := range rows {
		seen[t.ID] = true
		fp := fingerprint(t.ScheduleCron, t.UpdatedAt)

		// 已注册且指纹一致 → 跳过
		if eid, ok := s.entries[t.ID]; ok && s.versions[t.ID] == fp {
			_ = eid
			continue
		}
		// 已注册但指纹变了 → 先移除旧 entry
		if eid, ok := s.entries[t.ID]; ok {
			s.cron.Remove(eid)
			delete(s.entries, t.ID)
			delete(s.versions, t.ID)
		}
		// 注册新 entry
		tplCopy := t // 避免循环变量复用
		eid, err := s.cron.AddFunc(t.ScheduleCron, func() {
			s.runOne(&tplCopy)
		})
		if err != nil {
			s.log.Warn("scheduler: register template failed",
				zap.Int64("template_id", t.ID),
				zap.String("cron", t.ScheduleCron),
				zap.Error(err))
			continue
		}
		s.entries[t.ID] = eid
		s.versions[t.ID] = fp
	}

	// 清理已不应再跑的(被删/被关停/被驳回)
	for tid, eid := range s.entries {
		if !seen[tid] {
			s.cron.Remove(eid)
			delete(s.entries, tid)
			delete(s.versions, tid)
		}
	}
	return nil
}

// runOne 跑一次,失败只记 warn,不影响下次调度。
//
// 关键:用独立的 context 而非父 context,否则父 Stop 时正在跑的任务会被中断。
// 预算不再写死 8 分钟(旧值会把长文 30 分钟的分段续写预算掐死,文章写一半被判成功):
// 按模板目标字数推导生成窗口 + 派发余量(automationexec.GenBudget);渠道发布已改为
// 持久化意图异步执行,不占本预算。
func (s *Service) runOne(t *automation.Template) {
	if t == nil {
		return
	}
	// 跑前再读一次最新数据库状态(可能这分钟被超管关停了)
	fresh, err := s.autos.Get(t.TenantID, t.ID)
	if err != nil {
		s.log.Warn("scheduler: refresh template failed", zap.Int64("id", t.ID), zap.Error(err))
		return
	}
	if fresh.Enabled != 1 || fresh.ReviewStatus != automation.ReviewApproved {
		s.log.Info("scheduler: skip disabled/non-approved template",
			zap.Int64("id", t.ID),
			zap.Int8("enabled", fresh.Enabled),
			zap.String("review", fresh.ReviewStatus))
		return
	}

	// 认领本分钟的计划槽:(template_id, scheduled_slot) 唯一。
	// 进程内重入已被 SkipIfStillRunning 挡住;这里同时挡住多实例同时注册同一模板的双跑,
	// 以及「上一轮超时后 cron 补偿触发」的重复执行 —— 槽位被占直接让路,不产生第二个计费会话。
	slot := time.Now().In(beijingLocation()).Truncate(time.Minute).Format("200601021504")
	run, err := s.autos.ClaimRun(fresh, automation.TriggerCron, slot)
	if err != nil {
		if errors.Is(err, automation.ErrRunSlotTaken) {
			s.log.Info("scheduler: run slot already claimed, skip",
				zap.Int64("id", t.ID), zap.String("slot", slot))
			return
		}
		s.log.Warn("scheduler: claim run failed", zap.Int64("id", t.ID), zap.Error(err))
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), automationexec.GenBudget(fresh.WordCountRange))
	defer cancel()
	if _, err := s.exec.Run(ctx, fresh, run); err != nil {
		s.log.Warn("scheduler: run template failed",
			zap.Int64("id", t.ID), zap.Int64("run_id", run.ID), zap.Error(err))
	}
}

// heartbeat 每 60s 做一次 Reload 兜底,避免遗漏 handler 没主动通知的状态变化。
func (s *Service) heartbeat() {
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-t.C:
			s.safeReload()
		}
	}
}

// safeReload 给心跳的 Reload 套 panic 兜底:heartbeat 是独立 goroutine,不在 cron.Recover 链里,
// Reload panic 既不能掀整个多租户进程、也不该终止心跳循环。按 tick 兜底=panic 后下个 60s 照常重试。
func (s *Service) safeReload() {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("scheduler heartbeat reload panicked (recovered)", zap.Any("panic", r))
		}
	}()
	if err := s.Reload(); err != nil {
		s.log.Warn("scheduler heartbeat reload failed", zap.Error(err))
	}
}

// fingerprint 把 schedule_cron + updated_at 组成"指纹",用于判定是否要重新挂 entry。
func fingerprint(cronExpr string, updatedAt time.Time) uint64 {
	var h uint64 = 1469598103934665603 // FNV-1a 64
	for i := 0; i < len(cronExpr); i++ {
		h ^= uint64(cronExpr[i])
		h *= 1099511628211
	}
	// 把 updated_at 纳秒拌进去(同 cron 表达式但模板内容变了也要重挂)
	ns := uint64(updatedAt.UnixNano())
	for i := 0; i < 8; i++ {
		h ^= ns & 0xFF
		h *= 1099511628211
		ns >>= 8
	}
	return h
}

// zapPrintf 把 cron 库的 Printf 风格日志转成 zap。
type zapPrintf struct {
	z *zap.Logger
}

func (z zapPrintf) Printf(format string, args ...interface{}) {
	// cron 库内部日志比较散,用 sugar 简化
	z.z.Sugar().Infof("[cron] "+format, args...)
}
