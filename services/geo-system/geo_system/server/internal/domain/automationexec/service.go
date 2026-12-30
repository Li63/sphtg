// Package automationexec 把一条审核通过的 automation_template 翻译成一次完整运行:
//
//  1. 认领执行(automation.ClaimRun:计划槽唯一,根治 cron 重入/多实例双跑;run_seq 持久轮换游标)
//  2. 按策略选关键词矩阵/提示词/转化目标,选一个聚焦长尾词(全部按 run_seq 轮换,逐轮覆盖)
//  3. 计费预检(先于一切 LLM 调用)→ 生成 1 篇文章(generation.Stream + 静默回调)
//  4. 逐段扣费:失败绝不吞错 —— 文章不批准、不派发,本轮记失败
//  5. 文章标 approved(归属 automation_template_id 已随 INSERT 原子写入)+ 按开关提交异步生图
//  6. 写「渠道发布意图」(automation_publish_intents),后台 worker 异步执行+退避重试
//  7. 落 last_run_at / last_success_at;任何阶段失败落 run.error + 模板 last_error(门户可见)
//
// 注:旧的"平台规则发文(体系A,go-rod 浏览器逐账号发布)"已于 2026-05 下线。
//
// 失败策略:
//   - 关键词/提示词缺失、企业生命周期不合规 → 直接失败,不创建文章
//   - 生成失败 → 逐次冲销中心预扣,未落库的临时错误最多重试两次
//   - 扣费失败 → 整次 Run 失败,文章保持待审不外发(旧版吞错继续发布=白嫖口子,已根治)
//   - 渠道派发 → 意图行持久化,worker 重试;建记录前的瞬时失败不再永久漏发
package automationexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/automation"
	"github.com/yuanxujie/geo-system/internal/domain/customsite"
	"github.com/yuanxujie/geo-system/internal/domain/generation"
	"github.com/yuanxujie/geo-system/internal/domain/imagejob"
	"github.com/yuanxujie/geo-system/internal/domain/keywordgroup"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/meiti"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
	"github.com/yuanxujie/geo-system/internal/domain/sensitivephrase"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/titlebrand"
)

// Service 自动任务执行器。
type Service struct {
	autos    *automation.Service
	kwGroups *keywordgroup.Service
	gen      *generation.Service
	articles *article.Service
	// llm 用于标题等独立模型调用；客户二次分析由 generation 在企业租约内执行。可 nil(降级跳过)。
	llm *domainllm.Service
	// imageJob 可为 nil(测试场景);非 nil 且 template.AutoCover==1 时提交异步生图任务
	imageJob *imagejob.Service
	// mediaSquare 可为 nil;非 nil 且模板配置启用了媒体广场时,
	// 文章 approved 后会按配置创建 publish_records(pending 待超管审核)
	mediaSquare *meiti.Service
	// selfmedia 可为 nil;非 nil 且模板配置启用了自媒体通道时,文章 approved 后按账号派发
	// 发布记录(免审免费),实际浏览器发文由 selfmedia 对账循环执行(配图门禁等图齐再发)。
	// app 装配顺序上 selfmedia 晚于本服务构造,经 SetSelfmedia 注入。
	selfmedia *selfmedia.Service
	// customsite 可为 nil;非 nil 且模板配置启用了自定义站点通道时,文章 approved 后按站点派发
	// 发布记录(免审免费),实际 HTTP 直发由 customsite 对账循环执行。经 SetCustomsite 注入。
	customsite *customsite.Service
	// pricing 可为 nil(测试场景跳过计费)。自动任务生成文章与手动生成同口径计费:
	// 客户扣算力 + 三方分账;节点模式下中心 serve-time 幂等强扣代理批发(白嫖根治)。
	pricing *pricing.Service
	// tenants 可为 nil(测试场景)。仅在模板开了「标题带品牌词」时,用于取企业品牌名(org.Name)做标题改写。
	// 经 SetTenants 注入(构造顺序无强依赖,用 setter 避免改构造签名波及其它调用方)。
	tenants *tenant.Service
	// sensitive 可为 nil(测试场景/未装配时静默跳过)。模板挂了「敏感话术模板」时,每次运行现解析
	// sensitive_template_ids → 展开合并词表 → 注入 generation.Req.SensitivePhrases(迁移 0154/0156)。
	// 经 SetSensitive 注入。
	sensitive *sensitivephrase.Service
	log       *zap.Logger
	wechat    WechatNotifier // 微信公众号推送钩子(自动任务完成);app.go 注入;nil=不推送
	// intentStop 发布意图 worker 的停止信号(Start 创建,Stop 关闭;nil=未启动)。
	intentStop chan struct{}
}

// SetSensitive 注入敏感话术模板服务(展开自动任务所选模板的禁用词)。
func (s *Service) SetSensitive(svc *sensitivephrase.Service) { s.sensitive = svc }

