// service.go 业务编排层(handler 直接调它)。
//
// 不在 service 里做并发跑任务的事(那是 scheduler.executeTask 的活),
// service 只负责:
//   - CRUD(创建任务、改提问词、删任务、查列表/详情)
//   - 提问词智能生成(调 LLM,带 RAG 上下文,过滤企业主体名)
//   - 扫码登录会话:创建 → 内部起 goroutine 跑 prober.Login → cookies 写回 platform_accounts
//   - 时间趋势聚合:跨 task 同维度签名的 query 序列
package metric

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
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
	"github.com/yuanxujie/geo-system/internal/domain/conversiongoal"
	"github.com/yuanxujie/geo-system/internal/domain/keywordgroup"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/metric/template"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

var (
	ErrProxyUnavailable       = errors.New("当前没有可用代理 IP，请联系管理员检查代理池")
	ErrPlatformAccountManaged = errors.New("platform_account_managed")
)

var desktopCandidateContextSequence atomic.Int64

func nextDesktopCandidateContextAccountID() int64 {
	// Keep desktop validators far away from RuleProber's small negative login
	// identities. DiscardAllAccountContexts is suffix based, so overlapping
	// temporary IDs could otherwise tear down an unrelated live login context.
	return -(int64(1) << 62) - desktopCandidateContextSequence.Add(1)
}

// Service 测效果业务编排。
//
// 设计:服务级 ctx(rootCtx)用于派生所有"超出单次 HTTP 请求生命周期"的后台 worker,
// 例如扫码登录 worker(可能等用户 5 分钟扫码)、模板派发后台任务。app shutdown 时
// 通过 cancel rootCtx 让所有后台 worker 立刻退出,而不是依赖 context.Background()
// 让它们活到自然超时。
type Service struct {
	repo        *Repository
	probers     *prober.Factory
	rules       *rule.Service
	templates   *template.Service
	accountsSvc *platformaccount.Service
	proxySvc    *proxy.Service
	settings    *systemsettings.Service // 读 metric.proxy_tenant_cap 等运行时设置(可 nil)
	tenants     *tenant.Service
	conversion  *conversiongoal.Service
	knowledge   *knowledge.Service
	llm         *domainllm.Service
	browser     *browser.Manager
	// 提问生成的新数据源(0074):关键词矩阵(多维度候选)+ 随机文章标题。可 nil(降级)。
	kwGroups *keywordgroup.Service
	articles *article.Service
	insights *InsightBuilder // per-query 单点分析(scheduler 在 query 完成后调)
	log      *zap.Logger

	rootCtx         context.Context
	rootCancel      context.CancelFunc
	desktopAnalysis func(int64)

	// shotRoot 截图绝对根目录,与 scheduler.shotRoot 保持一致。
	// 由 app.go 装配时 SetScreenshotRoot 注入。
	shotRoot string

	// uploadsDir / uploadsPublicBase:把存为 web 路径的 logo(如 "/uploads/branding/x.png")
	// 映射回磁盘真实文件,供 PDF 导出读取代理/平台上传的 logo。
	// 背景:上传 logo 落库的是对外 web 路径(publicBase + 相对路径),并非磁盘路径;PDF 服务端按字面
	// os.ReadFile("/uploads/...") 必失败而回落内置默认 logo,导致代理/平台真实 logo 进不了 PDF。
	// 由 app.go 装配时 SetUploadsDir 注入;空=不映射(只认 http(s) 与绝对磁盘路径)。
	uploadsDir        string
	uploadsPublicBase string

	// loginWorkers 跟踪扫码会话的 worker cancel 函数,允许"前端关 modal → 后端 worker 立刻退出"。
	// key=session.ID, value=取消该 worker bgCtx 的 CancelFunc。
	loginWorkersMu sync.Mutex
	loginWorkers   map[int64]context.CancelFunc
	loginViewers   map[int64]*platform.ViewerSession
	manualDoneMu   sync.Mutex
	manualDone     map[int64]chan struct{} // 手动浏览 worker 清理完成信号,保存/关闭后再释放账号槽

	// sessionPages 保存交互式登录的 chromium page 句柄供 viewer handler 使用。
	// handler 用 sessID 取出 page 调 prober.RunViewer；worker 退出时统一清理。
	sessionPagesMu sync.RWMutex
	sessionPages   map[int64]*rod.Page

	// startLocks 只用于减少单进程内同一 task 的无效竞争。正确性不依赖它：中心端最终由
	// Repository 的 pending CAS + 行锁事务串行，并在同一事务内扣费、落 query、翻 queued。
	// key=taskID, value=*sync.Mutex。
	startLocks sync.Map

	// exportLimiter PDF 报告导出 + AI 总报告生成的频率限制器(nil 表示不限流)。
	// app.go 装配时通过 SetExportLimiter 注入。
	exportLimiter *ExportLimiter

	// pricing 测评按任务扣算力 + 分账(node 模式自动转调中心计量)。app.go 通过 SetPricing 注入,可 nil。
	pricing *pricing.Service

	// dashCache AI 数据看板的进程内短 TTL 缓存(公开免登录端点用)。
	// 公开端点每命中触发 ≥9 条实时聚合查询;结果对 (tenantID, ratio) 确定且容忍分钟级延迟,
	// 故缓存削掉重复命中/被刷 token 时落在 DB 的重聚合压力(预聚合层缺失的轻量缓解)。
	dashCacheMu sync.Mutex
	dashCache   map[string]dashCacheEntry
	// dashInflight 同 key 正在重算的信号(singleflight):公开端点冷键并发命中时,只让一个
	// 请求跑 BuildAIDashboard(每次 ≥9 条聚合查询),其余等它完成后复用缓存,挡住被刷 token 的惊群。
	dashInflight map[string]chan struct{}

	// 浏览器引擎路由(纯新增):默认 nil → 登录恒走 go(行为不变)。
	// app.go 在构造 pyClient/resolver 后经 SetEngineRouting 注入;engine=python 且子进程健康时,
	// 交互式登录走 geo-pybrowser(见 login_py.go runLoginWorkerPy)。
	pyClient     *pybrowser.Client
	engineRouter *browserengine.Resolver
}

func (s *Service) ProxyCapacityBlockers(ctx context.Context) ([]ProxyCapacityBlocker, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("metric repository unavailable")
	}
	limit := 2
	if s.settings != nil {
		limit = orDefault(s.settings.Int(settingsCategory, keyQueryProxyConcurrency), 2)
	}
	return s.repo.ListProxyCapacityBlockers(ctx, limit)
}

// dashCacheEntry 看板缓存条目。
type dashCacheEntry struct {
	data    *AIDashboard
	expires time.Time
}

// dashboardCacheTTL 看板缓存有效期。取 90s:远短于 handler 的 Cache-Control max-age=300,
// 又足以挡住短时间内的重复公开命中;授权/数据变化最多延迟一个 TTL 生效。
const dashboardCacheTTL = 90 * time.Second

// SetPricing 注入计费服务(测评按任务扣算力)。
func (s *Service) SetPricing(p *pricing.Service) { s.pricing = p }

// RefundMetricTask 对一个测评任务做幂等退费(任务执行期失败/中断/重启回收时调用)。
// 退费基建幂等且安全:任务从未扣费 → refundLocalByRef 找不到正向分账即 no-op;已退过 → 检测到反向冲销
// 行即跳过;node 形态自动双账本(本地+中心)各冲销一次。供 Scheduler 在失败收口反向调用,补齐不变量(B)。
func (s *Service) RefundMetricTask(taskID int64) {
	if s.pricing == nil || taskID <= 0 {
		return
	}
	_ = s.pricing.RefundByRef("metric_task", taskID)
}

// NewService 构造。
func NewService(
	repo *Repository,
	probers *prober.Factory,
	rules *rule.Service,
	templates *template.Service,
	accountsSvc *platformaccount.Service,
	proxySvc *proxy.Service,
	settings *systemsettings.Service,
	tenants *tenant.Service,
	cg *conversiongoal.Service,
	kb *knowledge.Service,
	llm *domainllm.Service,
	br *browser.Manager,
	kwGroups *keywordgroup.Service,
	articles *article.Service,
	log *zap.Logger,
) *Service {
	rootCtx, cancel := context.WithCancel(context.Background())
	// 把 logger 注入 prober 包,让扫码登录 worker 能输出诊断日志
	// (当前 URL / 每条 LoginCheckRule 命中情况),扫码后没自动判成功时
	// 运维直接 grep "metric login" 就能定位卡在哪个 rule。
	prober.SetLoginDebugLogger(log)
	s := &Service{
		repo: repo, probers: probers, rules: rules, templates: templates,
		accountsSvc: accountsSvc, proxySvc: proxySvc, settings: settings,
		tenants: tenants, conversion: cg, knowledge: kb,
		llm: llm, browser: br, kwGroups: kwGroups, articles: articles, log: log,
		rootCtx:      rootCtx,
		rootCancel:   cancel,
		loginWorkers: map[int64]context.CancelFunc{},
		loginViewers: map[int64]*platform.ViewerSession{},
		manualDone:   map[int64]chan struct{}{},
		sessionPages: map[int64]*rod.Page{},
		dashCache:    map[string]dashCacheEntry{},
		dashInflight: map[string]chan struct{}{},
	}
	if s.repo != nil {
		if err := s.repo.RecoverInterruptedManualSessions(context.Background()); err != nil {
			log.Warn("metric recover manual browser sessions failed", zap.Error(err))
		}
		if err := s.repo.InterruptActiveLoginSessions(context.Background()); err != nil {
			log.Warn("metric cleanup active login sessions failed", zap.Error(err))
		}
		go s.manualSessionReconcileLoop()
	}
	// per-query 单点分析:scheduler.runQueryOnce 成功后调 s.BuildInsight,
	// analyzer.Build 聚合 metric_query_insights 生成最终报告。
	s.insights = NewInsightBuilder(repo, llm, log)
	return s
}

// BuildInsight 给 scheduler 暴露的钩子:在 query 完成后跑一次 per-query LLM 分析。
//
// 失败不返错 — insight 写入是辅助路径,不应阻塞 query 主流程。失败已在 InsightBuilder
// 内落"带 error 的空记录",后续 admin 可重跑。
func (s *Service) BuildInsight(ctx context.Context, query *Query, question *Question, brandNames []string) {
	if s.insights == nil || query == nil || question == nil {
		return
	}
	if err := s.insights.Build(ctx, query, question, brandNames); err != nil {
		s.log.Warn("metric BuildInsight failed",
			zap.Int64("query", query.ID), zap.Int64("task", query.TaskID), zap.Error(err))
	}
}

// Shutdown app 关闭时调用,通知所有后台 worker 退出。
// 由 app.go.Shutdown 触发;在 scheduler.Stop / db.Close 之前调,让 worker 还有
// 短暂时间(<1s)优雅 close page。
func (s *Service) Shutdown() {
	if s.rootCancel != nil {
		s.rootCancel()
	}
}

// SetScreenshotRoot 把截图绝对根目录回填到 service(给 ScreenshotPath 取文件用)。
//
// 不在 NewService 入参里:app.go 装配顺序是 service.New → scheduler.New(已传 root)
// 再 SetService 回填;给 service 也单独 set,避免 service 多一个构造入参导致级联改动。
func (s *Service) SetScreenshotRoot(root string) {
	s.shotRoot = root
}

