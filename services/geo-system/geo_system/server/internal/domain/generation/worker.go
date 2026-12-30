// worker.go 跑后台批量生成 worker,并发数与任务间隔为内部固定值,不再对外暴露调节入口。
//
// 设计:
//   - supervisor goroutine 启动时一次 resize 到目标并发,之后定期巡检维持(避免外部因素导致 worker 异常退出后池子缩水)
//   - 每个 worker goroutine 拥有自己的 stopCh,关闭即退出
//   - 完成一个 job 后无间隔立即拉下一条
//   - 优雅停止:关 stopAll → supervisor resize 到 0 → 各 worker 退出
//
// 不做:
//   - 不中断已开始的 job(LLM API 调用 5min timeout 后自然返回)
//   - 不做跨进程任务窃取(单实例 server)
package generation

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/batchtask"
	"github.com/yuanxujie/geo-system/internal/domain/imagejob"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/infra/queue"
)

const (
	// workerConcurrency 文章生成 worker 并发线程数。
	// 调大可服务更多企业并发,LLM provider 自身有 RPM/TPM 限流,这里不再做额外节流。
	workerConcurrency = 16

	workerSupervisorInterval = 5 * time.Second

	// 僵尸批量任务回收(进程崩溃/部署重启会截断 in-flight 任务,这里定期捞回标 failed)。
	//   reconcileFirstDelay: 启动后先等一会,让队列里幸存的 job 有时间被消费完,避免误判。
	//   reconcileInterval:   之后的巡检周期。
	//   runningStaleAfter:   running 任务 updated_at 多久无推进算僵尸(>单篇 5min 上限留足余量)。
	//   pendingStaleAfter:   队列已空时,pending 任务超过多久算 job 丢失。
	reconcileFirstDelay = 60 * time.Second
	reconcileInterval   = 5 * time.Minute
	// runningStaleAfter:running 任务 updated_at 多久无推进算僵尸。为可选两阶段生成、
	// 标题分析、摘要、网络抖动和后置落库保留宽松窗口。
	runningStaleAfter = 40 * time.Minute
	pendingStaleAfter = 10 * time.Minute
)

// Worker 批量生成消费者。
//
// imageJobs / articles 可为 nil(老调用方未传):此时跳过封面/插图任务,
// 文章正文已保存,用户仍可在文章详情页手动触发 AI 生图补图。
//
// imageJobs 用 atomic.Pointer 而非裸指针:
//   - 当前调用方式是"NewWorker → SetImageJobs → Start",Go 内存模型靠 `go f()`
//     的 happens-before 已经足够保证可见性
//   - 但 SetImageJobs 暴露后,未来如果有人(或测试)想在 worker 跑着的过程中
//     热替换 imageJobs(例如运维触发 imagegen provider 切换),裸指针写就出 race
//   - atomic.Pointer 读侧只多一次原子 Load,代价可忽略,换"未来不踩坑"
//
// PublishIntentCreator 抽象「批量自动发布」出箱写入,由 batchpublish.Service 实现。
// worker 用接口而非直接依赖 batchpublish,保持 generation 域不反向耦合发布域。
type PublishIntentCreator interface {
	CreateIntent(ctx context.Context, tenantID, batchTaskID, articleID int64) error
}

type Worker struct {
	q         *queue.Client
	gen       *Service
	tasks     *batchtask.Service
	imageJobs atomic.Pointer[imagejob.Service]
	articles  *article.Service
	// publishIntents 可为 nil(未开自动发布能力 / 测试):非 nil 且 batch_task.auto_publish=1 时,
	// 文章入库 + 提交配图后写一条 pending 出箱,由 batchpublish 对账 loop 等配图齐后投放媒体广场。
	publishIntents atomic.Pointer[PublishIntentCreator]
	// pricing 可为 nil(测试)。批量生成文章与手动/自动同口径计费:客户扣算力 + 三方分账;
	// 节点模式下中心 serve-time 幂等强扣代理批发(白嫖根治),失败退款。
	pricing *pricing.Service
	log     *zap.Logger

	mu      sync.Mutex
	running []chan struct{} // 每个活动 worker 一个 stopCh
	wg      sync.WaitGroup
	stopAll chan struct{}
	stopped bool

	tenantMu     sync.Mutex
	tenantActive map[int64]bool // 防同企业任务占满本实例全部 worker，给其他企业保留并行能力
}

