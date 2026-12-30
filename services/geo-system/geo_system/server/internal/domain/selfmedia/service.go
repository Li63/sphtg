package selfmedia

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-rod/rod"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

// 错误。
var (
	ErrNotFound             = errors.New("not found")
	ErrPlatformDisabled     = errors.New("platform_disabled")
	ErrFeatureDisabled      = errors.New("企业未开通自媒体发文")
	ErrProxyUnavailable     = errors.New("当前没有可用代理 IP，请联系管理员检查代理池")
	ErrAcceptanceLocked     = errors.New("真站验收记录是一次性提交凭证，不能重试或删除")
	ErrFinalSubmitProtected = errors.New("存在最终提交检查点或平台回执，请先登录平台人工核验，禁止重试")
	// ErrDuplicateNoRetry:该失败记录是「去重跳过」(error_code=duplicate),且文章仍在别处发布/排队,
	// 重试只会被去重兜底再次标 duplicate 空转 —— 拒绝重试并提示用户。
	ErrDuplicateNoRetry                = errors.New("该文章已在其它平台账号发布,无需重试本条(全网去重);如要改投其它平台请到「自媒体·发布设置」切换去重模式")
	ErrRetryNotSafe                    = errors.New("仅明确发生在最终提交前的可恢复故障可重试；当前失败需人工核验")
	ErrExecutionChannelLocked          = errors.New("只有排队中的任务可以切换执行渠道")
	ErrOrphanGuardConfirmationRequired = errors.New("必须明确确认旧浏览器和执行进程已停止")
	ErrOrphanGuardNotClearable         = errors.New("该账号操作保护不是可人工解除的孤儿状态")
)

// 对账参数。
const (
	reconcileFirstDelay      = 15 * time.Second
	reconcileInterval        = 30 * time.Second
	reconcileBatchSize       = 50
	platformFailureWindow    = 10 * time.Minute
	platformFailureCooldown  = 30 * time.Minute
	platformFailureThreshold = 3
	publishTimeout           = 6 * time.Minute
	manualInterventionBudget = 10 * time.Minute
	// workerHardTimeout 单条发布 worker 的硬看门狗超时:超过此时长仍未返回,判定 worker 卡死
	// (多半卡在不响应 ctx 的底层 CDP/建页调用),放弃那个 goroutine、记录 unknown,
	// 并持久锁定真实账号的浏览器槽。必须 > publishTimeout(给正常 ctx 超时路径收尾余量),又
	// < staleRunningAfter(僵尸回收只兜「进程重启」的跨进程残留,不该先于看门狗触发)。
	workerHardTimeout = publishTimeout + 2*time.Minute // 8min
	// staleRunningAfter:running 超过此时长视为僵尸(进程崩溃留下),回退 failed。
	staleRunningAfter = 12 * time.Minute
	recoverEveryTicks = 10 // 每 N 轮跑一次僵尸回收
	maxStepHistory    = 40
	// imageWaitCap:发布前等该文章异步配图(封面/插图)最久多长时间。
	// 自动任务在文章 approved 时即派发发布记录,此刻生图任务可能还在跑;
	// 等图齐再发,发出去的才是带图成品。超时(生图卡死/僵尸)兜底强发,宁可少图也别永远 pending。
	// 与 batchpublish.imageWaitCap 同口径(imagejob worker 上限 12min + 僵尸回收 15min)。
	imageWaitCap = 30 * time.Minute

	recoveredPanicEvent       = "panic_recovered"
	manualBrowserPanicMessage = "内部异常: 手动浏览任务已终止"
	publishWorkerPanicMessage = "内部异常: 发布任务已终止"
	loginWorkerPanicMessage   = "内部异常: 登录任务已终止"
)

// recoveredPanicType returns type-only diagnostics without invoking Error,
// String, or any other method on an untrusted recovered panic payload.
func recoveredPanicType(value any) string {
	t := reflect.TypeOf(value)
	if t == nil {
		return "unknown"
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Name() == "" {
		return t.Kind().String()
	}
	if t.PkgPath() == "" {
		return t.Name()
	}
	return t.PkgPath() + "." + t.Name()
}

// Service 自媒体发文编排域服务。
//
// 复用 platform_accounts(账号 + 加密 cookies)与 publish_records(发布记录/任务队列);
// 发布机制在各 platform.Publisher 子包,本服务只做编排 + 发布前逐平台校验 + 登录/调度 + 实时观看。
// WechatNotifier 自媒体单平台发布结果的微信公众号推送钩子。由 app.go 注入 wechatmp.Service;nil=不推送。
type WechatNotifier interface {
	NotifySelfMediaResult(ctx context.Context, tenantID int64, platformName, title string, ok bool, listPath string)
}

// SetWechatNotifier 注入微信公众号推送钩子(自媒体单平台发布成功推送运营关注者)。
func (s *Service) SetWechatNotifier(n WechatNotifier) { s.wechat = n }

type Service struct {
	db       *gorm.DB
	provider platform.BrowserProvider
	accounts *platformaccount.Service
	articles *article.Service
	tenants  *tenant.Service
	settings *systemsettings.Service
	proxies  *proxy.Service         // 出站代理池:企业固定出口 IP(可为 nil=不启用代理)
	captcha  platform.CaptchaSolver // 可选:B站字符验证码 OCR
	log      *zap.Logger
	wechat   WechatNotifier // 微信公众号推送钩子(自媒体单平台发布成功);app.go 注入;nil=不推送

	uploadsDir string
	publicBase string

	rootCtx context.Context
	cancel  context.CancelFunc

	globalLim *concurrentLimiter
	tenantLim *tenantLimiters

	// 实时浏览器页面句柄:viewer handler 据此 screencast(reuse metric prober.RunViewer)。
	sessionPagesMu sync.RWMutex
	sessionPages   map[int64]*rod.Page // 登录会话ID → page(用户在 viewer 里自助登录)
	recordPagesMu  sync.RWMutex
	recordPages    map[int64]*rod.Page // 发布记录ID → page(只读观看发文过程)

	// recordCancels:发布记录ID → 该记录在途 worker 的 cancel(runWorker 注册/收尾清理)。
	// 供用户「中断并删除发布中任务」用:cancel 叫醒 ctx-bound 的底层 CDP 调用 + 关页面,worker 随之收尾、
	// 释放两层并发名额。进程重启后的僵尸 running 在新进程无句柄(nil),直接删 DB 行即可(由 recoverStaleRunning 兜底)。
	recordCancelsMu sync.Mutex
	recordCancels   map[int64]onlineRecordCancel
	// hardTimedOut serializes the watchdog decision with the worker's ordinary
	// failure/failover path. Once an ID is present, an abandoned goroutine may
	// return but can never terminalize or manufacture a sibling task.
	hardTimeoutMu sync.Mutex
	hardTimedOut  map[onlineWorkerAttemptKey]struct{}

	loginWorkersMu sync.Mutex
	loginWorkers   map[int64]context.CancelFunc
	loginViewers   map[int64]*platform.ViewerSession
	manualDoneMu   sync.Mutex
	manualDone     map[int64]chan struct{} // 手动浏览 worker 清理完成信号,关闭/保存后再释放账号锁
	inspectionMu   sync.Mutex
	inspections    map[string]*dryRunInspection

	// 浏览器引擎路由(纯新增):默认 nil → 恒走 platform.Build(go,行为不变)。
	pyClient     *pybrowser.Client
	engineRouter *browserengine.Resolver
	optionClient selfmediaConfigOptionsClient

	// selfCallbackBase:engine=python 发文进度回调的回环 base(http://127.0.0.1:<port>;空=不回调)。
	// recordStepSinks:发布记录ID → 步骤回流闭包(=runPublish 的 opts.OnStep);Python 经 HTTP 回调喂步骤。
	selfCallbackBase    string
	recordStepSinksMu   sync.Mutex
	recordStepSinks     map[int64]onlineStepSink
	viewerMu            sync.RWMutex
	viewerInteractive   map[int64]bool
	interventionPending map[int64]bool

	// unknownVerifier has no publishing surface: it may only list/read already
	// submitted content. The mutex also prevents overlapping reconciliation
	// batches when a management-page lookup lasts longer than one scheduler tick.
	unknownReconcileMu      sync.Mutex
	unknownVerifier         UnknownReadOnlyVerifier
	unknownReconcileRunning bool
	unknownReconcileNext    map[int64]time.Time
	// Round-robin scan cursor keeps older unresolved submissions in rotation.
	unknownReconcileCursorID int64
	// Safe-probe evidence is valid only for this process boot and may be
	// overridden fail-closed in memory when persisting a new failure is
	// temporarily unavailable. A restart therefore requires a fresh dry-run.
	safeProbeBootAt     time.Time
	safeProbeOverrideMu sync.RWMutex
	safeProbeFailures   map[string]safeProbeOutcome
	// failureCircuitFailures is a process-local fail-closed latch for a
	// platform whose durable circuit event could not be committed. It prevents
	// other accounts from being claimed while persistence is unavailable.
	failureCircuitOverrideMu sync.RWMutex
	failureCircuitFailures   map[string]struct{}
	// Scheduler diagnostics contain only fixed stages and bounded counts.
	schedulerStage          atomic.Int32
	schedulerDiagMu         sync.Mutex
	schedulerDiagLast       time.Time
	schedulerRolloutDenied  atomic.Int64
	schedulerCircuitBlocked atomic.Int64
	schedulerAccountBlocked atomic.Int64
	schedulerImagesBlocked  atomic.Int64
	schedulerClaimRejected  atomic.Int64
	schedulerClaimed        atomic.Int64
}

type onlineStepSink struct {
	attemptID    string
	fn           func(step, submitState string) error
	bind         func(childHash string) error
	bindSohuFull func(childHash, parentHash string) error
	bindToutiao  func(subjectHash string) error
	bindBaijia   func(subjectHash string) error
}

type onlineWorkerAttemptKey struct {
	recordID  int64
	attemptID string
}

type onlineRecordCancel struct {
	attemptID string
	cancel    context.CancelFunc
}

func onlineWorkerKey(recordID int64, attemptID []string) onlineWorkerAttemptKey {
	key := onlineWorkerAttemptKey{recordID: recordID}
	if len(attemptID) > 0 {
		key.attemptID = attemptID[0]
	}
	return key
}

// SetEngineRouting 注入浏览器引擎路由(纯新增)。未注入时恒走 go(行为不变)。
func (s *Service) SetEngineRouting(c *pybrowser.Client, r *browserengine.Resolver) {
	s.pyClient = c
	s.engineRouter = r
	s.optionClient = c
}

// SetCallbackBase 注入本服务回环回调 base(app.go 据 cfg.Server.Addr 推导)。
// engine=python 发文时 Python 经此 base 拼出的端点回流进度;空=不回调(降级为只有首尾两帧)。
func (s *Service) SetCallbackBase(base string) { s.selfCallbackBase = base }

// publishCallbackURL 拼 engine=python 发文进度回调地址;未配 base 返回空(降级:无中途进度)。
func (s *Service) publishCallbackURL() string {
	if s.selfCallbackBase == "" {
		return ""
	}
	return strings.TrimRight(s.selfCallbackBase, "/") + "/internal/selfmedia/publish-progress"
}

// captchaSolveURL 拼 engine=python 发文遇验证码时的打码识别端点;未配 base 返回空(降级:Python 遇码回落人工)。
func (s *Service) captchaSolveURL() string {
	if s.selfCallbackBase == "" {
		return ""
	}
	return strings.TrimRight(s.selfCallbackBase, "/") + "/internal/selfmedia/captcha/solve"
}

// registerStepSink / unregisterStepSink:runPublish 注册本记录的步骤回流闭包(=opts.OnStep),
// 收尾 defer 注销 → 终态后迟到的 python 回调经 OnRecordStep 找不到 sink 自然 no-op。
func (s *Service) registerStepSink(recordID int64, attemptID string, fn func(step, submitState string) error, bind ...func(string) error) {
	s.recordStepSinksMu.Lock()
	if s.recordStepSinks == nil {
		s.recordStepSinks = map[int64]onlineStepSink{}
	}
	sink := onlineStepSink{attemptID: attemptID, fn: fn}
	if len(bind) >= 1 {
		sink.bind = bind[0]
	}
	if len(bind) >= 2 {
		sink.bindToutiao = bind[1]
	}
	if len(bind) >= 3 {
		sink.bindBaijia = bind[2]
	}
	s.recordStepSinks[recordID] = sink
	s.recordStepSinksMu.Unlock()
}

func (s *Service) setSohuFullSink(recordID int64, attemptID string, fn func(childHash, parentHash string) error) {
	s.recordStepSinksMu.Lock()
	if sink, ok := s.recordStepSinks[recordID]; ok && sink.attemptID == attemptID {
		sink.bindSohuFull = fn
		s.recordStepSinks[recordID] = sink
	}
	s.recordStepSinksMu.Unlock()
}

func (s *Service) unregisterStepSink(recordID int64, attemptID string) {
	s.recordStepSinksMu.Lock()
	if sink, ok := s.recordStepSinks[recordID]; ok && sink.attemptID == attemptID {
		delete(s.recordStepSinks, recordID)
	}
	s.recordStepSinksMu.Unlock()
}

// OnRecordStep 供内部回调 handler 调用:把 Python 回流的当前步骤喂给 runPublish 注册的 sink。
// 找不到 sink(记录已收尾/非 python/进程重启失忆)返回 found=false；handler 对严格最终
// 检查点回 409，使 Python 必须停在点击前。sink 内的 stepMu 同时串行化快照与落库。
func (s *Service) OnRecordStep(recordID int64, attemptID, step, submitState string) (bool, error) {
	step = strings.TrimSpace(step)
	if step == "" {
		return false, errors.New("发布步骤不能为空")
	}
	s.recordStepSinksMu.Lock()
	sink, ok := s.recordStepSinks[recordID]
	s.recordStepSinksMu.Unlock()
	if ok && sink.attemptID == attemptID && sink.fn != nil {
		submitState = strings.TrimSpace(submitState)
		if submitState == submitStateFinalStarted {
			s.setRecordViewerInteractive(recordID, false)
		}
		return true, sink.fn(step, submitState)
	}
	return false, nil
}

// OnRecordSohuChildBinding persists a verified runtime child identity before
// the first editor write. A late or wrong-attempt callback can never bind it.
func (s *Service) OnRecordSohuChildBinding(recordID int64, attemptID, childHash string, parentSubjectHash ...string) (bool, error) {
	parentHash := ""
	if len(parentSubjectHash) > 0 {
		parentHash = strings.TrimSpace(parentSubjectHash[0])
	}
	if attemptID == "" || !sohuHexHash.MatchString(childHash) ||
		(parentHash != "" && !sohuHexHash.MatchString(parentHash)) {
		return false, errors.New("搜狐子账号绑定请求无效")
	}
	s.recordStepSinksMu.Lock()
	sink, ok := s.recordStepSinks[recordID]
	s.recordStepSinksMu.Unlock()
	if ok && sink.attemptID == attemptID {
		if sink.bindSohuFull != nil {
			return true, sink.bindSohuFull(childHash, parentHash)
		}
		if sink.bind != nil {
			return true, sink.bind(childHash)
		}
	}
	return false, nil
}

// NewService 构造服务。provider 为 *browser.Manager 经 browser.NewProvider 适配的 BrowserProvider。
func NewService(
	db *gorm.DB,
	provider platform.BrowserProvider,
	accounts *platformaccount.Service,
	articles *article.Service,
	tenants *tenant.Service,
	settings *systemsettings.Service,
	proxies *proxy.Service,
	uploadsDir, publicBase string,
	log *zap.Logger,
) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		db:                     db,
		provider:               provider,
		accounts:               accounts,
		articles:               articles,
		tenants:                tenants,
		settings:               settings,
		proxies:                proxies,
		log:                    log,
		uploadsDir:             uploadsDir,
		publicBase:             publicBase,
		rootCtx:                ctx,
		cancel:                 cancel,
		globalLim:              newLimiter(defaultPublishConcurrency),
		tenantLim:              newTenantLimiters(defaultPerTenantConcurrency),
		sessionPages:           map[int64]*rod.Page{},
		recordPages:            map[int64]*rod.Page{},
		recordCancels:          map[int64]onlineRecordCancel{},
		hardTimedOut:           map[onlineWorkerAttemptKey]struct{}{},
		loginWorkers:           map[int64]context.CancelFunc{},
		loginViewers:           map[int64]*platform.ViewerSession{},
		manualDone:             map[int64]chan struct{}{},
		recordStepSinks:        map[int64]onlineStepSink{},
		viewerInteractive:      map[int64]bool{},
		interventionPending:    map[int64]bool{},
		unknownReconcileNext:   map[int64]time.Time{},
		safeProbeBootAt:        time.Now().UTC(),
		safeProbeFailures:      map[string]safeProbeOutcome{},
		failureCircuitFailures: map[string]struct{}{},
	}
}