// SetUploadsDir 注入上传根目录与对外 URL 前缀,让 PDF 导出能把 logo 的 web 路径
// (publicBase + 相对路径,如 "/uploads/branding/x.png")映射回磁盘真实文件读取。
// publicBase 为空时不启用映射(resolveLogoDataURI 退回只认 http(s) 与字面磁盘路径)。
func (s *Service) SetUploadsDir(dir, publicBase string) {
	s.uploadsDir = strings.TrimRight(strings.TrimSpace(dir), `/\`)
	if pb := strings.Trim(strings.TrimSpace(publicBase), "/"); pb != "" {
		s.uploadsPublicBase = "/" + pb
	} else {
		s.uploadsPublicBase = ""
	}
}

// ScreenshotPath 校验权限并返回截图的绝对路径。
//
// 安全:
//   - 必须传 tenantID,内部查 query 确认其 task 属于此租户
//   - filename 不允许包含 ".."(防 path traversal 跳出 shotRoot)
//   - taskID 在 path 中,filename 仅文件名(不含目录)
//
// 返回空串表示没权限或文件不存在。调用方应回 404。
// ListQuerySnapshots 查一个 query 的 debug 中间快照(任务详情页时间线用)。
//
// 权限:repo 内 JOIN metric_tasks 校验 tenant_id。非 debug 任务/查不到时返回空切片
// 而不是 error(让前端简单 v-if 渲染,不必每次 try/catch)。
func (s *Service) ListQuerySnapshots(ctx context.Context, tenantID, taskID, queryID int64) ([]QuerySnapshot, error) {
	q, err := s.repo.GetQuery(ctx, tenantID, queryID)
	if err != nil {
		return nil, err
	}
	if q.TaskID != taskID {
		return nil, ErrNotFound
	}
	if public, publicErr := s.queryUsesPublicAccount(q); publicErr != nil {
		return nil, publicErr
	} else if public {
		return []QuerySnapshot{}, nil
	}
	// 引导快照的首轮回答和固定引导过程只允许留在服务端审计表。
	// 运行中且已经锁定引导企业名的 query 也先 fail-closed，避免第二轮完成前
	// 通过可预测的调试文件名读取 round1/round2 现场。
	hadGuidedSnapshot, err := s.queryHasGuidedSnapshot(ctx, tenantID, queryID)
	if err != nil {
		return nil, err
	}
	if shouldHideScreenshotArtifact(q, true, hadGuidedSnapshot) {
		return []QuerySnapshot{}, nil
	}
	out, err := s.repo.ListQuerySnapshots(ctx, tenantID, taskID, queryID)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []QuerySnapshot{}
	}
	return out, nil
}

// GetQueryInsight 读单 query 的预计算 insight。
//
// 权限:repo.GetInsightByQuery 按 tenantID 过滤,不会泄露跨租户数据。
// insight 不存在(query 尚未跑过 insight 或还没完成)时返回 ErrNotFound,
// handler 应回 404 让前端显示"分析中"占位。
func (s *Service) GetQueryInsight(ctx context.Context, tenantID, queryID int64) (*QueryInsight, error) {
	return s.repo.GetInsightByQuery(ctx, tenantID, queryID)
}

// RebuildQueryInsight 重跑某 query 的 LLM 单点分析,覆盖旧 insight。
//
// 触发场景:
//   - LLM 此前失败留下 error 非空的占位行 → 修复后重跑
//   - LLM 模型升级 / prompt 调优后,管理员想刷新历史 query 的分析
//   - 字段 schema 增加(如新加 brand_attributes)后回填
//
// 权限校验:先按 tenant + queryID 拿 query,跨租户访问会被 GetQuery 直接拒。
// 同步阻塞调用(~1-2s LLM),前端应有 loading 状态。
func (s *Service) RebuildQueryInsight(ctx context.Context, tenantID, queryID int64) (*QueryInsight, error) {
	if err := s.ensureMetricEnabled(tenantID); err != nil {
		return nil, err // 重建 insight 会跑 LLM,未开通企业不放行
	}
	q, err := s.repo.GetQuery(ctx, tenantID, queryID)
	if err != nil {
		return nil, err
	}
	question, err := s.repo.GetQuestion(ctx, q.QuestionID)
	if err != nil {
		return nil, err
	}
	// 品牌名优先取任务字段(同 analyzer/scheduler 口径),老任务无 brand_name 才回落租户名。
	brandNames := s.brandNamesFor(ctx, tenantID)
	if t, terr := s.repo.GetTask(ctx, tenantID, q.TaskID); terr == nil {
		if names := brandNamesFromTaskFields(t); len(names) > 0 {
			brandNames = names
		}
	}
	if err := s.insights.Build(ctx, q, question, brandNames); err != nil {
		return nil, err
	}
	return s.repo.GetInsightByQuery(ctx, tenantID, queryID)
}

// brandNamesFor 内部 helper,跟 scheduler.brandNamesFor 等价但独立持有 tenants 引用。
func (s *Service) brandNamesFor(ctx context.Context, tenantID int64) []string {
	if s.tenants == nil {
		return nil
	}
	t, err := s.tenants.Get(tenantID)
	if err != nil || t == nil {
		return nil
	}
	out := []string{}
	if t.Name != "" {
		out = append(out, t.Name)
	}
	if t.DisplayName != "" && t.DisplayName != t.Name {
		out = append(out, t.DisplayName)
	}
	return out
}

func (s *Service) ScreenshotPath(ctx context.Context, tenantID, taskID int64, filename string) (string, error) {
	if s.shotRoot == "" {
		return "", errors.New("screenshot root 未配置")
	}
	if strings.ContainsAny(filename, `/\`) || strings.Contains(filename, "..") {
		return "", errors.New("非法文件名")
	}
	// 扩展名白名单(纵深防御):该目录经本租户级只读端点对外服务,只允许图片 —— 杜绝把偶然落入同目录的
	// 非图片文件(如历史遗留的调试包 zip)顺出。调试包现已改落 metric_debug 独立目录,这道闸永久兜底。
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".png", ".jpg", ".jpeg", ".webp":
	default:
		return "", errors.New("非法文件类型")
	}
	// 权限校验:任务必须属于该 tenant
	task, err := s.repo.GetTask(ctx, tenantID, taskID)
	if err != nil {
		return "", err
	}
	if task.ExecutionChannel == ExecutionChannelDesktop {
		queryID, parseErr := strconv.ParseInt(strings.TrimSuffix(filename, filepath.Ext(filename)), 10, 64)
		if parseErr != nil || queryID <= 0 {
			return "", ErrNotFound
		}
		query, err := s.repo.GetQuery(ctx, tenantID, queryID)
		if err != nil || query.TaskID != taskID || query.ScreenshotPath != filepath.Join("task-"+strconvI64(taskID), filename) {
			return "", ErrNotFound
		}
		return filepath.Join(s.shotRoot, query.ScreenshotPath), nil
	}
	// Historical rows may use a filename that predates metricScreenshotRef's
	// naming convention. Compare the persisted path as well so a caller cannot
	// recover a public-account screenshot merely by guessing that old filename.
	if taskQueries, queryErr := s.repo.ListQueriesByTask(ctx, taskID); queryErr != nil {
		return "", queryErr
	} else {
		accountIDs := make([]int64, 0, len(taskQueries))
		for _, query := range taskQueries {
			if query != nil && query.AccountID > 0 {
				accountIDs = append(accountIDs, query.AccountID)
			}
		}
		publicIDs, publicErr := s.accountsSvc.ManagedMetricAccountIDsForViewer(tenantID, accountIDs)
		if publicErr != nil {
			return "", publicErr
		}
		for _, query := range taskQueries {
			if query != nil && publicIDs[query.AccountID] && filepath.Base(query.ScreenshotPath) == filename {
				return "", ErrNotFound
			}
		}
	}
	// 主截图命名为 <platform>-<queryID>.png，调试截图命名为
	// <queryID>-<stage>.png。命中任一格式时必须进一步校验 query 归属，且引导
	// query 的全部浏览器截图均不得从企业端下载；不能只依赖前端隐藏按钮。
	if queryID, debugScreenshot, ok := metricScreenshotRef(filename); ok {
		q, err := s.repo.GetQuery(ctx, tenantID, queryID)
		if err != nil || q.TaskID != taskID {
			return "", ErrNotFound
		}
		if public, publicErr := s.queryUsesPublicAccount(q); publicErr != nil {
			return "", publicErr
		} else if public {
			return "", ErrNotFound
		}
		hadGuidedSnapshot := false
		if debugScreenshot {
			hadGuidedSnapshot, err = s.queryHasGuidedSnapshot(ctx, tenantID, queryID)
			if err != nil {
				return "", err
			}
		}
		if shouldHideScreenshotArtifact(q, debugScreenshot, hadGuidedSnapshot) {
			return "", ErrNotFound
		}
	}
	// 拼绝对路径并约束在 shotRoot 内(双保险)
	abs := filepath.Join(s.shotRoot, strconvI64(taskID), filename)
	cleanAbs := filepath.Clean(abs)
	cleanRoot := filepath.Clean(s.shotRoot)
	if !strings.HasPrefix(cleanAbs, cleanRoot+string(filepath.Separator)) {
		return "", errors.New("路径越界")
	}
	if _, err := os.Stat(cleanAbs); err != nil {
		return "", err
	}
	return cleanAbs, nil
}

func hidesGuidedArtifacts(q *Query) bool {
	if q == nil {
		return true
	}
	return q.ResultMode == ResultModeGuidedSnapshot ||
		(q.Status == QueryStatusRunning && strings.TrimSpace(q.GuidanceBrandName) != "")
}

func shouldHideScreenshotArtifact(q *Query, debugScreenshot, hadGuidedSnapshot bool) bool {
	return hidesGuidedArtifacts(q) || (debugScreenshot && hadGuidedSnapshot)
}

func (s *Service) queryHasGuidedSnapshot(ctx context.Context, tenantID, queryID int64) (bool, error) {
	ids, err := s.repo.GuidedSnapshotIDsByQuery(ctx, tenantID, []int64{queryID})
	if err != nil {
		return false, err
	}
	return ids[queryID] > 0, nil
}

// metricScreenshotRef 识别当前两类截图文件名。无法识别的历史文件继续走
// task+tenant 旧校验，保持向后兼容；新引导流程产出的文件名一定属于这两类。
func metricScreenshotRef(filename string) (queryID int64, debugScreenshot, ok bool) {
	base := strings.TrimSuffix(filename, filepath.Ext(filename))
	parts := strings.Split(base, "-")
	if len(parts) < 2 {
		return 0, false, false
	}
	if id, err := strconv.ParseInt(parts[0], 10, 64); err == nil && id > 0 {
		return id, true, true
	}
	if id, err := strconv.ParseInt(parts[len(parts)-1], 10, 64); err == nil && id > 0 {
		return id, false, true
	}
	return 0, false, false
}

// strconvI64 简单的 int64 → string;避免文件顶部引 strconv。
func strconvI64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	var buf [24]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// CreateTaskFromTemplate atomically claims the due cron slot, then materializes
// its single task. The durable run row makes this safe across process restarts.
func (s *Service) CreateTaskFromTemplate(ctx context.Context, tmpl *template.Template) error {
	if tmpl == nil {
		return errors.New("template nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	run, err := s.templates.ClaimDueRun(ctx, tmpl.ID)
	if err != nil || run == nil {
		return err
	}
	return s.processTemplateRun(ctx, run.ID)
}

// failPendingTask 把自动模板链路里"建了但没起起来"的半成品任务收口为 failed 终态,
// 避免留 pending 僵尸(它既不会被 pollOnce 拉起,又会让运营误以为还在排队)。
// 自带独立 ctx —— 这是失败收尾动作,不能因调用方 ctx 已取消/超时而落空。仅尽力而为。
func (s *Service) failPendingTask(tenantID, taskID int64, msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.repo.PatchTask(ctx, tenantID, taskID, map[string]any{
		"status":       TaskStatusFailed,
		"error":        msg,
		"completed_at": time.Now(),
	}); err != nil {
		s.log.Warn("metric: fail pending task failed", zap.Int64("task", taskID), zap.Error(err))
	}
}

// PollDueTemplates 由 scheduler 每分钟调一次,拉 due templates 并 CreateTaskFromTemplate。
//
// 单次最多派发 limit 个,防止某次故障堆积太多模板瞬间打爆调度器。
func (s *Service) PollDueTemplates(ctx context.Context, limit int) {
	if s.templates == nil {
		return
	}
	dues, err := s.templates.DueTemplates(ctx, limit)
	if err != nil {
		s.log.Warn("metric template due query failed", zap.Error(err))
		return
	}
	for _, tmpl := range dues {
		if ctx.Err() != nil {
			break
		}
		if _, err := s.templates.ClaimDueRun(ctx, tmpl.ID); err != nil {
			s.log.Warn("metric template slot claim failed", zap.Int64("template", tmpl.ID), zap.Error(err))
		}
	}
	// Recover interrupted preparation and promote only the newest deferred slot
	// when the previous task is terminal. Processing uses its own bounded context.
	ids, err := s.templates.ReadyRunIDs(ctx, max(20, limit))
	if err != nil {
		s.log.Warn("metric template ready run query failed", zap.Error(err))
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		if err := s.processTemplateRun(ctx, id); err != nil {
			s.log.Warn("metric template run failed", zap.Int64("run", id), zap.Error(err))
		}
	}
}

// ── Task CRUD ───────────────────────────────────────────────────────────

// CreateTaskInput 创建测效果任务的入参(handler 直接传)。
//
// 单一模式:BrandName + ProductDescription + BrandDescription + Region 等字段
// 由"用户手动填"或"AI 一键自动生成"两种方式产出。
// (旧的 SourceURL 模式已下线,前端不再展示;字段仍保留用作向后兼容)
type CreateTaskInput struct {
	TemplateRunID      *int64 // auto template slot identity; nil for manual tasks
	TenantID           int64
	UserID             int64
	Name               string
	BrandName          string
	BrandAliases       []string // 英文名/缩写/产品名,跟主名一起用于过滤提问词 + 检测曝光
	ProductDescription string   // 主营产品/服务/核心词,如 国学培训/20万SUV
	BrandDescription   string   // 品牌简介
	Region             string   // 地域,空=全国(提问词不带地域前缀)
	SourceURL          string   // 基于网站地址提取意图(可选)
	ConversionGoalID   int64
	ExtraParams        map[string]string // {key_effect:"...", ...}
	Platforms          []string          // 至少 1 个 platform_code
	QuestionCount      int
	KnowledgeBaseIDs   []int64
	// 选词配置(0074):提问改为依赖关键词矩阵(多选/全选/随机N≤3),候选空=全选本企业全部矩阵。
	KeywordGroupIDs  []int64
	KeywordStrategy  string // all / random(rotate 由自动模板侧解析后落为具体矩阵,task 只见 all)
	KeywordPickCount int    // 随机时用几个矩阵(运行时强制≤3)
	QuestionMode     string // 出题模式(0106):ai=LLM 改写拓词成提问(默认);direct=拓词原文直接当提问
	EvalKind         string // 测评类型(0113):unbranded=可见度(禁品牌名,默认)/branded=口碑品牌词(须含品牌名)
	// Debug=true → 任务跑起来时 Ask worker 在五个关键节点写中间快照,
	// 任务详情页能看到完整时间线。普通客户不开,排查问题时勾选。
	Debug bool
}

// CreateTask 仅创建任务行,不立刻生成问题(让用户先看预估,再点"生成问题"按钮)。
func (s *Service) CreateTask(ctx context.Context, in CreateTaskInput) (*Task, error) {
	if in.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	// 功能开通门控:未开通 AI 测评的企业不允许建任务(出题会烧 LLM),与实跑入口的 cert 门禁解耦。
	if err := s.ensureMetricEnabled(in.TenantID); err != nil {
		return nil, err
	}
	if err := s.normalizeAndValidateTaskInput(ctx, &in); err != nil {
		return nil, err
	}
	channel, _, err := s.ExecutionChannelForTenant(in.TenantID)
	if err != nil {
		return nil, err
	}
	t := &Task{
		ExecutionChannel: channel,
		TenantID:         in.TenantID,
		Status:           TaskStatusPending,
		Stage:            TaskStageQuestions,
		Progress:         0,
		CreatedBy:        in.UserID,
	}
	applyTaskConfig(t, in)
	t.TemplateRunID = in.TemplateRunID
	if err := s.repo.CreateTask(ctx, t); err != nil {
		return nil, err
	}
	return t, nil
}

// normalizeAndValidateTaskInput 归一化 + 业务校验任务配置(CreateTask / UpdateTask 共用)。
// 就地修改 in(TrimSpace、夹值、补默认),校验不过返回 error。
func (s *Service) normalizeAndValidateTaskInput(ctx context.Context, in *CreateTaskInput) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		in.Name = "未命名测效果任务"
	}
	if in.QuestionCount <= 0 {
		in.QuestionCount = 5
	}
	if in.QuestionCount > 20 {
		in.QuestionCount = 20
	}
	if len(in.Platforms) == 0 {
		return errors.New("至少选 1 个平台")
	}
	for _, p := range in.Platforms {
		if _, err := s.rules.GetByCode(ctx, p); err != nil {
			return fmt.Errorf("平台 %q 规则不存在或未启用", p)
		}
	}
	// 业务必填校验:必须至少有 BrandName,或者填了 SourceURL(后端抓页面)
	in.BrandName = strings.TrimSpace(in.BrandName)
	in.SourceURL = strings.TrimSpace(in.SourceURL)
	if in.BrandName == "" && in.SourceURL == "" {
		return errors.New("品牌名称或网站地址至少填一个")
	}
	in.ProductDescription = strings.TrimSpace(in.ProductDescription)
	in.BrandDescription = strings.TrimSpace(in.BrandDescription)
	in.Region = strings.TrimSpace(in.Region)
	return nil
}

// applyTaskConfig 把校验后的配置字段写入 Task(CreateTask / UpdateTask 共用);
// 不动 Status/Stage/Progress/CreatedBy 等生命周期字段。
func applyTaskConfig(t *Task, in CreateTaskInput) {
	extra, _ := json.Marshal(in.ExtraParams)
	kbIDs, _ := json.Marshal(in.KnowledgeBaseIDs)
	// brand_aliases 始终带上主名 + DisplayName + tenant Industry?
	// 主名总是会被加进去,但只把用户显式填的别名落库,运行时再拼上主名,避免冗余存储。
	aliasesJSON, _ := json.Marshal(in.BrandAliases)
	// keyword_group_ids 空=全选语义,落 NULL(不写 "[]"),与 metric 全选默认对齐。
	var kwIDs json.RawMessage
	if len(in.KeywordGroupIDs) > 0 {
		kwIDs, _ = json.Marshal(in.KeywordGroupIDs)
	}
	t.Name = in.Name
	t.BrandName = in.BrandName
	t.BrandAliases = aliasesJSON
	t.ProductDescription = in.ProductDescription
	t.BrandDescription = in.BrandDescription
	t.Region = in.Region
	t.SourceURL = in.SourceURL
	t.ConversionGoalID = in.ConversionGoalID
	t.ExtraParams = extra
	t.Platforms = strings.Join(in.Platforms, ",")
	t.QuestionCount = in.QuestionCount
	t.KnowledgeBaseIDs = kbIDs
	t.KeywordGroupIDs = kwIDs
	t.KeywordStrategy = normalizeKeywordStrategy(in.KeywordStrategy)
	t.KeywordPickCount = clampKeywordPick(in.KeywordPickCount)
	t.QuestionMode = normalizeQuestionMode(in.QuestionMode)
	t.EvalKind = normalizeEvalKind(in.EvalKind)
	if in.Debug {
		t.DebugEnabled = 1
	} else {
		t.DebugEnabled = 0
	}
}

// UpdateTask 仅允许修改【编辑中(pending)】任务的配置,复用 CreateTask 的校验/编排。
//
// 背景:新建向导"返回修改资料 → 重新提取意图"原来每次都 CreateTask 新建任务,
// 导致一堆 pending 草稿堆积(用户看到的"编辑中"幽灵任务即由此而来)。改成续编时
// 更新这同一个 pending 任务,既不堆草稿,也让改过的配置正确落库。
func (s *Service) UpdateTask(ctx context.Context, tenantID, taskID int64, in CreateTaskInput) (*Task, error) {
	if tenantID <= 0 || taskID <= 0 {
		return nil, errors.New("tenant_id / task_id required")
	}
	t, err := s.repo.GetTask(ctx, tenantID, taskID)
	if err != nil {
		return nil, err
	}
	if t.Status != TaskStatusPending {
		return nil, errors.New("只有编辑中的任务可以修改配置")
	}
	if err := s.normalizeAndValidateTaskInput(ctx, &in); err != nil {
		return nil, err
	}
	applyTaskConfig(t, in)
	if err := s.repo.UpdateTask(ctx, t); err != nil {
		return nil, err
	}
	return t, nil
}

// GetTask 详情(含 questions + queries + report)。
type TaskDetail struct {
	Task      *Task       `json:"task"`
	Questions []*Question `json:"questions"`
	Queries   []*Query    `json:"queries"`
	Report    *Report     `json:"report,omitempty"`
	// CitationIntel 任务级真实信源洞察(本任务全部 query 的真实链接按域名聚合 + 行动提示)。
	// 无真实信源时为 nil(前端面板隐藏)。每条 query 的明细仍由 Queries[].Citations 透传。
	CitationIntel *AICitationIntel `json:"citation_intel,omitempty"`
}

// GetTaskLite 只取任务本体(不带 questions/queries/report),供列表类调用方(如 GEO 体检历史)
// 查任务状态/进度用,避免为一行摘要把整个 TaskDetail(含全部答复文本)拉出来。
func (s *Service) GetTaskLite(ctx context.Context, tenantID, taskID int64) (*Task, error) {
	return s.repo.GetTask(ctx, tenantID, taskID)
}

func (s *Service) GetTaskDetail(ctx context.Context, tenantID, taskID int64) (*TaskDetail, error) {
	return s.getTaskDetail(ctx, tenantID, taskID, false)
}

// GetTaskDetailWithAccountNames is reserved for the enterprise administrator's
// task detail response. Other task-detail consumers retain account redaction.
func (s *Service) GetTaskDetailWithAccountNames(ctx context.Context, tenantID, taskID int64) (*TaskDetail, error) {
	return s.getTaskDetail(ctx, tenantID, taskID, true)
}

func (s *Service) getTaskDetail(ctx context.Context, tenantID, taskID int64, includeAccountNames bool) (*TaskDetail, error) {
	t, err := s.repo.GetTask(ctx, tenantID, taskID)
	if err != nil {
		return nil, err
	}
	qs, err := s.repo.ListQuestions(ctx, taskID)
	if err != nil {
		return nil, err
	}
	queries, err := s.repo.ListQueriesByTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	rep, err := s.repo.GetReport(ctx, taskID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	queryIDs := make([]int64, 0, len(queries))
	accountIDs := make([]int64, 0, len(queries))
	for _, q := range queries {
		if q != nil {
			queryIDs = append(queryIDs, q.ID)
			if q.AccountID > 0 {
				accountIDs = append(accountIDs, q.AccountID)
			}
		}
	}
	publicAccountIDs, err := s.accountsSvc.ManagedMetricAccountIDsForViewer(tenantID, accountIDs)
	if err != nil {
		return nil, err
	}
	if includeAccountNames && len(accountIDs) > 0 {
		operatorOrgID := int64(0)
		if s.tenants != nil {
			operatorOrgID, err = s.tenants.FindOperatorOrgID()
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
		}
		identities, nameErr := s.accountsSvc.MetricIdentitiesByIDsForViewer(tenantID, operatorOrgID, accountIDs)
		if nameErr != nil {
			return nil, nameErr
		}
		for _, q := range queries {
			if q != nil && q.AccountID > 0 {
				q.AccountReferenceID = q.AccountID
				if identity, ok := identities[q.AccountID]; ok {
					q.AccountName = identity.AccountName
					q.AccountLoginName = identity.LoginName
					q.AccountSource = identity.Source
				}
			}
		}
	}
	if snapshotIDs, snapErr := s.repo.SucceededGuidedSnapshotIDsByQuery(ctx, tenantID, queryIDs); snapErr != nil {
		return nil, snapErr
	} else {
		for _, q := range queries {
			redactGuidedPublicArtifacts(q)
			redactManagedMetricQuery(q, publicAccountIDs)
			if q != nil && q.Status == QueryStatusDone && q.ResultMode == ResultModeGuidedSnapshot {
				q.ResultSnapshotID = snapshotIDs[q.ID]
			}
		}
	}
	// 任务级信源洞察(确定性,不调 LLM):无真实信源时为 nil,前端面板自动隐藏。
	intel := s.buildTaskCitationIntel(ctx, tenantID, taskID)
	return &TaskDetail{Task: t, Questions: qs, Queries: queries, Report: rep, CitationIntel: intel}, nil
}

// redactManagedMetricQuery uses persisted credential ownership, never the
// enterprise's current source switch, so historical platform queries stay
// private even after the enterprise returns to its own accounts.
func redactManagedMetricQuery(q *Query, managedAccountIDs map[int64]bool) {
	if q == nil || !managedAccountIDs[q.AccountID] {
		return
	}
	q.AccountID = 0
	q.ProxyID = 0
	q.ScreenshotPath = ""
	q.ShareURL = ""
	q.DebugBundleAvailable = false
}

// redactGuidedPublicArtifacts is the final API boundary for browser-originated
// evidence. Persistence already clears these fields for guided results, but the
// response must remain safe when old or manually-corrupted rows still contain
// a first-round share URL or screenshot path.
func redactGuidedPublicArtifacts(q *Query) {
	if q == nil || !hidesGuidedArtifacts(q) {
		return
	}
	q.ResponseText, _ = cleanGuidedPublicResponse(q.ResponseText)
	q.ShareURL = ""
	q.ScreenshotPath = ""
	// 引导结果的可点击引用只能从经过专用 DTO 和 HTML/URL 消毒的快照页展示。
	// TaskDetail 继续保留最终回答与 Insight，但不能形成绕过“快照凭证”的第二套证据入口。
	q.Citations = json.RawMessage("[]")
}

// CanExposeQueryDebugBundle 是调试包下载和“可下载”标记的最终业务边界。
// 调试包包含 cookies/localStorage、页面 HTML 和两轮网络记录；只要查询曾锁定引导、
// 最终为引导结果，或历史上落过引导快照，就不得从 Portal 暴露，即使调用者是超管代入。
func (s *Service) CanExposeQueryDebugBundle(ctx context.Context, tenantID, taskID, queryID int64) (bool, error) {
	q, err := s.repo.GetQuery(ctx, tenantID, queryID)
	if err != nil {
		return false, err
	}
	if q.TaskID != taskID {
		return false, ErrNotFound
	}
	if public, publicErr := s.queryUsesPublicAccount(q); publicErr != nil || public {
		return false, publicErr
	}
	if q.ResultMode == ResultModeGuidedSnapshot || strings.TrimSpace(q.GuidanceBrandName) != "" {
		return false, nil
	}
	hadGuidedSnapshot, err := s.queryHasGuidedSnapshot(ctx, tenantID, queryID)
	if err != nil {
		return false, err
	}
	return !hadGuidedSnapshot, nil
}

func (s *Service) queryUsesPublicAccount(q *Query) (bool, error) {
	if q == nil || q.AccountID <= 0 || s.accountsSvc == nil {
		return false, nil
	}
	ids, err := s.accountsSvc.ManagedMetricAccountIDsForViewer(q.TenantID, []int64{q.AccountID})
	if err != nil {
		return false, err
	}
	return ids[q.AccountID], nil
}

func (s *Service) ListTasks(ctx context.Context, opts ListTaskOpts) ([]*Task, int64, error) {
	return s.repo.ListTasks(ctx, opts)
}

// DeleteTask 删除任务 + 物理清掉对应截图目录。
//
// 顺序:先删 DB(事务保证) → 再 rm -rf shotRoot/<taskID>/。
// 即使删目录失败也不回滚 DB——孤儿文件由 cleanupLoop 兜底(超过 deleteAfterDays 自动 GC)。
func (s *Service) DeleteTask(ctx context.Context, tenantID, taskID int64) error {
	if err := s.repo.DeleteTask(ctx, tenantID, taskID); err != nil {
		return err
	}
	if s.shotRoot != "" {
		dir := filepath.Join(s.shotRoot, strconvI64(taskID))
		if err := os.RemoveAll(dir); err != nil {
			// 文件清理失败不致命,记日志由 cleanupLoop 处理
			s.log.Warn("metric: delete task shot dir failed (will be GC'd by cleanup loop)",
				zap.Int64("task", taskID), zap.String("dir", dir), zap.Error(err))
		}
	}
	return nil
}

// SetTaskArchived 显式归档/恢复。归档不取消运行中的任务，也不改变看板聚合数据。
func (s *Service) SetTaskArchived(ctx context.Context, tenantID, taskID int64, archived bool) error {
	return s.repo.SetTaskArchived(ctx, tenantID, taskID, archived)
}

// ── 看板聚合数据 ──────────────────────────────────────────────

// DashboardSummary 效果看板一次性聚合所需的所有指标。
//
// 一次请求拿全:KPI + 平台曝光柱 + 品牌情感 + 月度趋势,避免前端发 N 个详情请求。
type DashboardSummary struct {
	// KPI
	TotalTasks             int     `json:"total_tasks"`
	DoneTasks              int     `json:"done_tasks"`
	RunningTasks           int     `json:"running_tasks"`
	LatestScore            int     `json:"latest_score"` // 最近一次完成任务的综合分(保留以防其它调用方依赖)
	LatestTaskName         string  `json:"latest_task_name"`
	OverallScoreAvg        int     `json:"overall_score_avg"`        // 全部已完成任务的"按 query 数加权平均"综合分
	ScoredTasks            int     `json:"scored_tasks"`             // 参与加权平均的任务数(过滤掉 0 query 的兜底任务)
	PlatformCount          int     `json:"platform_count"`           // 涉及过的平台数(distinct query.platform_code)
	BrandExposureRate      float64 `json:"brand_exposure_rate"`      // brand_hits / relevant_queries (0-1)
	RelevantQueries        int     `json:"relevant_queries"`         // AI 答复至少提到一个品牌的 query 数(分母,用户可在 caption 上看到样本量)
	TotalQueries           int     `json:"total_queries"`            // 全部 done query 数(原始询问总量,用于"覆盖"语境)
	KeywordsCovered        int     `json:"keywords_covered"`         // 累计覆盖关键词数(词级覆盖台账 COUNT(DISTINCT word);诉求4/5)
	OptimizedKeywordsTotal int     `json:"optimized_keywords_total"` // 关键词矩阵展开词总量:矩阵内去重,矩阵间不去重
	// 效果看板当前 KPI:最近 7 个自然日;窗口无成功询问时回退最近一次成功询问。
	// 与上面的累计字段并存,避免改变导出、AI 大屏及其它累计组件的既有口径。
	KPIVisibilityScore   int                       `json:"kpi_visibility_score"`
	KPIBrandExposureRate float64                   `json:"kpi_brand_exposure_rate"`
	KPIPlatformMentions  []DashboardPlatformBucket `json:"kpi_platform_mentions"`
	KPIScope             DashboardKPIScope         `json:"kpi_scope"`

	// 各平台 mention 柱图
	PlatformMentions []DashboardPlatformBucket `json:"platform_mentions"`

	// 累计情感(把每个 report.brand_sentiment 累加)
	Sentiment DashboardSentiment `json:"sentiment"`

	// 最近 6 个月任务数(月份 + 完成数 + 失败数)
	MonthlyTrend []DashboardMonth `json:"monthly_trend"`
}

// DashboardPlatformBucket 单个平台的曝光统计。
//
// 口径(2026-05 调整,源于客户反馈"有些问题本身 AI 不会推荐任何品牌,不该计入分母"):
//   - total_queries:    全部 done query
//   - relevant_queries: AI 答复至少提到一个品牌(本品牌 OR 任意竞品)的 query 数 ── 新分母
//   - brand_hits:       本品牌被提到的 query 数
//   - rate:             brand_hits / relevant_queries (0-1)。relevant=0 时为 0
//
// 旧 query 没有 insight 时:relevant 退化为只看本品牌(回退到 mentioned_brand),保证不报错。
type DashboardPlatformBucket struct {
	PlatformCode    string  `json:"platform_code"`
	TotalQueries    int     `json:"total_queries"`
	RelevantQueries int     `json:"relevant_queries"`
	BrandHits       int     `json:"brand_hits"`
	Rate            float64 `json:"rate"`
}

// DashboardSentiment 累计情感分布。
type DashboardSentiment struct {
	Positive int `json:"positive"`
	Neutral  int `json:"neutral"`
	Negative int `json:"negative"`
}

// DashboardMonth 月度任务数。
type DashboardMonth struct {
	YearMonth string `json:"year_month"` // 2026-05
	Total     int    `json:"total"`
	Done      int    `json:"done"`
	Failed    int    `json:"failed"`
}

// GetDashboardSummary 聚合看板所有指标。
func (s *Service) GetDashboardSummary(ctx context.Context, tenantID int64) (*DashboardSummary, error) {
	db := s.repo.DB().WithContext(ctx)
	out := &DashboardSummary{
		PlatformMentions:    []DashboardPlatformBucket{},
		KPIPlatformMentions: []DashboardPlatformBucket{},
		MonthlyTrend:        []DashboardMonth{},
	}

	// 1. 任务计数(分组 status)
	type statusCnt struct {
		Status string
		Cnt    int
	}
	var statusRows []statusCnt
	if err := db.Table("metric_tasks").
		Select("status, COUNT(*) AS cnt").
		Where("tenant_id = ? AND deleted_at IS NULL", tenantID).
		Group("status").
		Scan(&statusRows).Error; err != nil {
		return nil, err
	}
	for _, r := range statusRows {
		out.TotalTasks += r.Cnt
		switch r.Status {
		case TaskStatusDone:
			out.DoneTasks = r.Cnt
		case TaskStatusRunning, TaskStatusAnalyzing, TaskStatusQueued, TaskStatusWaitingAccount:
			out.RunningTasks += r.Cnt
		}
	}

	// 2. 最近一次完成任务(LatestScore 字段保留,看板不展示,仅向后兼容)
	var latest Task
	if err := db.Where("tenant_id = ? AND status = ? AND deleted_at IS NULL", tenantID, TaskStatusDone).
		Order("completed_at DESC").
		Limit(1).
		First(&latest).Error; err == nil {
		out.LatestScore = latest.OverallScore
		out.LatestTaskName = latest.Name
	}

	// 2.1 看板当前 KPI 与各平台曝光:最近 7 个自然日,无数据时取最近一次成功询问。
	// 只写新增字段;现有累计综合分/曝光率/平台桶继续供其它调用方使用。
	if err := s.populateDashboardKPIs(ctx, tenantID, time.Now(), out); err != nil {
		return nil, err
	}

	// 2.5 综合分(按 query 数加权平均)
	//
	// 直接算术平均会让"1 个 3 问的小任务"和"1 个 30 问的大任务"等权,使刚跑完一两条
	// 高分小样本就把均值拉很高。客户的"综合分"诉求更接近"在所有询问样本上整体表现",
	// 因此按每个任务的 query 数加权。0 query 的兜底任务(理论不存在,死任务/异常)直接排除,
	// 避免污染均值。
	type taskWeight struct {
		Score int
		Qcnt  int64
	}
	var twRows []taskWeight
	// 仅统计可见度任务(eval_kind=unbranded):综合分是可见度看板口径,branded 的分是口碑分(另轨),不混入。
	if err := db.Table("metric_tasks AS t").
		Select(`t.overall_score AS score,
			COALESCE((SELECT COUNT(*) FROM metric_queries q WHERE q.task_id = t.id), 0) AS qcnt`).
		Where("t.tenant_id = ? AND t.status = ? AND t.eval_kind = ? AND t.deleted_at IS NULL", tenantID, TaskStatusDone, EvalKindUnbranded).
		Scan(&twRows).Error; err == nil {
		var num, den int64
		for _, r := range twRows {
			if r.Qcnt <= 0 {
				continue
			}
			num += int64(r.Score) * r.Qcnt
			den += r.Qcnt
			out.ScoredTasks++
		}
		if den > 0 {
			out.OverallScoreAvg = int((num + den/2) / den) // 四舍五入
		}
	}

	if total, err := s.optimizedKeywordsTotal(ctx, tenantID); err != nil {
		return nil, err
	} else {
		out.OptimizedKeywordsTotal = total
	}

	// 3. 各平台 mention(过滤 done query)
	//
	// ── 命中口径(brand_hits) ─────────────
	// 优先以 metric_query_insights.brand_mentioned 为准 — LLM 判断的"答复是否真的提到本品牌";
	// metric_queries.mentioned_brand 是 prober.AnalyzeBrandMention 用 strings.Index 关键词匹配
	// 填的,会出现"AI 提到我品牌但关键词词形不匹配"或"AI 在列举竞品时顺带出现了我品牌字面
	// 但并未推荐我"这种误判,跟 portal 里 per-query 分析抽屉显示的"品牌情感/推荐力度"对不上,
	// 客户感知就是看板和详情数据矛盾。
	// COALESCE 保证向后兼容:还没跑出 insight 的 query 仍用旧字段兜底,不会突然变 0。
	//
	// ── 分母口径(relevant_queries, 2026-05 调整) ─────
	// 客户反馈:有些问题(纯科普/纯定义)AI 本来就不会推荐任何品牌,把它们计入分母会
	// 误降"曝光率"。新口径:只把"AI 答复至少提到一个品牌(本品牌 OR 任意竞品)"的 query
	// 当作分母。
	//   - 有 insight 时:本品牌命中 OR competitors_mentioned 非空数组 → relevant=1
	//   - 无 insight 时:回退到只看本品牌(mentioned_brand=1 → relevant=1)。此时无法
	//     感知"AI 推荐了竞品但没推我们",但旧数据不会突然变 0,保证 KPI 稳定。
	type platRow struct {
		PlatformCode string
		Total        int
		Hits         int
		Relevant     int
	}
	var platRows []platRow
	if err := db.Table("metric_queries AS q").
		Select(`q.platform_code,
			COUNT(*) AS total,
			SUM(CASE WHEN COALESCE(i.brand_mentioned, q.mentioned_brand) = 1 THEN 1 ELSE 0 END) AS hits,
			SUM(CASE WHEN
				COALESCE(i.brand_mentioned, q.mentioned_brand) = 1
				OR (i.competitors_mentioned IS NOT NULL AND JSON_LENGTH(i.competitors_mentioned) > 0)
			THEN 1 ELSE 0 END) AS relevant`).
		Joins("LEFT JOIN metric_query_insights AS i ON i.query_id = q.id").
		// 只算可见度轨(unbranded):branded 的 query 几乎必然提及品牌,计入会把曝光率虚抬到 ~100%,污染 KPI。
		Where("q.tenant_id = ? AND q.status = ? AND q.eval_kind = ?", tenantID, QueryStatusDone, EvalKindUnbranded).
		Group("q.platform_code").
		Scan(&platRows).Error; err != nil {
		return nil, err
	}
	var totalQ, totalHits, totalRelevant int
	for _, r := range platRows {
		rate := 0.0
		if r.Relevant > 0 {
			rate = float64(r.Hits) / float64(r.Relevant)
		}
		out.PlatformMentions = append(out.PlatformMentions, DashboardPlatformBucket{
			PlatformCode:    r.PlatformCode,
			TotalQueries:    r.Total,
			RelevantQueries: r.Relevant,
			BrandHits:       r.Hits,
			Rate:            rate,
		})
		totalQ += r.Total
		totalHits += r.Hits
		totalRelevant += r.Relevant
	}
	out.PlatformCount = len(platRows)
	out.TotalQueries = totalQ
	out.RelevantQueries = totalRelevant
	if totalRelevant > 0 {
		out.BrandExposureRate = float64(totalHits) / float64(totalRelevant)
	}

	// 4. 累计情感(累加每个 report.sentiment)——只取可见度任务的报告:口碑(branded)任务的情感属另一轨,
	//    在口碑视图单独展示,不混进可见度看板(否则"直接问品牌"的情感会主导这里)。
	var sentimentJSONs []string
	if err := db.Table("metric_reports AS r").
		Joins("JOIN metric_tasks AS t ON t.id = r.task_id").
		Where("r.tenant_id = ? AND t.eval_kind = ? AND t.deleted_at IS NULL", tenantID, EvalKindUnbranded).
		Pluck("r.sentiment", &sentimentJSONs).Error; err == nil {
		for _, raw := range sentimentJSONs {
			if raw == "" {
				continue
			}
			var seg struct {
				Positive int `json:"positive"`
				Neutral  int `json:"neutral"`
				Negative int `json:"negative"`
			}
			if json.Unmarshal([]byte(raw), &seg) == nil {
				out.Sentiment.Positive += seg.Positive
				out.Sentiment.Neutral += seg.Neutral
				out.Sentiment.Negative += seg.Negative
			}
		}
	}

	// 5. 最近 6 个月任务数(按 month group)
	type monthRow struct {
		YM     string
		Total  int
		Done   int
		Failed int
	}
	var monthRows []monthRow
	since := time.Now().AddDate(0, -6, 0)
	if err := db.Table("metric_tasks").
		Select(`DATE_FORMAT(created_at, '%Y-%m') AS ym,
			COUNT(*) AS total,
			SUM(CASE WHEN status='done' THEN 1 ELSE 0 END) AS done,
			SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END) AS failed`).
		Where("tenant_id = ? AND deleted_at IS NULL AND created_at >= ?", tenantID, since).
		Group("ym").
		Order("ym ASC").
		Scan(&monthRows).Error; err == nil {
		for _, r := range monthRows {
			out.MonthlyTrend = append(out.MonthlyTrend, DashboardMonth{
				YearMonth: r.YM, Total: r.Total, Done: r.Done, Failed: r.Failed,
			})
		}
	}

	// 6. 累计覆盖关键词数(词级覆盖台账;效果看板与 AI 看板同一真实口径)。
	out.KeywordsCovered = s.CoveredWordCount(ctx, tenantID)

	return out, nil
}

// ── 平台 × 时间趋势 ─────────────────────────────────────────────
//
// "AI 平台效果趋势"卡片用。GetDashboardSummary 里的 monthly_trend 只有 task 粒度
// 的完成/失败计数,看不出每个 AI 平台在不同时间点的"曝光好不好"。本接口按
// (platform_code, time_bucket) 二维聚合 metric_queries,前端拿到后画多平台折线。
//
// 支持四种 metric:
//   - exposure_rate:   brand_hits / total_queries (0-100)  ── 默认,衡量"AI 提到我的概率"
//   - brand_hits:      绝对命中数                          ── 体现曝光体量
//   - total_queries:   询问总数                            ── 衡量测试覆盖
//   - positive_ratio:  positive / (positive+neutral+negative) (0-100) ── 口碑趋势
//
// 支持三种粒度:month(默认,最近 12 个月) / week(最近 12 周,ISO 周) / day(最近 30 个自然日)。
// 缺失桶按 0 填充,折线连续,前端不必处理 sparse 数据。

// PlatformTrend 是平台 × 时间二维聚合的对外结构。
type PlatformTrend struct {
	Metric  string                `json:"metric"`  // exposure_rate | brand_hits | total_queries | positive_ratio
	Bucket  string                `json:"bucket"`  // month | week | day
	Buckets []string              `json:"buckets"` // ["2025-06", ...] / ["2026-W18", ...] / ["2026-07-27", ...]
	Series  []PlatformTrendSeries `json:"series"`  // 按 total_queries 降序
}

// PlatformTrendSeries 单个平台在一组时间桶上的取值序列。
type PlatformTrendSeries struct {
	PlatformCode string    `json:"platform_code"`
	TotalQueries int       `json:"total_queries"` // 平台累计 query 数(用于前端默认 Top N 排序)
	Points       []float64 `json:"points"`        // 与 Buckets 等长,缺失桶用 0 填
}

// GetPlatformTrend 按 (platform_code, time_bucket) 聚合 metric_queries 出曲线数据。
//
// metric 与 bucket 已在 handler 层做白名单校验,这里只在 default 兜底为 exposure_rate / month。
// 时间过滤:bucket=month 取最近 12 个月(按当月 1 号为起点),week 取最近 12 周(按 ISO 周一为起点),
// day 取最近 30 个自然日(含当天,从 29 天前零点起)。
// 没有数据(total_queries=0)的平台直接不进 series,前端"仅显示有数据的 AI 平台"约束在这里落地。
func (s *Service) GetPlatformTrend(ctx context.Context, tenantID int64, metricKey, bucket string) (*PlatformTrend, error) {
	db := s.repo.DB().WithContext(ctx)

	// 1. 按粒度生成 bucket key 序列 + DB 起始时间 + MySQL DATE_FORMAT 占位
	bucket, keys, since, dateFmt := platformTrendWindow(time.Now(), bucket)

	// 2. 一条 SQL 拉所有平台 × 桶的 raw 聚合,Go 端 pivot
	//
	// 命中口径(hits)与分母口径(relevant)与 GetDashboardSummary 保持一致:
	//   - hits:     COALESCE(i.brand_mentioned, q.mentioned_brand) = 1
	//   - relevant: 上式 OR insight 里 competitors_mentioned 非空(AI 至少推荐了某个品牌)
	// positive/judged 只看 insight.brand_sentiment;旧 query 没有该字段,该桶 ratio=0。
	type row struct {
		PlatformCode string
		BK           string
		Total        int
		Hits         int
		Relevant     int
		Positive     int
		Judged       int
	}
	var rows []row
	if err := db.Table("metric_queries AS q").
		Select(`q.platform_code,
			DATE_FORMAT(q.created_at, ?) AS bk,
			COUNT(*) AS total,
			SUM(CASE WHEN COALESCE(i.brand_mentioned, q.mentioned_brand) = 1 THEN 1 ELSE 0 END) AS hits,
			SUM(CASE WHEN
				COALESCE(i.brand_mentioned, q.mentioned_brand) = 1
				OR (i.competitors_mentioned IS NOT NULL AND JSON_LENGTH(i.competitors_mentioned) > 0)
			THEN 1 ELSE 0 END) AS relevant,
			SUM(CASE WHEN i.brand_sentiment = 'positive' THEN 1 ELSE 0 END) AS positive,
			SUM(CASE WHEN i.brand_sentiment IN ('positive','neutral','negative') THEN 1 ELSE 0 END) AS judged`, dateFmt).
		Joins("LEFT JOIN metric_query_insights AS i ON i.query_id = q.id").
		// 趋势只看可见度轨(unbranded);branded 的 query 不计入,exposure_rate/positive_ratio 才不被污染。
		Where("q.tenant_id = ? AND q.status = ? AND q.eval_kind = ? AND q.created_at >= ?", tenantID, QueryStatusDone, EvalKindUnbranded, since).
		Group("q.platform_code, bk").
		Scan(&rows).Error; err != nil {
		return nil, err
	}

	// 3. Pivot:per platform 一个 bucket→raw 的 map,缺失桶后续按 metric 算出 0 即可
	type acc struct {
		total int
		per   map[string][5]int // bk -> [total, hits, relevant, positive, judged]
	}
	accs := map[string]*acc{}
	for _, r := range rows {
		a, ok := accs[r.PlatformCode]
		if !ok {
			a = &acc{per: map[string][5]int{}}
			accs[r.PlatformCode] = a
		}
		a.per[r.BK] = [5]int{r.Total, r.Hits, r.Relevant, r.Positive, r.Judged}
		a.total += r.Total
	}

	// 4. 按 metric 算 points;按 total_queries 降序排平台
	series := make([]PlatformTrendSeries, 0, len(accs))
	for code, a := range accs {
		pts := make([]float64, len(keys))
		for i, k := range keys {
			v, ok := a.per[k]
			if !ok {
				continue
			}
			switch metricKey {
			case "brand_hits":
				pts[i] = float64(v[1])
			case "total_queries":
				pts[i] = float64(v[0])
			case "positive_ratio":
				if v[4] > 0 {
					pts[i] = round1(float64(v[3]) / float64(v[4]) * 100)
				}
			default:
				metricKey = "exposure_rate"
				// 新口径分母用 relevant(AI 至少推荐一个品牌的 query 数),与看板 KPI 一致
				if v[2] > 0 {
					pts[i] = round1(float64(v[1]) / float64(v[2]) * 100)
				}
			}
		}
		series = append(series, PlatformTrendSeries{
			PlatformCode: code,
			TotalQueries: a.total,
			Points:       pts,
		})
	}
	sort.Slice(series, func(i, j int) bool {
		if series[i].TotalQueries != series[j].TotalQueries {
			return series[i].TotalQueries > series[j].TotalQueries
		}
		// total 相同(都为 0 不会进来,因为聚合过滤过)时按 code 字典序保证稳定
		return series[i].PlatformCode < series[j].PlatformCode
	})

	return &PlatformTrend{
		Metric:  metricKey,
		Bucket:  bucket,
		Buckets: keys,
		Series:  series,
	}, nil
}

// platformTrendWindow 生成趋势粒度的规范值、连续桶、查询起点与 MySQL DATE_FORMAT。
// 独立为纯函数,确保日/周/月边界可用固定时间稳定回归测试。
func platformTrendWindow(now time.Time, bucket string) (string, []string, time.Time, string) {
	loc := now.Location()
	var (
		keys    []string
		since   time.Time
		dateFmt string
	)
	switch bucket {
	case "day":
		end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		start := end.AddDate(0, 0, -29)
		for cur := start; !cur.After(end); cur = cur.AddDate(0, 0, 1) {
			keys = append(keys, cur.Format("2006-01-02"))
		}
		since = start
		dateFmt = "%Y-%m-%d"
	case "week":
		// ISO 周:每周一作为该周锚点。用 %x-%v 而不是 %Y-%U,避免跨年第 1 周/第 53 周与 UI 上"第几周"的口径错位。
		end := startOfISOWeek(now)
		start := end.AddDate(0, 0, -7*11)
		for cur := start; !cur.After(end); cur = cur.AddDate(0, 0, 7) {
			y, w := cur.ISOWeek()
			keys = append(keys, fmt.Sprintf("%04d-W%02d", y, w))
		}
		since = start
		dateFmt = "%x-W%v"
	default:
		bucket = "month"
		end := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
		start := end.AddDate(0, -11, 0)
		for cur := start; !cur.After(end); cur = cur.AddDate(0, 1, 0) {
			keys = append(keys, cur.Format("2006-01"))
		}
		since = start
		dateFmt = "%Y-%m"
	}
	return bucket, keys, since, dateFmt
}

// startOfISOWeek 给定时间所在 ISO 周的周一 00:00。
// Go 自身的 Weekday() 把周日当 0,这里转成 ISO 的 1(周一)~7(周日)再回退到周一。
func startOfISOWeek(t time.Time) time.Time {
	wd := int(t.Weekday())
	if wd == 0 {
		wd = 7
	}
	delta := wd - 1
	return time.Date(t.Year(), t.Month(), t.Day()-delta, 0, 0, 0, 0, t.Location())
}

// round1 保留一位小数,避免曲线 tooltip 出现 12.345678 这种长尾。
func round1(v float64) float64 {
	return float64(int(v*10+0.5)) / 10
}

// ── AI 一键自动生成"提取意图"表单 ──────────────────────────────────────

// AIPrefillResult AI 自动生成的草稿,前端拿这个直接填表(或让用户继续编辑)。
type AIPrefillResult struct {
	Name               string            `json:"name"`
	BrandName          string            `json:"brand_name"`
	BrandAliases       []string          `json:"brand_aliases"`
	ProductDescription string            `json:"product_description"`
	BrandDescription   string            `json:"brand_description"`
	Region             string            `json:"region"`
	ExtraParams        map[string]string `json:"extra_params"`
	// SuggestedPlatforms 推荐勾选的平台 code 列表
	SuggestedPlatforms []string `json:"suggested_platforms"`
	QuestionCount      int      `json:"question_count"`
}

// AIPrefillTaskDraft 用 keyword_groups + knowledge + tenant 信息一键生成任务草稿。
//
// 输入 hint:用户给的简短业务描述(可空),例如"杭州的 国学培训"。
// 输出:填好的 AIPrefillResult,前端 fill 进表单,用户审视后可直接提交。
//
// 实现要点:
//   - tenant.Name / Industry / Description 当作"已知品牌信息"
//   - keyword_groups 的主词/副词聚合给 LLM 作为"业务关键词矩阵"参考
//   - knowledge 做 RAG 取最相关 3-5 片段
//   - LLM 用 JSON Mode 返回完整草稿
func (s *Service) AIPrefillTaskDraft(ctx context.Context, tenantID int64, hint string) (*AIPrefillResult, error) {
	if err := s.ensureMetricEnabled(tenantID); err != nil {
		return nil, err // AI 草稿生成会跑 LLM,未开通企业不放行
	}
	hint = strings.TrimSpace(hint)

	// 已知信息:tenant
	var brandName, industry, tenantDesc string
	if s.tenants != nil {
		if t, _ := s.tenants.Get(tenantID); t != nil {
			brandName = t.Name
			industry = t.Industry
			tenantDesc = t.Description
		}
	}

	// 关键词矩阵:聚合所有 group 的产品/服务词 + 区域(从 dimensions.region)
	kwSummary := s.summarizeKeywordGroups(ctx, tenantID)

	// RAG: 用 hint + brand + industry 作为 query
	kbCtx := ""
	if s.knowledge != nil {
		ragQuery := strings.TrimSpace(strings.Join(filterNonEmpty([]string{hint, brandName, industry}), " "))
		if ragQuery != "" {
			hits, _ := s.knowledge.SearchWithOptions(ctx, tenantID, ragQuery, knowledge.SearchOptions{
				TopK:                5,
				MinScore:            0.20,
				DedupByItem:         true,
				MaxPerItem:          2,
				CandidateMultiplier: 3,
			})
			if len(hits) > 0 {
				var sb strings.Builder
				sb.WriteString("【企业知识库相关片段】\n")
				for i, h := range hits {
					sb.WriteString(fmt.Sprintf("[#%d] %s\n", i+1, h.Content))
				}
				kbCtx = sb.String()
			}
		}
	}

	// 已启用平台
	enabledCodes, _ := s.probers.ListEnabledCodes(ctx)
	if len(enabledCodes) == 0 {
		enabledCodes = []string{"doubao", "deepseek"}
	}

	prompt := buildAIPrefillPrompt(hint, brandName, industry, tenantDesc, kwSummary, kbCtx, enabledCodes)

	resp, err := s.llm.Completion(ctx, domainllm.ChatReq{
		TenantID: tenantID,
		Messages: []infrallm.Message{
			{Role: "system", Content: "你是企业品牌曝光评估顾问,只输出严格 JSON。"},
			{Role: "user", Content: prompt},
		},
		Temperature: 0.4,
		// 0=按 provider 配置的输出上限走:AIPrefill 输出 JSON 字段多(name / brand_* /
		// product_description / suggested_platforms / question_count / keyword_suggestions 等),
		// 1500 token 实测会截到 JSON 末尾导致解析失败,故须在 provider 把该模型输出上限配足。
		MaxTokens: 0,
	})
	if err != nil {
		return nil, fmt.Errorf("AI 自动生成失败: %w", err)
	}
	raw := extractRawText(resp)
	out, err := parseAIPrefillJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("解析 AI 输出失败: %w", err)
	}
	// 兜底:平台必填,LLM 漏了就用全部已启用平台
	if len(out.SuggestedPlatforms) == 0 {
		out.SuggestedPlatforms = enabledCodes
	}
	if out.QuestionCount <= 0 {
		out.QuestionCount = 5
	}
	// 品牌名兜底用 tenant.Name
	if strings.TrimSpace(out.BrandName) == "" {
		out.BrandName = brandName
	}
	// 任务名兜底
	if strings.TrimSpace(out.Name) == "" {
		out.Name = fmt.Sprintf("%s · 测效果 · %s", out.BrandName, time.Now().Format("01-02"))
	}
	return out, nil
}

func optimizedKeywordsTotalFromGroups(
	tenantID int64,
	groupIDs []int64,
	expand func(tenantID, id int64, max int) (*keywordgroup.ExpandResult, error),
) int {
	if expand == nil || len(groupIDs) == 0 {
		return 0
	}
	total := 0
	for _, id := range groupIDs {
		r, err := expand(tenantID, id, keywordgroup.MaxExpandLimit)
		if err != nil || r == nil {
			continue
		}
		total += len(r.Words)
	}
	return total
}

func (s *Service) optimizedKeywordsTotal(ctx context.Context, tenantID int64) (int, error) {
	if s == nil || s.repo == nil || s.kwGroups == nil {
		return 0, nil
	}
	var groupIDs []int64
	if err := s.repo.DB().WithContext(ctx).
		Table("keyword_groups").
		Select("id").
		Where("tenant_id = ? AND deleted_at IS NULL", tenantID).
		Order("id ASC").
		Pluck("id", &groupIDs).Error; err != nil {
		return 0, err
	}
	return optimizedKeywordsTotalFromGroups(tenantID, groupIDs, s.kwGroups.Expand), nil
}

// summarizeKeywordGroups 聚合该 tenant 的关键词矩阵给 LLM 作为参考。
//
// 取每个 group 的 primary_keywords + sub_keywords 前几个(避免 prompt 太长),
// 同时把 dimensions.region 列出来作为地域候选。
func (s *Service) summarizeKeywordGroups(ctx context.Context, tenantID int64) string {
	// 通过 DB 直接拿 keyword_groups 表(避开 keywordgroup 包的 import 依赖)
	var rows []struct {
		Name            string `gorm:"column:name"`
		PrimaryKeywords string `gorm:"column:primary_keywords"` // JSON
		SubKeywords     string `gorm:"column:sub_keywords"`     // JSON
		Dimensions      string `gorm:"column:dimensions"`       // JSON
	}
	err := s.repo.DB().WithContext(ctx).
		Table("keyword_groups").
		Select("name, primary_keywords, sub_keywords, dimensions").
		Where("tenant_id = ? AND deleted_at IS NULL", tenantID).
		Limit(20).
		Find(&rows).Error
	if err != nil || len(rows) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("【企业关键词矩阵】\n")
	for _, r := range rows {
		var primary, sub []string
		_ = json.Unmarshal([]byte(r.PrimaryKeywords), &primary)
		_ = json.Unmarshal([]byte(r.SubKeywords), &sub)
		sb.WriteString("- 词组「" + r.Name + "」")
		if len(primary) > 0 {
			sb.WriteString(" 主词:" + strings.Join(truncateStrSlice(primary, 8), "/"))
		}
		if len(sub) > 0 {
			sb.WriteString(" 副词:" + strings.Join(truncateStrSlice(sub, 8), "/"))
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// buildAIPrefillPrompt 构造 AI prefill 提示词。
func buildAIPrefillPrompt(hint, brand, industry, desc, kw, kb string, plats []string) string {
	var sb strings.Builder
	sb.WriteString("请基于下面信息,为该企业生成一份『测效果任务』的草稿,用户拿到后会审视确认。\n\n")
	if hint != "" {
		sb.WriteString("【用户补充提示】" + hint + "\n\n")
	}
	if brand != "" {
		sb.WriteString("【已知品牌名】" + brand + "\n")
	}
	if industry != "" {
		sb.WriteString("【行业】" + industry + "\n")
	}
	if desc != "" {
		sb.WriteString("【企业简介】" + desc + "\n")
	}
	if kw != "" {
		sb.WriteString(kw + "\n")
	}
	if kb != "" {
		sb.WriteString(kb + "\n")
	}
	sb.WriteString("【已启用 AI 平台】" + strings.Join(plats, ",") + "\n\n")
	sb.WriteString("【输出 JSON Schema】(只输出 JSON,不要 markdown 围栏)\n")
	sb.WriteString(`{
  "name":"任务名,格式 [地域][产品或服务]·测效果·MM-DD",
  "brand_name":"主品牌名",
  "brand_aliases":["英文名","简称","核心产品名"],
  "product_description":"产品/服务核心词(从企业真实业务提炼,不预设任何行业)",
  "brand_description":"≥20 字的品牌描述,从知识库/企业资料提炼",
  "region":"客户地域,如 本地城市/全国(无地域属性可填全国)",
  "extra_params":{"key_effect":"用户希望达到的具体效果"},
  "suggested_platforms":["doubao","deepseek"],
  "question_count":5
}`)
	sb.WriteString("\n\n要求:\n")
	sb.WriteString("- name 与 product_description 严格从企业真实业务自动生成,**不要套用任何预设行业、不要编造与企业无关的内容**\n")
	sb.WriteString("- brand_aliases 至少 1 个(英文名/缩写/产品名,从知识库挖)\n")
	sb.WriteString("- region 优先用关键词矩阵 dimensions.region 中出现频次最高的;没有则填\"全国\"\n")
	sb.WriteString("- question_count 在 3-10 之间,默认 5\n")
	sb.WriteString("- suggested_platforms 仅从【已启用 AI 平台】中选\n")
	return sb.String()
}

func parseAIPrefillJSON(raw string) (*AIPrefillResult, error) {
	raw = strings.TrimSpace(raw)
	if i := strings.Index(raw, "{"); i > 0 {
		raw = raw[i:]
	}
	if j := strings.LastIndex(raw, "}"); j > 0 && j < len(raw)-1 {
		raw = raw[:j+1]
	}
	var out AIPrefillResult
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func truncateStrSlice(s []string, n int) []string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// ── 提问词智能生成 ──────────────────────────────────────────────────────

// normalizeKeywordStrategy 规整选词策略;非法/空 → all。
func normalizeKeywordStrategy(s string) string {
	switch strings.TrimSpace(s) {
	case KeywordStrategyRandom:
		return KeywordStrategyRandom
	case KeywordStrategyRotate:
		return KeywordStrategyRotate
	default:
		return KeywordStrategyAll
	}
}

// normalizeQuestionMode 规整出题模式;非法/空 → ai(默认走 LLM 改写)。
func normalizeQuestionMode(s string) string {
	if strings.TrimSpace(s) == QuestionModeDirect {
		return QuestionModeDirect
	}
	return QuestionModeAI
}

// normalizeEvalKind 规整测评类型;只认 branded,其它(含空)回落 unbranded(可见度,默认,向后兼容)。
func normalizeEvalKind(s string) string {
	if strings.ToLower(strings.TrimSpace(s)) == EvalKindBranded {
		return EvalKindBranded
	}
	return EvalKindUnbranded
}

// clampKeywordPick 把随机/轮流的 N 夹到 [0, MaxKeywordPick]。
func clampKeywordPick(n int) int {
	if n < 0 {
		return 0
	}
	if n > MaxKeywordPick {
		return MaxKeywordPick
	}
	return n
}

// deriveQuestionCount 按所用矩阵自动推导提问条数(不再让用户手填):
// **每个关键词矩阵恰好出 1 条提问**,故条数 = 本次实际使用的矩阵数量
// (用户要求:提问数严格跟随所选矩阵数量,1 矩阵 = 1 条)。矩阵已在
// assembleKeywordContext 里按 MaxMatricesPerTask 封顶,这里不再二次设限。
// 无矩阵时(兜底品牌/产品模式)回落 fallback(task.QuestionCount,默认 5)。
func deriveQuestionCount(kwCtx []matrixContext, fallback int) int {
	if len(kwCtx) == 0 {
		if fallback <= 0 {
			return 5
		}
		return fallback
	}
	return len(kwCtx)
}

// matrixContext 单个关键词矩阵贡献给提问生成的多维度候选。
type matrixContext struct {
	ID             int64
	Name           string
	Core           []string // 产品/服务词(core)
	Industry       []string // 商家类型词(industry,沿用旧 key)
	Region         []string // 地区词
	Prefix         []string // 前缀
	Suffix         []string // 后缀
	TargetCategory string   // 面向客户大类
	TargetInds     []string // 面向客户细分行业
	Sample         []string // 展开词样例(笛卡尔前若干条)
}

// assembleKeywordContext 装配本次提问要用的多维度候选池(矩阵 5 维 + 面向客户)+ 地区候选。
//
// 候选矩阵 = task.KeywordGroupIDs(空=全选本企业全部矩阵),再按 strategy/pickCount 选出实际用的;
// 对每个矩阵解析完整 5 维 + target_customer,并取若干展开词作样例。
// 返回的 regions 为去重后的地区候选(各矩阵 region ∪ task.Region),交给 LLM 智能辨别是否带地区。
//
// kwGroups 未注入(nil)或本企业无矩阵时返回空,GenerateQuestions 走品牌/产品兜底。
func (s *Service) assembleKeywordContext(t *Task) ([]matrixContext, []string) {
	if s.kwGroups == nil {
		return nil, nil
	}
	var ids []int64
	if len(t.KeywordGroupIDs) > 0 {
		if err := json.Unmarshal(t.KeywordGroupIDs, &ids); err != nil {
			s.log.Warn("metric: task.keyword_group_ids unmarshal failed (fallback to all)",
				zap.Int64("task", t.ID), zap.Error(err))
			ids = nil
		}
	}
	groups, err := s.kwGroups.ListByIDs(t.TenantID, ids)
	if err != nil {
		// DB 故障:不致命(降级到品牌/产品兜底提问),但必须记录,否则会被误当成"企业无矩阵"。
		s.log.Warn("metric: list keyword groups failed (fallback to brand/product)",
			zap.Int64("task", t.ID), zap.Error(err))
		return nil, nil
	}
	if len(groups) == 0 {
		// ids 非空却查不到 = 指定矩阵已被删除;记录以便排查"提问为何降级"。
		if len(ids) > 0 {
			s.log.Info("metric: selected keyword matrices not found (deleted?), fallback",
				zap.Int64("task", t.ID), zap.Any("ids", ids))
		}
		return nil, nil
	}
	// 选词策略(all/random/rotate)已下沉到【词】层(见 coverage.go selectWorkingWords):
	// 所选矩阵【全部】贡献词池,不再在矩阵层抽样。此处只做防爆封顶:矩阵过多(多为"不选=全部"
	// 且本企业矩阵 >5)时随机取 MaxMatricesPerTask 个,避免词池/prompt 爆炸。
	if len(groups) > MaxMatricesPerTask {
		rand.Shuffle(len(groups), func(i, j int) { groups[i], groups[j] = groups[j], groups[i] })
		s.log.Info("metric: keyword matrices over cap, randomly sampled",
			zap.Int64("task", t.ID), zap.Int("total", len(groups)), zap.Int("used", MaxMatricesPerTask))
		groups = groups[:MaxMatricesPerTask]
	}

	out := make([]matrixContext, 0, len(groups))
	regionSet := map[string]bool{}
	var regions []string
	addRegion := func(r string) {
		r = strings.TrimSpace(r)
		if r == "" || r == "全国" || regionSet[r] {
			return
		}
		regionSet[r] = true
		regions = append(regions, r)
	}
	for i := range groups {
		g := groups[i]
		mc := matrixContext{ID: g.ID, Name: g.Name}
		if dims := keywordgroup.ParseDimensions(g.Dimensions); dims != nil {
			mc.Core, mc.Industry, mc.Region = dims.Core, dims.Industry, dims.Region
			mc.Prefix, mc.Suffix = dims.Prefix, dims.Suffix
		}
		if tc := keywordgroup.ParseTargetCustomer(g.TargetCustomer); tc != nil {
			mc.TargetCategory, mc.TargetInds = tc.Category, tc.Industries
		}
		// 取少量展开词作样例(避免 prompt 过长):最多 12 条。
		if r, err := s.kwGroups.Expand(t.TenantID, g.ID, 12); err == nil && r != nil {
			mc.Sample = r.Words
		}
		for _, rg := range mc.Region {
			addRegion(rg)
		}
		out = append(out, mc)
	}
	addRegion(t.Region)
	return out, regions
}

// sanitizeTitlesForPrompt 清洗注入提问 prompt 的文章标题:剔含品牌名的整条 + 去空 + 限量。
//
// 必须剔除含品牌名的标题:否则 LLM 可能照抄进提问,最终被落库前的品牌过滤(questionLeaksBrand)
// 连带删掉整条问题,白白浪费 question 名额。
func sanitizeTitlesForPrompt(titles, brandNames []string, max int) []string {
	out := make([]string, 0, len(titles))
	for _, ti := range titles {
		ti = strings.TrimSpace(ti)
		if ti == "" {
			continue
		}
		// 不区分大小写匹配品牌名(英文品牌名/缩写大小写常不一致),避免漏放到 prompt 又被品牌过滤整条剔掉浪费名额。
		lowerTi := strings.ToLower(ti)
		bad := false
		for _, b := range brandNames {
			if b = strings.TrimSpace(b); b != "" && strings.Contains(lowerTi, strings.ToLower(b)) {
				bad = true
				break
			}
		}
		if bad {
			continue
		}
		out = append(out, ti)
		if len(out) >= max {
			break
		}
	}
	return out
}

// GenerateQuestions 调 LLM 智能生成不含主体名的提问词,保存到 metric_questions。
//
// 提问来源(0074 改造):依赖【关键词矩阵(多维度候选)+ 企业知识库 + 可选随机文章标题】,
// 由 LLM 在 产品/服务词、商家类型词、地区、前后缀、面向客户(细分行业) 这些候选维度上**智能组合 + 智能辨别**,
// 产出跨维度组合的多样化提问;不再用旧的"固定维度推荐集 + 一维度一题"硬编码模式。
//
// 强制约束(保留):
//   - 提问中**不得出现品牌名 / 任何别名**(prompt 明令 + 落库前 questionLeaksBrand 整条剔除)
//   - 地区作为候选维度交给 LLM 智能辨别:本地化问题自然带(可换不同候选地区),通用问题不带,
//     不再在代码里强制加/去地域前缀
//   - 真实用户口吻;从矩阵/知识库/标题里提取真实搜索意图,而非凭空想
//
// 手动与自动测评共用本函数(自动经 CreateTaskFromTemplate 调用),改一处两边生效。
func (s *Service) GenerateQuestions(ctx context.Context, tenantID, taskID int64) ([]*Question, error) {
	if err := s.ensureMetricEnabled(tenantID); err != nil {
		return nil, err // 出题会跑 LLM,未开通企业不放行(自动经 CreateTaskFromTemplate 调用时该企业必已开通,门控幂等通过)
	}
	t, err := s.repo.GetTask(ctx, tenantID, taskID)
	if err != nil {
		return nil, err
	}

	// 取转化目标信息
	cgText := ""
	if t.ConversionGoalID > 0 && s.conversion != nil {
		cg, _ := s.conversion.Get(tenantID, t.ConversionGoalID)
		if cg != nil {
			cgText = cg.Name
			if cg.Description != "" {
				cgText += " — " + cg.Description
			}
		}
	}
	extraParams := map[string]string{}
	if len(t.ExtraParams) > 0 {
		if err := json.Unmarshal(t.ExtraParams, &extraParams); err != nil {
			// JSON 损坏不致命,但要记录:可能意味着用户在 admin 端手改了 DB
			s.log.Warn("metric: task.extra_params unmarshal failed (continue with empty)",
				zap.Int64("task", taskID), zap.Error(err))
		}
	}
	// 品牌名集合(主名 + 别名)——既用于 prompt 自检又用于落库后过滤
	brandNames := s.brandNamesFromTask(t)

	// 多维度候选池(0074):关键词矩阵的产品/服务词、商家类型词、地区、前后缀 + 面向客户(大类+细分行业),
	// 由 LLM 智能组合 + 智能辨别。候选空=全选本企业全部矩阵;kwGroups 未注入时为空,走品牌/产品兜底。
	kwCtx, regions := s.assembleKeywordContext(t)

	// 知识库 RAG 上下文。query = 品牌/产品 + 矩阵的产品/服务词、商家类型词、面向客户细分行业(让检索贴合矩阵),
	// 并按 task.KnowledgeBaseIDs 限定知识库范围(此前忽略该字段,这里打通)。
	kbCtx := ""
	if s.knowledge != nil {
		qParts := []string{t.BrandName, t.ProductDescription, t.BrandDescription}
		for _, mc := range kwCtx {
			qParts = append(qParts, mc.Core...)
			qParts = append(qParts, mc.Industry...)
			qParts = append(qParts, mc.TargetInds...)
			if mc.TargetCategory != "" {
				qParts = append(qParts, mc.TargetCategory)
			}
		}
		// 地域也纳入检索 query(本地化业务的知识库往往按地区组织),让 RAG 更贴合多维候选。
		if t.Region != "" && t.Region != "全国" {
			qParts = append(qParts, t.Region)
		}
		ragQuery := strings.TrimSpace(strings.Join(filterNonEmpty(qParts), " "))
		if ragQuery != "" {
			var itemIDs []int64
			if len(t.KnowledgeBaseIDs) > 0 {
				_ = json.Unmarshal(t.KnowledgeBaseIDs, &itemIDs)
			}
			hits, _ := s.knowledge.SearchWithOptions(ctx, tenantID, ragQuery, knowledge.SearchOptions{
				TopK:                6,
				MinScore:            0.20,
				DedupByItem:         true,
				MaxPerItem:          2,
				CandidateMultiplier: 3,
				ItemIDs:             itemIDs, // 空=全库;非空=只在用户选中的知识库 item 里检索
			})
			if len(hits) > 0 {
				var sb strings.Builder
				sb.WriteString("【企业知识库片段(提取意图用)】\n")
				for i, h := range hits {
					sb.WriteString(fmt.Sprintf("[#%d] %s\n", i+1, h.Content))
				}
				kbCtx = sb.String()
			}
		}
	}

	// 本次实际用到的矩阵 id(供"标题只参考该矩阵生成的文章"过滤,以及自动计数)。
	usedGroupIDs := make([]int64, 0, len(kwCtx))
	for _, mc := range kwCtx {
		if mc.ID > 0 {
			usedGroupIDs = append(usedGroupIDs, mc.ID)
		}
	}

	// 随机文章标题样本:**只参考所用矩阵生成的已发文章标题**(无矩阵/无对应文章 → 空,自然跳过)。
	// 「有就自动」:有就用、无则跳过,无需开关。先剔含品牌名的整条。
	var titleSamples []string
	if s.articles != nil && len(usedGroupIDs) > 0 {
		if titles, terr := s.articles.RandomTitles(tenantID, usedGroupIDs, 50); terr != nil {
			s.log.Warn("metric: random article titles failed (continue without)",
				zap.Int64("task", taskID), zap.Error(terr))
		} else {
			titleSamples = sanitizeTitlesForPrompt(titles, brandNames, 50)
		}
	}

	// 词驱动出题(0092,诉求 4/5/6):所选矩阵笛卡尔展开 + 去重 = 词池,按策略(all/random/rotate)
	// 取本次【工作词】,每个工作词驱动 1 条提问;出题后把真实取用的源词写进覆盖台账(累计交付词数)。
	// 池空(无矩阵 / 矩阵无可展开词)→ 回落旧的品牌/产品兜底出题(wantCount=task.QuestionCount)。
	var workingWords []wordPoolItem
	if len(kwCtx) > 0 {
		pool := s.buildWordPool(tenantID, kwCtx)
		workingWords = s.selectWorkingWords(ctx, tenantID, pool, t.KeywordStrategy, clampQuestionCount(t.QuestionCount))
	}
	wordDriven := len(workingWords) > 0

	// 直接拓词出题(question_mode=direct,诉求 a):跳过 LLM,把每个工作词【原样】当作一条提问
	//(部分客户要直接用拓词去问,不要 AI 二次改写)。仅词驱动(有可用词池)时生效;无词池时回落 AI 出题。
	// branded(口碑测评)绝不走 direct 原样拓词出题:口碑必须由 LLM 生成"围绕品牌名的评价类提问",
	// 拓词原文(多为泛词)当问题既不含品牌也测不出口碑。故 direct 仅对 unbranded 生效。
	if normalizeQuestionMode(t.QuestionMode) == QuestionModeDirect && wordDriven && !t.IsBranded() {
		return s.directQuestionsFromWords(ctx, tenantID, taskID, workingWords, brandNames)
	}

	// 提问条数:词驱动 = 本次工作词数(每词 1 条)。
	// 非词驱动(池空)走 deriveQuestionCount:有矩阵→矩阵数(配 buildQuestionsPrompt 的"每矩阵 1 条"旧路径),
	// 无矩阵→task.QuestionCount(品牌/产品兜底,默认 5)。两分支的 wantCount 都与各自 prompt 期望一致。
	wantCount := deriveQuestionCount(kwCtx, t.QuestionCount)
	if wordDriven {
		wantCount = len(workingWords)
	}

	var prompt string
	sysContent := "你是企业品牌曝光评估顾问,只输出严格 JSON。"
	switch {
	case t.IsBranded():
		// 口碑/品牌词测评:生成"围绕品牌名的评价类提问"。有词池时用工作词当话题角度(1 词 1 题,保留覆盖统计);
		// 无词池时按总体口碑/靠谱度/优缺点/竞品对比/是否推荐等维度发问。
		prompt = s.buildBrandedQuestionsPrompt(t, wantCount, workingWords, kwCtx, cgText, extraParams, brandNames, kbCtx, regions)
		sysContent = "你是企业品牌口碑评估顾问,只输出严格 JSON。"
	case wordDriven:
		prompt = s.buildWordQuestionsPrompt(t, workingWords, kwCtx, cgText, extraParams, brandNames, kbCtx, regions, titleSamples)
	default:
		prompt = s.buildQuestionsPrompt(t, wantCount, cgText, extraParams, brandNames, kbCtx, kwCtx, regions, titleSamples)
	}

	out, err := generateQuestionsWithRetry(ctx, domainllm.ChatReq{
		TenantID: tenantID,
		Messages: []infrallm.Message{
			{Role: "system", Content: sysContent},
			{Role: "user", Content: prompt},
		},
		Temperature: 0.6,
		// 0=按 provider 配置的输出上限走:一次最多 20 个 question(dimension / question / intent),
		// 2000 token 实测在 question_count >= 10 时会截在 JSON 数组中段,故须在 provider 把上限配足。
		MaxTokens: 0,
	}, s.llm.CompleteStreamText, waitQueryRetry)
	if err != nil {
		return nil, err
	}

	// 落库:按 LLM 原始顺序遍历,剔除含品牌名的整条,封顶 wantCount。
	// **词驱动必须用原始下标 oi 锚定工作词**——LLM 按序为每个工作词出 1 题,中间某条被品牌过滤删掉后,
	// 若改用"过滤后序号"会让后续问题错位到错的词、污染覆盖统计(故遍历 out 而非过滤后的子集)。
	now := time.Now()
	questions := make([]*Question, 0, wantCount)
	coveredWords := make([]string, 0, wantCount)
	for oi, q := range out {
		if len(questions) >= wantCount {
			break
		}
		// 可见度测评:含品牌名整条剔除(LLM 偶尔违规)。口碑测评(branded)正相反——问题就该围绕品牌名,
		// 故跳过此过滤,保留含品牌名的问题。
		if !t.IsBranded() && questionLeaksBrand(q.Question, brandNames) {
			continue // 不占名额、不推进覆盖
		}
		// 源词(词驱动):优先 LLM 回填的 source_word(须落在工作词池内,防 LLM 乱编);
		// 不匹配时按【原始下标 oi】兜底锚定第 oi 个工作词。每条恰好锚 1 词 → 覆盖统计精确。
		var srcJSON json.RawMessage
		if wordDriven {
			src := matchWorkingWord(q.SourceWord, workingWords)
			if src == "" && oi < len(workingWords) {
				src = workingWords[oi].Word
			}
			if src != "" {
				if b, e := json.Marshal([]string{src}); e == nil {
					srcJSON = b
				}
				coveredWords = append(coveredWords, src)
			}
		}
		questions = append(questions, &Question{
			TaskID:             taskID,
			TenantID:           tenantID,
			Dimension:          strings.TrimSpace(q.Dimension),
			Question:           strings.TrimSpace(q.Question),
			Intent:             strings.TrimSpace(q.Intent),
			SourceWords:        srcJSON,
			Position:           len(questions),
			DimensionSignature: dimSig(q.Dimension, q.Question),
			CreatedAt:          now,
		})
	}
	// 不足告警:LLM 偶尔违规带品牌名被整条剔除,导致最终条数 < 期望。不致命(有几条算几条),
	// 但记 warn 便于运维发现"为何生成数偏少"。
	if len(questions) < wantCount {
		s.log.Warn("metric: generated questions fewer than expected",
			zap.Int64("task", taskID), zap.Int("got", len(questions)), zap.Int("want", wantCount))
	}

	if err := s.repo.ReplaceQuestions(ctx, taskID, questions); err != nil {
		return nil, err
	}
	// 出题成功后才记覆盖:把本次真实落库的源词累加进台账(累计交付词数 / rotate 推进)。
	if len(coveredWords) > 0 {
		if _, guarded := templateRunLeaseFromContext(ctx); !guarded {
			s.RecordWordCoverage(ctx, tenantID, coveredWords)
		}
	}
	return questions, nil
}

func generateQuestionsWithRetry(ctx context.Context, req domainllm.ChatReq,
	complete func(context.Context, domainllm.ChatReq) (string, error), wait queryRetryWait,
) ([]llmQuestion, error) {
	backoffs := [...]time.Duration{3 * time.Second, 6 * time.Second}
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		raw, err := complete(attemptCtx, req)
		if err == nil {
			err = attemptCtx.Err()
		}
		cancel()
		if parentErr := ctx.Err(); parentErr != nil {
			return nil, parentErr
		}
		if err != nil {
			err = fmt.Errorf("生成提问词失败: %w", err)
			if !retryableQuestionGenError(err) {
				return nil, err
			}
		} else {
			questions, parseErr := parseQuestionsJSON(raw)
			if parseErr == nil {
				return questions, nil
			}
			err = fmt.Errorf("解析 LLM 输出失败: %w", parseErr)
		}
		if attempt == len(backoffs) {
			return nil, err
		}
		if err := wait(ctx, backoffs[attempt]); err != nil {
			return nil, err
		}
	}
}

var questionGenStatus = regexp.MustCompile(`(?i)(?:(?:^|\s)(?:(?:llm\s+)?http|status|stream:)\s*|^)(4[0-9]{2}|50[234])\b`)

func extractQuestionGenHTTPStatus(message string) string {
	if m := questionGenStatus.FindStringSubmatch(message); len(m) == 2 {
		return m[1]
	}
	return ""
}

func retryableQuestionGenError(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	var streamErr *domainllm.StreamError
	if errors.As(err, &streamErr) && streamErr.NonRetryable {
		return false
	}
	message := strings.ToLower(err.Error())
	status := extractQuestionGenHTTPStatus(message)
	if strings.HasPrefix(status, "4") && status != "408" && status != "429" {
		return false
	}
	return !strings.Contains(message, "tenant_id required") &&
		!questionGenServiceUnavailable(message, status)
}

func questionGenServiceUnavailable(message, status string) bool {
	if status == "401" || status == "402" || status == "403" {
		return true
	}
	for _, permanent := range []string{
		"算力", "余额", "授权", "未配置", "select llm provider", "llm provider service unavailable",
		"provider not configured", "insufficient_quota", "invalid_api_key",
		"decrypt", "解密", "base64 decode", "ciphertext too short", "gcm open", "message authentication failed",
		"service_unavailable",
	} {
		if strings.Contains(message, permanent) {
			return true
		}
	}
	return false
}

// directQuestionsFromWords 直接拓词出题(question_mode=direct):把每个工作词【原样】落成一条提问,
// 不调 LLM。与 AI 路径收敛点对齐:含品牌名的词整条剔除(品牌词当问题会污染曝光判定)、去重、
// SourceWords 锚定该词、出题后推进覆盖台账(累计交付词数 / rotate 与 AI 路径同口径)。
func (s *Service) directQuestionsFromWords(ctx context.Context, tenantID, taskID int64, working []wordPoolItem, brandNames []string) ([]*Question, error) {
	now := time.Now()
	questions := make([]*Question, 0, len(working))
	coveredWords := make([]string, 0, len(working))
	seen := map[string]bool{}
	for _, it := range working {
		w := strings.TrimSpace(it.Word)
		if w == "" || questionLeaksBrand(w, brandNames) || seen[w] {
			continue
		}
		seen[w] = true
		var srcJSON json.RawMessage
		if b, e := json.Marshal([]string{w}); e == nil {
			srcJSON = b
		}
		coveredWords = append(coveredWords, w)
		questions = append(questions, &Question{
			TaskID:             taskID,
			TenantID:           tenantID,
			Dimension:          "关键词",
			Question:           w,
			Intent:             "直接以该关键词检索",
			SourceWords:        srcJSON,
			Position:           len(questions),
			DimensionSignature: dimSig("关键词", w),
			CreatedAt:          now,
		})
	}
	if len(questions) == 0 {
		return nil, fmt.Errorf("没有可用的拓词作为提问(词池为空或均含品牌名)")
	}
	if err := s.repo.ReplaceQuestions(ctx, taskID, questions); err != nil {
		return nil, err
	}
	if _, guarded := templateRunLeaseFromContext(ctx); !guarded {
		s.RecordWordCoverage(ctx, tenantID, coveredWords)
	}
	return questions, nil
}

// UpdateQuestions 用户编辑后整批替换。
func (s *Service) UpdateQuestions(ctx context.Context, tenantID, taskID int64, edits []*Question) error {
	if _, err := s.repo.GetTask(ctx, tenantID, taskID); err != nil {
		return err
	}
	for i, q := range edits {
		q.TaskID = taskID
		q.TenantID = tenantID
		q.Position = i
		q.DimensionSignature = dimSig(q.Dimension, q.Question)
		if q.CreatedAt.IsZero() {
			q.CreatedAt = time.Now()
		}
		// 前端"添加自定义问题"用 id:-Date.now() 作临时列表 key(负数避免与真实 id 撞),
		// 这里整批替换(ReplaceQuestions 先删后插),负数 id 会被 GORM 原样 INSERT 进
		// metric_questions.id(BIGINT UNSIGNED)→ 越界报错 → 事务回滚 → 自定义问题永远存不进、
		// 任务起不来。归一化:<0 一律置 0,交给 DB 自增。AI 生成的正数 id 保持不变。
		if q.ID < 0 {
			q.ID = 0
		}
	}
	return s.repo.ReplaceQuestions(ctx, taskID, edits)
}

// ── 启动任务执行 ─────────────────────────────────────────────────────────

// StartTask 用户确认问题后点"开始测效果",生成 queries 行 + 入队(scheduler 接管)。
// ensureMetricUsable 校验该企业当前可实跑 AI 测评:测评开关开启 + 企业认证已通过。
//
// 测评要实跑 chromium / 探针,占服务器性能,因此未认证企业一律拒绝(与"对外发布/投放"同口径,
// 但这里是资源保护而非合规)。手动启动 StartTask、扫码登录 CreateLoginSession、自动模板
// CreateTaskFromTemplate 都经此一处口径,避免逐处漏判。
func (s *Service) ensureMetricUsable(tenantID int64) error {
	if s.tenants == nil {
		return nil
	}
	org, err := s.tenants.Get(tenantID)
	if err != nil || org == nil {
		return errors.New("企业账号异常,请联系平台运营")
	}
	if org.MetricEnabled == 0 {
		return errors.New("贵企业的 AI 测评功能未开通,请联系平台运营开通")
	}
	// 运营方租户(售前 GEO 体检):发起方是超管/节点的内部工作台(internal)或被超管授权的
	// 中心代理(agent),不是企业客户,没有企业认证概念 → 跳过 cert 门禁。资源保护由
	// admin/agent 路由侧的 super_admin / geo_checkup_enabled 鉴权承担。
	if isOperatorOrgType(org.OrgType) {
		return nil
	}
	if !org.IsCertVerified() {
		return errors.New("企业认证尚未通过,完成认证审核后才能使用 AI 测评")
	}
	return nil
}

// MetricAccountManaged reports whether the enterprise is configured to use the
// central GEO checkup account workspace. Account-management callers use this as a
// fail-closed boundary; task execution separately resolves the same source.
func (s *Service) MetricAccountManaged(tenantID int64) (bool, error) {
	source, err := s.MetricAccountSource(tenantID)
	return source == tenant.MetricAccountSourcePlatform, err
}

// MetricAccountSource returns the normalized organization setting for portal
// DTOs and desktop policy gates. Legacy empty values are treated as tenant.
func (s *Service) MetricAccountSource(tenantID int64) (string, error) {
	if s.tenants == nil {
		return tenant.MetricAccountSourceTenant, nil
	}
	org, err := s.tenants.Get(tenantID)
	if err != nil || org == nil {
		if err == nil {
			err = ErrNotFound
		}
		return "", err
	}
	return tenant.NormalizeMetricAccountSource(org.MetricAccountSource)
}

func (s *Service) ensureMetricAccountWritable(tenantID int64) error {
	managed, err := s.MetricAccountManaged(tenantID)
	if err != nil {
		return err
	}
	if managed {
		return ErrPlatformAccountManaged
	}
	return nil
}

// LockMetricAccountWritable locks the organization row and verifies that
// private metric accounts are still writable. Callers must invoke it inside
// the same transaction as the final account mutation. SetMetricAccountSource
// takes the identical row lock, closing the check-then-write race across
// portal workers, desktop workers, and multiple server instances.
func (s *Service) LockMetricAccountWritable(tx *gorm.DB, tenantID int64) error {
	if tx == nil || tenantID <= 0 {
		return errors.New("tenant required")
	}
	var org tenant.Organization
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id", "metric_account_source").Where("id = ?", tenantID).
		Take(&org).Error; err != nil {
		return err
	}
	source, err := tenant.NormalizeMetricAccountSource(org.MetricAccountSource)
	if err != nil {
		return err
	}
	if source == tenant.MetricAccountSourcePlatform {
		return ErrPlatformAccountManaged
	}
	return nil
}

func (s *Service) metricAccountSource(tenantID int64) (string, error) {
	managed, err := s.MetricAccountManaged(tenantID)
	if err != nil {
		return "", err
	}
	if managed {
		if s.pricing != nil && s.pricing.IsNodeMode() {
			return "", errors.New("独立节点不支持平台托管 AI 测评账号")
		}
		return tenant.MetricAccountSourcePlatform, nil
	}
	return tenant.MetricAccountSourceTenant, nil
}

// isOperatorOrgType 运营方自用租户类别:internal=超管/节点的售前体检工作台;agent=中心代理。
// 这类租户的 metric 任务是【售前工具】用途:跳过企业认证门禁,且不走企业算力计费
// (credit 账本只对 org_type='enterprise' 有效,对其扣费本身也会硬失败)。
func isOperatorOrgType(orgType string) bool {
	return orgType == "agent" || orgType == "internal"
}

// isOperatorTenant tenantID 是否运营方自用租户(查不到组织按否处理)。
func (s *Service) isOperatorTenant(tenantID int64) bool {
	if s.tenants == nil {
		return false
	}
	org, err := s.tenants.Get(tenantID)
	return err == nil && org != nil && isOperatorOrgType(org.OrgType)
}

// ensureMetricEnabled 只校验「AI 测评功能开通」开关(与 cert 认证解耦:开通≠认证)。
// 给出题 / AI 草稿 / 重建 insight 等【消耗 LLM 成本】的入口用,防未开通企业绕过功能边界持续烧 LLM token
// (实跑入口另走 ensureMetricUsable 叠加 cert 门禁)。
func (s *Service) ensureMetricEnabled(tenantID int64) error {
	if s.tenants == nil {
		return nil
	}
	org, err := s.tenants.Get(tenantID)
	if err != nil || org == nil {
		return errors.New("企业账号异常,请联系平台运营")
	}
	if org.MetricEnabled == 0 {
		return errors.New("贵企业的 AI 测评功能未开通,请联系平台运营开通")
	}
	return nil
}

func (s *Service) StartTask(ctx context.Context, tenantID, taskID int64) error {
	if lease, guarded := templateRunLeaseFromContext(ctx); guarded {
		if err := s.repo.CheckTemplateRunLease(ctx, lease.runID, lease.owner); err != nil {
			return err
		}
	}
	// 串行化同一 task 的启动:并发双提交时,第一个完成"扣费+翻 queued"后,第二个在锁内重读到
	// status!=pending 直接返回,既不重复扣费、也不会触发"失败者按 ref 退款冲掉胜者扣费"的白送(根因见 startLocks)。
	lk, _ := s.startLocks.LoadOrStore(taskID, &sync.Mutex{})
	mu := lk.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()

	t, err := s.repo.GetTask(ctx, tenantID, taskID)
	if err != nil {
		return err
	}
	// AI 测评开关 + 企业认证:测评实跑占服务器性能,未开通或未认证直接拒绝。
	// 手动启动在此被拦;自动模板经 CreateTaskFromTemplate→StartTask 同样在此兜底。
	if err := s.ensureMetricUsable(tenantID); err != nil {
		return err
	}
	if t.Status != TaskStatusPending {
		return errors.New("任务当前状态不可启动")
	}
	// 运营方租户(售前 GEO 体检的内部工作台/代理组织)不走算力计费:售前工具,发起方已被
	// admin/agent 侧鉴权与能力位约束;且 credit 账本仅对 enterprise 有效,对其扣费必然失败。
	operatorRun := s.isOperatorTenant(tenantID)
	qs, err := s.repo.ListQuestions(ctx, taskID)
	if err != nil {
		return err
	}
	if len(qs) == 0 {
		return errors.New("提问词为空,请先生成或填写")
	}
	platformCodes := PlatformList(t.Platforms)
	if len(platformCodes) == 0 {
		return errors.New("任务未配置平台")
	}
	platformCodes = uniquePlatformCodes(platformCodes)
	accountSource, channel, _, err := s.metricExecutionPolicy(tenantID)
	if err != nil {
		return err
	}
	managed := accountSource == tenant.MetricAccountSourcePlatform
	if managed && s.pricing != nil && s.pricing.IsNodeMode() {
		return errors.New("独立节点不支持平台托管 AI 测评账号")
	}
	var operatorOrgID int64
	if managed {
		if s.tenants == nil {
			return errors.New("平台 AI 账号归属不可用")
		}
		operatorOrgID, err = s.tenants.FindOperatorOrgID()
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("读取平台 AI 账号归属失败: %w", err)
		}
	}
	candidatesByPlatform := make(map[string][]platformaccount.Account, len(platformCodes))
	runnablePlatforms := make([]string, 0, len(platformCodes))
	for _, pc := range platformCodes {
		var candidates []platformaccount.Account
		var listErr error
		if managed && operatorOrgID > 0 {
			candidates, listErr = s.accountsSvc.ListOperatorMetricCandidates(operatorOrgID, pc)
		} else if !managed {
			candidates, listErr = s.accountsSvc.ListMetricCandidates(tenantID, pc, false)
		}
		if listErr != nil {
			return fmt.Errorf("读取平台 %q 的可用账号失败: %w", pc, listErr)
		}
		candidatesByPlatform[pc] = candidates
		if len(candidates) > 0 {
			runnablePlatforms = append(runnablePlatforms, pc)
		}
	}
	if err := validateMetricAvailability(accountSource, len(runnablePlatforms), len(platformCodes)); err != nil {
		return err
	}
	guidanceBrandName := ""
	guidedEnabled := s.settings != nil && s.settings.Bool(settingsCategory, keyGuidedFollowUpEnabled)
	if shouldLockGuidanceBrandName(guidedEnabled, t.EvalKind, accountSource) {
		guidanceBrandName, err = taskGuidanceBrandName(t)
		if err != nil {
			return err
		}
	}

	// 平台托管模式为每个平台只选一个健康账号，同一任务的所有问题固定使用它。
	// 企业自有模式保持原有的逐问题随机选号行为。
	selectedByPlatform := make(map[string]*platformaccount.Account, len(platformCodes))
	selectedProxyByPlatform := make(map[string]int64, len(platformCodes))
	if managed {
		selectedByPlatform = selectOperatorAccountsByPlatform(platformCodes, candidatesByPlatform, operatorOrgID)
		for _, pc := range platformCodes {
			acc := selectedByPlatform[pc]
			if acc == nil {
				continue
			}
			proxyID, _, routeErr := s.resolveCredentialExecutionRoute(acc)
			if routeErr != nil {
				return fmt.Errorf("平台 %q 当前网络路线不可用: %w", pc, routeErr)
			}
			selectedProxyByPlatform[pc] = proxyID
		}
	}

	// 为本轮可运行的每个 (question × platform) 组装 query 占位(纯内存,先不落库):
	// 落库要等扣费成功后与"翻 queued"同事务进行,避免扣费失败留下脏 query 行 / 被重试叠加(根因 R10)。
	now := time.Now()
	queries := make([]*Query, 0, len(qs)*len(runnablePlatforms))
	for _, q := range qs {
		for _, pc := range runnablePlatforms {
			acc := selectedByPlatform[pc]
			if !managed {
				acc = pickAccountFrom(candidatesByPlatform[pc], tenantID, false, nil)
			}
			if acc == nil {
				return fmt.Errorf("平台 %q 的可用账号在任务启动时发生变化,请重试", pc)
			}
			// 每次创建任务都按租户当前策略选路，不再读取账号历史登录出口。
			tenantProxyID := selectedProxyByPlatform[pc]
			if !managed && channel == ExecutionChannelOnline {
				var routeErr error
				tenantProxyID, _, routeErr = s.resolveCredentialExecutionRoute(acc)
				if routeErr != nil {
					return fmt.Errorf("平台 %q 当前网络路线不可用: %w", pc, routeErr)
				}
			}
			// 每条 query 独立抽一次 0/1，并把结果随 query 入库。
			// 执行、换号或恢复时只读这把锁，不重新抽签。
			queryGuidanceBrandName := sampledGuidanceBrandName(guidanceBrandName, rand.Intn)
			queries = append(queries, &Query{
				TaskID:            taskID,
				TenantID:          tenantID,
				QuestionID:        q.ID,
				PlatformCode:      pc,
				AccountID:         acc.ID,
				ProxyID:           tenantProxyID,
				Status:            QueryStatusPending,
				EvalKind:          t.EvalKind, // 从 task 冗余,供租户级聚合按轨过滤(0113)
				ResultMode:        ResultModeNatural,
				GuidanceBrandName: queryGuidanceBrandName,
				CreatedAt:         now,
			})
		}
	}

	// 企业自有账号保持历史口径：整个任务只计 1 次。
	// 平台托管账号按实际可执行的 query 计费：每个“问题 × 已分配 AI 账号”计 1 次，
	// 缺号平台不生成 query、不计费。计费次数在任务启动时冻结，执行中换号重试不追加扣费。
	chargeUnits, err := metricChargeUnits(accountSource, queries)
	if err != nil {
		return err
	}
	if s.pricing != nil && !operatorRun {
		if managed {
			err = s.pricing.EnsureCreditEnough(tenantID, pricing.ActionMetric, chargeUnits)
		} else {
			err = s.pricing.EnsureCreditEnough(tenantID, pricing.ActionMetric, 1)
		}
		if err != nil {
			return err
		}
	}

	// 扣费 + 落 query + 翻 queued 这一段脱离调用方 ctx:用独立 background ctx,避免 HTTP
	// 客户端断开 / 导航离开把请求 ctx 取消,导致扣了费却没翻 queued、或 query 落一半的不一致(根因 R9)。
	// node 模式扣费是回中心的同步 RPC,给足 40s。
	opCtx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	if lease, guarded := templateRunLeaseFromContext(ctx); guarded {
		opCtx = withTemplateRunLease(opCtx, lease.runID, lease.owner)
	}

	platforms := strings.Join(runnablePlatforms, ",")
	if s.pricing != nil && !operatorRun && s.pricing.IsNodeMode() {
		// 节点扣费包含中心 RPC，无法加入本地数据库事务。保留原有 saga，并且 node 只能走
		// tenant 每轮一次扣费语义；platform 来源已在 metricAccountSource fail-closed。
		if _, cerr := s.pricing.ChargeCreditConsume(tenantID, pricing.ActionMetric, "metric_task", taskID, 0); cerr != nil {
			if errors.Is(cerr, pricing.ErrInsufficientCredits) {
				return s.pricing.CreditShortfallAfterCharge(tenantID, pricing.ActionMetric, 1)
			}
			return fmt.Errorf("测评扣费失败: %w", cerr)
		}
		if err := s.repo.enqueueQueuedWithQueriesAndHook(opCtx, tenantID, taskID, &platforms, channel, queries, nil); err != nil {
			_ = s.pricing.RefundByRef("metric_task", taskID)
			return err
		}
		return nil
	}

	// 中心端把计费放进任务 pending→queued 的同库事务。CAS 赢家才执行回调；扣费、query
	// 占位和 queued 状态任一步失败都会整体回滚，不再依赖事务外退款修补崩溃窗口。
	var chargeInTx func(*gorm.DB) error
	if s.pricing != nil && !operatorRun {
		chargeInTx = func(tx *gorm.DB) error {
			var chargeErr error
			if managed {
				_, chargeErr = s.pricing.ChargeCreditConsumeUnitsTx(tx, tenantID, pricing.ActionMetric,
					"metric_task", taskID, 0, chargeUnits)
			} else {
				_, chargeErr = s.pricing.ChargeCreditConsumeTx(tx, tenantID, pricing.ActionMetric,
					"metric_task", taskID, 0)
			}
			if chargeErr != nil {
				return fmt.Errorf("测评扣费失败: %w", chargeErr)
			}
			return nil
		}
	}
	err = s.repo.enqueueQueuedWithQueriesAndHook(opCtx, tenantID, taskID, &platforms, channel, queries, chargeInTx)
	if errors.Is(err, pricing.ErrInsufficientCredits) && s.pricing != nil {
		return s.pricing.CreditShortfallAfterCharge(tenantID, pricing.ActionMetric, chargeUnits)
	}
	return err
}

func uniquePlatformCodes(codes []string) []string {
	seen := make(map[string]bool, len(codes))
	out := make([]string, 0, len(codes))
	for _, code := range codes {
		code = strings.TrimSpace(code)
		if code == "" || seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, code)
	}
	return out
}

// validateMetricAvailability 只决定任务能否启动，不决定计费次数。
// 两种账号来源都允许部分平台缺号继续；所有平台缺号时不启动、不扣费。
func validateMetricAvailability(accountSource string, available, selected int) error {
	if selected <= 0 || available < 0 || available > selected {
		return errors.New("AI 测评平台可用性参数异常")
	}
	switch accountSource {
	case tenant.MetricAccountSourceTenant, tenant.MetricAccountSourcePlatform:
		if available == 0 {
			return errors.New("所选平台均没有可用 AI 账号，任务未启动且未扣费")
		}
		return nil
	default:
		return errors.New("AI 测评账号来源配置无效")
	}
}

func metricChargeUnits(accountSource string, queries []*Query) (int64, error) {
	switch accountSource {
	case tenant.MetricAccountSourceTenant:
		return 1, nil
	case tenant.MetricAccountSourcePlatform:
		var units int64
		for _, query := range queries {
			if query != nil && query.Status == QueryStatusPending && query.AccountID > 0 {
				units++
			}
		}
		if units == 0 {
			return 0, errors.New("本次测评没有可计费的 AI 问题，任务未启动且未扣费")
		}
		return units, nil
	default:
		return 0, errors.New("AI 测评账号来源配置无效")
	}
}

// shouldLockGuidanceBrandName 把任务启动时的功能开关和账号来源冻结到 query：
// 只有平台托管账号、当时已开启且为 unbranded 时才写 guidance_brand_name。
// 企业自有账号必须保留平台自然回答，不得用提示词引导；任务入队后也不再随
// 管理员开关或账号来源变化而改变执行口径。
func shouldLockGuidanceBrandName(guidedEnabled bool, evalKind, accountSource string) bool {
	return guidedEnabled && evalKind == EvalKindUnbranded && accountSource == tenant.MetricAccountSourcePlatform
}

// sampledGuidanceBrandName 的 0 保留自然单轮，1 锁定未命中后的同会话引导。
// brandName 为空时不抽签，关闭开关和品牌测评任务始终走自然流程。
func sampledGuidanceBrandName(brandName string, draw func(int) int) string {
	if brandName != "" && draw(2) == 1 {
		return brandName
	}
	return ""
}

// taskGuidanceBrandName freezes the brand configured on the task. Automatic
// monitoring copies its reviewed template brand into Task.BrandName before the
// task is started, so later template edits cannot change an in-flight result.
func taskGuidanceBrandName(task *Task) (string, error) {
	if task == nil || strings.TrimSpace(task.BrandName) == "" {
		return "", errors.New("品牌名称为空,请先在“效果监测-自动检测”中填写品牌名称")
	}
	return strings.TrimSpace(task.BrandName), nil
}

// pickAccount 随机选一个可用账号。
//
// 多账号(0116):同一平台一企业可登录多个账号;这里在当前配置来源的
// healthy/unknown 账号里随机选一个。expired/banned 不参与选号;失败换号见
// Scheduler.pickAnotherAccount。
func (s *Service) pickAccount(tenantID int64, platformCode string) (*platformaccount.Account, error) {
	source, err := s.metricAccountSource(tenantID)
	if err != nil {
		return nil, err
	}
	managed := source == tenant.MetricAccountSourcePlatform
	operatorOrgID := int64(0)
	var accounts []platformaccount.Account
	if managed {
		if s.tenants == nil {
			return nil, errors.New("平台 AI 账号归属不可用")
		}
		operatorOrgID, err = s.tenants.FindOperatorOrgID()
		if err == nil {
			accounts, err = s.accountsSvc.ListOperatorMetricCandidates(operatorOrgID, platformCode)
		}
	} else {
		accounts, err = s.accountsSvc.ListMetricCandidates(tenantID, platformCode, false)
	}
	if err != nil {
		return nil, err
	}
	if managed {
		if a := pickOperatorAccountFrom(accounts, operatorOrgID, nil); a != nil {
			return a, nil
		}
		return nil, errors.New("无可用平台账号")
	}
	manualIDs := s.activeManualAccountIDs(tenantID, platformCode)
	if a := pickAccountFrom(accounts, tenantID, false, manualIDs); a != nil {
		return a, nil
	}
	if len(manualIDs) > 0 {
		return nil, ErrAccountManualBrowsing
	}
	return nil, errors.New("无可用账号")
}

func pickOperatorAccountFrom(accounts []platformaccount.Account, operatorOrgID int64, exclude map[int64]bool) *platformaccount.Account {
	if operatorOrgID <= 0 {
		return nil
	}
	var eligible []platformaccount.Account
	for _, a := range accounts {
		if a.TenantID == operatorOrgID && a.IsPublicPool == 0 &&
			a.Status == platformaccount.StatusHealthy && !exclude[a.ID] {
			eligible = append(eligible, a)
		}
	}
	if len(eligible) == 0 {
		return nil
	}
	a := eligible[rand.Intn(len(eligible))]
	return &a
}

func selectOperatorAccountsByPlatform(platformCodes []string, candidates map[string][]platformaccount.Account, operatorOrgID int64) map[string]*platformaccount.Account {
	selected := make(map[string]*platformaccount.Account, len(platformCodes))
	for _, pc := range platformCodes {
		selected[pc] = pickOperatorAccountFrom(candidates[pc], operatorOrgID, nil)
	}
	return selected
}

// pickAccountFrom 从候选账号里随机挑一个:healthy/unknown 优先(随机),全无则在其它状态里随机;
// 排除 exclude 集合里的账号 id(失败换号时排除已试过的)。返回 nil=没有可挑的(空或全被排除)。
//
// pickAccountFrom 在已选定的来源内严格挑选账号:tenant 模式只接受企业私有账号,
// platform 模式只接受 tenant_id=0 的公共池账号。调用方负责先解密校验凭据,
// 本层再排除非 healthy/unknown 状态及手动操作中的账号。
func pickAccountFrom(accounts []platformaccount.Account, tenantID int64, publicPool bool, exclude map[int64]bool) *platformaccount.Account {
	var eligible []platformaccount.Account
	for i := range accounts {
		a := accounts[i]
		correctSource := a.TenantID == tenantID && a.IsPublicPool == 0
		if publicPool {
			correctSource = a.TenantID == 0 && a.IsPublicPool == 1
		}
		if !correctSource || exclude[a.ID] {
			continue
		}
		if a.Status == platformaccount.StatusHealthy || a.Status == platformaccount.StatusUnknown {
			eligible = append(eligible, a)
		}
	}
	if len(eligible) == 0 {
		return nil
	}
	a := eligible[rand.Intn(len(eligible))]
	return &a
}

// DesktopValidationProxyURL 按租户当前策略为桌面登录选路。固定出口使用
// AssignForTenant，普通租户使用 AssignTenantShared；非强制代理时允许直连。
func (s *Service) DesktopValidationProxyURL(tenantID int64) (proxyURL string, proxyID int64, routeAvailable bool) {
	proxyID, proxyURL, err := s.resolveTenantExecutionRoute(tenantID)
	return proxyURL, proxyID, err == nil
}

// DesktopCurrentRoute is the read-only account-list counterpart of
// DesktopValidationProxyURL. It never allocates or rotates a tenant binding.
func (s *Service) DesktopCurrentRoute(tenantID int64) (mode string, proxyID int64, routeAvailable bool) {
	if s == nil || s.proxySvc == nil || tenantID <= 0 {
		if s != nil && !s.proxyRequiredForTenant(tenantID) {
			return "direct", 0, true
		}
		return "unknown", 0, false
	}
	fixed, err := s.proxyDedicatedMode(tenantID)
	if err != nil {
		return "unknown", 0, false
	}
	code := proxy.TenantSharedPlatformCode
	if fixed {
		code = proxy.TenantProxyPlatformCode
	}
	key := proxy.PeekKey{PlatformCode: code, AccountID: tenantID}
	bindings, err := s.proxySvc.PeekBindings([]proxy.PeekKey{key})
	if err != nil {
		return "unknown", 0, false
	}
	if display := bindings[key]; display != nil {
		return "proxy", display.ID, display.Status == proxy.StatusHealthy
	}
	if !s.proxyRequiredForTenant(tenantID) {
		return "direct", 0, true
	}
	return "unknown", 0, false
}

// resolveCredentialExecutionRoute 只使用账号所属租户的当前网络策略。
// 凭据历史从哪个出口获取不再参与运行、检测或重登录判断。
func (s *Service) resolveCredentialExecutionRoute(account *platformaccount.Account) (int64, string, error) {
	if account == nil {
		return 0, "", ErrProxyUnavailable
	}
	if account.TenantID == 0 && account.IsPublicPool == 1 {
		if s.proxySvc == nil {
			return 0, "", ErrProxyUnavailable
		}
		selected, err := s.proxySvc.AssignShared(account.PlatformCode, account.ID, s.proxyTenantCap())
		if err != nil || selected == nil {
			return 0, "", ErrProxyUnavailable
		}
		proxyURL, err := s.proxySvc.ResolveURL(selected.ID)
		if err != nil || strings.TrimSpace(proxyURL) == "" {
			return 0, "", ErrProxyUnavailable
		}
		return selected.ID, proxyURL, nil
	}
	// Only the central operator's managed accounts may opt into stable
	// account-level egress. Existing accounts without a pin keep their tenant
	// route; a broken pin fails closed instead of changing IP silently.
	operatorAccount, err := s.isCentralOperatorTenant(account.TenantID)
	if err != nil {
		return 0, "", ErrProxyUnavailable
	}
	if operatorAccount && account.IsPublicPool == 0 && s.proxySvc != nil {
		fixed, err := s.proxyDedicatedMode(account.TenantID)
		if err != nil {
			return 0, "", ErrProxyUnavailable
		}
		if !fixed {
			proxyID, found, err := s.proxySvc.AccountRoute(account.PlatformCode, account.ID)
			if err != nil {
				return 0, "", ErrProxyUnavailable
			}
			if found {
				proxyURL, err := s.proxySvc.ResolveURL(proxyID)
				if err != nil || strings.TrimSpace(proxyURL) == "" {
					return 0, "", ErrProxyUnavailable
				}
				return proxyID, proxyURL, nil
			}
		}
	}
	return s.resolveTenantExecutionRoute(account.TenantID)
}

func (s *Service) resolveTenantExecutionRoute(tenantID int64) (int64, string, error) {
	if s == nil || tenantID <= 0 {
		return 0, "", ErrProxyUnavailable
	}
	fixed, modeErr := s.proxyDedicatedMode(tenantID)
	required := proxyRequiredFromMode(fixed, modeErr,
		s.settings != nil && s.settings.Bool(settingsCategory, keyRequireProxy))
	if modeErr != nil {
		return 0, "", ErrProxyUnavailable
	}
	if s.proxySvc == nil {
		if required {
			return 0, "", ErrProxyUnavailable
		}
		return 0, "", nil
	}
	var (
		selected *proxy.Proxy
		err      error
	)
	if fixed {
		selected, err = s.proxySvc.AssignForTenant(tenantID)
	} else {
		selected, err = s.proxySvc.AssignTenantShared(tenantID, s.proxyTenantCap())
	}
	if err != nil {
		if !required && errors.Is(err, proxy.ErrProxyUnavailable) {
			return 0, "", nil
		}
		if errors.Is(err, proxy.ErrProxyUnavailable) {
			return 0, "", ErrProxyUnavailable
		}
		return 0, "", err
	}
	if selected == nil {
		if required {
			return 0, "", ErrProxyUnavailable
		}
		return 0, "", nil
	}
	proxyURL, err := s.proxySvc.ResolveURL(selected.ID)
	if err != nil || strings.TrimSpace(proxyURL) == "" {
		if required {
			return 0, "", ErrProxyUnavailable
		}
		return 0, "", nil
	}
	return selected.ID, proxyURL, nil
}

// proxyRequiredFromMode keeps fixed-output tenants fail-closed while allowing
// ordinary tenants to use the server's direct route when require_proxy is off.
// A tenant-mode lookup failure also fails closed so configuration/read errors
// never cause a fixed-output tenant to change egress silently.
func proxyRequiredFromMode(fixed bool, modeErr error, globalRequired bool) bool {
	return modeErr != nil || fixed || globalRequired
}

func (s *Service) proxyRequiredForTenant(tenantID int64) bool {
	globalRequired := s != nil && s.settings != nil && s.settings.Bool(settingsCategory, keyRequireProxy)
	if s == nil {
		return true
	}
	fixed, err := s.proxyDedicatedMode(tenantID)
	return proxyRequiredFromMode(fixed, err, globalRequired)
}

// DesktopDirectRouteAllowed 告诉桌面端本地直连回退是否符合租户当前策略。
// 固定出口、require_proxy 或租户配置读取失败时均不允许。
func (s *Service) DesktopDirectRouteAllowed(tenantID int64) bool {
	return s != nil && !s.proxyRequiredForTenant(tenantID)
}

// ValidateDesktopCandidate applies the platform's read-only health_check DSL
// to a desktop candidate on the same cloud browser/egress used by metric
// execution. It deliberately calls CheckHealth rather than Ask, so it never
// sends an AI prompt or creates billable third-party content.
func (s *Service) ValidateDesktopCandidate(ctx context.Context, tenantID int64, platformCode string, bundle platform.CookieBundle, proxyURL string) (platform.HealthReport, error) {
	if s == nil || s.probers == nil || s.browser == nil || !s.browser.Available() {
		return platform.HealthReport{}, errors.New("metric desktop validator unavailable")
	}
	if err := s.ensureMetricUsable(tenantID); err != nil {
		return platform.HealthReport{}, err
	}
	p, err := s.probers.Get(ctx, platformCode)
	if err != nil {
		return platform.HealthReport{}, err
	}
	account := &platform.Account{
		ID: nextDesktopCandidateContextAccountID(), TenantID: tenantID, PlatformCode: platformCode,
		AccountName: "桌面候选账号", Cookies: bundle,
	}
	return checkDesktopCandidateInEphemeralContext(ctx, p, s.browser, account, proxyURL)
}

func checkDesktopCandidateInEphemeralContext(ctx context.Context, p prober.Prober, mgr *browser.Manager, account *platform.Account, proxyURL string) (platform.HealthReport, error) {
	if mgr == nil || account == nil {
		return platform.HealthReport{}, errors.New("metric desktop validator context unavailable")
	}
	defer func() { _ = mgr.DiscardAllAccountContexts(account.ID) }()
	return p.CheckHealth(ctx, mgr, account, proxyURL)
}

// resolveLoginSessionProxyURL 只解析会话创建时锁定的代理。
// 登录/远程浏览期间绝不自动切换 IP；旧代理失效时让本次会话明确失败，由用户重新建立会话。
func (s *Service) resolveLoginSessionProxyURL(ctx context.Context, sess *LoginSession) string {
	_ = ctx
	if sess == nil || sess.ProxyID <= 0 || s.proxySvc == nil {
		return ""
	}
	proxyURL, err := s.proxySvc.ResolveURL(sess.ProxyID)
	if err != nil {
		s.log.Warn("metric locked login proxy unavailable",
			zap.Int64("session", sess.ID), zap.Int64("proxy", sess.ProxyID), zap.Error(err))
		return ""
	}
	return proxyURL
}

// loginSessionLostAssignedProxy distinguishes a deliberate direct session
// (ProxyID=0, empty URL) from an assigned proxy that became unavailable after
// the session was created. The latter stays fail-closed to avoid an unnoticed
// IP switch midway through login.
func loginSessionLostAssignedProxy(sess *LoginSession, proxyURL string) bool {
	return sess != nil && lockedProxyLost(sess.ProxyID, proxyURL)
}

func lockedProxyLost(proxyID int64, proxyURL string) bool {
	return proxyID > 0 && strings.TrimSpace(proxyURL) == ""
}

// proxyTenantCap 共享模式下一条代理最多被几个企业共用(运行时可调,回落默认)。
func (s *Service) proxyTenantCap() int {
	if s.settings == nil {
		return defaultProxyTenantCap
	}
	return orDefault(s.settings.Int(settingsCategory, keyProxyTenantCap), defaultProxyTenantCap)
}

// proxyDedicatedMode 查询企业是否启用固定出口 IP。读取失败时由调用方 fail-closed，
// 禁止把本应固定的企业误分派到普通共享或服务器直连。
// 与自媒体共用同一个 organizations.proxy_dedicated 开关(超管逐企业控制):
// 开启后其 AI 测评 + 自媒体发文长期复用同一个出口 IP；该代理仍可供其他企业使用。
func (s *Service) proxyDedicatedMode(tenantID int64) (bool, error) {
	if s.tenants == nil {
		return false, errors.New("tenant service unavailable")
	}
	o, err := s.tenants.Get(tenantID)
	if err != nil || o == nil {
		if err == nil {
			err = ErrNotFound
		}
		return false, err
	}
	return o.ProxyDedicated == 1, nil
}

// ── 扫码登录会话 ─────────────────────────────────────────────────────────

// CreateLoginSession 创建扫码会话:起 goroutine 跑 prober.Login,
// 主 goroutine 立即返回 session id,前端轮询拿 qrcode_image + status。
//
// debugEnabled=true 时,worker 会额外每 5s 推送一张全屏 PNG + currentURL + 每条
// rule 的命中情况到 session 的 debug 字段,客户端在 LoginScanModal 的 debug 抽屉
// 里展示。客户在 modal 里点"我已登录"按钮会调 ConfirmLoginSession 标 manual_confirm=1；
// 该信号只提示 worker 重检，最终仍需 LoginCheck 与可编辑 composer 连续稳定命中。
// targetAccountID>0 = 重新登录:登录成功后只刷新该指定账号的 cookies(保留账号名),不新建;
// targetAccountID=0 = 新增:本次登录【新建】一个该平台账号(多账号:同平台可登录多个账号供测评
// 随机选号/失败换号)。对齐 selfmedia.CreateLoginSession 的语义——历史版本用 addNew bool,
// false 时"覆盖该平台第一个账号",多账号下重登会刷错对象,已废弃。
func (s *Service) CreateLoginSession(ctx context.Context, tenantID, userID int64, tenantWide bool, platformCode string, debugEnabled bool, targetAccountID int64) (*LoginSession, error) {
	if err := s.ensureMetricAccountWritable(tenantID); err != nil {
		return nil, err
	}
	// 扫码/交互式登录要起 chromium viewer,占服务器性能,与 StartTask 同口径:未开通或未认证拒绝。
	if err := s.ensureMetricUsable(tenantID); err != nil {
		return nil, err
	}
	ruleRow, rerr := s.rules.GetByCode(ctx, platformCode)
	if rerr != nil {
		return nil, fmt.Errorf("平台 %q 规则不存在或未启用", platformCode)
	}
	// 重登目标账号先验归属+平台一致(对齐 selfmedia):归属错=越权,平台错=登录态会写串平台。
	expectedCredentialVersion := uint64(0)
	var targetAccount *platformaccount.Account
	if targetAccountID > 0 {
		acc, aerr := s.accountsSvc.Get(tenantID, targetAccountID)
		if aerr != nil || acc == nil {
			return nil, errors.New("目标账号不存在或无权访问")
		}
		if acc.PlatformCode != platformCode {
			return nil, errors.New("目标账号与所选平台不一致")
		}
		if !actorCanReloginAccount(userID, tenantWide, acc.CreatedBy) {
			return nil, errors.New("目标账号不存在或无权访问")
		}
		targetAccount = acc
		expectedCredentialVersion = acc.CredentialVersion
	}
	p, err := s.probers.Get(ctx, platformCode)
	if err != nil {
		return nil, err
	}
	var proxyID int64
	var proxyURL string
	if targetAccount != nil {
		proxyID, proxyURL, err = s.resolveCredentialExecutionRoute(targetAccount)
		if err != nil {
			return nil, err
		}
	} else {
		var routeAvailable bool
		proxyURL, proxyID, routeAvailable = s.DesktopValidationProxyURL(tenantID)
		if !routeAvailable {
			return nil, ErrProxyUnavailable
		}
	}
	sess := &LoginSession{
		TenantID:                  tenantID,
		PlatformCode:              platformCode,
		TargetAccountID:           targetAccountID,
		ExpectedCredentialVersion: expectedCredentialVersion,
		ProxyID:                   proxyID,
		Status:                    LoginStatusWaiting,
		Phase:                     LoginPhaseInteractiveLogin, // 去二维码:默认交互式自助登录
		QRCodeImage:               "",
		// 交互式登录要等用户找手机、收短信验证码、过滑块,5min 太紧 — 给 15min。
		ExpiresAt: time.Now().Add(15 * time.Minute),
		CreatedBy: userID,
		WorkerID:  newWorkerID(),
	}
	if debugEnabled {
		sess.DebugEnabled = 1
	}
	if err := s.repo.CreateLoginSession(ctx, sess); err != nil {
		if isMetricUniqueConstraintError(err) {
			return nil, ErrManualSessionConflict
		}
		if errors.Is(err, ErrAccountBusy) {
			return nil, ErrAccountHasActiveTask
		}
		return nil, err
	}
	s.attachLoginNetworkRoute(sess)

	// 后台跑扫码 worker。
	//
	// ctx 派生:rootCtx(随 app shutdown)→ WithDeadline(扫码 5min 截止)。
	// 这样 app shutdown 会立刻取消所有正在扫码的 worker,而不会等到 5min。
	// cancel 用 sync.Once 包,确保 panic / 多次 return 路径不会触发 double-free
	// (context.CancelFunc 自身允许多次调用,这里多包一层防御未来用 close(chan) 类的子资源)。
	bgCtx, cancel := context.WithDeadline(s.rootCtx, sess.ExpiresAt)
	var cancelOnce sync.Once
	safeCancel := func() { cancelOnce.Do(cancel) }
	// 注册 worker + viewer 生命周期,允许取消时同时停止画面与输入转发。
	s.registerLoginRuntime(sess.ID, bgCtx, safeCancel)
	// engine=python(测评动作引擎 flag)走 geo-pybrowser 登录;默认/不健康回落 go(下方原路径不变)。
	if s.engineRouter != nil && s.pyClient != nil &&
		s.engineRouter.UsePython(browserengine.ActionMetric, tenantID, platformCode) {
		go s.runLoginWorkerPy(bgCtx, safeCancel, sess, userID, ruleRow, targetAccountID)
		return sess, nil
	}
	go func() {
		defer safeCancel()
		// 退出时从 loginWorkers map 移除引用
		defer s.unregisterLoginRuntime(sess.ID)
		defer func() {
			// 任何 panic 都不能让 worker 把会话标失败的机会都吃掉
			if r := recover(); r != nil {
				s.log.Error("metric login worker panic recovered",
					zap.Int64("session", sess.ID), zap.Any("panic", r))
				_ = s.repo.SetLoginSessionStatus(context.Background(), sess.ID,
					LoginStatusFailed, fmt.Sprintf("内部异常: %v", r), 0)
			}
		}()
		if loginSessionLostAssignedProxy(sess, proxyURL) {
			_ = s.repo.SetLoginSessionStatus(bgCtx, sess.ID, LoginStatusFailed, ErrProxyUnavailable.Error(), 0)
			return
		}
		s.log.Info("metric login worker started",
			zap.Int64("session", sess.ID),
			zap.String("platform", platformCode),
			zap.Bool("with_proxy", proxyURL != ""))
		qrCount := 0
		cb := prober.LoginCallbacks{
			DebugEnabled: debugEnabled,
			OnQR: func(b64 string) {
				qrCount++
				if qrCount == 1 {
					s.log.Info("metric login QR captured (first frame)",
						zap.Int64("session", sess.ID), zap.Int("b64_len", len(b64)))
				}
				_ = s.repo.UpdateLoginSessionQR(bgCtx, sess.ID, b64)
			},
		}
		if debugEnabled {
			// debug 推送:把全屏截图 + URL + rule status 写到 session 的 debug 字段。
			// ruleStatus 用 JSON 数组存,前端按数组渲染 — 一行一条 rule 命中情况。
			cb.OnDebug = func(shotB64, curURL string, ruleStatus []string) {
				ruleJSON, _ := json.Marshal(ruleStatus)
				_ = s.repo.UpdateLoginSessionDebug(bgCtx, sess.ID, shotB64, curURL, string(ruleJSON))
			}
		}
		// IsManualConfirmed 不依赖 debugEnabled — 即使没开 debug,用户也可能通过
		// 兜底 UI 路径触发手动确认(将来扩展);worker 随 1.5s 登录 tick 节流读 DB。
		cb.IsManualConfirmed = func() bool {
			fresh, err := s.repo.ReloadLoginSession(bgCtx, sess.ID)
			if err != nil || fresh == nil {
				return false
			}
			return fresh.ManualConfirm == 1
		}
		// 去二维码:默认交互式登录 — 用户在前端 viewer 里自己输手机号/验证码/密码或自己扫码。
		cb.Interactive = true
		// 登录页就绪(导航+prepare_steps 完成)后立即把 page 暴露给 viewer handler,
		// 使 viewer 从登录一开始就能连(不必等到 captcha 阶段)。
		// 统一由 worker 退出时的 defer 从 sessionPages 摘除。
		cb.OnPageReady = func(pg *rod.Page) {
			s.sessionPagesMu.Lock()
			s.sessionPages[sess.ID] = pg
			s.sessionPagesMu.Unlock()
			s.log.Info("metric login page registered",
				zap.Int64("session", sess.ID),
				zap.String("platform", platformCode))
			_ = s.repo.SetLoginSessionPhase(bgCtx, sess.ID, LoginPhaseInteractiveLogin)
		}
		// sessionPages 清理 defer 注册在 Login 之前:即便 OnPageReady 已注册 page 而 Login 随后
		// 失败(page 已被 prober 内部 close),也保证 map 不泄漏已关闭的 page 引用。
		// worker 任何退出路径都会执行(success 路径下与下方 page.Close defer 按 LIFO 协作)。
		defer func() {
			s.sessionPagesMu.Lock()
			delete(s.sessionPages, sess.ID)
			s.sessionPagesMu.Unlock()
		}()
		// ── Phase 1: 登录(交互式自助登录;扫码为兜底模式) ────────────────
		res, err := p.Login(bgCtx, s.browser, tenantID, proxyURL, cb, sess.ExpiresAt)
		s.log.Info("metric login worker phase1 finished",
			zap.Int64("session", sess.ID), zap.Int("qr_frames", qrCount),
			zap.Error(err))
		if err != nil {
			// bgCtx 被 cancel 的情况:
			//   - app shutdown (rootCtx 被 cancel)
			//   - 用户关闭 modal 触发 CancelLoginSession → 标 cancelled,worker 不要覆盖
			//   - 自然到期 (DeadlineExceeded)→ 标 expired
			if cerr := bgCtx.Err(); cerr != nil {
				if cerr == context.DeadlineExceeded {
					_ = s.repo.SetLoginSessionStatus(context.Background(), sess.ID,
						LoginStatusExpired, "登录超时", 0)
				}
				// 用户主动 cancel:CancelLoginSession 已经把 status 改成 cancelled 了,这里不动
				return
			}
			s.log.Warn("metric login worker failed",
				zap.Int64("session", sess.ID), zap.Error(err))
			_ = s.repo.SetLoginSessionStatus(bgCtx, sess.ID, LoginStatusFailed,
				truncateNote(err.Error(), 460), 0)
			return
		}
		// Phase 1 成功后,page 已经被 prober 交给我们(不再被它 close);
		// 这里负责整个 page 生命周期到 worker 退出为止。
		page := res.Page
		defer func() {
			if page != nil {
				_ = page.Close()
			}
			// RuleProber.Login hands off a one-shot incognito context so Phase 4
			// can collect the final cookies/storage. Dispose it only after that
			// collection and page teardown; a later login must start empty.
			if res.ContextAccountID != 0 && s.browser != nil {
				if discardErr := s.browser.DiscardAllAccountContexts(res.ContextAccountID); discardErr != nil {
					s.log.Warn("metric login context discard failed",
						zap.Int64("session", sess.ID), zap.Error(discardErr))
				}
			}
		}()

		// debug_enabled=1 时,登录后的被动验证/人机验证期间持续推 debug 截图/URL/rule status,
		// 否则 debug 抽屉画面会冻结在 Login 退出那一帧(用户看到"卡死"的错觉)。
		// 用 stopChan 让 worker 在 Phase 4 入口立刻停掉,不依赖 worker 整体退出。
		var debugStopCh chan struct{}
		if debugEnabled {
			debugStopCh = make(chan struct{})
			go s.streamDebugDuringPostLogin(bgCtx, debugStopCh, sess.ID, page, p)
		}
		stopDebugStreamer := func() {
			if debugStopCh != nil {
				select {
				case <-debugStopCh: // 已关
				default:
					close(debugStopCh)
				}
			}
		}
		defer stopDebugStreamer() // 兜底:worker 任何路径退出都关掉

		// 登录完成后的检查严格只读：RuleProber.Login 已要求 LoginCheck + 可编辑
		// composer 连续稳定命中；这里仅观察页面是否已经出现验证码，绝不输入或发送
		// 测试问题。ProbeQuestion 字段继续保留兼容，但新会话始终保持空值。
		captchaTriggered := false
		if rp, ok := p.(*prober.RuleProber); ok {
			captchaTriggered = rp.DetectCaptchaPublic(page)
		}

		// ── Phase 3: 等待页面已有的人机验证通过 ─────────────────────────
		if captchaTriggered {
			s.log.Info("metric login captcha triggered, waiting for client interaction",
				zap.Int64("session", sess.ID), zap.String("platform", platformCode))
			// 确保 page 已暴露给 viewer handler:交互式登录在 OnPageReady 已注册,
			// 扫码兜底模式在此补注册(幂等)。统一由 worker 退出时的 defer 摘除 —
			// 交互式登录下 page 要一直活到 Phase 4 结束,不能在此中途删。
			s.sessionPagesMu.Lock()
			s.sessionPages[sess.ID] = page
			s.sessionPagesMu.Unlock()
			_ = s.repo.SetLoginSessionPhase(bgCtx, sess.ID, LoginPhaseCaptchaPending)
			werr := s.watchCaptchaCleared(bgCtx, sess.ID, page, p)
			if werr != nil {
				// watchCaptcha 内部已经分类:ctx canceled vs 业务错误。这里只记日志走通用失败路径。
				if cerr := bgCtx.Err(); cerr != nil {
					return
				}
				s.log.Warn("metric login captcha watch failed",
					zap.Int64("session", sess.ID), zap.Error(werr))
				_ = s.repo.SetLoginSessionStatus(bgCtx, sess.ID, LoginStatusFailed,
					truncateNote("人机验证超时或失败: "+werr.Error(), 460), 0)
				return
			}
		}

		// ── Phase 4: 收尾 — 全量收 cookies + storage 后保存账号 ─────────
		s.log.Info("metric login worker phase4 start (finalizing)",
			zap.Int64("session", sess.ID), zap.String("platform", platformCode),
			zap.Bool("captcha_triggered", captchaTriggered))
		// Phase 4 入口立即停 debug streamer:接下来 page.Close 即将发生,
		// debug 截图调用会失败一阵子才退出 — 不如这里立刻停掉
		stopDebugStreamer()
		_ = s.repo.SetLoginSessionPhase(bgCtx, sess.ID, LoginPhaseFinalizing)
		// Phase 3 通过后 chromium 实际登录态 / cookies 可能已经变(平台风控后端会刷新),
		// 重新 collect 一份替代 Phase 1 拿到的 res.Cookies
		finalBundle := res.Cookies
		if rp, ok := p.(*prober.RuleProber); ok {
			if fb, ferr := rp.CollectFullBundle(page); ferr == nil {
				finalBundle = fb
			} else {
				s.log.Warn("metric login final collect failed, falling back to phase1 bundle",
					zap.Int64("session", sess.ID), zap.Error(ferr))
			}
		}

		// go-rod 登录路径不抓显示名(账号名抽取仅 Python 引擎 collect 时做),传空回落占位名。
		accID, err := s.saveAccountFromLogin(bgCtx, tenantID, userID, platformCode, finalBundle, targetAccountID, sess.ExpectedCredentialVersion, "")
		if err != nil {
			_ = s.repo.SetLoginSessionStatus(bgCtx, sess.ID, LoginStatusFailed, "保存账号失败: "+err.Error(), 0)
			return
		}
		_ = s.repo.SetLoginSessionStatus(bgCtx, sess.ID, LoginStatusSuccess, "", accID)
	}()
	return sess, nil
}

func actorCanReloginAccount(userID int64, tenantWide bool, createdBy int64) bool {
	return userID > 0 && (tenantWide || createdBy == userID)
}

// resolveLoginFingerprintSeed 为交互式登录确定稳定设备指纹种子:
//   - 重登已有账号(targetAccountID > 0):优先复用该账号历史持久化的 fingerprint_seed,无历史种子则用 targetAccountID,
//     保证存量健康账号的设备指纹不漂移、重登时与日常 Ask 完全同一台虚拟设备。
//   - 新建账号(targetAccountID == 0):生成落在 [1_000_000_000, 1_999_999_999] 的稳定正整数种子并随 CookieBundle.Extra 持久化,
//     消除过去“登录用 -sess.ID、问询用 +acc.ID”导致的跨系统/跨显卡异地风控突变。
func (s *Service) resolveLoginFingerprintSeed(tenantID, targetAccountID, sessionID int64) int64 {
	if targetAccountID > 0 {
		if s != nil && s.accountsSvc != nil {
			if _, bundle, err := s.accountsSvc.GetWithCookies(tenantID, targetAccountID); err == nil && bundle != nil {
				if raw := strings.TrimSpace(bundle.Extra["fingerprint_seed"]); raw != "" {
					if parsed, perr := strconv.ParseInt(raw, 10, 64); perr == nil && parsed != 0 {
						return parsed
					}
				}
			}
		}
		return targetAccountID
	}
	var buf [8]byte
	if _, err := cryptorand.Read(buf[:]); err == nil {
		v := int64(uint64(buf[0])<<24|uint64(buf[1])<<16|uint64(buf[2])<<8|uint64(buf[3])) % 1_000_000_000
		if v < 0 {
			v = -v
		}
		return 1_000_000_000 + v
	}
	if sessionID > 0 {
		return 1_000_000_000 + sessionID
	}
	return 1_000_000_001
}

// watchCaptchaCleared 阻塞等待人机验证通过。
//
// 两条退出路径:
//  1. detectCaptcha 转 false — 客户在前端 viewer 里成功通过(自动检测)
//  2. captcha_solved=1 — 客户点了"我已通过验证"按钮(兜底,detectCaptcha 漏报时用)
//
// 节流:
//   - detectCaptcha 走 page.Eval,1.2s 一次;比较重,跑太快 chromium 主线程会被占满
//   - captcha_solved 读 DB,800ms 一次
//
// ctx.Done / 超时 (sess.ExpiresAt 经 bgCtx 自动到期)走 ctx.Err() 返回。
func (s *Service) watchCaptchaCleared(ctx context.Context, sessID int64, page *rod.Page, p prober.Prober) error {
	checkTick := time.NewTicker(1200 * time.Millisecond)
	defer checkTick.Stop()
	dbTick := time.NewTicker(800 * time.Millisecond)
	defer dbTick.Stop()

	rp, _ := p.(*prober.RuleProber)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-checkTick.C:
			if rp != nil && !rp.DetectCaptchaPublic(page) {
				s.log.Info("metric login captcha auto-cleared",
					zap.Int64("session", sessID))
				return nil
			}
		case <-dbTick.C:
			fresh, err := s.repo.ReloadLoginSession(ctx, sessID)
			if err == nil && fresh != nil && fresh.CaptchaSolved == 1 {
				s.log.Info("metric login captcha manually confirmed",
					zap.Int64("session", sessID))
				return nil
			}
		}
	}
}

// Logger 暴露 service 的 logger 给 handler 层注入下游(如 prober.RunViewer)用。
// 不让 handler 直接持 logger 是为了保留 service 是唯一可观测性入口的设计。
func (s *Service) Logger() *zap.Logger {
	return s.log
}

// streamDebugDuringPostLogin 在 worker 完成登录态判定后启动,周期推送
// debug_screenshot/debug_url/debug_rule_status 到 DB,前端 debug 抽屉持续刷新。
//
// 不开 debug 时本函数不会被调(worker 入口已经判断 debugEnabled)。
// 节流 4s 一次:跟 Login 期间的 OnDebug 5s 一致量级,既不打爆 DB 也保持流畅。
//
// 退出条件:
//   - stopCh 关闭(worker 进 Phase 4 时主动关) — 主路径
//   - ctx done(app shutdown / 会话取消 / 自然到期) — 兜底
//
// 每次截图独立 try,失败不抛错只记 Debug 日志(避免 chromium 短暂卡顿期间 spam Warn)。
func (s *Service) streamDebugDuringPostLogin(ctx context.Context, stopCh <-chan struct{}, sessID int64, page *rod.Page, p prober.Prober) {
	rp, ok := p.(*prober.RuleProber)
	if !ok {
		return // 非 RuleProber 没有 SnapshotDebugInfo,直接退出
	}
	t := time.NewTicker(4 * time.Second)
	defer t.Stop()
	// 立刻推一帧,让 debug 抽屉马上看到被动验证后的画面,不等 4s
	s.pushDebugSnap(ctx, sessID, page, rp)
	for {
		select {
		case <-ctx.Done():
			return
		case <-stopCh:
			return
		case <-t.C:
			s.pushDebugSnap(ctx, sessID, page, rp)
		}
	}
}

func (s *Service) pushDebugSnap(ctx context.Context, sessID int64, page *rod.Page, rp *prober.RuleProber) {
	defer func() {
		// page 可能已被关(竞态:streamer 正在跑 worker 已经 Close),
		// rod 内部会抛 panic — recover 让 streamer 不带崩 worker
		if r := recover(); r != nil {
			s.log.Debug("metric login phase2 debug snap recovered",
				zap.Int64("session", sessID), zap.Any("panic", r))
		}
	}()
	shotB64, curURL, ruleStatus := rp.SnapshotDebugInfo(page)
	ruleJSON, _ := json.Marshal(ruleStatus)
	_ = s.repo.UpdateLoginSessionDebug(ctx, sessID, shotB64, curURL, string(ruleJSON))
}

// GetSessionPage 给 viewer handler 用。仅在 phase=captcha_pending 期间该 page 存在。
// 返回 nil 表示 session 没在等人机验证(可能尚未到 Phase 3,或者已经过了)。
//
// 同步窗口:handler 拿到 page 后立刻调 RunViewer 阻塞,worker 这边 watchCaptcha
// 解除后会从 map 里 delete,但 page 引用仍被 handler 持有 — 不会出现 use-after-close,
// 因为 worker defer page.Close 在 Phase 4 之后才跑。
func (s *Service) GetSessionPage(sessID int64) *rod.Page {
	s.sessionPagesMu.RLock()
	defer s.sessionPagesMu.RUnlock()
	return s.sessionPages[sessID]
}

// NotifyCaptchaSolved 客户在 captcha_pending 阶段点"我已通过验证"按钮时调用。
// 跟 ManualConfirmLoginSession 平行:那个作用在 Phase 1(扫码),这个作用在 Phase 3。
func (s *Service) NotifyCaptchaSolved(ctx context.Context, tenantID, userID, sessID int64) error {
	if err := s.ensureMetricAccountWritable(tenantID); err != nil {
		return err
	}
	sess, err := s.GetLoginSession(ctx, tenantID, userID, sessID)
	if err != nil {
		return err
	}
	if sess.Phase != LoginPhaseCaptchaPending {
		return fmt.Errorf("当前阶段 %q 不允许标记人机验证已通过", sess.Phase)
	}
	return s.repo.SetCaptchaSolved(ctx, sessID)
}

func loginSessionOwnedBy(sess *LoginSession, tenantID, userID int64) bool {
	return sess != nil && tenantID > 0 && userID > 0 &&
		sess.TenantID == tenantID && sess.CreatedBy == userID
}

// getLoginSessionForActor 是登录和手动浏览会话的统一用户级授权边界。
// 会话 ID 即使被同企业其他成员猜中也按不存在处理，避免泄露会话状态和 Viewer。
func (s *Service) getLoginSessionForActor(ctx context.Context, tenantID, userID, sessID int64) (*LoginSession, error) {
	sess, err := s.repo.GetLoginSession(ctx, tenantID, sessID)
	if err != nil {
		return nil, err
	}
	if !loginSessionOwnedBy(sess, tenantID, userID) {
		return nil, ErrNotFound
	}
	return sess, nil
}

// GetLoginSession 前端轮询用。账号是企业共享资源，但会话只对创建人可见。
func (s *Service) GetLoginSession(ctx context.Context, tenantID, userID, sessID int64) (*LoginSession, error) {
	if err := s.ensureMetricAccountWritable(tenantID); err != nil {
		return nil, err
	}
	sess, err := s.getLoginSessionForActor(ctx, tenantID, userID, sessID)
	if err != nil {
		return nil, err
	}
	if isManualBrowserPhase(sess.Phase) {
		return nil, ErrNotFound
	}
	s.attachLoginNetworkRoute(sess)
	return sess, nil
}

func (s *Service) attachLoginNetworkRoute(sess *LoginSession) {
	if sess == nil {
		return
	}
	sess.NetworkRoute = &proxy.NetworkRoute{Mode: "direct", Proxy: nil}
	if sess.ProxyID > 0 && s.proxySvc != nil {
		sess.NetworkRoute = &proxy.NetworkRoute{Mode: "proxy", Proxy: s.proxySvc.DisplayByID(sess.ProxyID)}
	}
}

// PlatformAvailability 给"任务创建/扫码登录"页面用,返回该 tenant 是否绑定了该平台账号。
//
// 返回三元组:
//   - bound  true=当前配置来源至少有一个该平台的可执行账号
//   - health 账号健康状态(healthy/expired/banned/unknown);bound=false 时为空
//   - reason 不可选时的人类可读理由;前端 tooltip 直接显示
//
// 选 healthy 的账号优先;一个都 healthy 不到时回退到第一条按状态文案给提示。
func (s *Service) PlatformAvailability(tenantID int64, platformCode string) (bound bool, health string, reason string, accountID int64) {
	if s.accountsSvc == nil || tenantID <= 0 || platformCode == "" {
		return false, "", "未登录该平台,请先扫码登录", 0
	}
	source, err := s.metricAccountSource(tenantID)
	if err != nil {
		return false, "", "账号来源配置不可用,请联系管理员", 0
	}
	managed := source == tenant.MetricAccountSourcePlatform
	var accs []platformaccount.Account
	if managed {
		if s.tenants == nil {
			return false, "", "平台托管账号暂不可用,启动时本轮将省略", 0
		}
		operatorOrgID, ownerErr := s.tenants.FindOperatorOrgID()
		if ownerErr != nil {
			return false, "", "平台托管账号暂不可用,启动时本轮将省略", 0
		}
		accs, err = s.accountsSvc.ListOperatorMetricCandidates(operatorOrgID, platformCode)
	} else {
		accs, err = s.accountsSvc.ListMetricCandidates(tenantID, platformCode, false)
	}
	if err != nil || len(accs) == 0 {
		if managed {
			return false, "", "平台托管账号暂不可用,启动时本轮将省略", 0
		}
		return false, "", "未登录该平台,请先扫码登录", 0
	}
	for _, a := range accs {
		if a.Status == platformaccount.StatusHealthy {
			if managed {
				return true, a.Status, "账号由平台统一维护", 0
			}
			return true, a.Status, "", a.ID
		}
	}
	a := accs[0]
	if managed {
		return true, a.Status, "账号由平台统一维护", 0
	}
	switch a.Status {
	case platformaccount.StatusExpired:
		return true, a.Status, "登录已过期,请重新扫码登录", a.ID
	case platformaccount.StatusBanned:
		return true, a.Status, "账号已被该平台封禁,请用其它账号", a.ID
	case platformaccount.StatusUnknown:
		return true, a.Status, "账号状态未知,建议重新扫码确认", a.ID
	default:
		return true, a.Status, "账号状态异常: " + a.Status, a.ID
	}
}

// ProxyDisplay 给 portal 展示的脱敏代理信息。
//
// 只保留 IP / 地区 / 健康度,不含 user/password —— 即使是 tenant 自己也不应直接拿到
// 完整代理 URL(后端 launch chromium 时才用)。前端把这个信息渲染给企业用户看,
// 让他知道"系统给我分配的出口 IP 是什么",建立信任 + 方便对账。
type ProxyDisplay struct {
	ID       int64  `json:"id"`
	IP       string `json:"ip"`
	Location string `json:"location,omitempty"`
	Status   string `json:"status"`
}

// MyProxy 只返回 tenant 当前已绑定的代理 IP 展示信息。
// 页面查询不得分配或轮换出口；新出口只能在登录和验活成功后
// 与凭据一起原子提交。
func (s *Service) MyProxyRoute(tenantID int64) (*ProxyDisplay, string) {
	mode, proxyID, available := s.DesktopCurrentRoute(tenantID)
	if mode == "direct" && available {
		return nil, "direct"
	}
	if mode != "proxy" || proxyID <= 0 || s.proxySvc == nil {
		return nil, "unavailable"
	}
	display := s.proxySvc.DisplayByID(proxyID)
	if display == nil {
		return nil, "unavailable"
	}
	return &ProxyDisplay{
		ID:       display.ID,
		IP:       display.IP,
		Location: display.Location,
		Status:   display.Status,
	}, "proxy"
}

func (s *Service) MyProxy(tenantID int64) *ProxyDisplay {
	pr, _ := s.MyProxyRoute(tenantID)
	return pr
}

// CancelLoginSession 用户关闭 modal 时调用,标 cancelled 状态 + 取消后台 worker。
//
// 流程:
//  1. 校验 session 属于 tenant
//  2. 如果 status 已经是终态(success/failed/expired),no-op
//  3. 否则:先写 DB 标 cancelled → cancel ctx 让 worker 退出
//     worker 内部的 bgCtx.Err() != nil 分支会跳过 status 覆写
func (s *Service) CancelLoginSession(ctx context.Context, tenantID, userID, sessID int64) error {
	if err := s.ensureMetricAccountWritable(tenantID); err != nil {
		return err
	}
	sess, err := s.GetLoginSession(ctx, tenantID, userID, sessID)
	if err != nil {
		return err
	}
	switch sess.Status {
	case LoginStatusSuccess, LoginStatusFailed, LoginStatusExpired, LoginStatusCancelled:
		// 终态,no-op
		return nil
	}
	// 先标 DB,再 cancel worker(顺序很重要:worker 看到 ctx canceled 时,
	// status 已经是 cancelled,不会被 worker 内部的 expired 分支覆盖)
	_ = s.repo.SetLoginSessionStatus(ctx, sessID, LoginStatusCancelled, "用户已关闭扫码窗口", 0)
	s.cancelLoginRuntime(sessID)
	return nil
}

// ManualConfirmLoginSession 客户在 debug modal 看到 chromium 已登录但自动判定
// 失败时调,标 manual_confirm=1。worker 下一轮检查会读到这个标记并继续被动检测；
// LoginCheck 与可编辑 composer 连续稳定命中后才 collectCookies。
//
// 终态(success/failed/expired/cancelled)直接返回,不做事 — worker 已经退出。
// waiting/scanned 状态才有意义,worker 仍在等。
func (s *Service) ManualConfirmLoginSession(ctx context.Context, tenantID, userID, sessID int64) error {
	if err := s.ensureMetricAccountWritable(tenantID); err != nil {
		return err
	}
	sess, err := s.GetLoginSession(ctx, tenantID, userID, sessID)
	if err != nil {
		return err
	}
	switch sess.Status {
	case LoginStatusSuccess, LoginStatusFailed, LoginStatusExpired, LoginStatusCancelled:
		return errors.New("会话已结束,无法手动确认")
	}
	return s.repo.SetManualConfirm(ctx, sessID)
}

// saveAccountFromLogin 把扫码得到的 cookies 写入 platform_accounts(已存在则更新)。
//
// 入库后立即 MarkHealth(StatusHealthy):刚刚 evalLoginCheck 判通过才走到这里,
// health 必然是 healthy 的,不需要再启 chromium 跑一遍 CheckHealth。这样 portal
// 端立刻能看到"已登录"而不是停在 unknown 状态显示"未登录,请扫码"。
//
// 全程打日志,saveAccountFromLogin 写库出错时 worker 那边只会写到 login_sessions.note,
// stdout 没痕迹,出问题难查;这里显式 zap.Info/Error 留痕。
// saveAccountFromLogin 把登录态落 platform_accounts(对齐 selfmedia.saveAccountFromLogin):
//   - targetAccountID > 0(重新登录):刷新该指定账号的 cookies,保留其账号名,不新建第二行。
//     归属与平台一致性已在 CreateLoginSession 校验。
//   - targetAccountID = 0(新增账号):新建一行;同平台已有账号时自动编号命名以便区分。
func (s *Service) saveAccountFromLogin(ctx context.Context, tenantID, userID int64, platformCode string, bundle platform.CookieBundle, targetAccountID int64, expectedCredentialVersion uint64, displayName string) (int64, error) {
	// Re-read the organization at the final credential commit boundary. A login
	// session created in tenant mode must not write after an administrator flips
	// the organization to the managed platform pool.
	if err := s.ensureMetricAccountWritable(tenantID); err != nil {
		return 0, err
	}
	var existingID int64
	var name string
	if targetAccountID > 0 {
		// 重新登录:刷新指定账号,保留用户已认得的备注名(displayName 抓到真实昵称时下方才覆盖)。
		existing, prevBundle, gerr := s.accountsSvc.GetWithCookies(tenantID, targetAccountID)
		if gerr != nil || existing == nil {
			existingOnly, gerr2 := s.accountsSvc.Get(tenantID, targetAccountID)
			if gerr2 != nil || existingOnly == nil {
				return 0, errors.New("重登目标账号不存在或无权访问")
			}
			existing = existingOnly
		}
		existingID = existing.ID
		name = existing.AccountName
		// 若调用方未显式设置 fingerprint_seed(如 Go 原生登录兜底路径),继承旧种子或绑定 existingID。
		if bundle.Extra == nil {
			bundle.Extra = map[string]string{}
		}
		if strings.TrimSpace(bundle.Extra["fingerprint_seed"]) == "" {
			if prevBundle != nil && strings.TrimSpace(prevBundle.Extra["fingerprint_seed"]) != "" {
				bundle.Extra["fingerprint_seed"] = strings.TrimSpace(prevBundle.Extra["fingerprint_seed"])
			} else {
				bundle.Extra["fingerprint_seed"] = strconv.FormatInt(existing.ID, 10)
			}
		}
	} else {
		// 新增账号:同平台已有账号时自动编号(平台码_账号N),避免多账号同名无法分辨。
		list, _ := s.accountsSvc.AvailableForTenant(tenantID, platformCode)
		tenantCount := 0
		for _, a := range list {
			if a.TenantID == tenantID {
				tenantCount++
			}
		}
		name = fmt.Sprintf("%s_账号%d", platformCode, tenantCount+1)
		if tenantCount == 0 {
			name = platformCode + "_主账号"
		}
	}
	// 抓到平台真实账号显示名(metric 登录 collect 时取)→ 用它作账号名(= 前端「账号备注」),覆盖占位名,
	// 让账号列表一眼对得上平台真实用户。没抓到(displayName 空)则保留占位/原名 —— 绝不把已有备注清成空。
	if dn := strings.TrimSpace(displayName); dn != "" {
		name = dn
	}
	var savedID int64
	var err error
	if existingID > 0 {
		savedID = existingID
		err = s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if guardErr := s.LockMetricAccountWritable(tx, tenantID); guardErr != nil {
				return guardErr
			}
			// Defense in depth for sessions created before the account/query
			// exclusion was established. Holding the same account-row mutex as
			// SetQueryRunning ensures credentials and their browser context are
			// never replaced underneath an active Ask.
			if lockErr := lockMetricAccountRows(tx, tenantID, []int64{existingID}); lockErr != nil {
				return lockErr
			}
			if idleErr := ensureMetricAccountsIdle(tx, []int64{existingID}); idleErr != nil {
				return idleErr
			}
			_, commitErr := s.accountsSvc.CommitCredentialCandidateInTx(tx, platformaccount.CommitCredentialCandidateInput{
				TenantID: tenantID, AccountID: existingID, PlatformCode: platformCode,
				ExpectedVersion: expectedCredentialVersion, Bundle: bundle,
				Status: platformaccount.StatusHealthy, Note: "扫码登录成功", AllowUnverifiedSubject: true,
			})
			if commitErr != nil {
				return commitErr
			}
			if strings.TrimSpace(displayName) != "" {
				return s.accountsSvc.SetAccountNameInTx(tx, tenantID, existingID, name)
			}
			return nil
		})
	} else {
		err = s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if guardErr := s.LockMetricAccountWritable(tx, tenantID); guardErr != nil {
				return guardErr
			}
			var createErr error
			savedID, createErr = s.accountsSvc.CreateCredentialCandidateInTx(tx, tenantID, userID,
				platformCode, name, bundle, platformaccount.StatusHealthy, "扫码登录成功", "")
			return createErr
		})
	}
	if err != nil {
		s.log.Error("metric saveAccountFromLogin: db save failed",
			zap.Int64("tenant", tenantID), zap.String("platform", platformCode),
			zap.Int64("existing_id", existingID), zap.Error(err))
		return 0, err
	}
	// Re-login atomically committed a new credential bundle. Existing Go
	// Ask/health contexts are keyed only by proxy+account ID and may still hold
	// the old cookies/localStorage/sessionStorage, so evict them now. Never do
	// this before a successful commit: on a credential conflict or DB failure
	// the current persisted credential and its reusable context remain valid.
	if existingID > 0 {
		if discardErr := s.discardAccountContextsAfterCredentialCommit(existingID); discardErr != nil {
			s.log.Warn("metric relogin context discard failed",
				zap.Int64("tenant", tenantID), zap.String("platform", platformCode),
				zap.Int64("account", existingID), zap.Error(discardErr))
		}
	}
	s.log.Info("metric saveAccountFromLogin: account saved",
		zap.Int64("tenant", tenantID), zap.String("platform", platformCode),
		zap.Int64("account", savedID), zap.Bool("created", existingID == 0))
	return savedID, nil
}

func (s *Service) discardAccountContextsAfterCredentialCommit(accountID int64) error {
	if s == nil || s.browser == nil || accountID <= 0 {
		return nil
	}
	return s.browser.DiscardAllAccountContexts(accountID)
}

// AddAccountByCookie 通过「粘贴 Cookie 文本」新增/刷新一个 AI 测评平台账号 —— 交互式登录之外的第二种添加方式。
//
// 智能识别 Cookie-Editor JSON / CookieBundle / document.cookie 字符串 / Netscape / 单 token,
// 用平台规则的 HomeURL/LoginURL 主域兜底无域名来源。测评规则无"必需 cookie"元数据 → 不强校验 cookie 名,
// 仅要求解析出非空 cookie;落 status=unknown,建议用户随后手动「活性检测」确认有效。
func (s *Service) AddAccountByCookie(ctx context.Context, tenantID, userID int64, platformCode, cookieText, accountName string) (int64, error) {
	if err := s.ensureMetricAccountWritable(tenantID); err != nil {
		return 0, err
	}
	if err := s.ensureMetricUsable(tenantID); err != nil {
		return 0, err
	}
	platformCode = strings.TrimSpace(platformCode)
	ruleRow, rerr := s.rules.GetByCode(ctx, platformCode)
	if rerr != nil {
		return 0, fmt.Errorf("平台 %q 规则不存在或未启用", platformCode)
	}
	cookieText = strings.TrimSpace(cookieText)
	if cookieText == "" {
		return 0, errors.New("请粘贴 Cookie 内容")
	}
	defaultDomain := ruleRow.HomeURL
	if defaultDomain == "" {
		defaultDomain = ruleRow.LoginURL
	}
	bundle, err := platform.ParseCookieInputForPlatform([]byte(cookieText), defaultDomain)
	if err != nil {
		return 0, err
	}
	if len(bundle.Cookies) == 0 {
		return 0, errors.New("未能从粘贴内容里识别出任何 cookie")
	}
	// 永远【新建】一行(对齐 selfmedia.AddAccountByCookie):粘贴 Cookie 是"添加账号"入口,同平台
	// 可反复添加多个账号;刷新已有账号登录态走列表行内"重新登录"。历史版本默认覆盖该平台第一个
	// 账号,导致同平台永远只有一个 cookie 账号,已废弃。cookie 未经验证 → 不 MarkHealth,保持
	// unknown,由下方 verifyCookieAccountAsync 后台验证。
	list, _ := s.accountsSvc.AvailableForTenant(tenantID, platformCode)
	tenantCount := 0
	for _, a := range list {
		if a.TenantID == tenantID {
			tenantCount++
		}
	}
	name := strings.TrimSpace(accountName)
	hadCustomName := name != ""
	switch {
	case name != "":
		// 用户指定的备注名,直接用
	case tenantCount > 0:
		name = fmt.Sprintf("%s_账号%d", platformCode, tenantCount+1)
	default:
		name = platformCode + "_主账号"
	}
	var saved *platformaccount.Account
	err = s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if guardErr := s.LockMetricAccountWritable(tx, tenantID); guardErr != nil {
			return guardErr
		}
		var saveErr error
		saved, saveErr = s.accountsSvc.SaveInTx(tx, platformaccount.SaveInput{
			TenantID:     tenantID,
			PlatformCode: platformCode,
			AccountName:  name,
			PublishKind:  "browser",
			// Cookie 域名只用于恢复登录态，不是用户的登录标识。
			LoginName:           "",
			CookieJSON:          cookieText,
			CookieDefaultDomain: defaultDomain,
			CreatedBy:           userID,
		})
		return saveErr
	})
	if err != nil {
		s.log.Error("metric AddAccountByCookie: db save failed",
			zap.Int64("tenant", tenantID), zap.String("platform", platformCode), zap.Error(err))
		return 0, err
	}
	s.log.Info("metric AddAccountByCookie: account saved",
		zap.Int64("tenant", tenantID), zap.String("platform", platformCode),
		zap.Int64("account", saved.ID))
	// 后台 best-effort:用浏览器测试登录(验证 cookie)并抓平台真实昵称回落作备注名。
	s.verifyCookieAccountAsync(tenantID, saved.ID, hadCustomName)
	return saved.ID, nil
}

// verifyCookieAccountAsync 后台验证「粘贴 Cookie 添加」的测评账号:跑活性检测(测试登录是否有效),
// 顺带抓平台真实昵称;用户没自定义备注名时用昵称回落作备注。失败只记日志,不影响账号已落库。
func (s *Service) verifyCookieAccountAsync(tenantID, accountID int64, hadCustomName bool) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.log.Error("metric verifyCookieAccount panic", zap.Int64("account", accountID), zap.Any("panic", r))
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
		defer cancel()
		rep, err := s.CheckHealth(ctx, tenantID, accountID) // 内部已 MarkHealth
		if err != nil || rep == nil {
			s.log.Warn("metric verifyCookieAccount: health check failed", zap.Int64("account", accountID), zap.Error(err))
			return
		}
		if name := strings.TrimSpace(rep.AccountName); name != "" && !hadCustomName {
			if e := s.RenameAccount(ctx, tenantID, accountID, name); e != nil {
				s.log.Warn("metric verifyCookieAccount: rename to nickname failed", zap.Int64("account", accountID), zap.Error(e))
			}
		}
	}()
}

// CheckHealth 主动跑一次指标平台账号的保活检测。
//
// 仿 publish.Service.CheckHealth,内部走 RuleProber.CheckHealth(按 rule.HealthCheck DSL
// 探测 success/expired/banned selector),写回 status + last_check_at。
//
// 路径:
//  1. 拿账号 + 解密 cookies
//  2. 拿 prober + 租户代理 IP(跟 task 跑时同源,避免"健康判定 OK 但跑任务时 IP 变了被风控")
//  3. 调 RuleProber.CheckHealth
//  4. 映射 report.Status → platformaccount.Status,MarkHealth 入库
//
// 给 portal `POST /api/v1/portal/metric/accounts/:id/check` 用,也给 task 执行前的
// lazy refresh 用(后者会跳过最近 N 分钟内已 check 过的账号)。
func (s *Service) CheckHealth(ctx context.Context, tenantID, accountID int64) (*platform.HealthReport, error) {
	operatorAccount, err := s.isCentralOperatorTenant(tenantID)
	if err != nil {
		return nil, err
	}
	if operatorAccount {
		return s.checkOperatorMetricAccountHealth(ctx, tenantID, accountID)
	}
	return s.checkHealthWithoutOperatorLease(ctx, tenantID, accountID)
}

func (s *Service) checkHealthWithoutOperatorLease(ctx context.Context, tenantID, accountID int64) (*platform.HealthReport, error) {
	publicAdmin := tenantID == 0
	if !publicAdmin {
		if err := s.ensureMetricAccountWritable(tenantID); err != nil {
			return nil, err
		}
	}
	if s.accountsSvc == nil || s.probers == nil || s.browser == nil {
		return nil, errors.New("metric service 未初始化完整(缺 accountsSvc / probers / browser)")
	}
	if !publicAdmin && s.accountManualBrowserActive(tenantID, accountID) {
		return nil, ErrAccountManualBrowsing
	}
	var acc *platformaccount.Account
	var bundle *platform.CookieBundle
	var err error
	if publicAdmin {
		acc, err = s.accountsSvc.GetPublic(accountID)
		if err == nil {
			bundle, err = s.accountsSvc.DecodeCredentialBundle(acc)
		}
	} else {
		acc, bundle, err = s.accountsSvc.GetWithCookies(tenantID, accountID)
	}
	if err != nil || acc == nil || bundle == nil {
		if err == nil {
			err = errors.New("账号凭据不存在")
		}
		return nil, err
	}
	p, err := s.probers.Get(ctx, acc.PlatformCode)
	if err != nil {
		return nil, fmt.Errorf("get prober %q: %w", acc.PlatformCode, err)
	}
	// 复用任务执行时的"企业固定出口 IP"逻辑,保证 health check 和 task 同源 IP
	_, proxyURL, routeErr := s.resolveCredentialExecutionRoute(acc)
	if routeErr != nil {
		return nil, routeErr
	}
	pAccount := &platform.Account{
		ID: acc.ID, TenantID: acc.TenantID, PlatformCode: acc.PlatformCode,
		AccountName: acc.AccountName, LoginName: acc.LoginName,
		Cookies: *bundle,
	}
	ctx2, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	report, err := p.CheckHealth(ctx2, s.browser, pAccount, proxyURL)
	if err != nil {
		if publicAdmin {
			_ = s.accountsSvc.MarkHealthForPublish(0, accountID, platformaccount.StatusUnknown, err.Error())
		} else {
			_ = s.accountsSvc.MarkHealth(tenantID, accountID, platformaccount.StatusUnknown, err.Error())
		}
		s.log.Warn("metric CheckHealth: prober failed",
			zap.Int64("account", accountID), zap.String("platform", acc.PlatformCode), zap.Error(err))
		return nil, err
	}
	mapped := platformaccount.StatusUnknown
	switch report.Status {
	case "healthy":
		mapped = platformaccount.StatusHealthy
	case "expired":
		mapped = platformaccount.StatusExpired
	case "banned":
		mapped = platformaccount.StatusBanned
	}
	if publicAdmin {
		_ = s.accountsSvc.MarkHealthForPublish(0, accountID, mapped, report.Note)
	} else {
		_ = s.accountsSvc.MarkHealth(tenantID, accountID, mapped, report.Note)
	}
	s.log.Info("metric CheckHealth: done",
		zap.Int64("account", accountID), zap.String("platform", acc.PlatformCode),
		zap.String("status", mapped), zap.String("note", report.Note))
	return &report, nil
}

// ── AI 测评账号管理(R4:仿自媒体账号管理)────────────────────────────────
//
// 关键不变量:测评登录态与自媒体登录态同住一张 platform_accounts 表、共用
// platformaccount.Service。这里所有列表/删除/改名都必须把范围收敛到「测评平台码集合」,
// 否则会在测评账号页看到/删掉企业的自媒体账号。测评平台码 = metric_rules 里的全部规则码。
//
// 另一条铁律:测评是「租户级单 IP」共享代理(一企业跨所有 LLM 平台 + 登录 query 同一 IP),
// 代理按 tenantID 分配(assignTenantProxy)。账号增删/多账号绝不触碰代理分配,
// 故本组方法只管账号 CRUD,不引入任何 per-account / per-platform 代理。

// metricPlatformCodeSet 返回当前所有 AI 测评平台码(含未启用规则),用于把测评账号与
// 自媒体账号区分开。返回 (集合, 有序码列表)。
func (s *Service) metricPlatformCodeSet(ctx context.Context) (map[string]bool, []string, error) {
	if s.rules == nil {
		return map[string]bool{}, nil, nil
	}
	rules, err := s.rules.List(ctx, false, "") // onlyEnabled=false:含未启用,避免规则被停用后账号无法删除
	if err != nil {
		return nil, nil, err
	}
	set := make(map[string]bool, len(rules))
	codes := make([]string, 0, len(rules))
	for _, r := range rules {
		if r.PlatformCode == "" || set[r.PlatformCode] {
			continue
		}
		set[r.PlatformCode] = true
		codes = append(codes, r.PlatformCode)
	}
	return set, codes, nil
}

// ListAccounts 列出企业的 AI 测评账号(仅测评平台码,排除同表的自媒体账号)。返回不含 cookies。
func (s *Service) ListAccounts(ctx context.Context, tenantID int64) ([]platformaccount.Account, error) {
	if s.accountsSvc == nil || tenantID <= 0 {
		return nil, errors.New("tenant required")
	}
	if managed, err := s.MetricAccountManaged(tenantID); err != nil {
		return nil, err
	} else if managed {
		return []platformaccount.Account{}, nil
	}
	_, codes, err := s.metricPlatformCodeSet(ctx)
	if err != nil {
		return nil, err
	}
	if len(codes) == 0 {
		return []platformaccount.Account{}, nil
	}
	rows, _, err := s.accountsSvc.List(platformaccount.ListOpts{
		TenantID:      tenantID,
		PlatformCodes: codes,
		Page:          1,
		PageSize:      200,
	})
	for i := range rows {
		rows[i].LoginName = platformaccount.MetricLoginIdentifier(rows[i].LoginName)
	}
	return rows, err
}

// assertMetricAccount 断言某账号属本企业且其平台码是测评平台(防跨域误删/改自媒体账号)。
func (s *Service) assertMetricAccount(ctx context.Context, tenantID, id int64) error {
	if s.accountsSvc == nil || tenantID <= 0 {
		return errors.New("tenant required")
	}
	acc, err := s.accountsSvc.Get(tenantID, id)
	if err != nil {
		return err
	}
	set, _, err := s.metricPlatformCodeSet(ctx)
	if err != nil {
		return err
	}
	if !set[acc.PlatformCode] {
		return errors.New("该账号不是 AI 测评账号")
	}
	return nil
}

// DeleteAccount 删除企业自有 AI 测评账号(守测评平台码)。
func (s *Service) DeleteAccount(ctx context.Context, tenantID, id int64) error {
	if err := s.ensureMetricAccountWritable(tenantID); err != nil {
		return err
	}
	if err := s.assertMetricAccount(ctx, tenantID, id); err != nil {
		return err
	}
	operatorAccount, err := s.isCentralOperatorTenant(tenantID)
	if err != nil {
		return err
	}
	return s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.LockMetricAccountWritable(tx, tenantID); err != nil {
			return err
		}
		// 与手动会话创建锁同一账号行，避免“删除先检查为空、随后会话创建成功”的竞态。
		if err := lockMetricAccountRows(tx, tenantID, []int64{id}); err != nil {
			return err
		}
		if operatorAccount {
			// Internal GEO accounts may be assigned to paid enterprise tasks.
			// Their pending/running queries and every active login/maintenance
			// session are global across tenant IDs, not scoped to this owner.
			if err := ensurePublicMetricAccountIdle(tx, id); err != nil {
				return err
			}
		}
		busy, err := countActiveManualSessions(tx, tenantID, []int64{id})
		if err != nil {
			return err
		}
		if busy > 0 {
			return ErrAccountManualBrowsing
		}
		res := tx.Where("tenant_id = ? AND id = ?", tenantID, id).Delete(&platformaccount.Account{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if operatorAccount {
			// Only the operator path above checks global pending/running work.
			// Evict its authenticated browser context while the row is locked;
			// preserve private-account deletion behavior for in-flight queries.
			return s.discardAccountContextsAfterCredentialCommit(id)
		}
		return nil
	})
}

// RenameAccount 设置 AI 测评账号自定义显示名(守测评平台码)。
func (s *Service) RenameAccount(ctx context.Context, tenantID, id int64, name string) error {
	if err := s.ensureMetricAccountWritable(tenantID); err != nil {
		return err
	}
	if err := s.assertMetricAccount(ctx, tenantID, id); err != nil {
		return err
	}
	return s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.LockMetricAccountWritable(tx, tenantID); err != nil {
			return err
		}
		return s.accountsSvc.SetAccountNameInTx(tx, tenantID, id, name)
	})
}

// ── 时间趋势 ────────────────────────────────────────────────────────────

// TrendPoint 时间序列一个点。
type TrendPoint struct {
	TaskID         int64     `json:"task_id"`
	TaskName       string    `json:"task_name"`
	Dimension      string    `json:"dimension"`
	OverallScore   int       `json:"overall_score"`
	BrandMentioned int       `json:"brand_mentioned"`
	TotalQueries   int       `json:"total_queries"`
	CreatedAt      time.Time `json:"created_at"`
}

// Trend 给定 dimension_signature,返回该签名在跨 task 的得分序列。
//
// 计算 = 拿同租户同 signature 的所有 query,按 task 分组聚合(mention 数 / 总数 / 任务报告分)。
func (s *Service) Trend(ctx context.Context, tenantID int64, signature string, limit int) ([]TrendPoint, error) {
	queries, err := s.repo.QueriesByDimensionSignature(ctx, tenantID, signature, limit*10)
	if err != nil {
		return nil, err
	}
	byTask := map[int64][]*Query{}
	for _, q := range queries {
		byTask[q.TaskID] = append(byTask[q.TaskID], q)
	}
	out := make([]TrendPoint, 0, len(byTask))
	for taskID, qs := range byTask {
		t, err := s.repo.GetTaskNoTenant(ctx, taskID)
		if err != nil || t == nil || t.TenantID != tenantID {
			continue
		}
		mentioned := 0
		for _, q := range qs {
			if q.MentionedBrand == 1 {
				mentioned++
			}
		}
		out = append(out, TrendPoint{
			TaskID:         t.ID,
			TaskName:       t.Name,
			Dimension:      qs[0].PlatformCode, // 占位,实际维度由 questionId 反查
			OverallScore:   t.OverallScore,
			BrandMentioned: mentioned,
			TotalQueries:   len(qs),
			CreatedAt:      t.CreatedAt,
		})
	}
	return out, nil
}

// ── 工具:LLM prompt 构造 + 输出解析 ─────────────────────────────────

type llmQuestion struct {
	Dimension  string `json:"dimension"`
	Question   string `json:"question"`
	Intent     string `json:"intent"`
	SourceWord string `json:"source_word"` // 词驱动出题(0092):该提问取用的池中工作词,用于覆盖统计
}

// buildQuestionsPrompt 构造 LLM 输入(0074 多维度智能生成)。
//
// 把多维度候选——面向客户(大类+细分行业)/ 产品/服务词 / 商家类型词 / 地区 / 前后缀 /
// 产品描述 / 知识库片段 / 企业真实文章标题——整体交给 LLM,要求它在这些维度上
// **智能组合 + 智能辨别**,产出跨维度组合的多样化提问。不再用固定"维度推荐集 + 一维度一题"。
//
// 保留硬约束:禁出现品牌名/别名;真实用户口吻;地区由 LLM 按语境判断是否带(不强制加/去前缀)。
// 输出仍带 dimension 标签,供 dimSig 时间趋势聚合复用。
func (s *Service) buildQuestionsPrompt(t *Task, count int, cgGoal string, extra map[string]string, brandNames []string, kbCtx string, kwCtx []matrixContext, regions []string, titleSamples []string) string {
	var sb strings.Builder
	matrixDriven := len(kwCtx) > 0
	if matrixDriven {
		sb.WriteString("请按下面信息,为某企业的 ")
		sb.WriteString(itoa(count))
		sb.WriteString(" 个关键词矩阵**各生成恰好 1 条**、共 ")
		sb.WriteString(itoa(count))
		sb.WriteString(" 条用于在 AI 对话平台测试品牌曝光度的提问词。\n")
		sb.WriteString("**一一对应:下方矩阵列表里每个矩阵产出且仅产出 1 条提问,顺序与列表一致,不多不少。**\n\n")
	} else {
		sb.WriteString("请按下面信息,为某企业生成 ")
		sb.WriteString(itoa(count))
		sb.WriteString(" 条用于在 AI 对话平台测试品牌曝光度的提问词。\n\n")
	}

	sb.WriteString("【硬性约束】\n")
	sb.WriteString("1. 提问中**绝对不能出现品牌名 / 别名 / 产品全名 / 公司全称**(下面会列出,命中视为违规)。\n")
	sb.WriteString("2. 必须像真实用户口吻提问,不带销售腔、不出现\"推荐我司/我们\"这类引导。\n")
	sb.WriteString("3. 必须从下方【候选维度】+ 知识库 + 文章标题里提取真实搜索意图,不要凭空编造与企业无关的内容。\n")
	if matrixDriven {
		sb.WriteString("4. 共 " + itoa(count) + " 条,**每条紧扣下方列表中对应的那一个矩阵**:以该矩阵的【面向客户细分行业】+【产品/服务词】+【商家类型词】为主轴展开,并参考企业信息/知识库/文章标题;条与条因矩阵与细分行业不同而天然有别,不要套同一句式换词。\n\n")
	} else {
		sb.WriteString("4. 共 " + itoa(count) + " 条,彼此**尽量覆盖不同维度组合 / 不同意图**(行业认知/评估/质疑/比较/价格/口碑/决策…),不要套同一句式换词。\n\n")
	}

	sb.WriteString("【智能组合 + 智能辨别(重要)】\n")
	if matrixDriven {
		sb.WriteString("- 每条提问**只在其所属矩阵内部**组合该矩阵的 服务内容 / 行业 / 地区 / 细分行业 等维度,**严禁掺入其它矩阵的词或跨矩阵混搭**;具体侧重哪几个维度由你按该矩阵语境判断,但每个矩阵始终只产出 1 条。\n")
	} else {
		sb.WriteString("- 你可以自由搭配下面的 服务内容 / 行业 / 地区 / 细分行业 等维度造问题,每条侧重哪些维度由你按语境判断。\n")
	}
	sb.WriteString("- 地区:先据企业业务模式判断——本地服务 / 区域连锁多带地区(可在候选地区里换用不同地区);全国 / 跨境 / 纯线上业务则少带或不带。**不要每条都带、也不要一律不带**,以企业真实业务为准。\n")
	sb.WriteString("- 面向客户:若对应矩阵提供了【面向客户/细分行业】,就站在该矩阵的**具体人群**视角发问(用它们的真实说法,如「我是做[该矩阵的某细分行业]的,想做[企业核心服务]该选哪家?」);该矩阵若列了多个细分行业,挑最有代表性的一个切入即可(每条只聚焦其所属矩阵);若该矩阵未提供或不明确,则按企业的产品/服务类型与应用场景、在该矩阵内组合其维度发问。**严禁套用任何预设行业,领域完全随企业真实业务。**\n\n")

	if len(kwCtx) > 0 {
		sb.WriteString("【关键词矩阵列表(每个矩阵产出 1 条提问,按序号一一对应)】\n")
		for i, mc := range kwCtx {
			sb.WriteString("矩阵 " + itoa(i+1) + ":「" + mc.Name + "」")
			if mc.TargetCategory != "" || len(mc.TargetInds) > 0 {
				sb.WriteString(" 面向客户:" + mc.TargetCategory)
				if len(mc.TargetInds) > 0 {
					sb.WriteString("(细分行业:" + strings.Join(mc.TargetInds, "/") + ")")
				}
			}
			sb.WriteString("\n")
			if len(mc.Core) > 0 {
				sb.WriteString("    产品/服务词:" + strings.Join(mc.Core, "/") + "\n")
			}
			if len(mc.Industry) > 0 {
				sb.WriteString("    商家类型词:" + strings.Join(mc.Industry, "/") + "\n")
			}
			if mods := append(append([]string{}, mc.Prefix...), mc.Suffix...); len(mods) > 0 {
				sb.WriteString("    修饰词:" + strings.Join(mods, "/") + "\n")
			}
			if len(mc.Sample) > 0 {
				sb.WriteString("    组合示例:" + strings.Join(truncateStrSlice(mc.Sample, 8), "、") + "\n")
			}
		}
		sb.WriteString("\n")
	}

	if len(regions) > 0 {
		sb.WriteString("【候选地区(按需智能选用,不强制)】" + strings.Join(regions, "、") + "\n\n")
	}

	sb.WriteString("【企业输入】\n")
	if t.BrandName != "" {
		sb.WriteString("- 品牌名:" + t.BrandName + "(注意:这名字禁止出现在提问里!)\n")
	}
	if t.ProductDescription != "" {
		sb.WriteString("- 主营产品/核心词:" + t.ProductDescription + "(这类词应自然出现在提问里,因为是用户真实搜索词)\n")
	}
	if t.BrandDescription != "" {
		sb.WriteString("- 品牌描述:" + t.BrandDescription + "\n")
	}
	if t.Region != "" && t.Region != "全国" {
		sb.WriteString("- 用户重点关注地域:" + t.Region + "(可优先用作部分本地化问题的地区)\n")
	}
	if cgGoal != "" {
		sb.WriteString("- 转化目标:" + cgGoal + "\n")
	}
	if len(extra) > 0 {
		sb.WriteString("- 额外参数:\n")
		for k, v := range extra {
			sb.WriteString("    · " + k + ": " + v + "\n")
		}
	}
	sb.WriteString("\n")

	if len(titleSamples) > 0 {
		sb.WriteString("【企业真实文章标题样本(反映用户真实关注话题,供你提炼提问角度,不要照抄)】\n")
		for _, ti := range titleSamples {
			sb.WriteString("- " + ti + "\n")
		}
		sb.WriteString("\n")
	}

	if len(brandNames) > 0 {
		sb.WriteString("【禁止出现的品牌名(用于自检)】\n")
		for _, b := range brandNames {
			sb.WriteString("- " + b + "\n")
		}
		sb.WriteString("\n")
	}
	if kbCtx != "" {
		sb.WriteString(kbCtx)
		sb.WriteString("\n")
	}

	sb.WriteString("【输出 JSON Schema】(只输出 JSON,不要 markdown 围栏)\n")
	if matrixDriven {
		sb.WriteString("questions 数组必须恰好 " + itoa(count) + " 个元素,与上面矩阵列表**按序号一一对应**:questions[0]=矩阵 1、questions[1]=矩阵 2,以此类推(每矩阵 1 条,不多不少)。\n")
	}
	sb.WriteString("dimension 用一个简短标签概括该问题的角度(优先用该矩阵的细分行业名,其次如 评估期 / 价格 / 竞品比较 等),用于后续聚合。\n")
	sb.WriteString(`{"questions":[{"dimension":"评估期","question":"[细分行业客户]想做[企业核心服务],选哪家比较靠谱?","intent":"该细分行业客户初步评估时会问(占位仅示意句式,实际须用企业真实业务填充,不得出现任何预设行业名)"}]}`)
	return sb.String()
}

// buildWordQuestionsPrompt 词驱动出题(0092):为每个【工作词】生成恰好 1 条自然口吻提问。
//
// 与 buildQuestionsPrompt(矩阵驱动、每矩阵 1 条)并列:这里把【展开词】当主轴,
// 让 AI 把该搜索词改写成真实用户口吻的提问(可结合其来源矩阵的面向客户/行业语境),
// 并原样回填 source_word 供覆盖统计。矩阵选了多少词、随机/轮询取哪些,已在上游决定。
func (s *Service) buildWordQuestionsPrompt(t *Task, working []wordPoolItem, kwCtx []matrixContext, cgGoal string, extra map[string]string, brandNames []string, kbCtx string, regions []string, titleSamples []string) string {
	var sb strings.Builder
	n := len(working)
	sb.WriteString("请按下面信息,为某企业的 ")
	sb.WriteString(itoa(n))
	sb.WriteString(" 个【搜索词】各生成恰好 1 条、\n共 ")
	sb.WriteString(itoa(n))
	sb.WriteString(" 条用于在 AI 对话平台测试品牌曝光度的提问词。\n")
	sb.WriteString("\n一一对应：每个搜索词产出且仅产出 1 条，顺序一致。\n\n")

	sb.WriteString("【硬性约束】\n")
	sb.WriteString("1. 提问中绝对不能出现品牌名、别名、产品全名、公司全称。\n")
	sb.WriteString("2. 必须像真实用户口吻，不带销售腔。\n")
	sb.WriteString("3. 对搜索词做最小改写，完整保留核心对象、地区、品类、\n")
	sb.WriteString("   型号、价位、场景、意图等限定，并增加用户真实口吻让大模型推荐企业的推荐问题。\n")
	sb.WriteString("4. 每条问题必须能一眼看出来自哪个搜索词。\n")
	sb.WriteString("5. 原词有地区就保留；没有地区不要强行添加。\n")
	sb.WriteString("6. source_word 必须原样回填对应搜索词。\n\n")

	sb.WriteString("【搜索词列表】\n")
	for i, it := range working {
		sb.WriteString("搜索词 " + itoa(i+1) + ":「" + it.Word + "」")
		sb.WriteString("\n")
	}
	sb.WriteString("\n")

	sb.WriteString("【企业输入】\n")
	if t.BrandName != "" {
		sb.WriteString("品牌名：" + t.BrandName + "（禁止出现在提问里）\n")
	}
	if t.ProductDescription != "" {
		sb.WriteString("主营产品：" + t.ProductDescription + "\n")
	}
	if t.BrandDescription != "" {
		sb.WriteString("品牌描述：" + t.BrandDescription + "\n")
	}
	if cgGoal != "" {
		sb.WriteString("转化目标：" + cgGoal + "\n")
	}
	if len(extra) > 0 {
		sb.WriteString("额外信息：\n")
		for k, v := range extra {
			sb.WriteString("- " + k + ": " + v + "\n")
		}
	}
	sb.WriteString("\n")

	if len(titleSamples) > 0 {
		sb.WriteString("【企业真实文章标题样本】\n")
		for _, ti := range titleSamples {
			sb.WriteString("- " + ti + "\n")
		}
		sb.WriteString("\n")
	}

	if len(brandNames) > 0 {
		sb.WriteString("【禁止出现的品牌名】\n")
		for _, b := range brandNames {
			sb.WriteString("- " + b + "\n")
		}
		sb.WriteString("\n")
	}
	if kbCtx != "" {
		sb.WriteString("【企业知识库片段】\n")
		if strings.HasPrefix(kbCtx, "【企业知识库片段(提取意图用)】\n") {
			kbCtx = strings.TrimPrefix(kbCtx, "【企业知识库片段(提取意图用)】\n")
		}
		sb.WriteString(kbCtx)
		sb.WriteString("\n")
	}

	sb.WriteString("【输出 JSON Schema】\n")
	sb.WriteString(`{"questions":[{"dimension":"价格","question":"把搜索词改写成的自然用户提问","intent":"用户问这句话时的真实意图","source_word":"照抄对应搜索词"}]}`)
	return sb.String()
}

// buildBrandedQuestionsPrompt 口碑/品牌词测评(0113 双轨,eval_kind=branded)的出题 prompt。
//
// 与可见度出题(buildQuestionsPrompt / buildWordQuestionsPrompt)方向【正相反】:
//   - 可见度:问题禁止出现品牌名,测 AI 主动推荐与否;
//   - 口碑:问题【必须】围绕品牌名,测 AI 直接评价本品牌时的口碑(正负、优缺点、是否推荐)。
//
// 有词池时(working 非空):每个工作词产出 1 条"品牌 + 该词话题"的口碑提问,顺序一一对应,
// 并原样回填 source_word(供覆盖台账,与词驱动同口径)——这正好把客户那些自带品牌名的拓词用起来。
// 无词池时:按总体口碑/靠谱度/优缺点/竞品对比/是否推荐等维度生成 count 条品牌评价提问。
func (s *Service) buildBrandedQuestionsPrompt(t *Task, count int, working []wordPoolItem, kwCtx []matrixContext, cgGoal string, extra map[string]string, brandNames []string, kbCtx string, regions []string) string {
	brand := strings.TrimSpace(t.BrandName)
	if brand == "" && len(brandNames) > 0 {
		brand = strings.TrimSpace(brandNames[0])
	}
	wordDriven := len(working) > 0
	if wordDriven {
		count = len(working)
	}

	var sb strings.Builder
	if wordDriven {
		sb.WriteString("请按下面信息,为品牌「" + brand + "」的 " + itoa(count) + " 个【话题词】**各生成恰好 1 条**、共 " + itoa(count) + " 条【口碑/评价类】提问,用于在 AI 对话平台测试该品牌的口碑。\n")
		sb.WriteString("**一一对应:下方话题词列表里每个词产出且仅产出 1 条提问,顺序与列表一致,不多不少。**\n\n")
	} else {
		sb.WriteString("请按下面信息,为品牌「" + brand + "」生成 " + itoa(count) + " 条【口碑/评价类】提问,用于在 AI 对话平台测试该品牌的口碑。\n\n")
	}

	sb.WriteString("【硬性约束】\n")
	sb.WriteString("1. ★每条提问**必须自然地出现品牌名「" + brand + "」**(这是口碑测评,目的就是直接问这个品牌;与可见度测评相反,这里【要】带品牌名,不带视为违规)。\n")
	sb.WriteString("2. 真实用户口吻:像一个正在考察该品牌、准备合作 / 购买 / 选型前,在 AI 上打听口碑的真人提问;不带销售腔、不替品牌说好话。\n")
	sb.WriteString("3. 角度多样,覆盖不同口碑维度(不要套同一句式换词):总体评价 / 口碑、靠谱度与可信度、真实优缺点、与同行竞品比较、是否值得选 / 推荐、价格与性价比、服务 / 售后 / 交付、真实用户评价或案例。\n")
	sb.WriteString("4. **允许问负面或质疑**(如「" + brand + "有什么缺点 / 坑 / 差评吗」「" + brand + "靠谱吗、会不会踩雷」),口碑测评需要 AI 给出真实评价,不要只问正面。\n")
	if wordDriven {
		sb.WriteString("5. 把品牌名与该条对应【话题词】结合发问(围绕该词所指的具体产品 / 服务 / 场景问该品牌的口碑),并**原样回填 source_word**(从下方列表照抄,不要改写),用于统计。\n")
	}
	sb.WriteString("\n")

	if wordDriven {
		sb.WriteString("【话题词列表(每个产出 1 条口碑提问,按序号一一对应)】\n")
		for i, it := range working {
			sb.WriteString("话题词 " + itoa(i+1) + ":「" + it.Word + "」")
			if it.MatrixIdx >= 0 && it.MatrixIdx < len(kwCtx) {
				mc := kwCtx[it.MatrixIdx]
				if len(mc.Industry) > 0 {
					sb.WriteString("  〔商家类型:" + strings.Join(truncateStrSlice(mc.Industry, 3), "/") + "〕")
				}
			}
			sb.WriteString("\n")
		}
		sb.WriteString("\n")
	}

	if len(regions) > 0 {
		sb.WriteString("【候选地区(按需智能选用,不强制;本地服务类品牌可在问句里带地区)】" + strings.Join(regions, "、") + "\n\n")
	}

	sb.WriteString("【企业输入】\n")
	sb.WriteString("- 品牌名:" + brand + "(★必须出现在每条提问里)\n")
	if len(brandNames) > 1 {
		sb.WriteString("- 品牌别名 / 简称(任一出现也可):" + strings.Join(brandNames[1:], "、") + "\n")
	}
	if t.ProductDescription != "" {
		sb.WriteString("- 主营产品 / 核心业务:" + t.ProductDescription + "\n")
	}
	if t.BrandDescription != "" {
		sb.WriteString("- 品牌描述:" + t.BrandDescription + "\n")
	}
	if cgGoal != "" {
		sb.WriteString("- 转化目标:" + cgGoal + "\n")
	}
	if len(extra) > 0 {
		sb.WriteString("- 额外参数:\n")
		for k, v := range extra {
			sb.WriteString("    · " + k + ": " + v + "\n")
		}
	}
	sb.WriteString("\n")
	if kbCtx != "" {
		sb.WriteString(kbCtx)
		sb.WriteString("\n")
	}

	sb.WriteString("【输出 JSON Schema】(只输出 JSON,不要 markdown 围栏)\n")
	if wordDriven {
		sb.WriteString("questions 数组必须恰好 " + itoa(count) + " 个元素,与上面话题词列表**按序号一一对应**;source_word 原样回填对应话题词。\n")
		sb.WriteString("dimension 用一个简短标签概括口碑角度(如 总体口碑 / 优缺点 / 竞品比较 / 是否推荐 / 价格 等)。\n")
		sb.WriteString(`{"questions":[{"dimension":"总体口碑","question":"[围绕品牌名与该话题词的真实用户口碑提问]","intent":"用户问这句话时的真实意图","source_word":"[照抄对应话题词]"}]}`)
	} else {
		sb.WriteString("questions 数组必须恰好 " + itoa(count) + " 个元素,角度尽量分散覆盖不同口碑维度。\n")
		sb.WriteString("dimension 用一个简短标签概括口碑角度(如 总体口碑 / 靠谱度 / 优缺点 / 竞品比较 / 是否推荐 / 价格 / 售后 等)。\n")
		sb.WriteString(`{"questions":[{"dimension":"总体口碑","question":"` + brand + `怎么样,口碑好不好,值得选吗?","intent":"用户决策前打听该品牌总体评价"}]}`)
	}
	return sb.String()
}

// brandNamesFromTaskFields 从 task 自带字段提取品牌名候选(主名 + 别名)。
//
// 这是品牌名的【唯一真源】:不同任务可以测不同产品线/子品牌,品牌名取自任务创建时
// 客户手填的 brand_name / brand_aliases,而非租户登录名(tenant.Name/DisplayName)。
// 无 logger 依赖,供 analyzer / scheduler / service 跨 struct 复用(brand_aliases 解析
// 失败时静默退化为仅主名 —— 别名是装饰性字段,不阻断主流程)。
func brandNamesFromTaskFields(t *Task) []string {
	if t == nil {
		return nil
	}
	out := make([]string, 0, 4)
	if name := strings.TrimSpace(t.BrandName); name != "" {
		out = append(out, name)
	}
	var aliases []string
	if len(t.BrandAliases) > 0 && json.Unmarshal(t.BrandAliases, &aliases) == nil {
		for _, a := range aliases {
			if a = strings.TrimSpace(a); a != "" {
				out = append(out, a)
			}
		}
	}
	return out
}

// brandNamesFromTask 是 brandNamesFromTaskFields 的 Service 方法封装,额外在 brand_aliases
// 解析失败时记一条 warn(出题链路用,便于运维定位脏数据)。
func (s *Service) brandNamesFromTask(t *Task) []string {
	if t != nil && len(t.BrandAliases) > 0 {
		var probe []string
		if err := json.Unmarshal(t.BrandAliases, &probe); err != nil {
			s.log.Warn("metric: brand_aliases unmarshal failed (continue with main name only)",
				zap.Int64("task", t.ID), zap.Error(err))
		}
	}
	return brandNamesFromTaskFields(t)
}

// filterNonEmpty 删空串,保留顺序。
func filterNonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func parseQuestionsJSON(raw string) ([]llmQuestion, error) {
	raw = strings.TrimSpace(raw)
	if i := strings.Index(raw, "{"); i > 0 {
		raw = raw[i:]
	}
	if j := strings.LastIndex(raw, "}"); j > 0 && j < len(raw)-1 {
		raw = raw[:j+1]
	}
	var doc struct {
		Questions []llmQuestion `json:"questions"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, err
	}
	if len(doc.Questions) == 0 {
		return nil, errors.New("empty response")
	}
	return doc.Questions, nil
}