// NewWorker 构造 worker。
//
// imageJobs / articles 可传 nil — 批量任务仍能生成文章正文,只是 AutoCover /
// AutoInline 字段被静默忽略(打 warn 日志,与 article handler 同口径)。
func NewWorker(
	q *queue.Client,
	gen *Service,
	tasks *batchtask.Service,
	imageJobs *imagejob.Service,
	articles *article.Service,
	pricingSvc *pricing.Service,
	log *zap.Logger,
) *Worker {
	if log == nil {
		log = zap.NewNop()
	}
	w := &Worker{
		q:            q,
		gen:          gen,
		tasks:        tasks,
		articles:     articles,
		pricing:      pricingSvc,
		log:          log,
		stopAll:      make(chan struct{}),
		tenantActive: make(map[int64]bool),
	}
	if imageJobs != nil {
		w.imageJobs.Store(imageJobs)
	}
	return w
}

func (w *Worker) reserveTenant(tenantID int64) bool {
	w.tenantMu.Lock()
	defer w.tenantMu.Unlock()
	if w.tenantActive == nil {
		w.tenantActive = make(map[int64]bool)
	}
	if w.tenantActive[tenantID] {
		return false
	}
	w.tenantActive[tenantID] = true
	return true
}

func (w *Worker) releaseTenant(tenantID int64) {
	w.tenantMu.Lock()
	delete(w.tenantActive, tenantID)
	w.tenantMu.Unlock()
}

// SetPublishIntents 注入「批量自动发布」出箱写入器(app 在 batchpublish 装配后调用)。
// 与 imageJobs 同理用 atomic.Pointer,允许 NewWorker 之后、Start 之前注入。传 nil 等同未启用。
//
// 关于 &p:PublishIntentCreator 是接口类型,atomic.Pointer[接口] 存的是「指向接口的指针」,
// 故须取地址。&p 不是悬空指针 —— Go 的逃逸分析会把地址逃逸出函数的 p 提升到堆上分配、由 GC 管理,
// Load 后解引用始终有效(与 C/C++ 的栈悬挂语义不同)。见 worker_publish_test.go 的回归验证。
func (w *Worker) SetPublishIntents(p PublishIntentCreator) {
	if p == nil {
		w.publishIntents.Store(nil)
		return
	}
	w.publishIntents.Store(&p)
}

// SetImageJobs 给 worker 注入 imagejob 服务。
//
// 出现的背景:app.go 里 imageJobSvc 在 NewWorker 之后才初始化(依赖 uploadsDir
// 等启动期才解析好的配置)。为避免在 NewWorker 处重排大量依赖,提供 setter,
// app 在 imageJobSvc Ready 后、Start() 之前注入即可。
//
// 并发安全:imageJobs 字段是 atomic.Pointer,可在 worker 运行中安全替换。
// 传 nil 会让后续的 submitPostJobs 静默跳过(等同未配置)。
func (w *Worker) SetImageJobs(jobs *imagejob.Service) {
	w.imageJobs.Store(jobs)
}

// Start 起 supervisor goroutine(拉起业务 worker)+ reconcile goroutine(回收僵尸任务)。
func (w *Worker) Start() {
	w.wg.Add(1)
	go w.supervisor()
	w.wg.Add(1)
	go w.reconcileLoop()
	w.log.Info("generation worker supervisor started")
}