// SetCaptcha 注入可选验证码识别器(B站字符码)。
func (s *Service) SetCaptcha(c platform.CaptchaSolver) { s.captcha = c }

// Logger 暴露 logger 给 handler(viewer WS 用)。
func (s *Service) Logger() *zap.Logger { return s.log }

// Start 启动后台发文对账循环。
func (s *Service) Start() {
	if err := s.ReconcileLegacyOnlineUnknownRecords(s.rootCtx); err != nil {
		s.log.Error("selfmedia legacy online unknown reconciliation failed", zap.Error(err))
	}
	s.recoverInterruptedManualSaves()
	go s.loop()
	go s.proactiveProbeLoop()
	s.log.Info("selfmedia publish reconciler started")
}

// Shutdown 取消 rootCtx(随 app 关停)。
func (s *Service) Shutdown() {
	s.closeAllDryRunInspections()
	if s.cancel != nil {
		s.cancel()
	}
}

// EnsureEnabled 服务层门禁:企业未开通自媒体发文 → ErrFeatureDisabled。
// handler 已按 /me 的 selfmedia_enabled 前置,但服务层兜底防绕过。
func (s *Service) EnsureEnabled(tenantID int64) error {
	o, err := s.tenants.Get(tenantID)
	if err != nil {
		return err
	}
	if o.SelfmediaEnabled != 1 {
		return ErrFeatureDisabled
	}
	return nil
}

// Platforms 返回全部平台规则(含未开放的,前端按 enabled 区分可选/不可选)。
func (s *Service) Platforms() []Spec { return All() }

// ─────────────────────────────── 账号 ───────────────────────────────

// ListAccounts 列出企业的全部自媒体账号(管理员兼容入口；仅自媒体平台 code,排除 AI 测评账号)。
func (s *Service) ListAccounts(tenantID int64) ([]platformaccount.Account, error) {
	return s.ListAccountsForActor(tenantID, 0, true)
}

func (s *Service) LoginAccountIDs(tenantID, accountID int64) ([]int64, error) {
	ids, _, err := douyinAccountIDs(s.db, tenantID, accountID)
	return ids, err
}

// ListAccountsForActor 按 Portal 视图范围列出自媒体账号。
// tenantWide=true 返回本企业全量账号（账号清单是企业共享的只读资源）；
// tenantWide=false 保留按 created_by=userID 的账号级隔离，供涉及登录态的操作使用。
func (s *Service) ListAccountsForActor(tenantID, userID int64, tenantWide bool) ([]platformaccount.Account, error) {
	if tenantID <= 0 || (!tenantWide && userID <= 0) {
		return nil, errors.New("tenant_id and user_id required")
	}
	opts := platformaccount.ListOpts{
		TenantID:      tenantID,
		PlatformCodes: AllCodes(),
		Page:          1,
		PageSize:      200,
	}
	if !tenantWide {
		opts.CreatedBy = &userID
	}
	rows, _, err := s.accounts.List(opts)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		state, stateErr := s.accounts.SensitiveConfigState(&rows[i])
		if stateErr != nil {
			return nil, errors.New("账号敏感发布参数无法解密")
		}
		rows[i].SensitiveConfig = state
	}
	return rows, nil
}

// DeleteAccount 删除企业自有自媒体账号。
func (s *Service) DeleteAccount(tenantID, id int64) error {
	return s.accounts.Delete(tenantID, id)
}

// RenameAccount 企业为自有自媒体账号设置自定义显示名(备注名),覆盖默认的「平台名/自动编号」。
// 校验账号确属本企业的已知自媒体平台账号,防误改 AI 测评账号。
func (s *Service) RenameAccount(tenantID, accountID int64, name string) error {
	acc, err := s.accounts.Get(tenantID, accountID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return err
	}
	if !IsKnownPlatform(acc.PlatformCode) {
		return ErrPlatformDisabled
	}
	return s.accounts.SetAccountName(tenantID, accountID, name)
}

// CheckHealth 对单个账号做登录态活性检测,刷新 status。
func (s *Service) CheckHealth(ctx context.Context, tenantID, accountID int64) (platform.HealthReport, error) {
	if err := s.requireOnline(tenantID); err != nil {
		return platform.HealthReport{}, err
	}
	startedAt := time.Now()
	leaseCtx, finishLease, err := s.acquireAccountBrowserLeaseControlled(ctx, tenantID, accountID, "健康检查")
	if err != nil {
		if acc, readErr := s.accounts.GetForPublish(tenantID, accountID); readErr == nil {
			_, _ = s.accounts.RecordHealthCheckForPublish(tenantID, accountID, acc.CredentialVersion,
				startedAt, "", "本次校验未完成（保留原状态）：账号正在执行其他浏览器操作")
		}
		return platform.HealthReport{Status: "unknown", Note: "本次校验未完成：账号正在执行其他浏览器操作"}, err
	}
	preserveLease := false
	defer func() { finishLease(preserveLease) }()
	ctx = leaseCtx
	acc, bundle, err := s.accounts.GetWithCookiesForPublish(tenantID, accountID)
	if err != nil {
		return platform.HealthReport{}, err
	}
	if !IsKnownPlatform(acc.PlatformCode) {
		return platform.HealthReport{}, ErrPlatformDisabled
	}
	// 健康检测与发文走同一个企业代理出口:平台风控眼里登录态始终来自同一 IP。
	pURL, routeErr := s.proxyURLForAccount(tenantID, acc.ID, acc.PlatformCode)
	if routeErr != nil {
		return s.inconclusiveHealthCheck(tenantID, acc, startedAt, "账号出口暂不可用", routeErr)
	}
	if pURL == "" && s.proxyRequiredForTenant(tenantID) {
		return s.inconclusiveHealthCheck(tenantID, acc, startedAt, "账号出口代理未就绪", errors.New(errNoProxy))
	}
	if s.pyClient == nil || !s.pyClient.Healthy() {
		return s.inconclusiveHealthCheck(tenantID, acc, startedAt, "Python 浏览器引擎不可用", platform.ErrPlatformDown)
	}
	// 线上发文统一走 Python；账号检测也必须使用同一执行器和出口。
	pub := &pyPublisher{cli: s.pyClient, code: acc.PlatformCode, name: acc.PlatformCode, proxyURL: pURL}
	pacc := toPlatformAccount(acc, bundle)
	rep, err := pub.CheckHealth(ctx, pacc)
	if isTransportAmbiguousPlatformError(err) {
		// The request reached the remote transport, but no terminal response was
		// received. Releasing here could let publishing overlap a still-running
		// browser health session, so keep the durable guard for operator review.
		preserveLease = true
	}
	// 只有明确的健康、登录失效或封禁证据才能改账号状态。
	status := platformaccount.StatusUnknown
	note := ""
	if err != nil {
		switch {
		case errors.Is(err, platform.ErrLoginRequired):
			status = platformaccount.StatusExpired
			note = "平台登录已失效"
		case errors.Is(err, platform.ErrAccountBanned):
			status = platformaccount.StatusBanned
			note = "平台账号已被限制"
		default:
			note = "平台或浏览器暂不可用"
		}
	} else {
		note = rep.Note
		status = accountStatusFromHealthReport(rep.Status)
		if status == platformaccount.StatusHealthy && !rep.OK {
			status = platformaccount.StatusUnknown
			note = "平台未返回一致的已登录证据"
		}
	}
	rep.Status = status
	rep.Note = note
	storedStatus := status
	storedNote := healthCheckStoredNote(status, note)
	if status == platformaccount.StatusUnknown {
		storedStatus = ""
		storedNote = "本次校验未完成（保留原状态）：" + note
	}
	updated, writeErr := s.accounts.RecordHealthCheckForPublish(tenantID, accountID, acc.CredentialVersion, startedAt, storedStatus, storedNote)
	if writeErr != nil {
		return platform.HealthReport{Status: "unknown", Note: "账号检测结果保存失败"}, writeErr
	}
	if !updated {
		return platform.HealthReport{Status: "unknown", Note: "检测期间账号凭据或状态已更新，请重新检测"}, nil
	}
	if isDouyinPlatform(acc.PlatformCode) && status != platformaccount.StatusUnknown {
		ids, _, groupErr := douyinAccountIDs(s.db, tenantID, accountID)
		if groupErr != nil {
			return platform.HealthReport{Status: "unknown", Note: "关联账号状态读取失败"}, groupErr
		}
		for _, peerID := range ids {
			if peerID == accountID {
				continue
			}
			peer, peerErr := s.accounts.GetForPublish(tenantID, peerID)
			if peerErr != nil {
				return platform.HealthReport{Status: "unknown", Note: "关联账号状态读取失败"}, peerErr
			}
			if peer.ManualCredentialUpdatedAt != nil && peer.ManualCredentialUpdatedAt.After(startedAt) {
				return platform.HealthReport{Status: "unknown", Note: "检测期间关联账号已重新登录，请重新检测"}, nil
			}
			peerUpdated, peerErr := s.accounts.RecordHealthCheckForPublish(tenantID, peerID, peer.CredentialVersion, startedAt, storedStatus, storedNote)
			if peerErr != nil {
				return platform.HealthReport{Status: "unknown", Note: "关联账号状态保存失败"}, peerErr
			}
			if !peerUpdated {
				return platform.HealthReport{Status: "unknown", Note: "检测期间关联账号状态已更新，请重新检测"}, nil
			}
		}
	}
	return rep, err
}

func (s *Service) inconclusiveHealthCheck(tenantID int64, acc *platformaccount.Account, startedAt time.Time, note string, cause error) (platform.HealthReport, error) {
	_, writeErr := s.accounts.RecordHealthCheckForPublish(tenantID, acc.ID, acc.CredentialVersion, startedAt, "", "本次校验未完成（保留原状态）："+note)
	if writeErr != nil {
		return platform.HealthReport{Status: "unknown", Note: "账号检测结果保存失败"}, writeErr
	}
	return platform.HealthReport{Status: "unknown", Note: "本次校验未完成：" + note}, cause
}

func healthCheckStoredNote(status, note string) string {
	if status == platformaccount.StatusHealthy {
		return truncate("健康检查通过："+note, 480)
	}
	return truncate(note, 480)
}

// accountStatusFromHealthReport normalizes both the public account-health
// states and the stable Python executor error codes. The Python health endpoint
// may report authentication failures as login_required/account_banned rather
// than expired/banned; both service health paths must persist the same account
// state so dispatch cannot reuse an expired or banned account.
func accountStatusFromHealthReport(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "healthy":
		return platformaccount.StatusHealthy
	case "login_required", "expired":
		return platformaccount.StatusExpired
	case "account_banned", "banned":
		return platformaccount.StatusBanned
	default:
		return platformaccount.StatusUnknown
	}
}

// ─────────────────────────────── 派发 ───────────────────────────────

// DispatchInput 发文请求:一篇文章 → 一组账号。
type DispatchInput struct {
	TenantID   int64
	UserID     int64
	ArticleID  int64
	AccountIDs []int64
	// SkipContentCheck 跳过派发时的平台内容校验(标题/正文/封面)。
	// 自动任务在文章 approved 时即派发,此刻封面/插图还在异步生成,按当时快照校验会把
	// 「必须有封面」的平台误跳过 —— 置 true 后派发只查账号/平台/去重,内容校验交给
	// runPublish(配图门禁保证它拿到的是图齐后的最终内容)权威复核。手动/批量流不要置 true。
	SkipContentCheck bool
	// DeclareAIGenerated 发文时是否勾选平台「内容由 AI 生成」声明。由企业客户在门户发文时【自行勾选】
	// (平台不代客户决定),随发布记录存储,runPublish 透传给 Python publisher 勾选对应控件。
	DeclareAIGenerated bool
	// ScheduleAt 仅对声明支持定时的淘江湖账号生效；nil 表示从当前时间寻找最早可用时段。
	ScheduleAt *time.Time
	// ExecutionChannel selects the executor explicitly. Empty keeps every
	// existing caller on the legacy online path.
	ExecutionChannel string
}

// DispatchSkip 某账号被跳过的原因。
type DispatchSkip struct {
	AccountID   int64    `json:"account_id"`
	AccountName string   `json:"account_name"`
	Platform    string   `json:"platform"`
	Reasons     []string `json:"reasons"`
}

// DispatchResult 发文结果。
type DispatchResult struct {
	Created []publish.Record `json:"created"`
	Skipped []DispatchSkip   `json:"skipped"`
}