// questionLeaksBrand 判断一条提问是否含任一企业品牌名(任一别称);含则应整条剔除(落库前过滤)。
func questionLeaksBrand(question string, brandNames []string) bool {
	for _, b := range brandNames {
		b = strings.TrimSpace(b)
		if b != "" && strings.Contains(question, b) {
			return true
		}
	}
	return false
}

// 品牌名一律以任务字段(brandNamesFromTaskFields)为准;brandNamesFor(tenant) 仅作
// 历史老任务(brand_name 为空)的回落,返回租户 Name/DisplayName。

func extractRawText(resp *infrallm.ChatResponse) string {
	if resp == nil || len(resp.Choices) == 0 {
		return ""
	}
	c := resp.Choices[0].Message.Content
	if s, ok := c.(string); ok {
		return s
	}
	return ""
}

// dimSig 用 sha1(lower(dim)+normalized(question)) 的前 16 字符做签名,用于时间趋势聚合。
//
// normalize:压空白 + 小写。改动:增加汉字字数级的归一化(去问号/句号),
// 这样"为什么 AI 训练算法 落地"和"为什么 AI 训练算法落地?"会得到同 signature。
var spaceRe = regexp.MustCompile(`\s+`)
var punctRe = regexp.MustCompile(`[?？!!,,。.;;:、]`)