// Stop 优雅停止:关 stopAll → supervisor 把所有业务 worker 关掉 → 在 ctx 截止前等 wg.Wait。
//
// ctx 到期仍未停完(有 in-flight 的 LLM 长调用)时不再死等:直接返回,残留 job 对应的
// batch_task 会在下次启动 / 周期巡检里被 reconcile 标 failed。这避免了"优雅停机死等
// 5min/篇,而部署脚本 ~5s 就 kill -9"的错配。
func (w *Worker) Stop(ctx context.Context) {
	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		return
	}
	w.stopped = true
	w.mu.Unlock()

	close(w.stopAll)
	done := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		w.log.Info("generation worker stopped")
	case <-ctx.Done():
		w.log.Warn("generation worker stop deadline exceeded; in-flight jobs left for reconcile",
			zap.Error(ctx.Err()))
	}
}

// reconcileLoop 周期性回收僵尸批量任务(首跑延迟 reconcileFirstDelay,之后每 reconcileInterval)。
func (w *Worker) reconcileLoop() {
	defer w.wg.Done()
	t := time.NewTimer(reconcileFirstDelay)
	defer t.Stop()
	for {
		select {
		case <-w.stopAll:
			return
		case <-t.C:
			w.reconcileOnce()
			t.Reset(reconcileInterval)
		}
	}
}

// reconcileOnce 单次僵尸回收:
//  1. running 但计数长时间无推进 → 进程崩溃截断,标 failed。
//  2. generate 队列已空却仍有 pending → job 丢失(Redis 重启/逐出/从未入队),标 failed。
func (w *Worker) reconcileOnce() {
	if n, err := w.tasks.ReconcileStuckRunning(runningStaleAfter); err != nil {
		w.log.Warn("batch reconcile stuck running failed", zap.Error(err))
	} else if n > 0 {
		w.log.Info("batch reconcile: marked stuck running tasks failed", zap.Int64("count", n))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	qlen, err := w.q.Length(ctx, queue.NameGenerate)
	cancel()
	if err != nil {
		w.log.Warn("batch reconcile: queue length check failed", zap.Error(err))
		return
	}
	if qlen == 0 {
		if m, err := w.tasks.FailStalePending(pendingStaleAfter); err != nil {
			w.log.Warn("batch reconcile fail stale pending failed", zap.Error(err))
		} else if m > 0 {
			w.log.Info("batch reconcile: marked stale pending tasks failed (queue empty)", zap.Int64("count", m))
		}
	}
}

// supervisor 周期性巡检业务 worker 池,确保维持目标并发。
func (w *Worker) supervisor() {
	defer w.wg.Done()

	// 启动立即 resize 一次(避免等首个 ticker)
	w.resize(workerConcurrency)

	t := time.NewTicker(workerSupervisorInterval)
	defer t.Stop()
	for {
		select {
		case <-w.stopAll:
			w.resize(0) // 关闭所有业务 worker
			return
		case <-t.C:
			w.resize(workerConcurrency)
		}
	}
}

// resize 把活动 worker 数对齐到 target。
func (w *Worker) resize(target int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	cur := len(w.running)
	switch {
	case target > cur:
		for i := cur; i < target; i++ {
			stop := make(chan struct{})
			w.running = append(w.running, stop)
			w.wg.Add(1)
			go w.loop(i, stop)
		}
		w.log.Info("worker pool scaled up", zap.Int("from", cur), zap.Int("to", target))
	case target < cur:
		// 关闭尾部多余的
		for i := target; i < cur; i++ {
			close(w.running[i])
		}
		w.running = w.running[:target]
		w.log.Info("worker pool scaled down", zap.Int("from", cur), zap.Int("to", target))
	}
}

// loop 单个业务 worker 主循环。
//
// 退出条件:stop 关闭(被 supervisor scale down 或 stopAll → resize(0) 调到)。
func (w *Worker) loop(id int, stop chan struct{}) {
	defer w.wg.Done()
	for {
		select {
		case <-stop:
			return
		default:
		}
		// BRPOP 5s 超时让我们能定期检查 stop
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		job, err := w.q.BlockingPopGenerate(ctx, 5*time.Second)
		cancel()
		if err != nil {
			if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				w.log.Warn("worker brpop error", zap.Int("id", id), zap.Error(err))
				// 避免连续打满 Redis;sleep 期间响应 stop
				select {
				case <-stop:
					return
				case <-time.After(time.Second):
				}
			}
			continue
		}
		if job == nil {
			continue
		}
		w.process(id, job)
	}
}

