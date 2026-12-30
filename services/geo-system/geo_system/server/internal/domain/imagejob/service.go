// service.go 业务编排 + 后台 worker。
//
// 调用入口:Submit(立即落库返回 Job,内部 goroutine 跑 run)。
//
// worker 生命周期:
//   - 用 service 持有的 rootCtx 派生 jobCtx,12 分钟超时(LLM 30s + imagegen 10min + 落库)
//   - app shutdown 时 cancel rootCtx,所有在跑的 worker 会立刻收到 ctx.Done
//   - panic 由 defer recover 收住,只写 failed,不让进程崩
//
// 状态流转: pending → running → succeeded | failed | cancelled
//
// 不依赖外部 MQ:Submit 直接 go run。一旦进程崩,RestartZombies 会把
// status=pending/running 且 updated_at 太老的标 failed,用户可重发任务。
package imagejob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/aiprompt"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/articlecover"
	"github.com/yuanxujie/geo-system/internal/domain/embedding"
	"github.com/yuanxujie/geo-system/internal/domain/imagegen"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/media"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/infra/tenantqueue"
)

// 单个 worker 最长执行时间。比 imagegen 默认 10min 超时大,留出 LLM 改写 + 本地化时间。
const workerDeadline = 12 * time.Minute

// 进程启动时,把 status=pending/running 且 updated_at 超过此阈值的任务标 failed。
// 阈值 > workerDeadline,避免误杀仍在跑的正常任务。
const zombieAfter = 15 * time.Minute

// 图片来源模式:
//   - SourceModeAI:     AI 生图(默认)。走 LLM 改写 prompt + 多米生图 + 本地化。
//   - SourceModeGallery: 从指定图库分类随机选一张已有图片,跳过 AI 与计费,直接用作封面/插图。
const (
	SourceModeAI      = "ai"
	SourceModeGallery = "gallery"
)

// NormalizeSourceMode 归一化来源串:非 "gallery" 一律视作 "ai"(向后兼容老调用方/老队列任务不传)。
func NormalizeSourceMode(s string) string {
	if s == SourceModeGallery {
		return SourceModeGallery
	}
	return SourceModeAI
}

// ImageGenAllowed 该企业是否开通「AI 生图」(image_gen_enabled,默认关闭,迁移 0152)。
// tenants 未装配或读库失败按放行处理(best-effort:门禁失效不放大为链路不可用)。
func (s *Service) ImageGenAllowed(tenantID int64) bool {
	if s == nil || s.tenants == nil {
		return true
	}
	o, err := s.tenants.Get(tenantID)
	if err != nil || o == nil {
		return true
	}
	return o.ImageGenEnabled == 1
}

// EffectiveSourceMode 按企业「AI 生图」开关折算配图来源:开关关闭时 'ai' 一律降级 'gallery'。
// 供 generation/automationexec 在提交生图任务前调用,覆盖存量模板/队列任务里仍存着 'ai' 的情况,
// 让自动链路(自动任务/批量/单篇后台生成)优雅降级为图库选图而不是中途报错。
func (s *Service) EffectiveSourceMode(tenantID int64, want string) string {
	mode := NormalizeSourceMode(want)
	if mode == SourceModeAI && !s.ImageGenAllowed(tenantID) {
		return SourceModeGallery
	}
	return mode
}

// Service 生图任务域服务。
//
// 任一依赖 nil 时 Submit 直接报错"image gen service not configured",
// 不进库 pending 状态,免得前端看到一个永远不会跑的任务。
//
// 生命周期:NewService 内部创建 rootCtx;app.Shutdown 调 Service.Shutdown() 取消它,
// 所有在跑的 worker 会通过 ctx.Done 提前退出。
type Service struct {
	repo        *Repository
	imageGen    *imagegen.Service
	llm         *domainllm.Service
	mediaSvc    *media.Service
	tenants     *tenant.Service
	knowledge   *knowledge.Service
	articles    articleImageStore
	pricing     *pricing.Service // 图片生成扣算力值 + 三方分账(可为 nil)
	tenantQueue *tenantqueue.Coordinator
	uploadsDir  string
	publicBase  string
	// siteBase 平台站点根 URL(cfg.Site.URL,如 https://geo.example.com),用于把相对参考图
	// (企业 Logo /uploads/...)补成外部生图服务可抓取的绝对 URL。与 publicBase 区别:publicBase
	// 是落地结果的相对前缀(/uploads,按白标设计相对 origin 显示),siteBase 是给第三方抓取用的绝对根。
	siteBase string
	// embed 可为 nil。非 nil 时图库选图优先按语义向量(embedding)匹配文章主题(R8 智能选图)。
	embed   *embedding.Service
	log     *zap.Logger
	rootCtx context.Context
	cancel  context.CancelFunc
	jobsMu  sync.Mutex
	jobs    map[int64]context.CancelFunc
}