// sensitivePhrasesFor 解析模板的 sensitive_template_ids 并展开合并词表。
// 服务未装配/未挂模板/解析失败一律返回 nil(生成不受影响,best-effort;失败仅 warn 留痕)。
func (s *Service) sensitivePhrasesFor(t *automation.Template) []string {
	if s.sensitive == nil || len(t.SensitiveTemplateIDs) == 0 {
		return nil
	}
	var ids []int64
	if err := json.Unmarshal(t.SensitiveTemplateIDs, &ids); err != nil || len(ids) == 0 {
		return nil
	}
	phrases, err := s.sensitive.PhrasesForTemplates(t.TenantID, ids)
	if err != nil {
		s.log.Warn("automationexec: 展开敏感话术模板失败(本次运行不注入禁用词)",
			zap.Int64("template_id", t.ID), zap.Error(err))
		return nil
	}
	return phrases
}

// WechatNotifier 自动任务执行完成的微信公众号推送钩子。由 app.go 注入 wechatmp.Service;nil=不推送。
type WechatNotifier interface {
	NotifyAutomationDone(ctx context.Context, tenantID int64, taskName, articleTitle, path string)
}

// SetWechatNotifier 注入微信公众号推送钩子(自动任务完成推送运营关注者)。
func (s *Service) SetWechatNotifier(n WechatNotifier) { s.wechat = n }

func NewService(
	autos *automation.Service,
	kwGroups *keywordgroup.Service,
	gen *generation.Service,
	articles *article.Service,
	imageJob *imagejob.Service,
	mediaSquare *meiti.Service,
	pricingSvc *pricing.Service,
	llm *domainllm.Service,
	log *zap.Logger,
) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{
		autos: autos, kwGroups: kwGroups, gen: gen,
		articles: articles, imageJob: imageJob,
		mediaSquare: mediaSquare, pricing: pricingSvc, llm: llm, log: log,
	}
}

// SetSelfmedia 注入自媒体发文服务(构造顺序晚于本服务,故用 setter)。
func (s *Service) SetSelfmedia(sm *selfmedia.Service) { s.selfmedia = sm }

// SetCustomsite 注入自定义站点发布服务(构造顺序晚于本服务,故用 setter;迁移 0169)。
func (s *Service) SetCustomsite(cs *customsite.Service) { s.customsite = cs }

// SetTenants 注入租户服务(用于「标题带品牌词」取企业品牌名)。
func (s *Service) SetTenants(t *tenant.Service) { s.tenants = t }

// rotIndex 持久游标 → 候选下标:seq 从 1 起(ClaimRun 先 +1),首轮命中第 0 个,逐轮 +1 环绕全覆盖。
func rotIndex(seq int64, n int) int {
	if n <= 0 {
		return 0
	}
	idx := int((seq - 1) % int64(n))
	if idx < 0 {
		idx += n
	}
	return idx
}

const maxEmptyGenRetries = 2

// GenBudget 预留全部正文尝试,外加退避、标题优化、面向客户分析与落库派发余量。
func GenBudget(wordCountRange string) time.Duration {
	_ = wordCountRange
	return time.Duration(maxEmptyGenRetries+1)*generation.SingleCallTimeout(30*time.Minute) + 5*time.Minute
}

func genRetryBackoff(retryIdx int) time.Duration {
	return 3 * time.Second << retryIdx
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
	return ctx.Err()
}