func (w *Worker) process(id int, job *queue.GenerateJob) {
	w.log.Info("worker process",
		zap.Int("worker", id),
		zap.Int64("batch_task_id", job.BatchTaskID),
		zap.Int64("tenant_id", job.TenantID),
		zap.String("title", job.Title),
	)

	// 计数不变式:一条 job 无论以何种路径离开 process(正常 / 早退 / panic),都必须对所属
	// batch_task 恰好计一次数(成功或失败)。否则 succeeded+failed 永远凑不齐 total →
	// MarkDoneIfComplete 永不触发 → 任务永久卡 running(根因 R3)。
	// counted 守卫 + defer 兜底保证这一点;defer 末尾统一 MarkDoneIfComplete。
	counted := false
	countFailed := func() {
		if counted {
			return
		}
		counted = true
		if err := w.tasks.IncFailed(job.BatchTaskID); err != nil {
			w.log.Error("IncFailed", zap.Error(err))
		}
	}
	defer func() {
		// 单条 job 的 panic 不再 crash 整个进程(根因 R4):recover 后兜底计 failed。
		if r := recover(); r != nil {
			w.log.Error("worker process panic recovered",
				zap.Int("worker", id),
				zap.Int64("batch_task_id", job.BatchTaskID),
				zap.Any("panic", r))
			countFailed()
		}
		if err := w.tasks.MarkDoneIfComplete(job.BatchTaskID); err != nil {
			w.log.Warn("MarkDoneIfComplete", zap.Error(err))
		}
	}()

	bt, err := w.tasks.GetSystem(job.BatchTaskID)
	if err != nil {
		// 取任务失败(DB 抖动)也要计数,否则这一篇永久缺一个计数(根因 R3)。
		w.log.Error("worker GetSystem", zap.Int64("batch_task_id", job.BatchTaskID), zap.Error(err))
		countFailed()
		return
	}
	if batchtask.IsTerminal(bt.Status) {
		// 任务已 canceled/failed/done(用户取消或被僵尸回收标 failed):这条迟到 job 不再计数,
		// 直接丢弃(计数语义只对 running 有效,避免把终态任务的计数搞乱)。
		w.log.Info("batch task already terminal, skip job",
			zap.Int64("batch_task_id", job.BatchTaskID), zap.String("status", bt.Status))
		return
	}
	// 一个企业在本实例最多占一个 worker；同企业其余 job 放回 Redis 队尾。
	// 这样即使某企业一次提交很多篇，也不会让 16 个 worker 全部阻塞在同一租约上，
	// 其他企业仍能立即被消费并与之并行。
	if !w.reserveTenant(job.TenantID) {
		requeueCtx, requeueCancel := context.WithTimeout(context.Background(), 5*time.Second)
		requeueErr := w.q.EnqueueGenerate(requeueCtx, []queue.GenerateJob{*job})
		requeueCancel()
		if requeueErr != nil {
			w.log.Warn("batch worker: requeue same-tenant job failed",
				zap.Int64("batch_task_id", job.BatchTaskID), zap.Int64("tenant", job.TenantID), zap.Error(requeueErr))
			countFailed()
		} else {
			time.Sleep(10 * time.Millisecond)
		}
		return
	}
	defer w.releaseTenant(job.TenantID)

	// 批量任务以落库快照为权威：所有文章共用提交时锁定的提示词。
	// 单篇后台任务仍只看 job 开关，并在真正执行时读取当时的活动提示词。
	optimizeForLLM, rewriteSnapshot := rewriteConfigForJob(bt, job)

	// 兜底会话计费 id:正常由入队时设好;但部署前残留在 Redis 的旧 job、或入队时 rand 极罕见失败,
	// 可能 BillRefID==0。多个 0-ref job 会在 nodeChargeAlreadySettled 按 ("article",0) 互相碰撞 →
	// 除首篇外漏扣=白嫖。故此处为 0 时补发一个唯一 ref(本系统队列不重投,worker 内补发不影响幂等);
	// 补发再失败(rand 双重失败,近乎不可能)则判本篇失败,绝不带 0-ref 进入计费。
	if w.pricing != nil && job.BillRefID <= 0 {
		if job.BillRefID = pricing.NewBillRefID(); job.BillRefID <= 0 {
			w.log.Warn("batch worker: 会话计费 id 初始化失败,跳过本篇",
				zap.Int64("batch_task_id", job.BatchTaskID), zap.Int64("tenant", job.TenantID))
			countFailed()
			return
		}
	}

	// 单次生成:按目标上限估算最终计费档位预检;成稿后按实际 Markdown 字符数复核。
	estimatedUnits := EstimatedGenerationBillingUnits(job.WordCountRange, optimizeForLLM)
	// 计费预检(与手动/自动同口径):节点模式查【客户本地算力 + 代理中心算力】,不足则本篇判失败、
	// 不浪费生成,也不让代理被白扣。中心模式查客户本地。
	if w.pricing != nil {
		if _, ok := w.pricing.CheckCreditEnoughN(job.TenantID, pricing.ActionArticle, estimatedUnits); !ok {
			w.log.Warn("batch worker: 算力不足,跳过本篇生成",
				zap.Int64("batch_task_id", job.BatchTaskID), zap.Int64("tenant", job.TenantID))
			countFailed()
			return
		}
	}

	// 同一企业严格 FIFO 串行。任务拿到租约前保持 pending,避免 UI 把排队误报成正在调模型。
	waitDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-waitDone:
				return
			case <-ticker.C:
				if err := w.tasks.TouchPending(job.BatchTaskID); err != nil {
					w.log.Warn("batch worker: touch queued task failed",
						zap.Int64("batch_task_id", job.BatchTaskID), zap.Error(err))
				}
			}
		}
	}()
	lease, err := w.gen.AcquireTenant(context.Background(), job.TenantID)
	close(waitDone)
	if err != nil {
		w.log.Warn("batch worker: acquire tenant generation queue failed",
			zap.Int64("batch_task_id", job.BatchTaskID), zap.Int64("tenant", job.TenantID), zap.Error(err))
		countFailed()
		return
	}
	defer lease.Release()
	// 用户可能在排队期间取消任务；取得租约后必须再读一次终态，不能继续调用模型。
	latest, latestErr := w.tasks.GetSystem(job.BatchTaskID)
	if latestErr != nil {
		w.log.Error("worker recheck task after queue", zap.Int64("batch_task_id", job.BatchTaskID), zap.Error(latestErr))
		countFailed()
		return
	}
	if batchtask.IsTerminal(latest.Status) {
		w.log.Info("batch task became terminal while queued, skip job",
			zap.Int64("batch_task_id", job.BatchTaskID), zap.String("status", latest.Status))
		return
	}
	if err := w.tasks.MarkRunning(job.BatchTaskID); err != nil {
		w.log.Warn("MarkRunning failed (may already be running)",
			zap.Int64("batch_task_id", job.BatchTaskID), zap.Error(err))
	}

	// 单阶段 240s;可选二次优化使用两阶段总预算。租约上下文让 generation/llm
	// 内层调用复用本次所有权,不会对自己二次排队。
	ctx, cancel := context.WithTimeout(lease.Context(context.Background()), GenerationTimeout(optimizeForLLM, 30*time.Minute))
	defer cancel()
	req := Req{
		TenantID:              job.TenantID,
		BatchTaskID:           job.BatchTaskID,
		KeywordGroupID:        job.KeywordGroupID,
		CategoryID:            job.CategoryID,
		Title:                 job.Title,
		BodyDrivenTitle:       job.BodyDrivenTitle,
		TitleAddTimeLabel:     job.TitleAddTimeLabel,
		TitleOptimize:         job.TitleOptimize,
		TitleIncludeBrand:     job.TitleIncludeBrand,
		Keywords:              job.Keywords,
		PromptTemplateID:      job.PromptTemplateID,
		PromptCode:            job.PromptCode,
		Model:                 job.Model,
		Variables:             job.Variables,
		UseRAG:                job.UseRAG,
		TopK:                  job.TopK,
		KnowledgeItemIDs:      job.KnowledgeItemIDs,
		ConversionGoalID:      job.ConversionGoalID,
		IncludeContactInfo:    job.IncludeContactInfo,
		GenerateSummary:       job.GenerateSummary,
		AnalyzeTargetCustomer: job.AnalyzeTargetCustomer,
		SensitivePhrases:      job.SensitivePhrases,
		WordCountRange:        job.WordCountRange,
		AutoInline:            job.AutoInline,
		OptimizeForLLM:        optimizeForLLM,
		RewritePromptSnapshot: rewriteSnapshot,
		CreatedBy:             job.CreatedBy,
		// 白嫖根治:入队时已定的会话计费 id;中心 serve-time 据此幂等强扣代理批发。
		BillAction: pricing.ActionArticle,
		BillRefID:  job.BillRefID,
	}
	// 面向客户语境(批量按所选矩阵透传):有任一非空才注入。
	if job.TargetCustomerCategory != "" || len(job.TargetCustomerIndustries) > 0 || job.TargetCustomerAnalysis != "" {
		req.TargetCustomer = &TargetCustomerCtx{
			Category:   job.TargetCustomerCategory,
			Industries: job.TargetCustomerIndustries,
			Regions:    job.TargetCustomerRegions,
			Analysis:   job.TargetCustomerAnalysis,
		}
	}

	res, genErr := w.gen.Generate(ctx, req)
	if genErr != nil || res == nil || res.Article == nil {
		// 失败(含空生成):按已 attempted 的段数冲销中心 serve-time 对代理的预扣(中心模式 no-op)。
		if w.pricing != nil {
			w.pricing.RefundNodeServeChargeN(
				pricing.ActionArticle, job.BillRefID, AttemptedBillingUnitsForRefund(res),
			)
		}
		if genErr == nil {
			genErr = errors.New("生成内容为空")
		}
		w.log.Error("generation failed",
			zap.Int64("batch_task_id", job.BatchTaskID),
			zap.Error(genErr))
		countFailed()
		return
	}
	art := res.Article
	inlineHandled := !job.AutoInline
	defer func() {
		if !inlineHandled && w.articles != nil {
			if err := w.articles.RemoveAllInlinePlaceholders(art.TenantID, art.ID); err != nil {
				w.log.Warn("batch worker: cleanup unresolved inline placeholders failed",
					zap.Int64("article_id", art.ID), zap.Error(err))
			}
		}
	}()
	// 非空结果一律按最终 Markdown 每 5000 非空白字符一档结算;疑似截断稿也计费,但保持 draft。
	if w.pricing != nil {
		if _, ok := w.pricing.CheckCreditEnoughN(job.TenantID, pricing.ActionArticle, res.BilledSegments); !ok {
			w.pricing.RefundNodeServeChargeN(pricing.ActionArticle, job.BillRefID, res.AttemptedSegments)
			if w.articles != nil {
				_ = w.articles.MarkBillingHold(job.TenantID, art.ID, "最终字数对应的算力余额不足，文章已保存为计费暂缓草稿")
			}
			w.log.Warn("batch worker: final billing units exceed balance",
				zap.Int64("batch_task_id", job.BatchTaskID), zap.Int64("article_id", art.ID), zap.Int("billing_units", res.BilledSegments))
			countFailed()
			return
		}
		if cerr := w.pricing.ChargeCreditConsumeN(job.TenantID, pricing.ActionArticle, "article", job.BillRefID, res.BilledSegments, job.CreatedBy); cerr != nil {
			w.pricing.RefundNodeServeChargeN(pricing.ActionArticle, job.BillRefID, res.AttemptedSegments)
			if w.articles != nil {
				_ = w.articles.MarkBillingHold(job.TenantID, art.ID, "生成扣费失败，文章已保存为计费暂缓草稿")
			}
			w.log.Warn("batch worker: article credit charge failed",
				zap.Int64("batch_task_id", job.BatchTaskID), zap.Int64("article_id", art.ID),
				zap.Int64("bill_ref", job.BillRefID), zap.Int("billing_units", res.BilledSegments), zap.Error(cerr))
			countFailed()
			return
		}
	}
	if len(res.QualityWarnings) > 0 {
		w.log.Warn("batch worker: generation completed with non-blocking warnings",
			zap.Int64("batch_task_id", job.BatchTaskID),
			zap.Int64("article_id", art.ID),
			zap.Strings("quality_warnings", res.QualityWarnings))
	}
	if !res.Complete {
		w.log.Warn("batch worker: generated article is incomplete; kept as draft",
			zap.Int64("batch_task_id", job.BatchTaskID), zap.Int64("article_id", art.ID),
			zap.String("finish_reason", res.FinishReason), zap.Int("visible_word_count", res.VisibleWordCount))
		countFailed()
		return
	}
	counted = true
	if err := w.tasks.IncSucceeded(job.BatchTaskID); err != nil {
		w.log.Error("IncSucceeded", zap.Error(err))
	}
	// 文章入库后异步提交 AI 配图任务:不阻塞下一篇出队,失败仅 warn。
	// 使用独立 ctx(不复用生成 ctx) — Submit 内部会自己起 worker。
	w.submitPostJobs(context.Background(), job, art)
	inlineHandled = true

	// 批量自动发布:文章 + 配图任务都已提交后,写一条 pending 出箱意图。
	// 必须在 submitPostJobs 之后 —— 确保配图任务已入库,batchpublish 对账判「配图是否齐」才准确,
	// 不会在配图任务入库前抢跑空投。配图齐后由 batchpublish 对账 loop 投放媒体广场。
	if bt.AutoPublish == 1 {
		if pc := w.publishIntents.Load(); pc != nil {
			if err := (*pc).CreateIntent(context.Background(), art.TenantID, job.BatchTaskID, art.ID); err != nil {
				w.log.Warn("batch worker: create publish intent failed",
					zap.Int64("batch_task_id", job.BatchTaskID),
					zap.Int64("article_id", art.ID), zap.Error(err))
			}
		}
	}
}