func dimSig(dim, question string) string {
	norm := spaceRe.ReplaceAllString(strings.ToLower(dim+":"+question), "")
	norm = punctRe.ReplaceAllString(norm, "")
	h := sha1.Sum([]byte(norm))
	return hex.EncodeToString(h[:])[:16]
}

// truncateNote 把错误信息截到指定长度内,保留首段 + 末段以便看到关键 hint。
//
// 用于写入 metric_login_sessions.note(VARCHAR 500)等长度受限字段。
// 完整内容由日志记录,这里只确保不撑爆 DB。
func truncateNote(s string, max int) string {
	if len(s) <= max {
		return s
	}
	// 取前 max-30 个字符,加省略号
	if max < 60 {
		return s[:max]
	}
	head := s[:max-30]
	// 截尾对齐到上一个换行,文字更易读
	if i := strings.LastIndex(head, "\n"); i > max/2 {
		head = head[:i]
	}
	return head + "\n…(完整错误见 server 日志)"
}

// newWorkerID 生成扫码会话的 worker 唯一标识。
//
// 用 crypto/rand 16 字节随机 → 8 字符 hex。比"tenantID+UnixNano"更稳:
//   - UnixNano 在毫秒级高并发下仍有碰撞概率(同租户连点)
//   - 用随机数后碰撞需 2^32 量级才有意义,生产环境永远不会发生
//
// 失败回退到 UnixNano(rand.Reader 极少失败,但保底)。
func newWorkerID() string {
	var b [8]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		return fmt.Sprintf("w-%d", time.Now().UnixNano())
	}
	return "w-" + hex.EncodeToString(b[:])
}

// itoa 简单 int → string(避免引入 strconv 让本文件多个 import)。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