func isRetryableGenerationError(parentCtx context.Context, err error) bool {
	if parentCtx != nil && parentCtx.Err() != nil {
		return false
	}
	if err == nil {
		return true
	}
	var inputErr *generation.InputValidationError
	if errors.As(err, &inputErr) {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, permanent := range []string{
		"算力", "余额不足", "http 402", "http 400", "http 401", "http 403", "http 404",
		"central llm stream: 400", "central llm stream: 401", "central llm stream: 402",
		"central llm stream: 403", "central llm stream: 404", "节点授权无效",
		"save article:",
		"提示词模板不可用", "template: record not found", "internal prompt", "encrypted template",
		"select llm provider", "llm provider service unavailable", "tenant_id required",
		"prompt_template_id or prompt_code required", "文章二次优化暂不可用", "生成会话初始化失败",
	} {
		if strings.Contains(message, permanent) {
			return false
		}
	}
	return true
}

type generationRunner struct {
	stream        func(context.Context, generation.Req, generation.StreamCallback) (*generation.GenOutcome, error)
	setRunBillRef func(runID, billRefID int64)
	refund        func(action string, billRefID int64, segments int)
	log           *zap.Logger
}

func (runner generationRunner) runGenerationWithRetry(ctx context.Context, runID int64, req generation.Req) (*generation.GenOutcome, int64, error) {
	var lastErr error
	silent := &silentCB{}
	for attempt := 0; attempt <= maxEmptyGenRetries; attempt++ {
		if attempt > 0 {
			if err := sleepWithContext(ctx, genRetryBackoff(attempt-1)); err != nil {
				break
			}
			billRefID := pricing.NewBillRefID()
			if billRefID == 0 {
				return nil, 0, errors.New("生成会话初始化失败")
			}
			runner.setRunBillRef(runID, billRefID)
			req.BillRefID = billRefID
		}
		genCtx, cancel := context.WithTimeout(ctx, generation.SingleCallTimeout(30*time.Minute))
		res, err := runner.stream(genCtx, req, silent)
		cancel()
		if err == nil && res != nil && res.Article != nil {
			return res, req.BillRefID, nil
		}
		if runner.refund != nil {
			runner.refund(pricing.ActionArticle, req.BillRefID, generation.AttemptedBillingUnitsForRefund(res))
		}
		if err == nil {
			err = errors.New("生成内容为空")
		}
		if attempt > 0 {
			lastErr = fmt.Errorf("生成文章失败（已重试 %d 次）: %w", attempt, err)
		} else {
			lastErr = fmt.Errorf("生成文章失败: %w", err)
		}
		if res != nil && res.Article != nil {
			return res, req.BillRefID, lastErr
		}
		if attempt == maxEmptyGenRetries || !isRetryableGenerationError(ctx, err) {
			break
		}
		runner.log.Warn("automationexec: generation failed; retrying",
			zap.Int64("template_id", req.AutomationTemplateID), zap.Int64("run_id", runID),
			zap.Int("attempt", attempt+1), zap.Int("max_retries", maxEmptyGenRetries),
			zap.Duration("next_backoff", genRetryBackoff(attempt)), zap.Error(err))
	}
	return nil, req.BillRefID, lastErr
}

// Run 跑一次【已认领】的执行(run 须来自 automation.ClaimRun)。返回生成的文章。
//
// 与旧版的关键差异:
//   - 防重入:槽位唯一认领挡住 cron 重入/多实例双跑,每轮不再各自 NewBillRefID 双计费;
//   - 轮换:词/矩阵/提示词/转化目标一律用 run.RunSeq 持久游标(每次认领 +1),不再用
//     last_run_at 分钟取模(整除间隔下推进量恒 0,线上实拍 41 篇文章钉死同一个词);
//   - 计费:预检先于一切 LLM 调用;正文扣费失败不再吞错(文章不批准不派发);
//   - 派发:写持久化发布意图,worker 异步执行+退避重试;
//   - 可见性:每个阶段失败 FinishRun 落 error + 模板 last_error。
func (s *Service) Run(ctx context.Context, t *automation.Template, run *automation.Run) (retArt *article.Article, retErr error) {
	if t == nil || t.ID <= 0 {
		return nil, errors.New("template is nil")
	}
	if run == nil || run.ID <= 0 {
		return nil, errors.New("run 未认领,须经 automation.ClaimRun 后执行")
	}
	stage := automation.StageClaimed
	var savedArtID int64
	defer func() {
		if retErr != nil {
			artID := savedArtID
			if artID == 0 && retArt != nil {
				artID = retArt.ID
			}
			if ferr := s.autos.FinishRun(run, automation.RunStatusFailed, stage, stage+"_failed", retErr.Error(), artID); ferr != nil {
				s.log.Warn("automationexec: finish failed-run failed", zap.Int64("run_id", run.ID), zap.Error(ferr))
			}
		}
	}()
	if t.ReviewStatus != automation.ReviewApproved {
		return nil, fmt.Errorf("template #%d 未通过审核,不可运行", t.ID)
	}
	// 认领后、任何 LLM/计费/外发副作用前:企业生命周期二次校验
	// (调度扫描已联表预过滤;这里拦「扫描→执行」窗口内的停用/到期/迁出)。
	if err := s.autos.EnsureRunnableTenant(t.TenantID); err != nil {
		return nil, fmt.Errorf("企业不可运行自动任务:%w", err)
	}
	seq := run.RunSeq

	// 1. 关键词矩阵:多选按策略挑一个(round_robin 走持久游标);数组空回落单 ID 兼容老数据。
	groupID, err := s.pickKeywordGroupID(t, seq)
	if err != nil {
		return nil, err
	}
	if groupID == 0 {
		return nil, fmt.Errorf("template #%d 未关联关键词矩阵", t.ID)
	}
	expand, err := s.kwGroups.Expand(t.TenantID, groupID, keywordgroup.MaxExpandLimit)
	if err != nil {
		return nil, fmt.Errorf("展开关键词失败: %w", err)
	}
	if len(expand.Words) == 0 {
		return nil, errors.New("关键词矩阵展开后为空")
	}

	// 2. prompt 模板按策略选一个;转化目标按持久游标轮换(旧版 conversion_goal_ids 存而不用,已接通)。
	var promptIDs []int64
	if len(t.PromptTemplateIDs) > 0 {
		_ = json.Unmarshal(t.PromptTemplateIDs, &promptIDs)
	}
	if len(promptIDs) == 0 {
		return nil, errors.New("template 未指定 prompt template")
	}
	promptID := pickByStrategy(promptIDs, t.PromptStrategy, seq)
	goalID := pickConversionGoalID(t, seq)

	// 3. 计费预检【先于一切 LLM 调用】:标题优化/面向客户分析也是模型成本,
	//    零余额模板不再每个 cron tick 白烧未计费调用。
	estimatedUnits := generation.EstimatedBillingUnitsForWordRange(t.WordCountRange)
	if s.pricing != nil {
		if _, ok := s.pricing.CheckCreditEnoughN(t.TenantID, pricing.ActionArticle, estimatedUnits); !ok {
			return nil, errors.New("算力值不足,自动任务跳过本次生成")
		}
	}
	// 白嫖根治:预生成「生成会话」级稳定计费 id,并落到 run 行(崩溃后对账凭据;恢复严禁另起新 ref)。
	billRefID := pricing.NewBillRefID()
	if billRefID == 0 {
		return nil, errors.New("生成会话初始化失败")
	}
	s.autos.SetRunBillRef(run.ID, billRefID)

	// 自动任务在真正取得本企业文本模型执行权前保持 claimed，
	// 拿到后才转 generating。租约覆盖工作标题、客户分析、正文与摘要，
	// generation/llm 内层通过上下文标记重入，不会对自己再次排队。
	lease, err := s.gen.AcquireTenant(ctx, t.TenantID)
	if err != nil {
		return nil, fmt.Errorf("等待企业生成队列: %w", err)
	}
	defer lease.Release()
	genLeaseCtx := lease.Context(ctx)
	stage = automation.StageGenerating
	s.autos.SetRunStage(run.ID, automation.StageGenerating)

	// 4. 单篇聚焦词:持久游标轮换,逐轮覆盖全部展开词。
	//    先按模板三开关生成工作标题，供正文把握方向；最终标题由正文完成后反推。
	//    keywords 始终保持裸拓词，作为正文主题与出口校验依据。
	focusWord := pickFocusWord(expand.Words, seq)
	title := titlebrand.OptimizeTitle(genLeaseCtx, s.llm, s.tenants, t.TenantID, focusWord, time.Now(),
		t.TitleAddTimeLabel == 1, t.TitleOptimize == 1, t.IncludeBrandInTitle == 1)
	keywords := []string{focusWord}

	// 手动选择的知识库 item id(空=自动检索全部);与单篇/批量生成对齐,持久化在模板上(迁移 0071)。
	var kbItemIDs []int64
	if len(t.KnowledgeItemIDs) > 0 {
		_ = json.Unmarshal(t.KnowledgeItemIDs, &kbItemIDs)
	}
	// 面向客户语境:从本次所选矩阵取 target_customer + 候选地区。可选二次分析
	// 由 generation 在取得企业文章租约后执行，避免排队阶段提前占用模型。
	var tcCtx *generation.TargetCustomerCtx
	if g, gerr := s.kwGroups.Get(t.TenantID, groupID); gerr == nil && g != nil {
		if tc := keywordgroup.ParseTargetCustomer(g.TargetCustomer); tc != nil {
			tcCtx = &generation.TargetCustomerCtx{Category: tc.Category, Industries: tc.Industries}
			if dims := keywordgroup.ParseDimensions(g.Dimensions); dims != nil {
				tcCtx.Regions = dims.Region
			}
		}
	}

	req := generation.Req{
		TenantID:              t.TenantID,
		KeywordGroupID:        groupID,
		Title:                 title,
		BodyDrivenTitle:       true,
		TitleAddTimeLabel:     t.TitleAddTimeLabel == 1,
		TitleOptimize:         t.TitleOptimize == 1,
		TitleIncludeBrand:     t.IncludeBrandInTitle == 1,
		Keywords:              keywords,
		PromptTemplateID:      promptID,
		Model:                 t.ModelSnapshot,
		UseRAG:                true,
		TopK:                  5,
		KnowledgeItemIDs:      kbItemIDs,
		TargetCustomer:        tcCtx,
		AnalyzeTargetCustomer: t.AnalyzeTargetCustomer == 1,
		// 转化目标:多选按持久游标轮换注入(generation 内部查表校验租户归属并拼 CTA 锚点)。
		ConversionGoalID: goalID,
		// 归属随文章 INSERT 原子写入(不再依赖生成后补 UPDATE,杜绝"已外发却反查不到"的孤儿产物)。
		AutomationTemplateID: t.ID,
		// 敏感话术模板:每次运行现解析现展开(模板词条后续编辑对既有自动任务即时生效)。
		SensitivePhrases: s.sensitivePhrasesFor(t),
		// 是否带联系方式:默认 0=不带(抑制企业资料/转化目标/知识库泄露的联系方式)。
		IncludeContactInfo: t.IncludeContactInfo == 1,
		// 是否 AI 生成摘要(可选):默认 0=不生成(摘要为空,无机械兜底)。
		GenerateSummary: t.GenerateSummary == 1,
		// 生成字数范围:空时 generation 内部回落系统默认 1500-2000。
		WordCountRange: t.WordCountRange,
		// 把模板里"文章正文自动插图"开关透传到 generation,LLM 会在文章里输出
		// ![desc](inline://N) 占位符,saveArticle 后由本服务扫描提交 imagejob。
		AutoInline: t.AutoInlineImages == 1,
		// 自动任务只发 automation_done 汇总,抑制 per-article「文章生成成功」推送,避免双推刷屏。
		SuppressArticleGeneratedNotify: true,
		CreatedBy:                      t.CreatedBy,
		BillAction:                     pricing.ActionArticle,
		BillRefID:                      billRefID,
	}
	runner := generationRunner{stream: s.gen.Stream, setRunBillRef: s.autos.SetRunBillRef, log: s.log}
	if s.pricing != nil {
		runner.refund = s.pricing.RefundNodeServeChargeN
	}
	res, billRefID, err := runner.runGenerationWithRetry(genLeaseCtx, run.ID, req)
	if err != nil {
		if res != nil && res.Article != nil {
			savedArtID = res.Article.ID
		}
		return nil, err
	}
	art := res.Article
	retArt = art
	savedArtID = art.ID
	inlineHandled := t.AutoInlineImages != 1
	defer func() {
		if !inlineHandled && s.articles != nil {
			if err := s.articles.RemoveAllInlinePlaceholders(t.TenantID, art.ID); err != nil {
				s.log.Warn("automationexec: cleanup unresolved inline placeholders failed",
					zap.Int64("template_id", t.ID), zap.Int64("article_id", art.ID), zap.Error(err))
			}
		}
	}()

	// 5. 逐段扣费:失败绝不再吞 —— 并发运行可能同时过余额预检,后到者实扣失败时,
	//    旧版只记日志、文章照常批准外发(等于免费外发);现在文章保持待审、渠道意图不写、
	//    本轮失败留痕,并冲销中心 serve-time 全部段预扣(代理不背锅)。
	stage = automation.StageBilling
	s.autos.SetRunStage(run.ID, automation.StageBilling)
	if s.pricing != nil {
		if _, ok := s.pricing.CheckCreditEnoughN(t.TenantID, pricing.ActionArticle, res.BilledSegments); !ok {
			s.pricing.RefundNodeServeChargeN(pricing.ActionArticle, billRefID, res.AttemptedSegments)
			_ = s.articles.MarkBillingHold(t.TenantID, art.ID, "最终字数对应的算力余额不足，文章已保存为计费暂缓草稿")
			return nil, fmt.Errorf("最终字数需要 %d 个计费档位,算力余额不足;文章 #%d 已保存为草稿", res.BilledSegments, art.ID)
		}
		if cerr := s.pricing.ChargeCreditConsumeN(t.TenantID, pricing.ActionArticle, "article", billRefID, res.BilledSegments, t.CreatedBy); cerr != nil {
			s.pricing.RefundNodeServeChargeN(pricing.ActionArticle, billRefID, res.AttemptedSegments)
			// Create 默认即 approved:必须主动打回 draft,否则没付钱的稿子就是可发布产物。
			if herr := s.articles.MarkBillingHold(t.TenantID, art.ID, "自动任务生成扣费失败,文章暂缓发布(补足算力后可人工恢复)"); herr != nil {
				s.log.Warn("automationexec: billing-hold article failed",
					zap.Int64("article_id", art.ID), zap.Error(herr))
			}
			return nil, fmt.Errorf("生成扣费失败,文章 #%d 已暂缓发布: %w", art.ID, cerr)
		}
	}
	if err := s.checkPublishReadiness(t.ID, run.ID, res); err != nil {
		if !res.ContentComplete {
			stage = automation.StageGenerating
		} else {
			stage = automation.StageApproving
		}
		return nil, err
	}

	// 6. 批准(自动任务上线前模板已审,产物免逐篇人工;归属列已在 INSERT 时写入)。
	//    批准失败=文章停在待审:渠道意图不写(自动渠道只发已批准产物),本轮失败留痕。
	stage = automation.StageApproving
	s.autos.SetRunStage(run.ID, automation.StageApproving)
	note := "由自动任务 #" + strconv.FormatInt(t.ID, 10) + " 生成"
	if err := s.articles.MarkApproved(t.TenantID, art.ID, t.CreatedBy, note, t.ID); err != nil {
		return nil, fmt.Errorf("文章批准失败(已生成 #%d,可在文章列表手动处理): %w", art.ID, err)
	}
	art.Status = article.StatusApproved

	// 6.1 按模板开关提交异步生图任务(封面):失败只留痕,不影响发布意图(worker 有配图门禁)。
	if t.AutoCover == 1 && s.imageJob != nil && s.imageJob.Ready() {
		if _, err := s.imageJob.Submit(ctx, imagejob.SubmitInput{
			TenantID:  t.TenantID,
			UserID:    t.CreatedBy,
			Scene:     imagejob.SceneArticleCover,
			RelatedID: art.ID,
			PromptRaw: art.Title,
			Keywords:  keywords,
			AutoSave:  true,
			// EffectiveSourceMode:企业「AI 生图」开关关闭时存量模板里的 'ai' 降级 'gallery'。
			SourceMode:        s.imageJob.EffectiveSourceMode(t.TenantID, t.CoverImageSource),
			GalleryCategoryID: t.CoverGalleryCategoryID,
		}); err != nil {
			s.log.Warn("automationexec: submit cover job failed",
				zap.Int64("template_id", t.ID),
				zap.Int64("article_id", art.ID),
				zap.Error(err))
		}
	}
	// 6.2 正文插图任务:扫描 ![alt](inline://N) 占位符逐个提交(上限 maxInlineImagesPerArticle)。
	if t.AutoInlineImages == 1 {
		if s.imageJob != nil && s.imageJob.Ready() {
			s.submitInlineImageJobs(ctx, t, art)
		} else if s.articles != nil {
			if err := s.articles.RemoveAllInlinePlaceholders(t.TenantID, art.ID); err != nil {
				s.log.Warn("automationexec: image service unavailable; cleanup inline placeholders failed",
					zap.Int64("template_id", t.ID), zap.Int64("article_id", art.ID), zap.Error(err))
			}
		}
		inlineHandled = true
	}

	// 7. 渠道发布意图:原子落库,后台 worker 异步执行+退避重试。
	//    媒体广场的「配图就绪门禁」也在 worker 里非阻塞轮询 —— 不再占用生成 context
	//    (旧版在 8 分钟父超时里同步等图最长 30 分钟,等图中 ctx 取消=永久漏投)。
	stage = automation.StageDispatching
	s.autos.SetRunStage(run.ID, automation.StageDispatching)
	if err := s.insertPublishIntents(run, t, art); err != nil {
		return nil, fmt.Errorf("写入渠道发布意图失败(文章 #%d 已生成批准,渠道未派发): %w", art.ID, err)
	}

	// 8. 收尾:last_run_at(保留「最近成功运行」老语义)+ run 终态 + 微信汇总推送(best-effort 异步)。
	if err := s.autos.MarkRun(t.TenantID, t.ID); err != nil {
		s.log.Warn("automationexec: mark last_run_at failed", zap.Error(err))
	}
	if err := s.autos.FinishRun(run, automation.RunStatusSucceeded, automation.StageDone, "", "", art.ID); err != nil {
		s.log.Warn("automationexec: finish run failed", zap.Int64("run_id", run.ID), zap.Error(err))
	}
	if s.wechat != nil {
		name, title, tid := t.Name, art.Title, t.TenantID
		go func() {
			defer func() {
				if r := recover(); r != nil {
					s.log.Error("automation done notify panic recovered", zap.Any("panic", r))
				}
			}()
			nctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			s.wechat.NotifyAutomationDone(nctx, tid, name, title, "/automation-templates")
		}()
	}

	s.log.Info("automation run done",
		zap.Int64("template_id", t.ID),
		zap.Int64("run_id", run.ID),
		zap.Int64("article_id", art.ID))
	return art, nil
}

func (s *Service) checkPublishReadiness(templateID, runID int64, res *generation.GenOutcome) error {
	if res.ContentComplete && res.Complete {
		return nil
	}
	s.log.Warn("automationexec: article saved as draft; publication blocked",
		zap.Int64("template_id", templateID),
		zap.Int64("run_id", runID),
		zap.Int64("article_id", res.Article.ID),
		zap.Bool("content_complete", res.ContentComplete),
		zap.String("incomplete_reason", res.IncompleteReason),
		zap.String("finish_reason", res.FinishReason))
	if !res.ContentComplete {
		return fmt.Errorf("正文生成未完成，文章 #%d 已保存为草稿：%s", res.Article.ID, res.Warning)
	}
	return fmt.Errorf("文章 #%d 未通过发布校验，已保存为草稿：%s", res.Article.ID, res.Warning)
}

// insertPublishIntents 按模板渠道配置写发布意图(仅启用的渠道;配置 JSON 快照随行持久化,
// 模板后续编辑/删除不影响已生成文章的派发口径)。(article_id, channel) 唯一,重复写入幂等。
func (s *Service) insertPublishIntents(run *automation.Run, t *automation.Template, art *article.Article) error {
	rows := make([]automation.PublishIntent, 0, 3)
	add := func(channel string, payload json.RawMessage) {
		rows = append(rows, automation.PublishIntent{
			TenantID:   t.TenantID,
			TemplateID: t.ID,
			RunID:      run.ID,
			ArticleID:  art.ID,
			Channel:    channel,
			Payload:    payload,
			Status:     automation.IntentPending,
		})
	}
	if len(t.MediaSquare) > 0 {
		var cfg meiti.AutomationExtra
		if json.Unmarshal(t.MediaSquare, &cfg) == nil && cfg.Enabled {
			add(automation.ChannelMediaSquare, t.MediaSquare)
		}
	}
	if len(t.Selfmedia) > 0 {
		var cfg selfmedia.ChannelConfig
		if json.Unmarshal(t.Selfmedia, &cfg) == nil && cfg.Active() {
			add(automation.ChannelSelfmedia, t.Selfmedia)
		}
	}
	if len(t.CustomSites) > 0 {
		var cfg customsite.ChannelConfig
		if json.Unmarshal(t.CustomSites, &cfg) == nil && cfg.Active() {
			add(automation.ChannelCustomSites, t.CustomSites)
		}
	}
	return s.autos.InsertIntents(rows)
}

// pickKeywordGroupID 从模板的多选矩阵里按 KeywordGroupStrategy 挑一个。
//
// 优先级:
//   - 数组非空 → 按策略选(random / round_robin / first)
//   - 数组空 → 回退到 KeywordGroupID(老模板兼容路径)
func (s *Service) pickKeywordGroupID(t *automation.Template, seq int64) (int64, error) {
	var ids []int64
	if len(t.KeywordGroupIDs) > 0 {
		if err := json.Unmarshal(t.KeywordGroupIDs, &ids); err != nil {
			return 0, fmt.Errorf("keyword_group_ids 解析失败: %w", err)
		}
	}
	// 清理 0/重复
	if len(ids) > 0 {
		seen := map[int64]struct{}{}
		cleaned := ids[:0]
		for _, v := range ids {
			if v <= 0 {
				continue
			}
			if _, ok := seen[v]; ok {
				continue
			}
			seen[v] = struct{}{}
			cleaned = append(cleaned, v)
		}
		ids = cleaned
	}
	if len(ids) == 0 {
		return t.KeywordGroupID, nil
	}
	return pickByStrategy(ids, t.KeywordGroupStrategy, seq), nil
}

// pickByStrategy 从多个候选 id 里选一个。
//
// strategy:
//   - "random":       真随机(math/rand 全局源,Go 1.20+ 自动播种;不再用 last_run_at 当种子)
//   - "round_robin":  持久游标 run_seq 取模(每次认领 +1,严格逐个轮换)。
//     旧实现用 last_run_at 的分钟数取模:调度间隔(分钟)被候选数整除时推进量恒 0,
//     每小时/每天跑的模板会永远选中同一个候选 —— 已根治。
//   - "first" 或其他: 总是第一个(向后兼容)
func pickByStrategy(ids []int64, strategy string, seq int64) int64 {
	if len(ids) == 0 {
		return 0
	}
	if len(ids) == 1 {
		return ids[0]
	}
	switch strategy {
	case "random":
		return ids[rand.Intn(len(ids))]
	case "round_robin":
		return ids[rotIndex(seq, len(ids))]
	}
	return ids[0]
}

// pickFocusWord 从本次展开词里按持久游标挑一个核心长尾词:run_seq 每次认领 +1,
// 逐轮 +1 环绕覆盖全部展开词(上限 maxAutomationExpand)。词只有 1 个时恒定返回它。
func pickFocusWord(words []string, seq int64) string {
	if len(words) == 0 {
		return ""
	}
	return words[rotIndex(seq, len(words))]
}

// pickConversionGoalID 从模板多选转化目标里按持久游标轮换挑一个(空=不注入 CTA)。
// 旧版 conversion_goal_ids 可配置可保存可回显,但执行时从未消费 —— 已接通。
func pickConversionGoalID(t *automation.Template, seq int64) int64 {
	if len(t.ConversionGoalIDs) == 0 {
		return 0
	}
	var ids []int64
	if err := json.Unmarshal(t.ConversionGoalIDs, &ids); err != nil {
		return 0
	}
	cleaned := ids[:0]
	seen := map[int64]struct{}{}
	for _, v := range ids {
		if v <= 0 {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		cleaned = append(cleaned, v)
	}
	if len(cleaned) == 0 {
		return 0
	}
	return cleaned[rotIndex(seq, len(cleaned))]
}

// pickMediaResources 按策略从所选外发媒体里挑本次投放的若干个。
//
//   - all / 空:全投(返回原列表)。
//   - random:随机 N 个;rotate:从 cursor 起取 N 个(环绕),返回前移后的新游标。
//   - N<=0 或 N>=所选数 一律视为全投(上限就是所选数量)。
//
// 仅 rotate 返回的新游标有意义(其它策略原样返回入参 cursor)。
func pickMediaResources(ids []int64, strategy string, n, cursor int) ([]int64, int) {
	if len(ids) == 0 {
		return ids, cursor
	}
	switch strings.TrimSpace(strategy) {
	case "random":
		if n <= 0 || n >= len(ids) {
			return ids, cursor
		}
		out := make([]int64, 0, n)
		for _, i := range rand.Perm(len(ids))[:n] {
			out = append(out, ids[i])
		}
		return out, cursor
	case "rotate":
		if n <= 0 || n >= len(ids) {
			return ids, cursor
		}
		start := cursor % len(ids)
		if start < 0 {
			start += len(ids)
		}
		out := make([]int64, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, ids[(start+i)%len(ids)])
		}
		return out, (start + n) % len(ids)
	default: // all
		return ids, cursor
	}
}

// 媒体广场自动投放前的配图就绪门禁参数(worker 里非阻塞轮询)。
const (
	// mediaImageWaitCap 配图等待上限;与 selfmedia/batchpublish 的 imageWaitCap 同口径
	// (imagejob worker 上限 12min + 僵尸回收 15min)。超时即跳过投放(不发半成品),非强发。
	mediaImageWaitCap = 30 * time.Minute
)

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

// articleHasUnresolvedInline 重新拉取文章,判断正文是否仍含未被替换的 inline:// 占位符。
// 查询出错时保守按"仍有占位符"处理(返回 true),避免故障下把半成品发出去。
func (s *Service) articleHasUnresolvedInline(tenantID, articleID int64) bool {
	if s.articles == nil {
		return false
	}
	art, err := s.articles.Get(tenantID, articleID)
	if err != nil || art == nil {
		return true
	}
	return strings.Contains(art.Content, "inline://") || strings.Contains(art.ContentMD, "inline://")
}

// resolveMediaSquareByFilter 按 filter 在本地资源缓存里挑出可用 id。
//
// 取前 20 条;若 filter 设置过严没结果,会回退到不下单(不报错)。
// 不直接暴露给外部,只服务于"模板没填 id 但填了 filter"的兜底场景。
func (s *Service) resolveMediaSquareByFilter(cfg meiti.AutomationExtra) []int64 {
	if s.mediaSquare == nil || cfg.Filter == nil {
		return nil
	}
	f := cfg.Filter
	providerID := cfg.ProviderID
	if providerID <= 0 {
		provider, err := s.mediaSquare.ResolveProvider(context.Background(), 0, false)
		if err != nil {
			return nil
		}
		providerID = provider.ID
	}
	modelID := cfg.ModelID
	if !meiti.IsSupportedModel(modelID) {
		modelID = meiti.ModelNews
	}
	rows, _, err := s.mediaSquare.Repo().List(meiti.ListOpts{
		ProviderID: providerID,
		ModelID:    modelID,
		Keyword:    f.Keyword,
		Area:       f.Area,
		Category:   f.Category,
		Platform:   f.Platform,
		Industry:   f.Industry,
		AIInclude:  f.AIInclude,
		PriceMin:   f.PriceMin,
		PriceMax:   f.PriceMax,
		Status:     f.Status,
		Page:       1,
		PageSize:   20,
	})
	if err != nil {
		return nil
	}
	out := make([]int64, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.ResourceID)
	}
	return out
}