type articleImageStore interface {
	UpdateCover(tenantID, id int64, coverURL string) error
	ReplaceInlinePlaceholder(tenantID, id int64, seq, newURL string) error
	RemoveInlinePlaceholder(tenantID, id int64, seq string) error
}

// SetEmbedder 注入 embedding 服务(R8 图库语义选图;构造顺序无强依赖,用 setter 避免改构造签名)。
func (s *Service) SetEmbedder(e *embedding.Service) { s.embed = e }

// SetTenantQueue makes image jobs FIFO per enterprise. It is separate from the
// text-model queue: only the short prompt-enhancement call enters the text
// queue, while the long-running image provider call occupies this image queue.
func (s *Service) SetTenantQueue(q *tenantqueue.Coordinator) { s.tenantQueue = q }

// NewService 装配。返回的 Service 自带 rootCtx,调用 Shutdown 取消。
func NewService(
	repo *Repository,
	imageGen *imagegen.Service,
	llm *domainllm.Service,
	mediaSvc *media.Service,
	tenants *tenant.Service,
	knowledgeSvc *knowledge.Service,
	articles *article.Service,
	pricingSvc *pricing.Service,
	uploadsDir, publicBase, siteBase string,
	log *zap.Logger,
) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	rootCtx, cancel := context.WithCancel(context.Background())
	return &Service{
		repo:       repo,
		imageGen:   imageGen,
		llm:        llm,
		mediaSvc:   mediaSvc,
		tenants:    tenants,
		knowledge:  knowledgeSvc,
		articles:   articles,
		pricing:    pricingSvc,
		uploadsDir: uploadsDir,
		publicBase: publicBase,
		siteBase:   strings.TrimRight(strings.TrimSpace(siteBase), "/"),
		log:        log,
		rootCtx:    rootCtx,
		cancel:     cancel,
		jobs:       make(map[int64]context.CancelFunc),
	}
}

func (s *Service) registerJob(jobID int64) context.Context {
	ctx, cancel := context.WithCancel(s.rootCtx)
	s.jobsMu.Lock()
	if s.jobs == nil {
		s.jobs = make(map[int64]context.CancelFunc)
	}
	s.jobs[jobID] = cancel
	s.jobsMu.Unlock()
	return ctx
}

func (s *Service) unregisterJob(jobID int64) {
	s.jobsMu.Lock()
	cancel := s.jobs[jobID]
	delete(s.jobs, jobID)
	s.jobsMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Service) cancelJob(jobID int64) {
	s.jobsMu.Lock()
	cancel := s.jobs[jobID]
	s.jobsMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// ArticleImagesReady 文章配图是否就绪(发布硬门禁用,R13):
// 无在进行(pending/running)的封面/插图生图任务即就绪。返回 (ready, pending任务数, err)。
//
// 与 selfmedia/batchpublish 的「软等待」(等满 30min 仍强发,防生图卡死永久堵队列)是两条不同的线:
// 软等待在 domain 派发流程里、给自动流兜底;本方法只供【手动发布 HTTP handler】做硬门禁,
// 在 handler 层拦住「没生完就点发布」,绝不加进 domain 派发本体(否则会误拦 automationexec 的自动流)。
func (s *Service) ArticleImagesReady(ctx context.Context, tenantID, articleID int64) (bool, int, error) {
	if s == nil || s.repo == nil {
		return true, 0, nil // 服务未装配(测试/降级):不拦
	}
	n, err := s.repo.CountUnfinishedArticleImages(ctx, tenantID, articleID)
	if err != nil {
		return false, 0, err
	}
	return n == 0, int(n), nil
}

// ArticleImagesStatusBatch 批量返回多篇文章的配图未完成任务数(id → pending,0=就绪)。
// 供前端发布模态一次性查询多篇选中文章的配图就绪状态。
func (s *Service) ArticleImagesStatusBatch(ctx context.Context, tenantID int64, articleIDs []int64) (map[int64]int, error) {
	if s == nil || s.repo == nil {
		return map[int64]int{}, nil
	}
	counts, err := s.repo.CountUnfinishedArticleImagesBatch(ctx, tenantID, articleIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int, len(articleIDs))
	for _, id := range articleIDs {
		out[id] = int(counts[id]) // 缺省 0 = 就绪
	}
	return out, nil
}

// ArticleImageStatesBatch 批量返回多篇文章的配图状态(pending/failed/total),供前端展示
// 「生成中 / 部分失败 / 就绪」可见状态(R2「做个状态,是否已做」)。装配未齐时返回空 map(不报错)。
func (s *Service) ArticleImageStatesBatch(ctx context.Context, tenantID int64, articleIDs []int64) (map[int64]ArticleImageState, error) {
	if s == nil || s.repo == nil {
		return map[int64]ArticleImageState{}, nil
	}
	return s.repo.ArticleImageStatesBatch(ctx, tenantID, articleIDs)
}

// Shutdown 取消 rootCtx,通知所有在跑的 worker 退出。app.Shutdown 调用。
func (s *Service) Shutdown() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}