// Dispatch 选文发布到一组自媒体账号:逐账号按平台规则校验,通过的建一条 pending 发布记录(免审,
// review_status=auto_approved),交后台对账循环异步发文;不通过的归入 skipped 并附原因。
func (s *Service) Dispatch(in DispatchInput) (*DispatchResult, error) {
	if err := s.EnsureEnabled(in.TenantID); err != nil {
		return nil, err
	}
	// 认证域门禁(与媒体广场 Place 的 certGuard 同口径):未认证企业不可对外发布 ——
	// 此前只查功能开关,开关先开、认证后被驳回的企业仍能真实外发。
	if err := s.tenants.EnsureCertVerified(in.TenantID); err != nil {
		return nil, err
	}
	if in.ArticleID <= 0 || len(in.AccountIDs) == 0 {
		return nil, errors.New("article_id 与 account_ids 必填")
	}
	channel := strings.TrimSpace(in.ExecutionChannel)
	if channel == "" {
		channel = publish.ExecutionOnline
	}
	if channel != publish.ExecutionOnline && channel != publish.ExecutionDesktop {
		return nil, errors.New("execution_channel 必须是 online 或 desktop")
	}
	if channel == publish.ExecutionOnline {
		if err := s.requireOnline(in.TenantID); err != nil {
			return nil, err
		}
	}
	art, err := s.articles.Get(in.TenantID, in.ArticleID)
	if err != nil {
		return nil, fmt.Errorf("文章不存在或无权访问: %w", err)
	}
	title := strings.TrimSpace(art.Title)
	content := articleContent(art)
	cover := strings.TrimSpace(art.CoverURL)
	hasInline := len(extractImageURLs(content)) > 0

	// 文章去重模式(企业级,客户在门户自助切换):叠加在「同一账号同一篇硬幂等」之上的内容策略。
	// 在循环内逐账号判定;同一次 Dispatch 内先建的 pending 记录会被后建账号的判定看到(顺序提交),
	// 故 all 模式下一次选多账号只有第一个有效账号建记录,其余按策略跳过(矩阵铺量请改模式或分篇生成)。
	dedupMode := s.dedupModeForTenant(in.TenantID)

	// 多平台轮转分发(根治「所有文章全压第一个平台」):account_ids 顺序固定时,all/per_platform 去重下
	// 每篇文章都只有列表首个有效账号建记录;而手动批量/自动任务/批量发布三条链路每篇都传同一份固定顺序的
	// account_ids,于是所有文章都落到第一个平台、其余所选平台零产出。按 article_id 派生稳定起始位移轮转
	// 账号顺序,使不同文章轮流以不同账号(平台)为首、均摊到所选各平台。articleID 派生保证同一文章在重试/
	// 失败转投间起点一致(与 failover 按 article 排除已试账号正交)。零回归:none 模式所有账号都建记录、
	// 与顺序无关;per_platform 仍每平台恰一条、只改同平台内选哪个账号;failover 单账号入参 off=0 天然 no-op;
	// 硬幂等((租户,文章,账号))与每日上限(账号级)均与遍历顺序无关。
	accountIDs := rotateForDistribution(dedupIDs(in.AccountIDs), in.ArticleID)

	// Created/Skipped 必须初始化为空切片:nil 切片 JSON 序列化成 null,
	// 前端 data.created.length / data.skipped.length 会直接抛 TypeError。
	res := &DispatchResult{Created: []publish.Record{}, Skipped: []DispatchSkip{}}
	for _, accID := range accountIDs {
		acc, err := s.accounts.GetForPublish(in.TenantID, accID)
		if err != nil {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, Reasons: []string{"账号不存在或无权访问"}})
			continue
		}
		physicalAccountIDs, groupErr := douyinSafetyAccountIDs(s.db, in.TenantID, accID)
		if groupErr != nil {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Reasons: []string{"读取账号关联关系失败"}})
			continue
		}
		spec, ok := Get(acc.PlatformCode)
		if !ok {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: acc.PlatformCode, Reasons: []string{"未知平台"}})
			continue
		}
		if !spec.Enabled {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{"该平台暂未开放发布"}})
			continue
		}
		if acc.Status == platformaccount.StatusExpired || acc.Status == platformaccount.StatusBanned {
			reason := "账号登录已失效，请重新登录后再发布"
			if acc.Status == platformaccount.StatusBanned {
				reason = "账号已被封禁，禁止分配发布任务"
			}
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{reason}})
			continue
		}
		if blocked, checkErr := douyinPairBlockedStatus(s.db, in.TenantID, accID); checkErr != nil {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{"账号组状态检查失败"}})
			continue
		} else if blocked != "" {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{"关联的抖音账号登录已失效或受限，请重新登录"}})
			continue
		}
		if channel == publish.ExecutionDesktop {
			if allowed, reason := s.desktopDispatchAdmission(spec.Code); !allowed {
				res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName,
					Platform: spec.Name, Reasons: []string{reason}})
				continue
			}
		}
		publicConfig, sensitiveConfig, configErr := s.accountPublishConfig(acc)
		if configErr != nil {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{configErr.Error()}})
			continue
		}
		publishConfig := mergeAccountPublishConfig(publicConfig, sensitiveConfig)
		if reasons := spec.ValidateAccountConfig(publishConfig); len(reasons) > 0 {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: reasons})
			continue
		}
		if reasons := spec.ValidateStaticContent(title, content); len(reasons) > 0 {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: reasons})
			continue
		}
		if !in.SkipContentCheck {
			if reasons := spec.ValidateMediaForAccount(cover, hasInline, publishConfig); len(reasons) > 0 {
				res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: reasons})
				continue
			}
		}
		if duplicate, checkErr := douyinGroupRecordConflict(s.db, publish.Record{
			TenantID: in.TenantID, ArticleID: in.ArticleID, PlatformCode: spec.Code, AccountID: accID,
		}, false); checkErr != nil {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{"抖音账号去重检查失败"}})
			continue
		} else if duplicate {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{"该文章在同一抖音账号已有发布记录，请到原记录处理"}})
			continue
		}
		// Unknown or any non-success row with durable final-submit evidence is
		// a hard safety boundary independent of the tenant's distribution mode.
		// Reject at dispatch time so dedup=none cannot even create a sibling
		// record that would only be retired later at claim time.
		ambiguous, ambiguousErr := hasAmbiguousPlatformSubmit(s.db, publish.Record{
			TenantID: in.TenantID, ArticleID: in.ArticleID,
			PlatformCode: spec.Code, AccountID: accID,
		})
		if ambiguousErr != nil {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{"最终提交安全检查失败,请稍后重试"}})
			continue
		}
		if ambiguous {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{"该文章在本平台已有最终提交结果待核验的记录，禁止创建换号任务"}})
			continue
		}
		// 内容去重策略(企业级 dedupMode):该文章在**其它账号/其它平台**已有活跃记录(排队/发布中/已发布)
		// 时按模式跳过。失败记录不挡(失败可换平台重投)。查询出错保守跳过,避免故障下绕过策略反而重复发布。
		if conflict, reason, derr := s.dedupConflict(dedupMode, in.TenantID, in.ArticleID, accID, spec.Code); derr != nil {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{"去重检查失败,请稍后重试"}})
			continue
		} else if conflict {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{reason}})
			continue
		}
		// 幂等硬上限:同一 (租户, 文章, 账号) 最多保留一条发布记录 —— 无论它当前是
		// pending/running/success 还是 failed,只要已存在就跳过,绝不再新建第二条。
		//
		// 这是「批量选 5 篇发头条却猛发 30 条」的根因修复:旧逻辑只挡 pending/running/success,
		// failed 不在窗口内 → 任何会反复对同一 (文章, 账号) 重新 Dispatch 的驱动方都会在记录
		// 失败后每轮新建一条 pending,堆出几十条重复(典型:batchpublish 媒体广场失败 retryOrFail
		// 把 job 翻回 pending → 每 45s 又 dispatchSelfmedia 一次,而头条记录已先被翻 failed 不挡去重)。
		// 把 failed 也纳入占位后,自动流重投 / 用户手动重提一律幂等零新增。
		//
		// 「确实想重发失败记录」的语义由 RetryRecord 承担(failed→pending,不经 Dispatch),
		// 不在此放开,以免重新打开 failed 缺口。查询出错时保守跳过,避免故障下重复创建。
		var existing publish.Record
		dupErr := s.db.Select("id, status").
			Where("tenant_id = ? AND article_id = ? AND account_id = ?", in.TenantID, in.ArticleID, accID).
			Order("id DESC").First(&existing).Error
		if dupErr == nil {
			reason := "该文章在此账号已有发布记录"
			switch existing.Status {
			case publish.StatusSuccess:
				reason = "该文章已发布到此账号"
			case publish.StatusPending, publish.StatusRunning:
				reason = "该文章在此账号已有进行中的发布"
			case publish.StatusFailed:
				reason = "该文章在此账号已有失败记录；仅明确发生在最终提交前的平台临时故障可在发布记录中重试"
			}
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{reason}})
			continue
		}
		if !errors.Is(dupErr, gorm.ErrRecordNotFound) {
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{"去重检查失败,请稍后重试"}})
			continue
		}

		// 每日发布上限(账号级,企业自设;0=不限)。统计该账号当天(北京)排队/发布中/已发布条数,
		// 达上限即跳过(次日恢复)。同一次 Dispatch 内先建的记录会被后续账号判定看到(顺序提交),
		// 跨次 Dispatch(批量/自动逐篇)随 pending 累加自然收敛;为软限流,极端并发下可能轻微超额。
		if acc.DailyPublishLimit > 0 && spec.Code != taojianghuCode {
			todayN, cerr := s.countTodayForAccounts(physicalAccountIDs)
			if cerr != nil {
				res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{"每日上限检查失败,请稍后重试"}})
				continue
			}
			if todayN >= int64(acc.DailyPublishLimit) {
				res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name,
					Reasons: []string{fmt.Sprintf("该账号今日发布已达上限(%d 篇),明日自动恢复;如需提高请到「自媒体账号」调整每日上限", acc.DailyPublishLimit)}})
				continue
			}
		}

		extra, _ := json.Marshal(recordExtra{
			Kind:         "selfmedia",
			AccountName:  acc.AccountName,
			PlatformName: spec.Name,
			CurrentStep:  "排队中",
		})
		rec := &publish.Record{
			TenantID:           in.TenantID,
			ArticleID:          in.ArticleID,
			PlatformCode:       spec.Code,
			AccountID:          accID,
			Mode:               publish.ModeManual,
			Status:             publish.StatusPending,
			ExecutionChannel:   channel,
			ControlMode:        "agent",
			CurrentStep:        "排队中",
			ReviewStatus:       publish.ReviewAutoApproved, // 自媒体发文无需审核
			DeclareAIGenerated: in.DeclareAIGenerated,      // 客户发文时自选的「AI 生成声明」,透传给 runPublish
			Extra:              extra,
			CreatedBy:          in.UserID,
		}
		if err := s.createPublishRecord(rec, acc, in.ScheduleAt); err != nil {
			if errors.Is(err, errDouyinGroupDuplicate) {
				res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{err.Error()}})
				continue
			}
			// 活跃槽唯一键(迁移0179)兜住并发派发的 TOCTOU:同 (租户,文章,平台,账号) 已有
			// 进行中/成功记录时按去重跳过,不算失败(与上方查询式去重语义一致,这里是并发兜底)。
			if strings.Contains(err.Error(), "Duplicate entry") {
				res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{"该账号已有此文章的进行中/成功发布记录(并发去重)"}})
				continue
			}
			if spec.Code == taojianghuCode && (errors.Is(err, errTaojianghuScheduleUnavailable) ||
				strings.Contains(err.Error(), "淘江湖")) {
				res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{err.Error()}})
				continue
			}
			res.Skipped = append(res.Skipped, DispatchSkip{AccountID: accID, AccountName: acc.AccountName, Platform: spec.Name, Reasons: []string{"创建发布记录失败"}})
			continue
		}
		res.Created = append(res.Created, *rec)
	}
	return res, nil
}

// ─────────────────────────────── 记录 ───────────────────────────────

// ListRecordsOpts 记录列表过滤。
type ListRecordsOpts struct {
	TenantID     int64
	PlatformCode string
	Status       string
	ArticleID    int64
	StartAt      *time.Time // 包含下界：created_at >= StartAt
	EndAt        *time.Time // 排他上界：created_at < EndAt
	Page         int
	PageSize     int
}