// maxInlineImagesPerArticle 单篇文章最多触发多少个 inline 占位符生图任务。
// 与 article handler 保持一致(8 张),避免 LLM 一次产出几十张刷生图额度。
//
// 超出上限的占位符会被 RemoveInlinePlaceholder 主动从文章里删掉,避免前端
// 永远渲染"AI 正在生成插图"的占位卡。
const maxInlineImagesPerArticle = 8

// submitInlineImageJobs 扫描文章 inline 占位符并提交 imagejob 任务。
//
// 失败只 warn,不阻塞发布主流程。Submit/worker 会清理失败任务对应的占位符。
func (s *Service) submitInlineImageJobs(ctx context.Context, t *automation.Template, art *article.Article) {
	source := art.ContentMD
	if source == "" {
		source = art.Content
	}
	placeholders := article.ExtractInlinePlaceholders(source)
	if len(placeholders) == 0 {
		return
	}
	// 超出上限的占位符:不提交任务,直接从文章里删掉
	if len(placeholders) > maxInlineImagesPerArticle {
		excess := placeholders[maxInlineImagesPerArticle:]
		placeholders = placeholders[:maxInlineImagesPerArticle]
		for _, ph := range excess {
			if err := s.articles.RemoveInlinePlaceholder(t.TenantID, art.ID, ph.Seq); err != nil {
				s.log.Warn("automationexec: remove excess inline placeholder failed",
					zap.Int64("template_id", t.ID),
					zap.Int64("article_id", art.ID),
					zap.String("seq", ph.Seq),
					zap.Error(err))
			}
		}
	}
	// EffectiveSourceMode:企业「AI 生图」开关关闭时存量模板里的 'ai' 降级 'gallery'。
	inlineSource := s.imageJob.EffectiveSourceMode(t.TenantID, t.InlineImageSource)
	for _, ph := range placeholders {
		prompt := ph.Alt
		if prompt == "" {
			prompt = art.Title
		}
		if _, err := s.imageJob.Submit(ctx, imagejob.SubmitInput{
			TenantID:          t.TenantID,
			UserID:            t.CreatedBy,
			Scene:             imagejob.SceneArticleInline,
			RelatedID:         art.ID,
			PromptRaw:         prompt,
			InlineSeq:         ph.Seq,
			AutoSave:          false, // 自动任务里的正文插图不污染图库
			SourceMode:        inlineSource,
			GalleryCategoryID: t.InlineGalleryCategoryID,
		}); err != nil {
			s.log.Warn("automationexec: submit inline image job failed",
				zap.Int64("template_id", t.ID),
				zap.Int64("article_id", art.ID),
				zap.String("seq", ph.Seq),
				zap.Error(err))
		}
	}
}

// silentCB 实现 StreamCallback 但什么都不做,用于非 SSE 场景。
type silentCB struct{}

func (*silentCB) OnStart(map[string]any)   {}
func (*silentCB) OnDelta(string)           {}
func (*silentCB) OnFinish(string)          {}
func (*silentCB) OnUsage(generation.Usage) {}