// Ready 装配齐全才返回 true。handler/调用方提前判断,避免空跑入库。
func (s *Service) Ready() bool {
	if s == nil {
		return false
	}
	return s.repo != nil && s.imageGen != nil && s.mediaSvc != nil && strings.TrimSpace(s.uploadsDir) != ""
}

// SubmitInput 创建任务的入参。
//
// PromptRaw 必填(图库用户输入 / 文章标题);article_cover 场景下 Keywords 用来跟 title 拼出更具
// 视觉化的 prompt。Refs 可选,空时若企业有 Logo,worker 会自动注入 Logo 作参考图。
//
// InlineSeq 仅 article_inline 场景使用:对应文章正文里 `![alt](inline://N)` 的 N。
// worker 跑完会用它定位占位符并替换为本地 result_url。该字段会持久化，
// 以便失败、取消或进程重启收尸时仍能删除对应占位符。
type SubmitInput struct {
	TenantID  int64
	UserID    int64
	Scene     Scene
	RelatedID int64
	PromptRaw string
	Keywords  []string // 仅 article_cover 用
	Refs      []string
	Size      string
	Quality   string
	AutoSave  bool
	InlineSeq string // 仅 article_inline 用
	// SourceMode 图片来源:""/"ai"=AI 生图(默认);"gallery"=从图库分类随机选图(跳过 AI 与计费)。
	SourceMode string
	// GalleryCategoryID SourceMode="gallery" 时,从该图库分类(0=默认分类)随机取一张。
	GalleryCategoryID int64
	// SaveCategoryID AutoSave 入库时落到的图库分类(0=默认分类)。仅 SceneGallery 的 AI 生图用
	// (让用户在某分类下生图直接归类);文章封面/插图沉淀一律落默认分类。
	SaveCategoryID int64
}

// Submit 立即落库 + 启动后台 worker,返回新任务。
//
// 返回的 Job 已包含数据库分配的 ID,前端拿着轮询 GET /ai-image-jobs/{id} 即可。
func (s *Service) Submit(ctx context.Context, in SubmitInput) (job *Job, retErr error) {
	// Any submission failure must remove the placeholder because no worker will
	// be able to replace it. Empty inline metadata makes this a no-op for covers
	// and gallery-only jobs.
	defer func() {
		if retErr != nil {
			s.cleanupInline(in.TenantID, in.RelatedID, in.InlineSeq)
		}
	}()
	if !s.Ready() {
		return nil, errors.New("image gen service not configured")
	}
	if in.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	if !in.Scene.Valid() {
		return nil, fmt.Errorf("invalid scene: %s", in.Scene)
	}
	prompt := strings.TrimSpace(in.PromptRaw)
	if prompt == "" {
		return nil, errors.New("prompt required")
	}

	var refsJSON json.RawMessage
	if len(in.Refs) > 0 {
		b, err := json.Marshal(in.Refs)
		if err != nil {
			return nil, fmt.Errorf("marshal refs: %w", err)
		}
		refsJSON = b
	}
	autoSave := int8(0)
	if in.AutoSave {
		autoSave = 1
	}
	// 图库模式:从已有图片随机选,不调 AI、不消耗算力 → 跳过算力预检与扣费。
	gallery := in.SourceMode == SourceModeGallery
	// 企业级「AI 生图」开关硬门禁:关闭时拒绝创建 AI 生图任务(图库模式不受影响)。
	// 常规调用方(handler 403 / EffectiveSourceMode 降级)不会走到这里,这是最后一道兜底。
	if !gallery && !s.ImageGenAllowed(in.TenantID) {
		return nil, errors.New("AI 生图功能未开通,请联系服务方开启")
	}
	// 算力值预检:不足则拒绝创建任务(图库模式免预检)。
	if s.pricing != nil && !gallery {
		if err := s.pricing.EnsureCreditEnough(in.TenantID, pricing.ActionImage, 1); err != nil {
			return nil, err
		}
	}
	job = &Job{
		TenantID:  in.TenantID,
		UserID:    in.UserID,
		Scene:     string(in.Scene),
		RelatedID: in.RelatedID,
		InlineSeq: in.InlineSeq,
		PromptRaw: prompt,
		Refs:      refsJSON,
		Size:      in.Size,
		Quality:   in.Quality,
		AutoSave:  autoSave,
		Status:    string(StatusPending),
	}
	if err := s.repo.Create(ctx, job); err != nil {
		return nil, fmt.Errorf("create job: %w", err)
	}
	// 扣算力值 + 三方分账;失败则标 job failed 并返回,不启动 worker(job 失败时 fail() 退款)。
	// 图库模式不扣费。
	if s.pricing != nil && !gallery {
		if _, err := s.pricing.ChargeCreditConsume(in.TenantID, pricing.ActionImage, "image_job", job.ID, in.UserID); err != nil {
			s.fail(job.ID, "算力值扣费失败", err)
			if errors.Is(err, pricing.ErrInsufficientCredits) {
				return nil, s.pricing.CreditShortfallAfterCharge(in.TenantID, pricing.ActionImage, 1)
			}
			return nil, err
		}
	}

	// 拷一份关键字段给 worker,避免 caller 修改 in.Refs 影响后台执行。
	jobCtx := s.registerJob(job.ID)
	go s.run(runParams{
		jobID:        job.ID,
		scene:        in.Scene,
		tenantID:     in.TenantID,
		userID:       in.UserID,
		relatedID:    in.RelatedID,
		raw:          prompt,
		keywords:     append([]string(nil), in.Keywords...),
		refs:         append([]string(nil), in.Refs...),
		size:         in.Size,
		quality:      in.Quality,
		autoSave:     in.AutoSave,
		inlineSeq:    in.InlineSeq,
		sourceMode:   in.SourceMode,
		galleryCatID: in.GalleryCategoryID,
		saveCatID:    in.SaveCategoryID,
		workerCtx:    jobCtx,
	})

	return job, nil
}