// rewriteConfigForJob keeps task/job compatibility explicit. Batch tasks use
// their persisted flag and immutable prompt snapshot as the authority; single
// background jobs continue to resolve the active prompt at execution time.
func rewriteConfigForJob(bt *batchtask.BatchTask, job *queue.GenerateJob) (bool, *RewritePromptSnapshot) {
	if job == nil {
		return false, nil
	}
	if bt == nil || bt.Kind != batchtask.KindBatch {
		return job.OptimizeForLLM, nil
	}
	if bt.OptimizeForLLM != 1 {
		return false, nil
	}
	return true, &RewritePromptSnapshot{
		Content: bt.RewritePromptContent,
		Version: bt.RewritePromptVersion,
	}
}

// maxInlineImagesPerArticle 单篇文章最多触发多少个 inline 占位符生图任务。
// 与 article handler / automationexec 保持一致(8 张),避免 LLM 一次产出几十张刷生图额度。
const maxInlineImagesPerArticle = 8

// submitPostJobs 文章入库后的后置任务:按 job.AutoCover / AutoInline 提交 imagejob。
//
// imageJobs / articles 任一为 nil 或 Service 未 Ready → 静默跳过,文章正文不受影响,
// 用户可在文章详情页手动触发 AI 生图补图,与 article handler 同语义。
//
// 只 Load 一次:整段后置逻辑用同一个 imageJobs 实例,避免热替换时半段用新半段用旧。
func (w *Worker) submitPostJobs(ctx context.Context, job *queue.GenerateJob, art *article.Article) {
	if art == nil {
		return
	}
	jobs := w.imageJobs.Load()
	if jobs == nil || !jobs.Ready() {
		if job.AutoInline && w.articles != nil {
			if err := w.articles.RemoveAllInlinePlaceholders(art.TenantID, art.ID); err != nil {
				w.log.Warn("batch worker: image service unavailable; cleanup inline placeholders failed",
					zap.Int64("article_id", art.ID), zap.Error(err))
			}
		}
		return
	}
	if job.AutoCover {
		if _, err := jobs.Submit(ctx, imagejob.SubmitInput{
			TenantID:  art.TenantID,
			UserID:    job.CreatedBy,
			Scene:     imagejob.SceneArticleCover,
			RelatedID: art.ID,
			PromptRaw: art.Title,
			Keywords:  job.Keywords,
			AutoSave:  true,
			// EffectiveSourceMode:企业「AI 生图」开关关闭时 'ai' 降级 'gallery',自动链路不报错。
			SourceMode:        jobs.EffectiveSourceMode(art.TenantID, job.CoverImageSource),
			GalleryCategoryID: job.CoverGalleryCategoryID,
		}); err != nil {
			w.log.Warn("batch worker: submit article cover job failed",
				zap.Int64("article_id", art.ID), zap.Error(err))
		}
	}
	if job.AutoInline && w.articles != nil {
		source := art.ContentMD
		if source == "" {
			source = art.Content
		}
		placeholders := article.ExtractInlinePlaceholders(source)
		if len(placeholders) > maxInlineImagesPerArticle {
			excess := placeholders[maxInlineImagesPerArticle:]
			placeholders = placeholders[:maxInlineImagesPerArticle]
			for _, ph := range excess {
				if err := w.articles.RemoveInlinePlaceholder(art.TenantID, art.ID, ph.Seq); err != nil {
					w.log.Warn("batch worker: remove excess inline placeholder failed",
						zap.Int64("article_id", art.ID), zap.String("seq", ph.Seq), zap.Error(err))
				}
			}
		}
		for _, ph := range placeholders {
			prompt := ph.Alt
			if prompt == "" {
				prompt = art.Title
			}
			if _, err := jobs.Submit(ctx, imagejob.SubmitInput{
				TenantID:          art.TenantID,
				UserID:            job.CreatedBy,
				Scene:             imagejob.SceneArticleInline,
				RelatedID:         art.ID,
				PromptRaw:         prompt,
				InlineSeq:         ph.Seq,
				AutoSave:          false, // 正文插图不污染图库
				SourceMode:        jobs.EffectiveSourceMode(art.TenantID, job.InlineImageSource),
				GalleryCategoryID: job.InlineGalleryCategoryID,
			}); err != nil {
				w.log.Warn("batch worker: submit inline image job failed",
					zap.Int64("article_id", art.ID), zap.String("seq", ph.Seq), zap.Error(err))
			}
		}
	}
}

// CurrentConcurrency 当前实际活动的 worker 数(给状态页用)。
func (w *Worker) CurrentConcurrency() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.running)
}