// ListRecords 列出企业的自媒体发布记录(仅自媒体平台 code)。
func (s *Service) ListRecords(opts ListRecordsOpts) ([]publish.Record, int64, error) {
	q := s.db.Model(&publish.Record{}).
		Where("tenant_id = ? AND platform_code IN ?", opts.TenantID, AllCodes())
	if opts.PlatformCode != "" {
		q = q.Where("platform_code = ?", opts.PlatformCode)
	}
	if opts.Status != "" {
		q = q.Where("status = ?", opts.Status)
	}
	if opts.ArticleID > 0 {
		q = q.Where("article_id = ?", opts.ArticleID)
	}
	if opts.StartAt != nil {
		q = q.Where("created_at >= ?", *opts.StartAt)
	}
	if opts.EndAt != nil {
		q = q.Where("created_at < ?", *opts.EndAt)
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
	var rows []publish.Record
	err := q.Order("id DESC").Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}

// GetRecord 单查发布记录(强 tenant 隔离 + 仅自媒体)。
func (s *Service) GetRecord(tenantID, id int64) (*publish.Record, error) {
	var rec publish.Record
	err := s.db.Where("id = ? AND tenant_id = ? AND platform_code IN ?", id, tenantID, AllCodes()).First(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &rec, err
}

// RetryRecord 把一条 failed 记录重置为 pending,交对账循环重发。
// extra 里的步骤状态一并重置为「排队中」(保留账号/平台展示名),否则列表会出现
// 「状态=排队中、当前步骤=发布失败」的矛盾展示。
func (s *Service) RetryRecord(tenantID, id int64) error {
	if s.acceptanceRecordLocked(tenantID, id) {
		return ErrAcceptanceLocked
	}
	var rec publish.Record
	err := s.db.Select("id, article_id, account_id, platform_code, status, execution_channel, error_code, scheduled_at, extra, final_submit_started_at, platform_post_id, published_url, published_at").
		Where("id = ? AND tenant_id = ? AND platform_code IN ? AND status = ?", id, tenantID, AllCodes(), publish.StatusFailed).
		First(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if rec.ExecutionChannel == publish.ExecutionOnline {
		if err := s.requireOnline(tenantID); err != nil {
			return err
		}
	}
	if RecordHasFinalSubmitEvidence(rec) {
		return ErrFinalSubmitProtected
	}
	if historical, err := hasManualSubmitHistory(s.db, id); err != nil {
		return err
	} else if historical {
		return ErrFinalSubmitProtected
	}
	// duplicate 从来不可直接重新入队；保留稳定的专用错误码，避免门户把它
	// 混成普通 retry_not_safe。若去重冲突已经消失，用户也应重新派发并重新
	// 经过完整内容/账号校验，而不是复活历史失败记录。
	if rec.ErrorCode == "duplicate" {
		return ErrDuplicateNoRetry
	}
	// 用户手动重试也必须遵守单次提交安全边界：只有明确发生在最终提交前的
	// platform_down、task_prepare_failed 或 format_repair_exhausted 才可安全复用原记录。内容错误、验证码、
	// 限流、登录失效、封禁与普通超时都需要先处理根因，不能直接重新入队。
	if !retryablePreSubmitFailure(rec) {
		return ErrRetryNotSafe
	}
	updates := retryRecordUpdates(rec)
	res := s.db.Model(&publish.Record{}).
		Where("id = ? AND tenant_id = ? AND platform_code IN ? AND status = ?", id, tenantID, AllCodes(), publish.StatusFailed).
		Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func retryablePreSubmitFailure(rec publish.Record) bool {
	if rec.Status != publish.StatusFailed ||
		// A desktop failure may have been completed manually in the platform
		// browser after the client stopped. Portal retry cannot prove otherwise.
		rec.ExecutionChannel == publish.ExecutionDesktop ||
		(rec.ErrorCode != "platform_down" && rec.ErrorCode != "task_prepare_failed" && rec.ErrorCode != "format_repair_exhausted") ||
		(rec.ErrorCode == "task_prepare_failed" && rec.ExecutionChannel != publish.ExecutionOnline) ||
		RecordHasFinalSubmitEvidence(rec) {
		return false
	}
	var ex recordExtra
	return json.Unmarshal(rec.Extra, &ex) == nil && ex.RetrySafety == retrySafetySafeBeforeSubmit
}

// ChangeExecutionChannel permits an explicit channel change only before a
// task is claimed. It never performs automatic desktop/online fallback.
func (s *Service) ChangeExecutionChannel(tenantID, id int64, channel string) error {
	channel = strings.TrimSpace(channel)
	if channel == publish.ExecutionOnline {
		if err := s.requireOnline(tenantID); err != nil {
			return err
		}
	}
	if channel != publish.ExecutionOnline && channel != publish.ExecutionDesktop {
		return errors.New("execution_channel 必须是 online 或 desktop")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var rec publish.Record
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id, platform_code, status, execution_channel, created_at, error_code, extra, final_submit_started_at, platform_post_id, published_url, published_at").
			Where("id = ? AND tenant_id = ? AND platform_code IN ?", id, tenantID, AllCodes()).
			First(&rec).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if rec.Status != publish.StatusPending || RecordHasFinalSubmitEvidence(rec) {
			return ErrExecutionChannelLocked
		}
		if channel == publish.ExecutionDesktop {
			if allowed, reason := s.desktopDispatchAdmission(rec.PlatformCode); !allowed {
				return errors.New(reason)
			}
			acceptance, err := s.DesktopAcceptance(rec.PlatformCode)
			if err != nil || !rec.CreatedAt.After(acceptance.acceptanceStartedAt()) {
				return errors.New("该记录早于桌面平台验收，不能切换为桌面任务；仅后续新任务可领取")
			}
		}
		if rec.ExecutionChannel == channel {
			return nil
		}
		step := "等待线上执行器"
		if channel == publish.ExecutionDesktop {
			step = "等待桌面客户端"
		}
		res := tx.Model(&publish.Record{}).
			Where("id = ? AND tenant_id = ? AND status = ?", id, tenantID, publish.StatusPending).
			Updates(map[string]any{"execution_channel": channel, "current_step": step, "updated_at": time.Now()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrExecutionChannelLocked
		}
		return nil
	})
}

// retryRecordUpdates 把上一次失败的状态、回执和最终提交检查点全部清空，
// 使原记录作为一条普通 pending 任务重新入队。
func retryRecordUpdates(rec publish.Record) map[string]any {
	var ex recordExtra
	_ = json.Unmarshal(rec.Extra, &ex)
	ex.AllowManualIntervention = rec.ExecutionChannel == publish.ExecutionOnline
	ex.CurrentStep = "排队中"
	if rec.PlatformCode == taojianghuCode && rec.ScheduledAt != nil && rec.ScheduledAt.After(time.Now()) {
		ex.CurrentStep = "等待定时发布，计划 " + formatBeijingMinute(*rec.ScheduledAt) + " 开始"
	}
	ex.StepHistory = nil
	ex.Reasons = nil
	ex.SubmitState = ""
	ex.DesktopAttemptID = ""
	ex.DesktopAssets = nil
	ex.DesktopSnapshotDigest = ""
	ex.FailurePhase = ""
	ex.FailureFingerprint = ""
	ex.RetrySafety = ""
	ex.RateLimitRecoverAt = nil
	ex.FormatValidation = nil
	ex.PreSubmitDiagnostic = nil
	ex.PostSubmitDiagnostic = nil
	extraJSON, _ := json.Marshal(ex)
	return map[string]any{
		"status":                  publish.StatusPending,
		"error_code":              "",
		"error_message":           "",
		"platform_post_id":        "",
		"published_url":           "",
		"published_at":            nil,
		"attempt_id":              "",
		"executor_revision":       "",
		"device_id":               "",
		"current_agent":           "",
		"current_step":            ex.CurrentStep,
		"control_mode":            "agent",
		"progress_percent":        0,
		"event_sequence":          0,
		"last_heartbeat_at":       nil,
		"manual_intervention_at":  nil,
		"final_submit_started_at": nil,
		"extra":                   extraJSON,
		"updated_at":              time.Now(),
	}
}

// RecordHasFinalSubmitEvidence treats both the new checkpoint column and
// historical evidence as immutable. Older releases stored the checkpoint only
// in extra.submit_state and sometimes returned a receipt while leaving status
// as failed. Retrying or deleting any such row could create a duplicate post.
func RecordHasFinalSubmitEvidence(rec publish.Record) bool {
	if rec.FinalSubmitStartedAt != nil || rec.PublishedAt != nil ||
		strings.TrimSpace(rec.PlatformPostID) != "" || strings.TrimSpace(rec.PublishedURL) != "" {
		return true
	}
	var ex recordExtra
	if json.Unmarshal(rec.Extra, &ex) == nil {
		if ex.SubmitState == submitStateFinalStarted || ex.ManualReview != nil ||
			(rec.ExecutionChannel == publish.ExecutionOnline && ex.RetrySafety == retrySafetyOutcomeUnknown) {
			return true
		}
	}
	errorCode := strings.TrimSpace(rec.ErrorCode)
	if errorCode == "submit_result_unknown" {
		return true
	}
	// Unknown is intentionally conservative across both online and historical
	// desktop rows. Older clients sometimes used it for pre-submit runtime
	// failures, but absence of a checkpoint is not proof that a third party did
	// not receive the action. Such rows require explicit reconciliation rather
	// than entering the ordinary retry/delete path.
	return errorCode == "unknown"
}

// setRecordCancel / clearRecordCancel / interruptRecord:在途 worker 的取消句柄管理。
func (s *Service) setRecordCancel(id int64, attemptID string, cancel context.CancelFunc) {
	s.recordCancelsMu.Lock()
	s.recordCancels[id] = onlineRecordCancel{attemptID: attemptID, cancel: cancel}
	s.recordCancelsMu.Unlock()
}

func (s *Service) clearRecordCancel(id int64, attemptID string) {
	s.recordCancelsMu.Lock()
	if current, ok := s.recordCancels[id]; ok && current.attemptID == attemptID {
		delete(s.recordCancels, id)
	}
	s.recordCancelsMu.Unlock()
}

func (s *Service) markWorkerAbandoned(id int64, attemptID ...string) {
	s.hardTimeoutMu.Lock()
	if s.hardTimedOut == nil {
		s.hardTimedOut = make(map[onlineWorkerAttemptKey]struct{})
	}
	s.hardTimedOut[onlineWorkerKey(id, attemptID)] = struct{}{}
	s.hardTimeoutMu.Unlock()
}

func (s *Service) clearWorkerAbandoned(id int64, attemptID ...string) {
	s.hardTimeoutMu.Lock()
	delete(s.hardTimedOut, onlineWorkerKey(id, attemptID))
	s.hardTimeoutMu.Unlock()
}

// hardTimeoutDoneStateSafe is deliberately narrower than "not running".
// Pending is not a terminal result, and a missing/unknown database read is not
// evidence that the abandoned browser stopped without an external action.
func hardTimeoutDoneStateSafe(status string) bool {
	switch status {
	case publish.StatusSuccess, publish.StatusFailed, publish.StatusUnknown:
		return true
	default:
		return false
	}
}

func (s *Service) hardTimeoutWorkerReachedSafeTerminal(recordID int64, attemptID ...string) (bool, error) {
	var row struct {
		Status    string
		AttemptID string
	}
	err := s.db.Model(&publish.Record{}).Select("status, attempt_id").Where("id = ?", recordID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(attemptID) > 0 && row.AttemptID != attemptID[0] {
		return false, nil
	}
	return hardTimeoutDoneStateSafe(row.Status), nil
}

// failRecordFromWorker makes the watchdog decision atomic with the ordinary
// failure/failover transition. Holding the mutex through failRecord is
// intentional: if a definitive failure owns the lock first, it completed
// before abandonment; if the watchdog owns it first, the late goroutine can no
// longer create a retryable terminal state or an account-failover sibling.
func (s *Service) failRecordFromWorker(recordID int64, cause error, attemptID ...string) bool {
	s.hardTimeoutMu.Lock()
	defer s.hardTimeoutMu.Unlock()
	if _, abandoned := s.hardTimedOut[onlineWorkerKey(recordID, attemptID)]; abandoned {
		return false
	}
	return s.failRecord(recordID, cause, attemptID...)
}

func (s *Service) handleWorkerFailure(rec publish.Record, cause error, allowFailover bool) {
	s.hardTimeoutMu.Lock()
	defer s.hardTimeoutMu.Unlock()
	if _, abandoned := s.hardTimedOut[onlineWorkerKey(rec.ID, []string{rec.AttemptID})]; abandoned {
		return
	}
	if s.failRecord(rec.ID, cause, rec.AttemptID) && allowFailover {
		// Keep failover in the same critical section as the terminal transition:
		// either this definitive failure path linearizes before the watchdog, or
		// the watchdog wins and no sibling can ever be dispatched.
		s.tryAccountFailover(rec.ID, rec.TenantID, rec.ArticleID, rec.PlatformCode,
			rec.AccountID, rec.CreatedBy, classifyErr(cause), rec.DeclareAIGenerated)
	}
}

// interruptRecord 中断一条「发布中」记录的在途 worker:cancel 其 ctx(叫醒 ctx-bound 的底层 CDP 调用)
// + 关掉发文页面(unblock 卡在该 page 上的调用),worker 随之收尾并释放两层并发名额。无在途 worker
// (如进程重启后的僵尸 running)则为 no-op。幂等:重复 cancel / 重复关页面都安全。
func (s *Service) interruptRecord(id int64) {
	s.recordCancelsMu.Lock()
	current := s.recordCancels[id]
	s.recordCancelsMu.Unlock()
	if current.cancel != nil {
		current.cancel()
	}
	s.closeRecordPage(id)
}

// DeleteRecord 删除一条「排队中(pending)」/「发布中(running)」/「失败(failed)」的发布记录(硬删)。
//
//   - failed:发布失败,删了清理列表。
//   - pending:还排在队里没轮到发(用户「不想发了」),删了即从对账队列移除、不会再发。
//   - running(线上):仅允许在最终提交检查点之前删除,随后中断在途 worker；写检查点与删除用
//     final_submit_started_at 条件竞争，只有一个能成功，因此已开始提交的记录不会被删除。
//   - running(桌面):不硬删，只给当前租约写 cancel_requested，由客户端按检查点前/后分别安全释放。
//
// success 禁删:已是发布凭证(平台上文章已生成),删本地记录只会丢失追踪、并不能撤回平台文章。
// WHERE status IN (pending,running,failed) + 先读后判,兜住与对账 CAS / worker 状态回写的竞态:
// 期间若记录已跑成 success,删除影响 0 行返回 ErrNotFound(不误删刚成功的凭证)。
func (s *Service) DeleteRecord(tenantID, id int64) error {
	if s.acceptanceRecordLocked(tenantID, id) {
		return ErrAcceptanceLocked
	}
	var rec publish.Record
	err := s.db.Select("id, status, platform_code, execution_channel, current_step, final_submit_started_at, platform_post_id, published_url, published_at, error_code, extra").
		Where("id = ? AND tenant_id = ? AND platform_code IN ?", id, tenantID, AllCodes()).
		First(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if rec.Status == publish.StatusSuccess || rec.Status == publish.StatusUnknown || RecordHasFinalSubmitEvidence(rec) {
		return ErrNotFound // 发布凭证不可删(404 语义)
	}
	if desktopPreSubmitDeleteProtected(rec) {
		return ErrNotFound
	}
	if audited, err := preSubmitRecoveryAuditExists(s.db, id); err != nil {
		return err // 审计表不可读时禁止删除
	} else if audited {
		return ErrNotFound
	}
	if historical, err := hasManualSubmitHistory(s.db, id); err != nil {
		return err
	} else if historical {
		return ErrNotFound
	}
	if rec.Status == publish.StatusRunning && rec.ExecutionChannel == publish.ExecutionDesktop {
		return s.db.Transaction(func(tx *gorm.DB) error {
			var current publish.Record
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Select("id, status, execution_channel, final_submit_started_at").
				Where("id = ? AND tenant_id = ?", id, tenantID).First(&current).Error; err != nil {
				return ErrNotFound
			}
			if current.Status != publish.StatusRunning || current.ExecutionChannel != publish.ExecutionDesktop || current.FinalSubmitStartedAt != nil {
				return ErrNotFound
			}
			var lease DesktopPublishLease
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("record_id = ? AND tenant_id = ?", id, tenantID).First(&lease).Error; err != nil {
				return ErrNotFound
			}
			res := tx.Model(&DesktopPublishLease{}).Where("id = ?", lease.ID).
				Updates(map[string]any{"cancel_requested": true, "updated_at": time.Now()})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return ErrNotFound
			}
			return tx.Model(&publish.Record{}).
				Where("id = ? AND tenant_id = ? AND status = ? AND execution_channel = ? AND final_submit_started_at IS NULL",
					id, tenantID, publish.StatusRunning, publish.ExecutionDesktop).
				Updates(map[string]any{"current_step": "已请求客户端安全停止", "control_mode": "paused", "updated_at": time.Now()}).Error
		})
	}
	res := s.db.
		Where("id = ? AND tenant_id = ? AND platform_code IN ? AND status IN ?",
			id, tenantID, AllCodes(), []string{publish.StatusPending, publish.StatusRunning, publish.StatusFailed}).
		Where("final_submit_started_at IS NULL").
		Where("NOT (execution_channel = ? AND error_code = ?)",
			publish.ExecutionDesktop, "desktop_pre_submit_validation_failed").
		Where("JSON_EXTRACT(extra, '$.pre_submit_review') IS NULL").
		Where("NOT EXISTS (SELECT 1 FROM selfmedia_manual_record_events e WHERE e.record_id = publish_records.id AND e.action IN ?)",
			[]string{"pre_submit_review", "pre_submit_retry"}).
		Delete(&publish.Record{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	// 删成功后再尽力中断在途 worker:此刻读取 cancel 句柄能兜住「读状态时还是 pending、随即被对账
	// 认领成 running」的竞态(runWorker 先注册句柄再认领,故 running 时句柄必已就位)。如果 worker
	// 同时尝试进入最终提交，其检查点 CAS 会因记录已删除而失败，发布器不会点击最终按钮。
	s.interruptRecord(id)
	return nil
}

// BatchDeleteRecords 多选批量删除/中断:逐条复用 DeleteRecord(含 running 中断)。
// 返回实际删除条数;success/已完成/不存在的按跳过处理(不计入、不报错),仅 DB 故障才中断返回。
func (s *Service) BatchDeleteRecords(tenantID int64, ids []int64) (int, error) {
	deleted := 0
	for _, id := range dedupIDs(ids) {
		switch err := s.DeleteRecord(tenantID, id); {
		case err == nil:
			deleted++
		case errors.Is(err, ErrNotFound), errors.Is(err, ErrAcceptanceLocked):
			continue // success / 验收凭证 / 不存在:跳过
		default:
			return deleted, err // DB 故障:返回已删数 + 错误
		}
	}
	return deleted, nil
}

// CancelPending 批量停止该企业全部「排队中(pending)」的发布任务(硬删),返回实际删除条数。
// platformCode 非空时仅停该平台的排队任务(配合记录列表的平台筛选)。
//
// 只删 pending:running 在途不动、success/failed 是终态不动。与对账 CAS 同样安全
// (已被认领成 running 的不在 status='pending' 范围内,自然不删)。用于「不想发了,一键停掉」。
func (s *Service) CancelPending(tenantID int64, platformCode string) (int64, error) {
	q := s.db.Model(&publish.Record{}).
		Where("tenant_id = ? AND platform_code IN ? AND status = ?", tenantID, AllCodes(), publish.StatusPending)
	if platformCode != "" {
		q = q.Where("platform_code = ?", platformCode)
	}
	// Pending is normally pre-submit, but historical/imported rows may carry a
	// durable checkpoint or receipt while retaining the old status. Resolve the
	// exact rows first and reuse DeleteRecord so those irreversible credentials
	// can never be bulk-deleted and later dispatched again.
	var ids []int64
	if err := q.Order("id ASC").Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	var deleted int64
	for _, id := range ids {
		switch err := s.DeleteRecord(tenantID, id); {
		case err == nil:
			deleted++
		case errors.Is(err, ErrNotFound), errors.Is(err, ErrAcceptanceLocked):
			continue
		default:
			return deleted, err
		}
	}
	return deleted, nil
}

// DeleteAllFailed 一键批量删除该企业全部普通失败记录(硬删),返回实际删除条数。
// platformCode 非空时仅删该平台的失败记录(配合记录列表的平台筛选)。
//
// 只删明确发生在最终提交前的 failed 终态:pending/running 在途不动；带历史
// submit_state、unknown 错误码、平台回执或最终检查点的 failed 也按发布凭证保留。
// 与 CancelPending 对称,用于「一键清掉可安全删除的失败噪音」。
func (s *Service) DeleteAllFailed(tenantID int64, platformCode string) (int64, error) {
	q := s.db.
		Model(&publish.Record{}).
		Where("tenant_id = ? AND platform_code IN ? AND status = ?", tenantID, AllCodes(), publish.StatusFailed)
	if platformCode != "" {
		q = q.Where("platform_code = ?", platformCode)
	}
	var ids []int64
	if err := q.Order("id ASC").Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	var deleted int64
	for _, id := range ids {
		switch err := s.DeleteRecord(tenantID, id); {
		case err == nil:
			deleted++
		case errors.Is(err, ErrNotFound), errors.Is(err, ErrAcceptanceLocked):
			continue
		default:
			return deleted, err
		}
	}
	return deleted, nil
}

// acceptanceRecordLocked 以独立唯一凭证表判断，不依赖可变/可删除的 publish_records.extra。
// 查询异常按锁定处理，避免数据库抖动时误放行删除/重试这一不可逆动作。
func (s *Service) acceptanceRecordLocked(tenantID, recordID int64) bool {
	var n int64
	err := s.db.Table("selfmedia_acceptance_attempts").
		Where("tenant_id = ? AND record_id = ?", tenantID, recordID).
		Count(&n).Error
	return err != nil || n > 0
}

// GetRecordPage 取正在发布的页面句柄(viewer 用);未在发布或已结束返回 nil。
func (s *Service) GetRecordPage(recordID int64) *rod.Page {
	s.recordPagesMu.RLock()
	defer s.recordPagesMu.RUnlock()
	return s.recordPages[recordID]
}

// RecordBelongsTo 校验记录归属(viewer WS upgrade 前鉴权用)。
func (s *Service) RecordBelongsTo(tenantID, id int64) bool {
	var cnt int64
	s.db.Model(&publish.Record{}).Where("id = ? AND tenant_id = ?", id, tenantID).Count(&cnt)
	return cnt > 0
}

// ─────────────────────────────── 对账循环 ───────────────────────────────

func (s *Service) loop() {
	t := time.NewTimer(reconcileFirstDelay)
	defer t.Stop()
	tick := 0
	for {
		select {
		case <-s.rootCtx.Done():
			return
		case <-t.C:
			s.safeTick(&tick)
			t.Reset(reconcileInterval)
		}
	}
}

// safeTick 单轮对账的 panic 隔离:常驻 loop 不经过 HTTP Recovery 中间件,任一记录处理 panic
// 会掀翻整个多租户进程。按 tick recover=坏记录只毁当轮,下轮照常(与 scheduler.safeReload 同哲学)。
func (s *Service) safeTick(tick *int) {
	done := make(chan struct{})
	s.schedulerStage.Store(1)
	defer func() { close(done); s.schedulerStage.Store(0) }()
	go s.watchSchedulerTick(done)
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("selfmedia reconcile tick panicked (recovered)",
				zap.String("event", recoveredPanicEvent),
				zap.String("panic_type", recoveredPanicType(r)))
		}
	}()
	s.refreshLimits()
	s.schedulerStage.Store(2)
	s.expireStaleManualBrowserSessions()
	// Desktop clients may never reconnect after a crash. Reap their expired
	// leases from the server loop so pre-submit work is requeued and any task
	// that crossed the final-submit checkpoint becomes unknown without needing
	// another device heartbeat to trigger recovery.
	s.schedulerStage.Store(3)
	s.recoverExpiredDesktopLeases(s.rootCtx, 0)
	s.schedulerStage.Store(4)
	s.startUnknownReadOnlyReconciliation()
	s.schedulerStage.Store(5)
	s.reconcileOnce()
	*tick++
	if *tick%recoverEveryTicks == 0 {
		s.schedulerStage.Store(9)
		s.recoverStaleRunning()
		s.sweepUnpublishedSuccess()
	}
}

func schedulerStageName(stage int32) string {
	switch stage {
	case 1:
		return "refresh_limits"
	case 2:
		return "manual_session_cleanup"
	case 3:
		return "desktop_lease_recovery"
	case 4:
		return "unknown_reconciliation_start"
	case 5:
		return "reconcile_start"
	case 6:
		return "browser_availability"
	case 7:
		return "pending_query"
	case 8:
		return "round_robin"
	case 9:
		return "periodic_recovery"
	case 10:
		return "worker_dispatch"
	default:
		return "idle"
	}
}

func (s *Service) watchSchedulerTick(done <-chan struct{}) {
	t := time.NewTimer(90 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-s.rootCtx.Done():
			return
		case <-t.C:
			s.log.Warn("selfmedia scheduler tick stalled", zap.String("stage", schedulerStageName(s.schedulerStage.Load())))
			t.Reset(5 * time.Minute)
		}
	}
}

func (s *Service) logSchedulerSummary(reason string, candidates, finalEvidence, tenantLimit, started int) {
	now := time.Now()
	s.schedulerDiagMu.Lock()
	if now.Sub(s.schedulerDiagLast) < 5*time.Minute {
		s.schedulerDiagMu.Unlock()
		return
	}
	s.schedulerDiagLast = now
	s.schedulerDiagMu.Unlock()
	bounded := func(n int64) int64 {
		if n > 1000 {
			return 1000
		}
		return n
	}
	s.log.Info("selfmedia scheduler summary", zap.String("reason", reason),
		zap.Int("candidates", candidates), zap.Int("final_evidence", finalEvidence),
		zap.Int("tenant_limit", tenantLimit), zap.Int("started", started),
		zap.Int64("rollout_denied", bounded(s.schedulerRolloutDenied.Swap(0))),
		zap.Int64("circuit_blocked", bounded(s.schedulerCircuitBlocked.Swap(0))),
		zap.Int64("account_blocked", bounded(s.schedulerAccountBlocked.Swap(0))),
		zap.Int64("images_blocked", bounded(s.schedulerImagesBlocked.Swap(0))),
		zap.Int64("claim_rejected", bounded(s.schedulerClaimRejected.Swap(0))),
		zap.Int64("claimed", bounded(s.schedulerClaimed.Swap(0))))
}

// ── 自媒体代理 IP 分配 ──
//
// 两种模式,按 organizations.proxy_dedicated 逐企业切换:
//
//   - 共享(默认):多家企业共用代理池,同一条代理在同一平台最多挂 N 个账号
//     (N=proxy_platform_cap),跨平台可复用。代理利用率高,适合大多数企业。
//     绑定键 = (平台码, 真实 platform_accounts.id)。
//   - 固定出口:企业长期复用一个出口 IP(跨所有平台同一 IP,与 metric 测评同口径),
//     但该代理允许被其他企业共享。复用 proxy.AssignForTenant。
//
// 登录、九平台发文、账号健康检测全部走同一个解析口径,平台风控眼里登录态始终来自
// 该企业稳定的出口 IP。固定模式分配不到代理时必须失败，禁止降级服务器直连。

// proxyDedicatedMode 查询企业是否开启固定出口。读取失败必须 fail-closed，
// 避免把固定出口企业误分派到普通共享代理或服务器直连。
func (s *Service) proxyDedicatedMode(tenantID int64) (bool, error) {
	if tenantID == 0 {
		// 超管公共池没有 organizations 行，使用账号级共享出口。
		return false, nil
	}
	var row struct {
		ProxyDedicated int8 `gorm:"column:proxy_dedicated"`
	}
	err := s.db.Table("organizations").Select("proxy_dedicated").
		Where("id = ? AND deleted_at IS NULL", tenantID).Take(&row).Error
	if err != nil {
		return false, err
	}
	return row.ProxyDedicated == 1, nil
}

// proxyPlatformCap 共享代理「同平台账号上限」(运行时可调,回落默认)。
func (s *Service) proxyPlatformCap() int {
	if s.settings == nil {
		return defaultProxyPlatformCap
	}
	return orDefault(s.settings.Int(settingsCategory, keyProxyPlatformCap), defaultProxyPlatformCap)
}

// resolveProxyURL 把一条 *proxy.Proxy 解析成出口 URL;nil/出错返回空串。
func (s *Service) resolveProxyURL(p *proxy.Proxy, tenantID int64) string {
	if p == nil {
		return ""
	}
	u, err := s.proxies.ResolveURL(p.ID)
	if err != nil {
		s.log.Warn("selfmedia resolve proxy url failed",
			zap.Int64("tenant", tenantID), zap.Int64("proxy", p.ID), zap.Error(err))
		return ""
	}
	return u
}

// proxyURLForAccount 按企业当前策略为发布、检测和配置读取选择出口。
// 凭据取得时使用过哪个出口不再参与决策：固定出口企业使用租户绑定，普通企业使用
// 当前账号的共享绑定；没有可用代理且企业未要求代理时安全回退直连。
func (s *Service) proxyURLForAccount(tenantID, accountID int64, platformCode string) (string, error) {
	url, _, err := s.proxyRouteForAccount(tenantID, accountID, platformCode)
	return url, err
}

func (s *Service) proxyRouteForAccount(tenantID, accountID int64, platformCode string) (string, int64, error) {
	if s == nil || s.accounts == nil {
		return "", 0, errors.New("账号服务不可用")
	}
	account, err := s.accounts.GetForPublish(tenantID, accountID)
	if err != nil {
		return "", 0, fmt.Errorf("读取账号失败: %w", err)
	}
	if strings.TrimSpace(platformCode) != "" && account.PlatformCode != platformCode {
		return "", 0, errors.New("账号与平台不匹配")
	}
	return s.resolveCurrentEgress(tenantID, account.PlatformCode, account.ID)
}

// resolveCurrentEgress is the only self-media route selector. accountID=0 is
// used before a new account row exists and therefore only picks a shared
// candidate; existing accounts use AssignShared so stale bindings may rotate.
func (s *Service) resolveCurrentEgress(tenantID int64, platformCode string, accountID int64) (string, int64, error) {
	policy, err := s.OnlinePublishPolicy(tenantID)
	if err != nil {
		return "", 0, err
	}
	if !policy.Allowed {
		return "", 0, onlineDisabledError(policy.Reason)
	}
	if isDouyinPlatform(platformCode) {
		if accountID == 0 {
			platformCode = "douyin"
		} else {
			_, groupID, groupErr := douyinAccountIDs(s.db, tenantID, accountID)
			if groupErr != nil {
				return "", 0, groupErr
			}
			if groupID > 0 {
				platformCode, accountID = "douyin", groupID
			}
		}
	}
	fixed, err := s.proxyDedicatedMode(tenantID)
	if err != nil {
		return "", 0, err
	}
	required := policy.RestrictedToPool || fixed || s.requireProxy()
	if s.proxies == nil {
		if required {
			return "", 0, ErrProxyUnavailable
		}
		return "", 0, nil
	}

	var selected *proxy.Proxy
	switch {
	case policy.RestrictedToPool && fixed:
		selected, err = s.proxies.AssignForTenantInPool(tenantID, policy.AllowedProxyIDs)
	case policy.RestrictedToPool && accountID > 0:
		selected, err = s.proxies.AssignSharedInPool(platformCode, accountID, s.proxyPlatformCap(), policy.AllowedProxyIDs)
	case policy.RestrictedToPool:
		selected, err = s.proxies.PickSharedProxyInPool(platformCode, s.proxyPlatformCap(), nil, policy.AllowedProxyIDs)
	case fixed:
		selected, err = s.proxies.AssignForTenant(tenantID)
	case accountID > 0:
		selected, err = s.proxies.AssignShared(platformCode, accountID, s.proxyPlatformCap())
	default:
		selected, err = s.proxies.PickSharedProxy(platformCode, s.proxyPlatformCap())
	}
	return s.resolveSelectedEgress(tenantID, selected, err, required, policy.RestrictedToPool)
}

func (s *Service) resolveSelectedEgress(tenantID int64, selected *proxy.Proxy, err error, required, restricted bool) (string, int64, error) {
	if err != nil && !errors.Is(err, proxy.ErrProxyUnavailable) {
		return "", 0, err
	}
	if err == nil && selected != nil {
		if restricted {
			if err := s.checkOnlineRoute(tenantID, &selected.ID); err != nil {
				return "", 0, err
			}
		}
		if proxyURL := s.resolveProxyURL(selected, tenantID); strings.TrimSpace(proxyURL) != "" {
			return proxyURL, selected.ID, nil
		}
	}
	if required || restricted {
		return "", 0, ErrProxyUnavailable
	}
	return "", 0, nil
}

// AccountProxyDisplays 账号列表页展示"每账号的出口代理 IP"(只读,绝不触发分配):
// 固定出口企业 → 所有账号同一条(*tenant* 绑定);普通企业 → 各账号按 (平台, 账号id) 查现有绑定。
// 未绑定的账号不出现在 map(前端显示"首次发文时自动分配");查询失败返回 nil(展示降级,不报错)。
func (s *Service) AccountProxyDisplays(
	tenantID int64, rows []platformaccount.Account,
) map[int64]*proxy.Display {
	if s.proxies == nil || len(rows) == 0 {
		return nil
	}
	policy, err := s.OnlinePublishPolicy(tenantID)
	if err != nil || !policy.Allowed {
		return nil
	}
	fixed, modeErr := s.proxyDedicatedMode(tenantID)
	if modeErr != nil {
		s.log.Warn("selfmedia read fixed proxy route failed", zap.Int64("tenant", tenantID), zap.Error(modeErr))
		return nil
	}
	if fixed {
		code := proxy.TenantProxyPlatformCode
		if policy.RestrictedToPool {
			code = proxy.SelfmediaTenantProxyPlatformCode
		}
		k := proxy.PeekKey{PlatformCode: code, AccountID: tenantID}
		m, err := s.proxies.PeekBindings([]proxy.PeekKey{k})
		if err != nil {
			s.log.Warn("selfmedia peek tenant proxy failed", zap.Int64("tenant", tenantID), zap.Error(err))
			return nil
		}
		d := m[k]
		if d == nil || !policy.permits(d.ID) {
			return nil
		}
		out := make(map[int64]*proxy.Display, len(rows))
		for _, r := range rows {
			out[r.ID] = d
		}
		return out
	}
	keys := make([]proxy.PeekKey, 0, len(rows))
	for _, r := range rows {
		code, id := r.PlatformCode, r.ID
		if isDouyinPlatform(code) && r.DouyinGroupID > 0 {
			code, id = "douyin", r.DouyinGroupID
		}
		keys = append(keys, proxy.PeekKey{PlatformCode: code, AccountID: id})
	}
	m, err := s.proxies.PeekBindings(keys)
	if err != nil {
		s.log.Warn("selfmedia peek shared proxies failed", zap.Int64("tenant", tenantID), zap.Error(err))
		return nil
	}
	out := make(map[int64]*proxy.Display, len(m))
	for _, r := range rows {
		code, id := r.PlatformCode, r.ID
		if isDouyinPlatform(code) && r.DouyinGroupID > 0 {
			code, id = "douyin", r.DouyinGroupID
		}
		if d := m[proxy.PeekKey{PlatformCode: code, AccountID: id}]; d != nil && policy.permits(d.ID) {
			out[r.ID] = d
		}
	}
	return out
}

// resolveLoginEgress 按企业当前策略选择本次登录路线。重新登录不会读取凭据历史
// 出口；失效的共享/固定绑定可以由代理服务自动替换。第三返回值仅为旧调用契约保留。
func (s *Service) resolveLoginEgress(tenantID int64, platformCode string, targetAccountID int64) (proxyURL string, proxyID, seedProxyID int64, routeErr error) {
	if s == nil {
		return "", 0, 0, ErrProxyUnavailable
	}
	if targetAccountID > 0 {
		if s.accounts == nil {
			return "", 0, 0, errors.New("账号服务不可用")
		}
		account, err := s.accounts.GetForPublish(tenantID, targetAccountID)
		if err != nil {
			return "", 0, 0, fmt.Errorf("读取账号失败: %w", err)
		}
		if account.PlatformCode != platformCode {
			return "", 0, 0, errors.New("账号与平台不匹配")
		}
	}
	proxyURL, proxyID, routeErr = s.resolveCurrentEgress(tenantID, platformCode, targetAccountID)
	return proxyURL, proxyID, 0, routeErr
}

// DesktopValidationRoute resolves the same egress used by subsequent cloud
// execution. An empty proxy URL is a valid direct-cloud route when this tenant
// does not require a proxy.
func (s *Service) DesktopValidationRoute(tenantID int64, platformCode string, targetAccountID int64) (proxyURL string, proxyID, seedProxyID int64, routeAvailable bool) {
	proxyURL, proxyID, seedProxyID, err := s.resolveLoginEgress(tenantID, platformCode, targetAccountID)
	return proxyURL, proxyID, seedProxyID, err == nil
}

func (s *Service) DesktopDirectRouteAllowed(tenantID int64) bool {
	return s != nil && !s.proxyRequiredForTenant(tenantID)
}

func (s *Service) DesktopUsesTenantRoute(tenantID int64) bool {
	if s == nil {
		return false
	}
	fixed, err := s.proxyDedicatedMode(tenantID)
	return err == nil && fixed
}

// DesktopValidationFallbackRoute selects another candidate for a new account
// when the first current-policy proxy cannot reach the platform.
func (s *Service) DesktopValidationFallbackRoute(tenantID int64, platformCode string, targetAccountID int64, excludedProxyIDs []int64) (string, int64, error) {
	if s == nil {
		return "", 0, ErrProxyUnavailable
	}
	policy, err := s.OnlinePublishPolicy(tenantID)
	if err != nil {
		return "", 0, err
	}
	if !policy.Allowed {
		return "", 0, onlineDisabledError(policy.Reason)
	}
	if s.proxies == nil || targetAccountID > 0 {
		return "", 0, ErrProxyUnavailable
	}
	fixed, err := s.proxyDedicatedMode(tenantID)
	if err != nil {
		return "", 0, err
	}
	if fixed {
		return "", 0, ErrProxyUnavailable
	}
	var p *proxy.Proxy
	if policy.RestrictedToPool {
		p, err = s.proxies.PickSharedProxyInPool(platformCode, s.proxyPlatformCap(), excludedProxyIDs, policy.AllowedProxyIDs)
	} else {
		p, err = s.proxies.PickSharedProxyExcluding(platformCode, s.proxyPlatformCap(), excludedProxyIDs)
	}
	return s.resolveSelectedEgress(tenantID, p, err, true, policy.RestrictedToPool)
}

func (s *Service) attachLoginNetworkRoute(sess *LoginSession) {
	if sess == nil {
		return
	}
	sess.NetworkRoute = &proxy.NetworkRoute{Mode: "direct", Proxy: nil}
	if sess.ProxyID > 0 && s.proxies != nil {
		sess.NetworkRoute = &proxy.NetworkRoute{Mode: "proxy", Proxy: s.proxies.DisplayByID(sess.ProxyID)}
	}
}

// requireProxy 系统设置 selfmedia.require_proxy:true=分配不到代理时登录/发布直接失败。
func (s *Service) requireProxy() bool {
	return s != nil && s.settings != nil && s.settings.Bool(settingsCategory, keyRequireProxy)
}

func (s *Service) proxyRequiredForTenant(tenantID int64) bool {
	policy, err := s.OnlinePublishPolicy(tenantID)
	if err != nil || !policy.Allowed || policy.RestrictedToPool {
		return true
	}
	fixed, err := s.proxyDedicatedMode(tenantID)
	return err != nil || fixed || s.requireProxy()
}

// errNoProxy 强制代理但租户分配不到时的统一报错文案(登录会话 note / 发布记录共用)。
const errNoProxy = "企业当前没有可用固定出口 IP;请联系超管在「代理 IP 池」补充健康代理或重新分配"

// proxyProvider 把「发布器传空 proxyURL」的取页请求改写为租户分配的代理出口。
// 九个 platform.Publisher 一律传空串取页,代理分配对它们完全透明,零改发布器。
type proxyProvider struct {
	base     platform.BrowserProvider
	proxyURL string
}

func (p *proxyProvider) Available() bool { return p.base.Available() }

func (p *proxyProvider) NewPageForAccount(accountID int64, proxyURL string) (platform.PageSession, error) {
	if proxyURL == "" {
		proxyURL = p.proxyURL
	}
	return p.base.NewPageForAccount(accountID, proxyURL)
}

// refreshLimits 从系统设置读两层并发上限(运行时可调)。
func (s *Service) refreshLimits() {
	g := orDefault(s.settings.Int(settingsCategory, keyPublishConcurrency), defaultPublishConcurrency)
	pt := orDefault(s.settings.Int(settingsCategory, keyPerTenantConcurrency), defaultPerTenantConcurrency)
	s.globalLim.setMax(g)
	s.tenantLim.setMax(pt)
}

// reconcileOnce 取一批 pending 记录,在两层限流名额内异步发文。
func (s *Service) reconcileOnce() {
	s.schedulerStage.Store(6)
	if s.provider == nil || !s.provider.Available() {
		s.logSchedulerSummary("browser_unavailable", 0, 0, 0, 0)
		return // chromium 未就绪,下轮再来
	}
	s.schedulerStage.Store(7)
	var recs []publish.Record
	if err := s.db.
		Where("platform_code IN ? AND status = ? AND execution_channel = ?", AllCodes(), publish.StatusPending, publish.ExecutionOnline).
		Where("scheduled_at IS NULL OR scheduled_at <= ?", time.Now()).
		Order("COALESCE(scheduled_at, updated_at) ASC, updated_at ASC").Limit(reconcileBatchSize).Find(&recs).Error; err != nil {
		s.log.Warn("selfmedia reconcile query failed", zap.Error(err))
		return
	}
	s.schedulerStage.Store(8)
	// 按平台轮询重排:平台A发一篇→平台B发一篇→…交错,而非把一个平台的文章发完再换下一个。
	s.orderByPlatformRoundRobin(recs)
	s.schedulerStage.Store(10)
	finalEvidence, tenantLimit, started := 0, 0, 0
	scheduledAccounts := make(map[int64]struct{}, len(recs))
	onlineAdmission := make(map[int64]error)
	for i := range recs {
		rec := recs[i]
		if RecordHasFinalSubmitEvidence(rec) {
			finalEvidence++
			continue
		}
		if !s.admitPendingOnline(rec, onlineAdmission) {
			continue
		}
		// A denied queue head must not consume the tenant's only worker slot.
		// processOne checks again after scheduling so a revoked grant still
		// stops the record before claim.
		rollout, rolloutErr := s.rolloutGateAdmission(rec, time.Now())
		if rolloutErr != nil {
			s.schedulerRolloutDenied.Add(1)
			s.log.Warn("selfmedia rollout gate unavailable, conservatively pausing task",
				zap.Int64("record", rec.ID), zap.String("platform", rec.PlatformCode), zap.Error(rolloutErr))
			continue
		}
		if !rollout.Allowed {
			s.schedulerRolloutDenied.Add(1)
			_ = s.db.Model(&publish.Record{}).
				Where("id = ? AND status = ? AND current_step <> ?", rec.ID, publish.StatusPending, rollout.Reason).
				Updates(map[string]any{"current_step": rollout.Reason, "updated_at": time.Now()}).Error
			continue
		}
		// A platform-wide pre-submit failure circuit has the same queue-head
		// effect as a denied rollout. Keep its worker-side recheck for revocation
		// races, but skip the blocked record before taking tenant capacity.
		circuitOpen, circuitErr := s.platformFailureCircuitOpen(rec)
		if circuitErr != nil {
			s.schedulerCircuitBlocked.Add(1)
			s.log.Warn("selfmedia platform failure circuit unavailable, conservatively pausing task",
				zap.Int64("record", rec.ID), zap.String("platform", rec.PlatformCode), zap.Error(circuitErr))
			continue
		}
		if circuitOpen {
			s.schedulerCircuitBlocked.Add(1)
			continue
		}
		// A durable manual or desktop browser lease must not consume a tenant slot.
		// Claim checks the account again under its row lock to close this race.
		if _, alreadyScheduled := scheduledAccounts[rec.AccountID]; alreadyScheduled {
			s.schedulerAccountBlocked.Add(1)
			continue
		}
		busy, busyErr := accountBrowserBusyTx(s.db, rec.AccountID)
		if busyErr != nil {
			s.schedulerAccountBlocked.Add(1)
			s.log.Warn("selfmedia account browser precheck unavailable, conservatively pausing task",
				zap.Int64("record", rec.ID), zap.String("platform", rec.PlatformCode), zap.Error(busyErr))
			continue
		}
		if busy {
			s.schedulerAccountBlocked.Add(1)
			continue
		}
		if !s.globalLim.tryAcquire() {
			s.logSchedulerSummary("global_limit", len(recs), finalEvidence, tenantLimit, started)
			return // 全局名额满,本轮结束
		}
		tl := s.tenantLim.get(rec.TenantID)
		if !tl.tryAcquire() {
			tenantLimit++
			s.globalLim.release()
			continue // 该租户名额满,跳过试下一条(别的租户可能有空位)
		}
		scheduledAccounts[rec.AccountID] = struct{}{}
		started++
		go s.runWorker(rec, tl)
	}
	s.logSchedulerSummary("checked", len(recs), finalEvidence, tenantLimit, started)
}

// orderByPlatformRoundRobin 把一批 pending 记录按「平台轮询」重排:同一租户内让不同平台交错发布
// —— 平台A一篇 → 平台B一篇 → 平台A一篇 → …,而不是把某个平台的文章全发完再换下一个平台
// (需求:自媒体轮询发布,一个平台一篇后切到下一个平台)。
//
// 无状态实现(不引入游标状态,重启/多实例安全)。排序键 = 每条记录「在其 (租户,平台) 队列里、
// 自本批发布周期开始以来是第几篇」(0-based 轮次号):
//
//	轮次号(rec) = 该 (租户,平台) 自锚点以来【已处理】记录数 + 该 rec 在当前 pending 组内的序号
//
// 按轮次号升序 → 所有平台的「第 0 篇」先发、再所有平台的「第 1 篇」…… 天然交错。两个加数各司其职:
//   - 组内序号(当前 pending 里同平台第几条,按 updated_at FIFO):保证【同一轮 reconcile 里】一次
//     启动多条(per_tenant_concurrency>1)也交错,而非把该平台的前几条一次全启动。
//   - 已处理数(带 created_at 锚点):保证【跨轮次】记忆——上一轮某平台发掉一篇,这一轮它整体 +1
//     排名后移,自动换别的平台上。
//
// ⭐锚点 = 本批 pending 最早的 created_at:已处理数只统计「自本批任务开始排队以来」被处理的记录,
// 排除历史发布污染。否则一个老平台历史已发几百篇,会让它的 pending 永远排在新平台之后直到追平
// (旧实现漏了这个下界 → 名为轮询实为「追平历史」,新接入平台要连发到追平老平台才开始交错)。
//
// 例(单租户,首轮已处理全 0):P1 有 a1,a2,a3、P2 有 b1,b2(updated_at 升序)。
// 轮次号 a1=0,a2=1,a3=2,b1=0,b2=1 → 排序 a1,b1,a2,b2,a3。per_tenant=1 时逐轮各发一条也收敛到同序。
func (s *Service) orderByPlatformRoundRobin(recs []publish.Record) {
	if len(recs) < 2 {
		return
	}
	// 一次遍历同时求锚点 min(created_at) 与去重租户集合。
	anchor := recs[0].CreatedAt
	tenantSet := make(map[int64]struct{})
	for i := range recs {
		if recs[i].CreatedAt.Before(anchor) {
			anchor = recs[i].CreatedAt
		}
		tenantSet[recs[i].TenantID] = struct{}{}
	}
	tenantIDs := make([]int64, 0, len(tenantSet))
	for t := range tenantSet {
		tenantIDs = append(tenantIDs, t)
	}
	// 统计各 (租户,平台) 自锚点以来【已处理】(非 pending:running/success/failed)记录数
	// —— 即「该平台在本轮询周期里已经轮到过几篇」。created_at >= anchor 是排除历史污染的命门。
	type statRow struct {
		TenantID     int64
		PlatformCode string
		N            int64
	}
	var stats []statRow
	if err := s.db.Model(&publish.Record{}).
		Select("tenant_id, platform_code, COUNT(*) AS n").
		Where("tenant_id IN ? AND platform_code IN ? AND status <> ? AND created_at >= ?",
			tenantIDs, AllCodes(), publish.StatusPending, anchor).
		Group("tenant_id, platform_code").Scan(&stats).Error; err != nil {
		s.log.Warn("selfmedia round-robin stats failed, fallback to FIFO", zap.Error(err))
		return // 统计失败:保持 updated_at FIFO(降级不影响发布正确性)
	}
	processed := make(map[int64]map[string]int64, len(tenantIDs))
	for _, r := range stats {
		if processed[r.TenantID] == nil {
			processed[r.TenantID] = make(map[string]int64)
		}
		processed[r.TenantID][r.PlatformCode] = r.N
	}
	interleaveByPlatform(recs, processed)
}

// interleaveByPlatform 是平台轮询的纯排序核心(无 DB 依赖,便于单测)。recs 须已按 updated_at
// 升序(FIFO);processed[租户][平台] = 该平台自本批锚点以来已处理数。就地重排为平台轮询序。
func interleaveByPlatform(recs []publish.Record, processed map[int64]map[string]int64) {
	if len(recs) < 2 {
		return
	}
	type key struct {
		tenant   int64
		platform string
	}
	idxInGroup := make(map[int64]int64, len(recs)) // recID -> 当前 pending 组内序号(0-based,FIFO)
	headPos := make(map[key]int, len(recs))        // (租户,平台) -> 该平台队头在 recs 的原始下标
	counter := make(map[key]int64, len(recs))
	for i := range recs {
		k := key{recs[i].TenantID, recs[i].PlatformCode}
		if _, ok := headPos[k]; !ok {
			headPos[k] = i // recs 已 FIFO,首次出现即该平台最老的一条
		}
		idxInGroup[recs[i].ID] = counter[k]
		counter[k]++
	}
	roundNo := func(r publish.Record) int64 {
		var done int64
		if m := processed[r.TenantID]; m != nil {
			done = m[r.PlatformCode]
		}
		return done + idxInGroup[r.ID]
	}
	sort.SliceStable(recs, func(i, j int) bool {
		if recs[i].TenantID != recs[j].TenantID {
			return recs[i].TenantID < recs[j].TenantID // 跨租户各自独立名额,聚合稳定即可
		}
		ri, rj := roundNo(recs[i]), roundNo(recs[j])
		if ri != rj {
			return ri < rj // 先所有平台第 0 篇,再第 1 篇……
		}
		// 同一轮内:按平台队头先后(更老队头的平台先),同轮平台顺序稳定 + 合 FIFO 直觉。
		return headPos[key{recs[i].TenantID, recs[i].PlatformCode}] <
			headPos[key{recs[j].TenantID, recs[j].PlatformCode}]
	})
}

// runWorker 跑一条发布记录,并用硬看门狗兜底:即便 processOne 卡死永不返回(底层 CDP/建页
// 无界阻塞,6min publishTimeout 这类 ctx 超时叫不醒它),也在 workerHardTimeout 后把记录和
// 真实账号转入 fail-closed 状态。租户/全局调度名额可回收,但该账号的浏览器槽不释放。
//
// 这是「CSDN 卡死后,同企业其它平台永远停在排队中」的根因修复:per_tenant_concurrency=1 时,
// 一个永不返回的 worker 会把该企业唯一的并发名额永久占住,而 recoverStaleRunning 只翻 DB 状态
// (running→failed)、既不取消 goroutine 也不释放名额 —— 队列从此再不推进。
//
// 命门:只有正常收尾或 fail-closed 状态已持久化后,外层 goroutine 才恰好释放一次
// 两层调度名额;内层 goroutine 绝不碰 limiter。DB 不可用或服务关停时宁可不释放,也不允许新 worker 冒险进入。
func (s *Service) runWorker(rec publish.Record, tl *concurrentLimiter) {
	// The watchdog and claimant must refer to the same round even if the
	// database claim stalls. The pending row is unchanged until claim commits.
	preparedAttemptID, err := desktopUUID()
	if err != nil {
		s.globalLim.release()
		tl.release()
		return
	}
	rec.AttemptID = preparedAttemptID
	// 可取消的 worker ctx:看门狗触发时 cancel,叫醒一切 ctx-bound 的底层操作,让卡死的
	// 内层 goroutine 尽快收尾(收不收得尾都不影响名额回收)。
	workCtx, workCancel := context.WithCancel(s.rootCtx)
	defer workCancel()
	// 注册 cancel 句柄,供用户「中断并删除发布中任务」按需 cancel;worker 收尾时清理(defer 必在 select 之后)。
	s.setRecordCancel(rec.ID, rec.AttemptID, workCancel)
	defer s.clearRecordCancel(rec.ID, rec.AttemptID)

	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				s.log.Error("selfmedia publish worker panic",
					zap.Int64("record", rec.ID),
					zap.String("event", recoveredPanicEvent),
					zap.String("panic_type", recoveredPanicType(r)))
				s.failRecordFromWorker(rec.ID, errors.New(publishWorkerPanicMessage), rec.AttemptID)
			}
		}()
		s.processOne(workCtx, rec, preparedAttemptID)
	}()

	hardTimeout := workerHardTimeout + onlineInterventionBudget(rec)
waitWorker:
	select {
	case <-done:
		// 正常结束(成功/失败/早退留 pending)。
	case <-time.After(hardTimeout):
		// Avoid declaring a timeout when completion and the timer became ready in
		// the same scheduler turn.
		select {
		case <-done:
			break waitWorker
		default:
		}
		// worker 卡死:cancel ctx 叫醒 ctx-bound 调用,关掉发文页面释放 chromium tab(并叫醒
		// 卡在该 page 上的底层调用)。在两层调度名额回收前,必须先持久化
		// failed + 不过期的账号浏览器槽。如果 DB 暂时不可用,就继续占住调度名额并重试,
		// 不能先释放后把安全交给“希望旧 goroutine 已停”。
		s.markWorkerAbandoned(rec.ID, rec.AttemptID)
		s.setRecordViewerInteractive(rec.ID, false)
		// markWorkerAbandoned may briefly wait for a definitive failure handler
		// that linearized before the timer. done alone is insufficient: when the
		// watchdog latch wins, handleWorkerFailure intentionally no-ops and then
		// closes done while the database row is still running. Only an
		// authoritative terminal database state may take the normal exit here.
		select {
		case <-done:
			safeTerminal, err := s.hardTimeoutWorkerReachedSafeTerminal(rec.ID, rec.AttemptID)
			if err != nil {
				s.log.Error("verify selfmedia worker terminal state after hard-timeout failed",
					zap.Int64("record", rec.ID), zap.Error(err))
			}
			if safeTerminal {
				s.clearWorkerAbandoned(rec.ID, rec.AttemptID)
				break waitWorker
			}
		default:
		}
		s.log.Error("selfmedia publish worker hard-timeout, preserving account slot (goroutine abandoned)",
			zap.Int64("record", rec.ID), zap.Duration("after", hardTimeout))
		workCancel()
		s.closeRecordPage(rec.ID)
		for {
			if err := s.markWorkerHardTimeout(rec, time.Now()); err == nil {
				break
			} else {
				s.log.Error("persist selfmedia hard-timeout fail-closed state failed",
					zap.Int64("record", rec.ID), zap.Int64("account", rec.AccountID), zap.Error(err))
			}
			select {
			case <-s.rootCtx.Done():
				// The process is shutting down. Do not release in-memory slots: no
				// durable evidence exists that makes another claimant safe.
				return
			case <-time.After(5 * time.Second):
			}
		}
	}
	s.globalLim.release()
	tl.release()
}

// closeRecordPage 主动关闭某发布记录正在用的浏览器页面(看门狗强杀用):关 tab 释放 chromium
// 资源,同时让任何卡在该 page 上的底层 CDP 调用立即报错返回,帮被放弃的 worker goroutine 尽快
// 收尾。关页面本身也加超时盒,防 close 又卡死。与 runPublish 的 recordPages 清理 defer 幂等。
func (s *Service) closeRecordPage(recordID int64) {
	s.recordPagesMu.Lock()
	pg := s.recordPages[recordID]
	delete(s.recordPages, recordID)
	s.recordPagesMu.Unlock()
	if pg != nil {
		_ = rod.Try(func() { pg.Timeout(3 * time.Second).MustClose() })
	}
}

// processOne 原子认领一条记录并发文。parentCtx 由 runWorker 传入(可被看门狗 cancel):
// 看门狗判定卡死时 cancel 它,叫醒下面 publishTimeout 派生 ctx 上一切 ctx-bound 的底层调用。
func (s *Service) processOne(parentCtx context.Context, rec publish.Record, preparedAttemptID string) {
	// Formal publishing is separately rollout-gated even when a platform's
	// implementation capability is Enabled. With no explicit grant, the record
	// stays pending. Canary grants name exactly one account and one record; broad
	// release additionally requires a successful canary and 24h observation.
	rollout, rolloutErr := s.rolloutGateAdmission(rec, time.Now())
	if rolloutErr != nil {
		s.schedulerRolloutDenied.Add(1)
		s.log.Warn("selfmedia rollout gate unavailable, conservatively pausing task",
			zap.Int64("record", rec.ID), zap.String("platform", rec.PlatformCode), zap.Error(rolloutErr))
		return
	}
	if !rollout.Allowed {
		s.schedulerRolloutDenied.Add(1)
		_ = s.db.Model(&publish.Record{}).
			Where("id = ? AND status = ? AND current_step <> ?", rec.ID, publish.StatusPending, rollout.Reason).
			Updates(map[string]any{"current_step": rollout.Reason, "updated_at": time.Now()}).Error
		return
	}
	// Repeated identical pre-submit adapter failures are platform incidents, not
	// useful account work. Keep new tasks pending during a bounded cooldown so a
	// selector/editor regression cannot burn through every account in the queue.
	circuitOpen, circuitErr := s.platformFailureCircuitOpen(rec)
	if circuitErr != nil {
		s.schedulerCircuitBlocked.Add(1)
		// 故障门禁本身不可判定时必须 fail-closed。继续 claim 会在数据库/诊断
		// 不可靠时批量消耗账号；保留 pending 供下一轮重新检查。
		s.log.Warn("selfmedia platform failure circuit unavailable, conservatively pausing task",
			zap.Int64("record", rec.ID), zap.String("platform", rec.PlatformCode), zap.Error(circuitErr))
		return
	}
	if circuitOpen {
		s.schedulerCircuitBlocked.Add(1)
		return
	}
	// 配图门禁(R2,自媒体浏览器发文的最后一道闸,手动+自动共享):
	//   · 生成中(pending/running):绝不发布"还在生成"的稿(硬不变量,与开关无关)——未超时等,超时也跳过不发。
	//   · 配图失败(正文残留未替换 inline:// 占位符):按企业「配图未就绪是否仍强发」开关,默认跳过不发坏图。
	// 手动发布的文章通常图早已齐(零延迟);自动任务在 approved 时即派发、生图在后,靠这里等齐。
	// 以 rec.CreatedAt 为超时基准:自动流在「提交生图任务之后」才派发记录,不会提前误触兜底。
	unfinished := waitingImages(s.db, rec.ArticleID)
	if unfinished || s.articleHasUnresolvedInline(rec.TenantID, rec.ArticleID) {
		if time.Since(rec.CreatedAt) < imageWaitCap {
			s.schedulerImagesBlocked.Add(1)
			return // 配图未就绪且未超时:留 pending,下轮再看
		}
		// 超时仍未就绪:生成中→硬跳过(忽略开关);仅失败→按开关(默认跳过)。
		if unfinished || !s.autoPublishWhenUnready(rec.TenantID) {
			s.schedulerImagesBlocked.Add(1)
			s.skipPendingForImages(rec.ID, unfinished)
			return
		}
		// 失败 + 开关=1:强发(老行为,接受可能少图),落到下方继续认领发布。
	}
	// 原子认领:pending → running(CAS 防多 worker / 重入双发)。手动浏览会话先落库占账号槽,
	// 这里用同一条 UPDATE 的 NOT EXISTS 守卫避让;被暂停的记录保持 pending,关闭后下轮自动恢复。
	claimed := s.claimPublishRecordWithGrantAndPreparedAttempt(&rec, rollout.OnlineGlobal, preparedAttemptID)
	if !claimed {
		s.schedulerClaimRejected.Add(1)
		return // 已被认领或出错
	}
	s.schedulerClaimed.Add(1)
	// 去重兜底:同租户并发=1(per-tenant limiter)使同租户记录严格串行执行,故此处看到的
	// 「同文章+同账号已有 success 兄弟记录」是可靠的 —— 跳过重发,防 Dispatch 并发去重 TOCTOU
	// 漏判产生两条 pending 时把同一文章重复发到同一账号。
	physicalAccountIDs, groupErr := douyinSafetyAccountIDs(s.db, rec.TenantID, rec.AccountID)
	if groupErr != nil {
		s.handleWorkerFailure(rec, fmt.Errorf("%w: account group unavailable", platform.ErrPlatformDown), false)
		return
	}
	var doneSibling int64
	if err := s.db.Model(&publish.Record{}).
		Where("tenant_id = ? AND article_id = ? AND account_id IN ? AND id <> ? AND status = ?",
			rec.TenantID, rec.ArticleID, physicalAccountIDs, rec.ID, publish.StatusSuccess).
		Count(&doneSibling).Error; err != nil {
		// This query is conclusively before any browser/publisher call. Persist a
		// retryable pre-submit failure when possible; if the database is still
		// unavailable the row stays running until protected stale recovery.
		s.log.Warn("selfmedia processOne 同账号去重兜底查询失败,已阻止发布",
			zap.Int64("record", rec.ID), zap.Error(err))
		s.handleWorkerFailure(rec, fmt.Errorf("%w: pre-submit dedup query unavailable", platform.ErrPlatformDown), false)
		return
	}
	if doneSibling > 0 {
		s.db.Model(&publish.Record{}).
			Where("id = ? AND status = ? AND attempt_id = ?", rec.ID, publish.StatusRunning, rec.AttemptID).Updates(map[string]any{
			"status":        publish.StatusFailed,
			"error_code":    "duplicate",
			"error_message": "该文章已发布到此账号,跳过重复发布",
			"updated_at":    time.Now(),
		})
		return
	}
	// 内容去重兜底(企业级 dedupMode):同租户并发=1 使同租户记录严格串行,先发完的标 success,后到的这条
	// 在此看到「同文章在其它账号(all)/同平台其它账号(per_platform)已 success」即跳过 —— 兜住「手动发A平台 +
	// 自动发B平台」这类跨次 Dispatch 并发各建一条 pending、Dispatch 去重彼此看不见的 TOCTOU。只数 success(终态)
	// 是刻意的:若也数 pending,并发>1 时两条会互相看到对方 pending 双双跳过、文章一处都发不出。
	if mode := s.dedupModeForTenant(rec.TenantID); mode == DedupModeAll || mode == DedupModePerPlatform {
		// platform_code IN AllCodes():只在自媒体记录范围内兜底,排除共用表里的媒体广场(meiti)记录,
		// 与 dedupConflict 同口径(否则同文已投媒体广场会把自媒体发布误判成重复)。
		q := s.db.Model(&publish.Record{}).
			Where("tenant_id = ? AND article_id = ? AND account_id <> ? AND id <> ? AND platform_code IN ? AND status = ?",
				rec.TenantID, rec.ArticleID, rec.AccountID, rec.ID, AllCodes(), publish.StatusSuccess)
		if mode == DedupModePerPlatform {
			q = q.Where("platform_code = ?", rec.PlatformCode)
		}
		var dup int64
		if err := q.Count(&dup).Error; err != nil {
			s.log.Warn("selfmedia processOne 跨账号去重兜底查询失败,已阻止发布",
				zap.Int64("record", rec.ID), zap.Error(err))
			s.handleWorkerFailure(rec, fmt.Errorf("%w: pre-submit dedup query unavailable", platform.ErrPlatformDown), false)
			return
		}
		if dup > 0 {
			reason := "该文章已发布到其它平台账号(全部去重),跳过重复发布"
			if mode == DedupModePerPlatform {
				reason = "该文章已在本平台发布(单平台去重),跳过重复发布"
			}
			s.db.Model(&publish.Record{}).
				Where("id = ? AND status = ? AND attempt_id = ?", rec.ID, publish.StatusRunning, rec.AttemptID).Updates(map[string]any{
				"status":        publish.StatusFailed,
				"error_code":    "duplicate",
				"error_message": reason,
				"updated_at":    time.Now(),
			})
			return
		}
	}
	ctx, cancel := context.WithTimeout(parentCtx, publishTimeout+onlineInterventionBudget(rec))
	defer cancel()
	runErr := s.runPublish(ctx, &rec, rollout.OnlineGlobal)
	if rollout.Canary {
		if err := s.recordRolloutCanaryOutcome(rec, runErr, time.Now()); err != nil {
			// The publish result remains authoritative. Failure to persist the
			// rollout state cannot make the platform open: missing state is denied.
			s.log.Error("persist selfmedia rollout canary outcome failed",
				zap.Int64("record", rec.ID), zap.String("platform", rec.PlatformCode), zap.Error(err))
		}
	}
	if runErr != nil {
		// 账号失败转投(企业开关开启时):某账号发文失败 → 自动轮询同平台未试过的其它账号重投。
		// 命门:仅当 failRecord 真把本记录 running→failed(返回 true)才转投 —— 用户中途删除/中断
		// (记录已删,翻 0 行)、看门狗硬超时抢先翻 failed(翻 0 行)都返回 false,从而不触发转投,
		// 杜绝"用户已点停止却又自动转投""被放弃的 goroutine 醒来后又转投"两类双发。
		// 此外 shouldFailover 只放行"平台侧确定未发出"的码(login/banned/captcha/rate_limit),
		// 把 6min ctx 超时、platform_down 等"是否已发出不确定"的码排除在外。
		// Canary authorization is bound to this exact account and record, so it
		// must never manufacture an unapproved sibling through account failover.
		s.handleWorkerFailure(rec, runErr, !rollout.Canary)
	}
}

type platformFailureSample struct {
	Fingerprint string
	At          time.Time
}

func circuitTriggeredAt(samples []platformFailureSample) time.Time {
	byFingerprint := make(map[string][]time.Time)
	var latest time.Time
	for _, sample := range samples {
		if sample.Fingerprint == "" || sample.At.IsZero() {
			continue
		}
		times := append(byFingerprint[sample.Fingerprint], sample.At)
		cutoff := sample.At.Add(-platformFailureWindow)
		first := 0
		for first < len(times) && times[first].Before(cutoff) {
			first++
		}
		times = times[first:]
		byFingerprint[sample.Fingerprint] = times
		if len(times) >= platformFailureThreshold && sample.At.After(latest) {
			latest = sample.At
		}
	}
	return latest
}

func circuitClearedBySafeProbe(triggeredAt, now time.Time, target safeProbeTarget, outcome safeProbeOutcome, found, configured bool) bool {
	return !triggeredAt.IsZero() &&
		configured && found &&
		outcome.Status == "passed" &&
		outcome.matchesTarget(target) &&
		!outcome.CheckedAt.IsZero() &&
		outcome.CheckedAt.After(triggeredAt) &&
		!outcome.CheckedAt.After(now)
}

func platformFailureSampleFromRecord(executionChannel string, extra json.RawMessage, updatedAt time.Time) (platformFailureSample, bool) {
	if executionChannel != publish.ExecutionOnline && executionChannel != publish.ExecutionDesktop {
		return platformFailureSample{}, false
	}
	var ex recordExtra
	if json.Unmarshal(extra, &ex) != nil || ex.RetrySafety != retrySafetySafeBeforeSubmit {
		return platformFailureSample{}, false
	}
	return platformFailureSample{Fingerprint: ex.FailureFingerprint, At: updatedAt}, true
}

func (s *Service) platformFailureCircuitOpen(rec publish.Record) (bool, error) {
	now := time.Now()
	if s.platformCircuitFailureOverride(rec.PlatformCode) {
		step := "平台故障状态持久化失败，暂停领取直至安全探针恢复"
		_ = s.db.Model(&publish.Record{}).
			Where("id = ? AND status = ? AND current_step <> ?", rec.ID, publish.StatusPending, step).
			Updates(map[string]any{"current_step": step, "updated_at": now}).Error
		return true, nil
	}
	// Probe maintenance describes the online executor. Desktop admission has
	// its own exact-target evidence; the durable cross-channel circuit below
	// still protects both execution channels.
	if rec.ExecutionChannel != publish.ExecutionDesktop {
		maintenance, err := s.platformProbeMaintenance(rec)
		if err != nil {
			return false, fmt.Errorf("query platform probe maintenance: %w", err)
		}
		if maintenance {
			step := "平台安全探针失败，暂停领取直至 safe dry-run 恢复"
			_ = s.db.Model(&publish.Record{}).
				Where("id = ? AND status = ? AND current_step <> ?", rec.ID, publish.StatusPending, step).
				Updates(map[string]any{"current_step": step, "updated_at": now}).Error
			return true, nil
		}
	}
	durable, durableFound, err := s.durablePlatformCircuit(rec.PlatformCode)
	if err != nil {
		return true, fmt.Errorf("query durable platform circuit: %w", err)
	}
	triggeredAt := time.Time{}
	if durableFound && !durable.TriggeredAt.IsZero() && !durable.ResumeAt.IsZero() && now.Before(durable.ResumeAt) {
		triggeredAt = durable.TriggeredAt
	}

	// Compatibility path for failures written before durable circuit events
	// were introduced. Once a legacy threshold is observed, copy its samples
	// into the immutable setting before making an admission decision.
	if !durableFound {
		var rows []struct {
			Extra            json.RawMessage
			ExecutionChannel string
			UpdatedAt        time.Time
		}
		if err := s.db.Model(&publish.Record{}).
			Select("extra, execution_channel, updated_at").
			Where("platform_code = ? AND execution_channel IN ? AND status = ? AND final_submit_started_at IS NULL AND updated_at >= ?",
				rec.PlatformCode, []string{publish.ExecutionOnline, publish.ExecutionDesktop}, publish.StatusFailed,
				now.Add(-(platformFailureWindow + platformFailureCooldown))).
			Order("updated_at DESC").Limit(200).Find(&rows).Error; err != nil {
			return false, fmt.Errorf("query platform failures: %w", err)
		}
		samples := make([]platformFailureSample, 0, len(rows))
		for _, row := range rows {
			if sample, ok := platformFailureSampleFromRecord(row.ExecutionChannel, row.Extra, row.UpdatedAt); ok {
				samples = append(samples, sample)
			}
		}
		sort.Slice(samples, func(i, j int) bool { return samples[i].At.Before(samples[j].At) })
		triggeredAt = circuitTriggeredAt(samples)
		if !triggeredAt.IsZero() && now.Sub(triggeredAt) < platformFailureCooldown {
			if err := s.db.Transaction(func(tx *gorm.DB) error {
				return persistLegacyPlatformCircuitTx(tx, rec.PlatformCode, samples, triggeredAt)
			}); err != nil {
				s.setPlatformCircuitFailureOverride(rec.PlatformCode)
				return true, fmt.Errorf("persist legacy platform circuit: %w", err)
			}
		}
	}
	if triggeredAt.IsZero() || now.Sub(triggeredAt) >= platformFailureCooldown {
		return false, nil
	}
	// 平台熔断后，只有绑定当前配置的 tenant/account/article 的持久化安全
	// dry-run 在触发点之后成功，才可提前恢复领取。普通登录健康记录只证明
	// Cookie 可用，不能证明编辑器/格式链已恢复，因此不参与解封。
	target, configured := s.safeProbeTargets()[rec.PlatformCode]
	if configured {
		target, err = s.currentSafeProbeTarget(rec.PlatformCode, target)
		if err != nil {
			return true, fmt.Errorf("resolve platform safe probe snapshot: %w", err)
		}
	}
	outcome, found, err := s.safeProbeOutcomeForPlatform(rec.PlatformCode)
	if err != nil {
		return false, fmt.Errorf("query platform safe probe state: %w", err)
	}
	if circuitClearedBySafeProbe(triggeredAt, now, target, outcome, found, configured) {
		return false, nil
	}
	resumeAt := triggeredAt.Add(platformFailureCooldown)
	step := "平台适配异常，暂停领取至 " + resumeAt.In(beijingZone).Format("01-02 15:04")
	_ = s.db.Model(&publish.Record{}).
		Where("id = ? AND status = ? AND current_step <> ?", rec.ID, publish.StatusPending, step).
		Updates(map[string]any{"current_step": step, "updated_at": now}).Error
	return true, nil
}

// claimPublishRecord serializes every claimant on the actual account row and
// admits at most one running record globally for that account. Public-pool
// accounts therefore cannot be used concurrently by records owned by different
// tenants. Tests call this boundary directly so they do not perform a real
// third-party publish after proving lease behavior.
func (s *Service) claimPublishRecord(rec publish.Record) bool {
	return s.claimPublishRecordWithGrant(rec, false)
}

func (s *Service) claimPublishRecordWithGrant(rec publish.Record, onlineGlobalGrant bool) bool {
	return s.claimPublishRecordWithGrantAndVersion(&rec, onlineGlobalGrant)
}

func (s *Service) claimPublishRecordWithGrantAndVersion(rec *publish.Record, onlineGlobalGrant bool) bool {
	return s.claimPublishRecordWithGrantAndPreparedAttempt(rec, onlineGlobalGrant, "")
}

func (s *Service) claimPublishRecordWithGrantAndPreparedAttempt(rec *publish.Record, onlineGlobalGrant bool, preparedAttemptID string) bool {
	if RecordHasFinalSubmitEvidence(*rec) {
		return false
	}
	if rec.PlatformCode == taojianghuCode {
		return s.claimTaojianghuRecordWithGrantAndAttempt(rec, onlineGlobalGrant, preparedAttemptID)
	}
	if !s.admitPendingOnline(*rec, nil) {
		return false
	}
	executorRevision := s.onlineExecutorRevision()
	claimed := false
	var rulesVersion, subjectHash, attemptID string
	_ = s.db.Transaction(func(tx *gorm.DB) error {
		if onlineGlobalGrant {
			openAll, err := onlineRolloutOpenAllTx(tx)
			if err != nil || !openAll {
				return err
			}
		}
		var err error
		rulesVersion, err = onlinePageRulesVersionTx(tx, rec.PlatformCode, rec.AccountID)
		if err != nil {
			return err
		}
		if rulesVersion != "" && !onlinePageRulesExecutable(rec.PlatformCode, rulesVersion) {
			const step = "页面规则待核验，新版暂不认领"
			return tx.Model(&publish.Record{}).
				Where("id = ? AND status = ? AND current_step <> ?", rec.ID, publish.StatusPending, step).
				Updates(map[string]any{"current_step": step, "updated_at": time.Now()}).Error
		}
		if rulesVersion != "" && executorRevision == "" {
			const step = "执行器版本待确认，新版页面规则暂不认领"
			return tx.Model(&publish.Record{}).
				Where("id = ? AND status = ? AND current_step <> ?", rec.ID, publish.StatusPending, step).
				Updates(map[string]any{"current_step": step, "updated_at": time.Now()}).Error
		}
		if err := lockDouyinGroupAnchor(tx, rec.TenantID, rec.AccountID); err != nil {
			return err
		}
		physicalAccountIDs, err := douyinSafetyAccountIDs(tx, rec.TenantID, rec.AccountID)
		if err != nil {
			return err
		}
		var lockedAccount struct {
			ID                  int64
			TenantID            int64
			PlatformCode        string
			CredentialVersion   uint64
			BundleSchemaVersion int
			CookiesCipher       string
			DailyPublishLimit   int
			Status              string
			PlatformSubjectHash string
		}
		lockedColumns := "id, daily_publish_limit, status, platform_subject_hash"
		if err := tx.Table("platform_accounts").Clauses(clause.Locking{Strength: "UPDATE"}).
			Select(lockedColumns).Where("id = ? AND (tenant_id = ? OR (tenant_id = 0 AND is_public_pool = 1))", rec.AccountID, rec.TenantID).
			Scan(&lockedAccount).Error; err != nil || lockedAccount.ID == 0 {
			return err
		}
		if rulesVersion != "" {
			if lockedAccount.PlatformSubjectHash != "" &&
				!onlineRuleSubjectHashValid(lockedAccount.PlatformSubjectHash) {
				const step = "账号主体证据无效，新版页面规则暂不认领"
				return tx.Model(&publish.Record{}).
					Where("id = ? AND status = ? AND current_step <> ?", rec.ID, publish.StatusPending, step).
					Updates(map[string]any{"current_step": step, "updated_at": time.Now()}).Error
			}
			subjectHash = lockedAccount.PlatformSubjectHash
		}
		if lockedAccount.Status == platformaccount.StatusExpired || lockedAccount.Status == platformaccount.StatusBanned {
			step := "账号登录已失效，重新登录前停止发布"
			if lockedAccount.Status == platformaccount.StatusBanned {
				step = "账号已封禁，停止发布"
			}
			return tx.Model(&publish.Record{}).Where("id = ? AND status = ?", rec.ID, publish.StatusPending).
				Updates(map[string]any{"current_step": step, "updated_at": time.Now()}).Error
		}
		if blocked, err := douyinPairBlockedStatus(tx, rec.TenantID, rec.AccountID); err != nil {
			return err
		} else if blocked != "" {
			return tx.Model(&publish.Record{}).Where("id = ? AND status = ?", rec.ID, publish.StatusPending).
				Updates(map[string]any{"current_step": "关联的抖音账号登录已失效或受限，重新登录前停止发布", "updated_at": time.Now()}).Error
		}
		if err := expireStaleAccountBrowserLeasesTx(tx, rec.AccountID, time.Now()); err != nil {
			return err
		}
		var running int64
		if err := tx.Model(&publish.Record{}).
			Where("account_id IN ? AND status = ? AND id <> ?", physicalAccountIDs, publish.StatusRunning, rec.ID).
			Count(&running).Error; err != nil {
			return err
		}
		if running > 0 {
			return nil
		}
		dailyLimitReached, err := claimDailyLimitReachedForAccountsTx(tx, physicalAccountIDs, rec.ID, lockedAccount.DailyPublishLimit, time.Now())
		if err != nil {
			return err
		}
		if dailyLimitReached {
			return tx.Model(&publish.Record{}).
				Where("id = ? AND status = ? AND current_step <> ?", rec.ID, publish.StatusPending, "账号今日发布已达上限，等待次日继续").
				Updates(map[string]any{"current_step": "账号今日发布已达上限，等待次日继续", "updated_at": time.Now()}).Error
		}
		conflict, err := s.lockArticleAndCheckClaim(tx, *rec)
		if err != nil {
			return err
		}
		if conflict {
			return nil
		}
		attemptID = preparedAttemptID
		if attemptID == "" {
			attemptID, err = desktopUUID()
			if err != nil {
				return err
			}
		}
		updates := map[string]any{"status": publish.StatusRunning, "attempt_id": attemptID,
			"executor_revision": executorRevision, "page_rules_version": rulesVersion,
			"account_subject_hash": subjectHash, "updated_at": time.Now()}
		res := tx.Model(&publish.Record{}).
			Where("id = ? AND status = ? AND execution_channel = ? AND final_submit_started_at IS NULL",
				rec.ID, publish.StatusPending, publish.ExecutionOnline).
			Where(`NOT EXISTS (
				SELECT 1 FROM selfmedia_login_sessions AS manual_session
				WHERE manual_session.target_account_id IN ?
				  AND manual_session.status = ?
				  AND manual_session.phase IN ?
			)`, physicalAccountIDs, LoginStatusWaiting, []string{LoginPhaseManualBrowse, LoginPhaseManualSaving}).
			Where(`NOT EXISTS (
				SELECT 1 FROM desktop_login_sessions AS desktop_session
				WHERE desktop_session.target_account_id IN ?
				  AND desktop_session.mode IN ?
				  AND desktop_session.status IN ?
			)`, physicalAccountIDs, []string{"relogin", "open"}, []string{"waiting_credentials", "uploaded", "validating", "confirmation_required"}).
			Updates(updates)
		claimed = res.Error == nil && res.RowsAffected == 1
		return res.Error
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if claimed {
		rec.AttemptID = attemptID
		rec.ExecutorRevision = executorRevision
		rec.PageRulesVersion = rulesVersion
		rec.AccountSubjectHash = subjectHash
	}
	return claimed
}

// recoverStaleRunning conservatively recovers records abandoned by a process
// crash. Absence of a callback checkpoint is not proof that a remote browser
// did not submit, so every stale running row becomes failed together with a
// non-expiring account guard; none is made retryable automatically.
func (s *Service) recoverStaleRunning() {
	cutoff := time.Now().Add(-staleRunningAfter)
	var records []publish.Record
	if err := s.db.Where(
		"platform_code IN ? AND status = ? AND execution_channel = ? AND updated_at < ?",
		AllCodes(), publish.StatusRunning, publish.ExecutionOnline, cutoff,
	).Where("updated_at < ? OR COALESCE(JSON_UNQUOTE(JSON_EXTRACT(extra, '$.allow_manual_intervention')), 'false') <> 'true'",
		cutoff.Add(-manualInterventionBudget)).Order("id ASC").Limit(100).Find(&records).Error; err != nil {
		s.log.Warn("query stale selfmedia running records failed")
		return
	}
	var recovered int64
	for _, record := range records {
		if err := s.markTransportAmbiguous(record, time.Now()); err != nil {
			s.log.Warn("preserve stale selfmedia running record failed",
				zap.Int64("record", record.ID), zap.Int64("account", record.AccountID))
			continue
		}
		recovered++
	}
	if recovered > 0 {
		s.log.Warn("selfmedia recovered stale running records as failed", zap.Int64("failed", recovered))
	}
}

// sweepUnpublishedSuccess 兜底:把「已有 success 自媒体发布记录、文章状态却仍停在 approved」的文章
// 重跑幂等 MarkPublished。修死角——runPublish 翻 success 后调 MarkPublished 因瞬时 DB 故障失败(仅 Warn 不阻断),
// 而 all 去重又会以这条 success 拦死该文章对所有其它账号的再派发 → 再无「后续发布」来补翻状态,文章已发却
// 徽标恒显未发布且无任何自愈路径。随僵尸回收同周期低频跑,单轮限量,MarkPublished 自带 WHERE status=approved 幂等。
func (s *Service) sweepUnpublishedSuccess() {
	if s.articles == nil {
		return
	}
	type row struct {
		TenantID  int64
		ArticleID int64
	}
	var rows []row
	if err := s.db.Table("publish_records").
		Joins("JOIN articles ON articles.id = publish_records.article_id AND articles.deleted_at IS NULL").
		Where("publish_records.platform_code IN ? AND publish_records.status = ? AND articles.status = ?",
			AllCodes(), publish.StatusSuccess, article.StatusApproved).
		Distinct("publish_records.tenant_id", "publish_records.article_id").
		Limit(100).
		Scan(&rows).Error; err != nil {
		s.log.Warn("selfmedia sweepUnpublishedSuccess 查询失败", zap.Error(err))
		return
	}
	for _, r := range rows {
		if err := s.articles.MarkPublished(r.TenantID, r.ArticleID); err != nil {
			s.log.Warn("selfmedia sweepUnpublishedSuccess 补翻文章状态失败",
				zap.Int64("article", r.ArticleID), zap.Error(err))
		}
	}
	if len(rows) > 0 {
		s.log.Info("selfmedia 补翻「已成功发布但徽标未发布」的文章", zap.Int("count", len(rows)))
	}
}

// skipPendingForImages 把因配图未就绪而不发的 pending 记录标 failed(CAS 防与认领竞争),给可读原因。
// 不走 failRecord/转投:配图问题是文章级的,转投到同平台其它账号也一样缺图,故只标本记录失败、不转投。
func (s *Service) skipPendingForImages(recordID int64, stillGenerating bool) {
	msg := "部分配图生成失败,未发布(如需仍强发可在「自媒体·发布设置」开启)"
	if stillGenerating {
		msg = "配图生成超时仍未完成,未发布(避免发出无图稿)"
	}
	s.db.Model(&publish.Record{}).
		Where("id = ? AND status = ?", recordID, publish.StatusPending).
		Updates(map[string]any{
			"status":        publish.StatusFailed,
			"error_code":    "images_not_ready",
			"error_message": msg,
			"updated_at":    time.Now(),
		})
}

// autoPublishWhenUnready 读企业「配图未就绪是否仍强发」开关(organizations.auto_publish_when_unready;默认 false)。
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

// articleHasUnresolvedInline 文章正文是否残留未替换的 inline:// 占位符(某张插图生成失败的特征)。
// 查询出错保守按「无残留」(false,不因 DB 抖动误拦正常发布;"生成中"硬门禁已由 waitingImages 兜住)。
func (s *Service) articleHasUnresolvedInline(tenantID, articleID int64) bool {
	if s.articles == nil {
		return false
	}
	art, err := s.articles.Get(tenantID, articleID)
	if err != nil || art == nil {
		return false
	}
	return strings.Contains(art.Content, "inline://") || strings.Contains(art.ContentMD, "inline://")
}

// waitingImages 该文章是否还有进行中的封面/插图生图任务(发布前等图齐用)。
// 查询失败按「不等」处理:门禁是体验优化,绝不能因临时查询故障把发布卡死。
func waitingImages(db *gorm.DB, articleID int64) bool {
	var unfinished int64
	if err := db.Table("image_gen_jobs").
		Where("related_id = ? AND scene IN ? AND status IN ?",
			articleID,
			[]string{"article_cover", "article_inline"},
			[]string{"pending", "running"}).
		Count(&unfinished).Error; err != nil {
		return false
	}
	return unfinished > 0
}

// rotateForDistribution 按 article_id 派生稳定起始位移轮转账号顺序,实现「多平台轮转分发」。
//
// 输入 ids 已 dedup 保序。off = articleID % n:不同 article_id 轮流以不同账号为首,使 all/per_platform
// 去重下「每篇只发首个有效账号」这一选择跨文章均摊到所选各平台(根治所有文章全压第一个平台)。
// len<=1(含失败转投单账号入参)或 off==0 时原样返回,零开销;articleID<=0(理论不发生)不轮转。
// 仅重排顺序、不增删账号:对 none(所有账号都建记录)、硬幂等、每日上限均零语义影响。
func rotateForDistribution(ids []int64, articleID int64) []int64 {
	n := len(ids)
	if n <= 1 || articleID <= 0 {
		return ids
	}
	off := int(articleID % int64(n))
	if off == 0 {
		return ids
	}
	out := make([]int64, 0, n)
	out = append(out, ids[off:]...)
	out = append(out, ids[:off]...)
	return out
}

// helper:依赖注入便于测试覆盖(extractImageURLs 包级别封装 browserkit)。
func dedupIDs(ids []int64) []int64 {
	seen := map[int64]struct{}{}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