// runParams 后台 worker 的入参。用结构体而非长位置参数列表,避免新增来源模式后参数膨胀难读。
type runParams struct {
	jobID        int64
	scene        Scene
	tenantID     int64
	userID       int64
	relatedID    int64
	raw          string
	keywords     []string
	refs         []string
	size         string
	quality      string
	autoSave     bool
	inlineSeq    string
	sourceMode   string // ""/"ai" 或 "gallery"
	galleryCatID int64  // gallery 模式:从该分类随机取图
	saveCatID    int64  // auto_save 入库分类
	workerCtx    context.Context
}

// Cancel stops a pending/running image job, refunds its charge and removes the
// corresponding inline marker. A late provider response cannot overwrite the
// cancelled terminal state because success/failure transitions are CAS-guarded.
func (s *Service) Cancel(ctx context.Context, tenantID, id int64) (*Job, error) {
	job, err := s.repo.Get(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	if Status(job.Status).IsTerminal() {
		if Status(job.Status) == StatusCancelled {
			s.cleanupInline(job.TenantID, job.RelatedID, job.InlineSeq)
		}
		return job, nil
	}
	changed, err := s.repo.Cancel(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	if !changed {
		return s.repo.Get(ctx, tenantID, id)
	}
	s.cancelJob(id)
	if s.pricing != nil {
		_ = s.pricing.RefundByRef("image_job", id)
	}
	s.cleanupInline(job.TenantID, job.RelatedID, job.InlineSeq)
	job.Status = string(StatusCancelled)
	job.ErrorMessage = "任务已取消"
	return job, nil
}

// Get 查询任务详情(强制租户隔离)。
func (s *Service) Get(ctx context.Context, tenantID, id int64) (*Job, error) {
	return s.repo.Get(ctx, tenantID, id)
}

// List 列表查询(handler 直接透传 query 参数)。
func (s *Service) List(ctx context.Context, opts ListOpts) ([]*Job, int64, error) {
	return s.repo.List(ctx, opts)
}

// FindRunning 给前端"原地恢复"用:同 tenant+scene+related 下取最近一条非终态任务。
// 没有时返回 (nil, nil),不是 not found 错误,handler 直接返回 null 即可。
func (s *Service) FindRunning(ctx context.Context, tenantID int64, scene Scene, relatedID int64) (*Job, error) {
	rows, _, err := s.repo.List(ctx, ListOpts{
		TenantID:  tenantID,
		Scene:     string(scene),
		RelatedID: relatedID,
		Limit:     20,
	})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		st := Status(r.Status)
		if !st.IsTerminal() {
			return r, nil
		}
	}
	return nil, nil
}

// RestartZombies 进程启动时调用,把上次崩溃留下的非终态任务标 failed。
// 不重新拉起任务:用户在前端会看到"已失败,请重试",自行决定是否再发。
func (s *Service) RestartZombies(ctx context.Context) error {
	rows, err := s.repo.FindZombies(ctx, zombieAfter)
	if err != nil {
		return err
	}
	now := time.Now()
	for _, r := range rows {
		changed, err := s.repo.PatchActive(ctx, r.ID, map[string]any{
			"status":        string(StatusFailed),
			"error_message": "服务已重启,生图任务被中断,请重新发起",
			"completed_at":  now,
		})
		if err != nil {
			s.log.Warn("imagejob restart zombie failed",
				zap.Int64("job_id", r.ID), zap.Error(err))
			continue
		}
		if !changed {
			continue
		}
		// 与正常失败路径(s.fail)对齐:已扣费的僵尸任务被标 failed 后必须退费,否则进程重启/部署即漏退、
		// 客户被白扣算力。RefundByRef 幂等且安全:图库模式从未扣费→no-op;已退过→跳过;node 形态自动双账本冲销。
		if s.pricing != nil {
			_ = s.pricing.RefundByRef("image_job", r.ID)
		}
		s.cleanupInline(r.TenantID, r.RelatedID, r.InlineSeq)
	}
	if n := len(rows); n > 0 {
		s.log.Info("imagejob restart zombies marked failed", zap.Int("count", n))
	}
	return nil
}

// run 后台 worker。panic 由 defer recover 收住。
//
// inlineSeq 仅 SceneArticleInline 使用:跑完后用来把文章里的 ![alt](inline://N) 替换为 result_url。
func (s *Service) run(p runParams) {
	// 解构到既有局部变量名,保持下方 AI 生图主链路改动面最小;新增逻辑只在「图库模式」分支。
	jobID, scene, tenantID, userID, relatedID := p.jobID, p.scene, p.tenantID, p.userID, p.relatedID
	raw, keywords, refs := p.raw, p.keywords, p.refs
	size, quality, autoSave, inlineSeq := p.size, p.quality, p.autoSave, p.inlineSeq
	defer s.unregisterJob(jobID)

	defer func() {
		if r := recover(); r != nil {
			s.log.Error("imagejob worker panic",
				zap.Any("recover", r), zap.Int64("job_id", jobID))
			_, _ = s.repo.PatchActive(context.Background(), jobID, map[string]any{
				"status":        string(StatusFailed),
				"error_message": "生图任务异常终止,请重试",
				"completed_at":  time.Now(),
			})
			// 与正常失败路径(s.fail)对齐:panic 标 failed 后补一次幂等退费,避免已扣费任务异常终止却不退、
			// 客户被白扣算力。RefundByRef 幂等:图库模式 no-op、已退跳过、node 自动双账本冲销。
			if s.pricing != nil {
				_ = s.pricing.RefundByRef("image_job", jobID)
			}
			s.cleanupInline(tenantID, relatedID, inlineSeq)
		}
	}()

	// 排队期间保持 pending；拿到本企业图片槽后才进入 running，并从此刻开始计算 12 分钟执行预算。
	workerCtx := p.workerCtx
	if workerCtx == nil {
		workerCtx = s.rootCtx
	}
	lease, err := s.tenantQueue.Acquire(workerCtx, tenantID)
	if err != nil {
		s.failRun(p, "配图排队被中断,请重试", err)
		return
	}
	defer lease.Release()
	ctx, cancel := context.WithTimeout(lease.Context(workerCtx), workerDeadline)
	defer cancel()

	// 1) 标 running + started_at
	now := time.Now()
	active, err := s.repo.PatchActive(ctx, jobID, map[string]any{
		"status":     string(StatusRunning),
		"started_at": now,
		"progress":   5,
	})
	if err != nil {
		s.failRun(p, "配图任务启动失败,请重试", err)
		return
	} else if !active {
		return
	}

	// 图库模式:从指定分类随机选一张已有图片,跳过 AI 生图/本地化/计费,直接用作封面或正文插图。
	if p.sourceMode == SourceModeGallery {
		s.runGallery(ctx, p)
		return
	}

	// 2) 加载企业上下文 + 知识库片段(失败不影响主链路,只是 prompt 没那么贴行业)
	orgCtx := aiprompt.LoadOrgContext(s.tenants, tenantID)
	var enhanced string
	switch scene {
	case SceneArticleCover:
		enhanced = enhanceArticleCoverPrompt(ctx, s.llm, tenantID, raw, keywords, orgCtx)
	case SceneArticleInline:
		// 正文插图复用 gallery 的五要素扩写配方:与封面不同,正文插图不强制 16:9,
		// 也允许细节更具体 — 由 LLM 按描述生成符合文章语境的画面。
		kb := aiprompt.LoadKnowledgeSnippets(ctx, s.knowledge, tenantID,
			strings.TrimSpace(raw+" "+orgCtx.Industry), 3)
		enhanced = enhanceGalleryPrompt(ctx, s.llm, tenantID, raw, orgCtx, kb)
	default:
		kb := aiprompt.LoadKnowledgeSnippets(ctx, s.knowledge, tenantID,
			strings.TrimSpace(raw+" "+orgCtx.Industry), 3)
		enhanced = enhanceGalleryPrompt(ctx, s.llm, tenantID, raw, orgCtx, kb)
	}

	// 3) 若调用方没传 refs 且企业有 Logo,自动注入 Logo。
	//
	// 例外:正文插图(article_inline)不强加 Logo 参考 — 一篇文章 2-4 张插图全带 Logo
	//      会让正文显得像广告海报合集,且 Logo 也不该出现在抽象插画场景里。
	// logoInjected 只在「本函数自动注入了企业 Logo」时为真,不依赖绝对化前的 refs[0] 比较 ——
	// 否则当调用方传入多张参考图(首张恰为 Logo)且 siteBase 未配致 Logo 被丢弃时,会误加 Logo 提示。
	// 自动注入是唯一会让 refs[0]=Logo 的路径(调用方传的 refs 来自图库生图,UI 不下发 refs)。
	logoInjected := false
	if scene != SceneArticleInline && len(refs) == 0 && orgCtx.LogoURL != "" {
		refs = []string{orgCtx.LogoURL}
		logoInjected = true
	}

	// 把参考图(企业 Logo / 用户外链)补成外部生图服务(多米)可抓取的绝对 URL,补不全的丢弃。
	// 修复「封面经常失败」根因:Logo 按白标设计存的是相对 /uploads/... 路径,直接塞给多米其服务器
	// 抓不到 → 带 Logo 的封面长期失败(正文插图不注入 Logo 故无此问题)。
	refs = absolutizeImageRefs(refs, s.siteBase)

	// Logo 使用约束只在 Logo 参考图确实被保留(绝对化成功)后才追加;否则 prompt 会提到一张
	// 并未传入的「第 1 张参考图」,误导模型。站点根未配 → Logo 被丢弃 → 不加提示,封面照常生成。
	if logoInjected && len(refs) > 0 {
		enhanced = appendLogoHint(enhanced, orgCtx.Name)
	} else if logoInjected {
		// Logo 注入了却在绝对化后被丢弃:siteBase(cfg.Site.URL)未配或非法,外部生图服务抓不到相对路径。
		// 不是硬错误(封面会无 Logo 照常出图),但运维该感知——否则封面长期"少品牌"且无人察觉。
		s.log.Warn("imagejob: 企业 Logo 参考图被丢弃(站点根 URL 未配置或非法,无法绝对化),本次封面将不含 Logo",
			zap.Int64("job_id", jobID), zap.Int64("tenant", tenantID),
			zap.String("logo_url", orgCtx.LogoURL), zap.String("site_base", s.siteBase))
	}

	_, _ = s.repo.PatchActive(ctx, jobID, map[string]any{
		"prompt_enhanced": enhanced,
		"progress":        15,
	})

	// 4) 调 imagegen 提交+轮询多米
	r, err := s.imageGen.Generate(ctx, imagegen.GenerateInput{
		TenantID: tenantID,
		Prompt:   enhanced,
		Size:     size,
		Quality:  quality,
		Refs:     refs,
		// 白嫖根治:job.ID 作中心 serve-time 扣费 ref。图片在创建任务时已按 image_job/job.ID 扣过
		// (含 fed 回中心),故此处中心 serve-time 扣费幂等命中→no-op;价值在于防"绕过 imagejob 直打
		// /node/image/generate"白嫖。失败仍由 s.fail→RefundByRef("image_job") 退中心。
		BillAction: pricing.ActionImage,
		BillRefID:  jobID,
	})
	if err != nil {
		s.failRun(p, "生图失败,请稍后重试", err)
		return
	}
	_, _ = s.repo.PatchActive(ctx, jobID, map[string]any{
		"duomi_task_id": r.TaskID,
		"progress":      75,
	})

	// 5) 本地化:把第三方 URL 下载 + 智能压缩到本地 uploads,避免 24-72h 失效死链
	loc, err := articlecover.LocalizeRemoteImage(ctx, s.uploadsDir, s.publicBase, tenantID, r.URL)
	if err != nil {
		s.failRun(p, "生图成功但本地化失败,请重试", err)
		return
	}
	_, _ = s.repo.PatchActive(ctx, jobID, map[string]any{
		"result_url": loc.PublicURL,
		"progress":   90,
	})

	// Win the database race with Cancel before any durable media/article side
	// effect. A cancelled job cannot enter finalizing, while a claimed worker is
	// allowed to finish the short commit section without a late cancel undoing it.
	if !s.beginFinalizing(p) {
		return
	}

	// 6) auto_save → 落图库
	var mediaID int64
	if autoSave {
		name := truncateRune(enhanced, 64)
		switch scene {
		case SceneArticleCover:
			name = "文章封面 · " + truncateRune(raw, 24)
		case SceneArticleInline:
			name = "文章插图 · " + truncateRune(raw, 24)
		}
		item, err := s.mediaSvc.Create(media.CreateInput{
			TenantID:   tenantID,
			Kind:       media.KindImage,
			Name:       name,
			URL:        loc.PublicURL,
			MIME:       loc.MIME,
			SizeBytes:  loc.SizeBytes,
			Source:     media.SourceAIGenerated,
			CategoryID: p.saveCatID, // 图库 AI 生图归到用户所选分类;文章封面/插图沉淀落默认(0)
			Prompt:     enhanced,
			CreatedBy:  userID,
		})
		if err != nil {
			s.log.Warn("imagejob save media failed", zap.Int64("job_id", jobID), zap.Error(err))
		} else {
			mediaID = item.ID
		}
	}

	// 7) 文章封面场景:回写 article.cover_url
	if scene == SceneArticleCover && relatedID > 0 && s.articles != nil {
		if err := s.articles.UpdateCover(tenantID, relatedID, loc.PublicURL); err != nil {
			s.failRun(p, "配图已生成但插入文章失败,可正常发布或补图", err)
			return
		}
	}

	// 7') 文章正文插图:把 ![alt](inline://N) 替换成本地 result_url。
	// 插入失败时任务标 failed 并清理占位符，正文成功状态保持不变。
	if scene == SceneArticleInline && relatedID > 0 && inlineSeq != "" && s.articles != nil {
		if err := s.articles.ReplaceInlinePlaceholder(tenantID, relatedID, inlineSeq, loc.PublicURL); err != nil {
			s.failRun(p, "配图已生成但插入正文失败,可正常发布或补图", err)
			return
		}
	}

	// 8) 标 succeeded
	completed := time.Now()
	patch := map[string]any{
		"status":       string(StatusSucceeded),
		"progress":     100,
		"completed_at": completed,
	}
	if mediaID > 0 {
		patch["media_id"] = mediaID
	}
	if _, err := s.repo.PatchActive(ctx, jobID, patch); err != nil {
		s.log.Warn("imagejob mark success failed", zap.Int64("job_id", jobID), zap.Error(err))
	}
}

// runGallery 图库模式 worker:从指定图库分类随机取一张已有图片,直接用作封面 / 正文插图。
//
// 与 AI 生图的区别:图库图本就是企业自己的素材,已是本地 URL —— 跳过 LLM 改写、多米生图、
// 本地化下载、auto_save 落库(图本来就在库里),也不消耗算力(Submit 已跳过计费)。
//
// 分类为空时标 failed 并给「请先上传图片」提示。正常路径已在提交入口(单篇/批量 handler)预校验
// 分类非空,这里是并发竞态(校验后图被删空)下的兜底,保证不会留下半截任务。
func (s *Service) runGallery(ctx context.Context, p runParams) {
	if s.mediaSvc == nil {
		s.failRun(p, "图库服务未就绪,请稍后重试", errors.New("media service nil"))
		return
	}
	// 智能选图:文章主题 = 标题 + 关键词。三级选图:
	//   ① 语义向量(R8,embedding 余弦,解决同义/改写词失配)→ ② 关键词标注匹配(0117)→ ③ 随机。
	query := strings.TrimSpace(p.raw + " " + strings.Join(p.keywords, " "))
	var item *media.Item
	if s.embed != nil && query != "" {
		if sig := s.embed.Signature(p.tenantID); sig != "" {
			if vecs, eerr := s.embed.Embed(ctx, p.tenantID, []string{query}); eerr == nil && len(vecs) > 0 && len(vecs[0]) > 0 {
				if it, perr := s.mediaSvc.PickByEmbedding(p.tenantID, p.galleryCatID, vecs[0], sig); perr == nil {
					item = it
				} else {
					s.log.Warn("imagejob(gallery) embedding pick failed, fallback keyword",
						zap.Int64("job_id", p.jobID), zap.Error(perr))
				}
			}
		}
	}
	if item == nil {
		it, aerr := s.mediaSvc.PickByAnnotation(p.tenantID, p.galleryCatID, query)
		if aerr != nil {
			s.log.Warn("imagejob(gallery) keyword pick failed, fallback random",
				zap.Int64("job_id", p.jobID), zap.Error(aerr))
			it = nil
		}
		item = it
	}
	if item == nil {
		// 向量/关键词均未命中(或未启用标注)→ 回落原随机选图。
		var rerr error
		item, rerr = s.mediaSvc.GetRandomByCategory(p.tenantID, p.galleryCatID)
		if rerr != nil {
			s.failRun(p, "图库选图失败,请重试", rerr)
			return
		}
	}
	if item == nil {
		s.failRun(p, "该图库分类暂无图片,请先往该分类上传图片后再生成", nil)
		return
	}
	if !s.beginFinalizing(p) {
		return
	}

	// 回写封面 / 替换正文占位符(图库图已是本地 URL,无需本地化/落库)。
	// 回写失败仅把图片任务标 failed，文章正文仍成功；正文占位符会被清理。
	if p.scene == SceneArticleCover && p.relatedID > 0 && s.articles != nil {
		if err := s.articles.UpdateCover(p.tenantID, p.relatedID, item.URL); err != nil {
			s.failRun(p, "配图已选择但插入文章失败,可正常发布或补图", err)
			return
		}
	}
	if p.scene == SceneArticleInline && p.relatedID > 0 && p.inlineSeq != "" && s.articles != nil {
		if err := s.articles.ReplaceInlinePlaceholder(p.tenantID, p.relatedID, p.inlineSeq, item.URL); err != nil {
			s.failRun(p, "配图已选择但插入正文失败,可正常发布或补图", err)
			return
		}
	}

	if _, err := s.repo.PatchActive(ctx, p.jobID, map[string]any{
		"status":       string(StatusSucceeded),
		"result_url":   item.URL,
		"media_id":     item.ID,
		"progress":     100,
		"completed_at": time.Now(),
	}); err != nil {
		s.log.Warn("imagejob(gallery) mark success failed", zap.Int64("job_id", p.jobID), zap.Error(err))
	}
}

// fail 统一失败处理:对外仅给可读 message,不暴露模型 / token / 内部错误细节(符合 portal 规范)。
// 内部错误日志保留 err.Error() 用于排查。
func (s *Service) fail(jobID int64, userMsg string, internalErr error) {
	s.log.Warn("imagejob failed",
		zap.Int64("job_id", jobID),
		zap.String("user_msg", userMsg),
		zap.Error(internalErr))
	changed := true
	if s.repo != nil {
		changed, _ = s.repo.PatchActive(context.Background(), jobID, map[string]any{
			"status":        string(StatusFailed),
			"error_message": userMsg,
			"completed_at":  time.Now(),
		})
	}
	// 任务失败 → 退还已扣算力值 + 回收代理分账(无扣费记录则 no-op)。
	if changed && s.pricing != nil {
		_ = s.pricing.RefundByRef("image_job", jobID)
	}
}

// failRun terminalizes an image job and removes its unresolved inline marker.
// The article itself remains successful and publishable; the failed job is
// retained so the UI can show a non-blocking warning and offer manual repair.
func (s *Service) failRun(p runParams, userMsg string, internalErr error) {
	if p.workerCtx != nil && errors.Is(p.workerCtx.Err(), context.Canceled) {
		s.cancelRun(p)
		return
	}
	s.fail(p.jobID, userMsg, internalErr)
	s.cleanupInline(p.tenantID, p.relatedID, p.inlineSeq)
}

func (s *Service) beginFinalizing(p runParams) bool {
	if p.workerCtx != nil && errors.Is(p.workerCtx.Err(), context.Canceled) {
		s.cancelRun(p)
		return false
	}
	if s.repo == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	changed, err := s.repo.BeginFinalizing(ctx, p.jobID)
	if err != nil {
		s.failRun(p, "配图已生成但提交结果失败,请重试", err)
		return false
	}
	return changed
}

func (s *Service) cancelRun(p runParams) {
	if s.repo != nil {
		_, _ = s.repo.Cancel(context.Background(), p.tenantID, p.jobID)
	}
	if s.pricing != nil {
		_ = s.pricing.RefundByRef("image_job", p.jobID)
	}
	s.cleanupInline(p.tenantID, p.relatedID, p.inlineSeq)
}

func (s *Service) cleanupInline(tenantID, articleID int64, seq string) {
	if s == nil || s.articles == nil || tenantID <= 0 || articleID <= 0 || strings.TrimSpace(seq) == "" {
		return
	}
	if err := s.articles.RemoveInlinePlaceholder(tenantID, articleID, seq); err != nil {
		s.log.Warn("imagejob remove failed inline placeholder",
			zap.Int64("tenant_id", tenantID), zap.Int64("article_id", articleID),
			zap.String("seq", seq), zap.Error(err))
	}
}

// truncateRune 按字符截断,避免在多字节中间切开破坏 utf8。
func truncateRune(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

// absolutizeImageRefs 把参考图 URL 规整为外部生图服务(多米)可抓取的绝对 URL。
//
// 规则:
//   - 已是 http(s):// 绝对 URL → 原样保留。
//   - 以 "/" 开头的站内相对路径(如企业 Logo /uploads/...)→ 用 siteBase(平台站点根)补全;
//     siteBase 为空(本地开发 / 未配 cfg.Site.URL)无法补全 → 丢弃,不把相对路径塞给抓不到的外部服务。
//   - 其它无法可靠绝对化的怪 URL → 丢弃。
//
// 设计取舍:宁可丢掉一张抓不到的参考图(顶多封面少了 Logo),也不让整条生图链路被它拖垮。
// 这是「封面经常失败」的根因修复 —— 封面强制注入 Logo 参考图,而 Logo 存的是相对路径。
func absolutizeImageRefs(refs []string, siteBase string) []string {
	base := strings.TrimRight(strings.TrimSpace(siteBase), "/")
	// 防御:cfg.Site.URL 被误配成无 scheme 的裸 host(如 "www.yxjai.cn")时,base+"/uploads/..."
	// 会拼出 "www.yxjai.cn/uploads/..." 这种上游抓不到的非法 URL。这里统一补 https://,保证产出绝对 URL。
	if base != "" && !strings.Contains(base, "://") {
		base = "https://" + base
	}
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		r = strings.TrimSpace(r)
		switch {
		case r == "":
			continue
		case strings.HasPrefix(r, "http://"), strings.HasPrefix(r, "https://"):
			out = append(out, r)
		case strings.HasPrefix(r, "//"):
			// 协议相对 URL(//host/path):不能 base+r 拼(会拼成 base//host),直接补 https。
			out = append(out, "https:"+r)
		case strings.HasPrefix(r, "/"):
			if base != "" {
				out = append(out, base+r)
			}
		}
	}
	return out
}
