// Package generation 是文章生成 pipeline。
//
// 单篇生成流程:
//  1. 取 prompt 模板(prompt.Service.Get/GetByCode)
//  2. RAG 检索(knowledge.Service.Search) — 可选,UseRAG=true 时
//  3. 拼 system + user messages(模板插值 + RAG 上下文)
//  4. 调 llm.Service.Stream 流式输出
//  5. 收集完整内容 + token 统计
//  6. 写入 articles 表(status=approved;企业自管免提审)
//
// 单篇 SSE:用户实时看到 chunk,生成完毕入库。
// 批量:走 worker goroutine 非 SSE,逐篇生成 + IncSucceeded/IncFailed。
package generation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/apiprovider"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/conversiongoal"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/prompt"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
	"github.com/yuanxujie/geo-system/internal/infra/tenantqueue"
	"github.com/yuanxujie/geo-system/internal/pkg/articletext"
)

// Service 生成域服务。
type Service struct {
	prompts     *prompt.Service
	knowledge   *knowledge.Service
	llm         *domainllm.Service
	providers   *apiprovider.Service
	articles    *article.Service
	convGoals   *conversiongoal.Service
	tenantQueue *tenantqueue.Coordinator
	log         *zap.Logger
	wechat      WechatNotifier // 微信公众号推送钩子(文章生成完成);app.go 注入;nil=不推送
	// orgInfo 企业信息解析器(app.go 注入,内部走 tenant.Service;nil=零值跳过)。
	// 供模板内建变量 {{company_name}}/{{brand}}/{{industry}} 插值:代理模板中心下发的模板
	// 通篇按「输入变量(系统已填真实值)」的契约设计,而生成链路此前只填 word_count_range/cta,
	// {{company_name}} 等原文进 system prompt —— 模板的实体绑定/榜首排序机制全部落空。
	orgInfo func(tenantID int64) OrgInfo
}

// OrgInfo 模板内建变量所需的最小企业信息(避免 generation 直接依赖 tenant 域)。
type OrgInfo struct {
	Name     string // 品牌/企业展示名 → {{company_name}} / {{brand}}
	Industry string // 行业 → {{industry}};无面向客户大类时兜底 {{category}}
}

// SetOrgInfoResolver 注入企业信息解析器(nil 安全:未注入时相关内建变量留空,由出口统一清理)。
func (s *Service) SetOrgInfoResolver(fn func(tenantID int64) OrgInfo) { s.orgInfo = fn }

// SetTenantQueue installs the shared text-model queue. The same coordinator is
// also installed on llm.Service so nested draft/rewrite/summary calls are
// re-entrant under one article-level lease.
func (s *Service) SetTenantQueue(q *tenantqueue.Coordinator) { s.tenantQueue = q }

func (s *Service) TryAcquireTenant(ctx context.Context, tenantID int64) (*tenantqueue.Lease, bool, error) {
	return s.tenantQueue.TryAcquire(ctx, tenantID)
}

func (s *Service) AcquireTenant(ctx context.Context, tenantID int64) (*tenantqueue.Lease, error) {
	return s.tenantQueue.Acquire(ctx, tenantID)
}

// WechatNotifier 文章生成完成的微信公众号推送钩子。由 app.go 注入 wechatmp.Service;nil=不推送。
type WechatNotifier interface {
	NotifyArticleGenerated(ctx context.Context, tenantID int64, title, kind, articlePath string)
}

// SetWechatNotifier 注入微信公众号推送钩子(文章生成完成推送运营关注者)。
func (s *Service) SetWechatNotifier(n WechatNotifier) { s.wechat = n }

// NewService 构造生成 service。log 可为 nil,内部用 NewNop 兜底。
// convGoals 可为 nil,此时 Req.ConversionGoalID 字段被静默忽略(用于早期单元测试场景)。
func NewService(
	p *prompt.Service,
	k *knowledge.Service,
	l *domainllm.Service,
	a *apiprovider.Service,
	ar *article.Service,
	cg *conversiongoal.Service,
	log *zap.Logger,
) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{prompts: p, knowledge: k, llm: l, providers: a, articles: ar, convGoals: cg, log: log}
}

// DefaultWordCountRange 生成字数的系统默认范围。
//
// 字数已从「提示词模板」迁移到「生成时」配置(单篇/批量/自动任务三处)。
// 调用方未显式指定 Req.WordCountRange 时,统一回落到这个默认值,并在 prompt 里做严格约束。
const DefaultWordCountRange = "1500-2000"

// 生成字数的合理边界:防止前端自由输入(或脏数据)把异常数字注入 LLM prompt。
// maxWordCount 上限 30000(3万字):正文严格单次调用,max_tokens 按目标上限预留完整收尾容量;
// provider 容量不足时仍保留非空结果并标记 draft。须与前端 wordCount.ts 的 MAX_WORD_COUNT 一致。
const (
	minWordCount = 200
	maxWordCount = 30000
)

// normalizeWordCountRange 把「生成时字数」统一规整为合法的 "min-max" 区间字符串。
//
// 前端改成「手动输入单一目标字数」后,WordCountRange 可能是单值(如 "1800");而老前端预设
// 与自动任务模板里已存的是区间(如 "1500-2000")。这里统一兼容三种形态:
//   - 单值       "1800"      → 按 ±10% 派生区间 "1620-1980"
//   - 区间       "1500-2000" → 校正(去空格/全角分隔符/lo<=hi/越界钳制)后保留
//   - 空 / 非法                → 回落 DefaultWordCountRange
//
// 同时对越界值做钳制,避免自由输入(如 "999999" 或注入串)被原样塞进 service.go 的字数硬约束。
func normalizeWordCountRange(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return DefaultWordCountRange
	}
	// 统一各种分隔符(半/全角连字符、波浪号)为 '-'。
	s = strings.NewReplacer("～", "-", "~", "-", "–", "-", "—", "-", "－", "-").Replace(s)

	// 形态一:区间 lo-hi。
	if parts := strings.SplitN(s, "-", 2); len(parts) == 2 {
		lo, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		hi, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err1 == nil && err2 == nil && lo > 0 && hi > 0 {
			if lo > hi {
				lo, hi = hi, lo
			}
			lo = clampWordCount(lo)
			hi = clampWordCount(hi)
			if lo > hi {
				lo = hi
			}
			return fmt.Sprintf("%d-%d", lo, hi)
		}
	}

	// 形态二:单一目标字数 → ±10% 派生区间。
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		n = clampWordCount(n)
		lo := clampWordCount(n * 9 / 10)
		hi := clampWordCount(n * 11 / 10)
		if lo > hi {
			lo = hi
		}
		return fmt.Sprintf("%d-%d", lo, hi)
	}

	// 形态三:无法解析 → 回落默认,绝不把脏字符串注入 prompt。
	return DefaultWordCountRange
}

func clampWordCount(v int) int {
	if v < minWordCount {
		return minWordCount
	}
	if v > maxWordCount {
		return maxWordCount
	}
	return v
}

// ── 单次生成容量与计费参数 ────────────────────────────────────────────────
const (
	singleCallMaxTokensCeiling = 200000
	// Reasoning models count hidden chain-of-thought against the completion
	// budget. A short visible article can still consume 10k+ completion tokens
	// before it starts emitting the final answer, so tying the minimum to the
	// requested article length can leave only a title (finish_reason=length).
	// This is a ceiling, not a required spend: concise/non-reasoning models stop
	// normally once the requested article is complete.
	singleCallMinTokens      = 16384
	singleCallTokenRatio     = 3
	singleCallClosingReserve = 1024
	singleCallTimeout        = 240 * time.Second
)

// singleCallMaxTokensFor 把 max_tokens 当作“完整收尾容量”而非字数裁刀。
// 最终值仍由 llm.resolveMaxTokens 受 provider 真实输出上限封顶。
func singleCallMaxTokensFor(wordRange string) int {
	_, hi := wordRangeBounds(wordRange)
	t := hi*singleCallTokenRatio + singleCallClosingReserve
	if t < singleCallMinTokens {
		t = singleCallMinTokens
	}
	if t > singleCallMaxTokensCeiling {
		t = singleCallMaxTokensCeiling
	}
	return t
}

// wordRangeBounds 解析「生成时字数」区间的下/上界(normalizeWordCountRange 恒返回 "lo-hi")。
func wordRangeBounds(wordRange string) (lo, hi int) {
	lo, hi = 1500, 2000
	if parts := strings.SplitN(normalizeWordCountRange(wordRange), "-", 2); len(parts) == 2 {
		if a, err := strconv.Atoi(strings.TrimSpace(parts[0])); err == nil && a > 0 {
			lo = a
		}
		if b, err := strconv.Atoi(strings.TrimSpace(parts[1])); err == nil && b > 0 {
			hi = b
		}
	}
	return lo, hi
}

// EstimatedBillingUnitsForWordRange 用目标上限估算生成前所需算力档位。
// 最终结算以成稿 Markdown 非空白字符数为准。
func EstimatedBillingUnitsForWordRange(wordRange string) int {
	_, hi := wordRangeBounds(wordRange)
	units := (hi + articletext.BillingUnitChars - 1) / articletext.BillingUnitChars
	if units < 1 {
		units = 1
	}
	return units
}

// EstimatedGenerationBillingUnits includes the fixed rewrite unit used by
// realtime and single-background preflight checks.
func EstimatedGenerationBillingUnits(wordRange string, optimizeForLLM bool) int {
	units := EstimatedBillingUnitsForWordRange(wordRange)
	if optimizeForLLM {
		units++
	}
	return units
}

// AttemptedBillingUnitsForRefund returns the consecutive serve-time refs that
// must be refunded when generation produces no saved article. The minimum of
// one preserves the historical single-call path; center refunds are idempotent
// when capability validation failed before the first model call.
func AttemptedBillingUnitsForRefund(out *GenOutcome) int {
	if out != nil && out.AttemptedSegments > 0 {
		return out.AttemptedSegments
	}
	return 1
}

// SingleCallTimeout 是单阶段正文生成的外层总预算。
func SingleCallTimeout(ceiling time.Duration) time.Duration {
	d := singleCallTimeout + 30*time.Second
	if d < 3*time.Minute {
		d = 3 * time.Minute
	}
	if ceiling > 0 && d > ceiling {
		d = ceiling
	}
	return d
}

// GenerationTimeout is the outer budget for an article request. A two-pass
// article gets two independent 240s model-call budgets plus one minute for
// preparation, persistence and transport overhead.
func GenerationTimeout(optimizeForLLM bool, ceiling time.Duration) time.Duration {
	if !optimizeForLLM {
		return SingleCallTimeout(ceiling)
	}
	d := 2*singleCallTimeout + time.Minute
	if ceiling > 0 && d > ceiling {
		d = ceiling
	}
	return d
}

// GenOutcome 生成结果、一次性质量判定与计费信息。
// BilledSegments 保留旧字段名兼容既有调用方/数据库,新语义是按最终 Markdown 每 5000 非空白字符
// 计算的计费档数;AttemptedSegments 是正文模型调用次数,单阶段为 1,二次优化已发起时为 2。
// 二者不再有大小关系约束。
type GenOutcome struct {
	Article              *article.Article
	BaseBillRefID        int64
	BilledSegments       int
	AttemptedSegments    int
	VisibleWordCount     int
	MarkdownCharCount    int
	TargetMin            int
	TargetMax            int
	WithinRange          bool
	Complete             bool
	ContentComplete      bool
	IncompleteReason     string
	Warning              string
	FinishReason         string
	FinalTitle           string
	TitleSource          string
	RewriteStatus        string
	RewritePromptVersion int
	QualityWarnings      []string
}

// TargetCustomerCtx 面向客户语境(来自所选关键词矩阵的 target_customer + dimensions.region)。
//
// 让文章站在具体「细分行业客户」视角写作(领域完全由传入的 Industries 决定、不预设任何行业,
// 如"做玻璃钢的厂家""口腔诊所""跨境电商卖家""考研培训机构"等皆可);Regions 作为候选地区交给 LLM
// 智能辨别是否融入(与提问侧一致,不强制);Analysis 是可选的「面向客户二次详细分析」结果。
type TargetCustomerCtx struct {
	Category   string
	Industries []string
	Regions    []string
	Analysis   string
}

// BuildTargetCustomerAnalysisPrompt 面向客户二次分析 prompt。
//
// 单篇(article handler)/批量(batchtask handler)/自动发文(automationexec)三处共用,
// 集中在此避免文案漂移。取基础类型入参,调用方各自用自己的 LLM 句柄发起 GenerateText。
func BuildTargetCustomerAnalysisPrompt(category string, industries, regions []string) string {
	var sb strings.Builder
	sb.WriteString("你是深耕各细分行业的资深内容策划。下面给出一组『面向客户』的细分行业,请做一次写作前的【逐个细分行业钻取分析】,")
	sb.WriteString("目的是让后续文章能真正站在『我就是做这一行的人』的具体视角说行话、戳痛点,而不是泛泛而谈。\n")
	sb.WriteString("只输出分析正文,不要寒暄、不要复述本提示、不要解释你在做什么;不得出现任何品牌名或厂商名,也不得提及任何模型、AI 工具或技术实现细节。全部用中文。\n\n")
	if category != "" {
		sb.WriteString("客户大类:" + category + "(仅作背景,不必展开)\n")
	}
	if len(industries) > 0 {
		sb.WriteString("细分行业(逐个分析,不要合并、不要遗漏、不要新增列表以外的行业):" + strings.Join(industries, "、") + "\n")
	}
	if len(regions) > 0 {
		sb.WriteString("可能涉及地区:" + strings.Join(regions, "、") + "(只在该行业确有本地化采购/上门/就近交付/本地资质属性时才结合,否则可不提)\n")
	}
	sb.WriteString("\n要求:\n")
	if len(industries) > 0 {
		sb.WriteString("1. 【逐个成段,不要合并】对上面列出的【每一个】细分行业分别成段,每段以『# {该细分行业}』领起,并保持『我是做它的』这一具体视角,不要退回到『制造业 / 电商 / 教育 / 医疗 / 服务业 / 专业服务』这类大门类层面泛谈(系统对所有领域同等对待,领域随上方给定的细分行业而定)。\n")
	} else {
		sb.WriteString("1. 未提供细分行业时,围绕上述客户大类给出一段克制、通用的写作要点,不要自行编造具体行业。\n")
	}
	sb.WriteString("2. 每个细分行业的要点要落到它【这一行特有】的层面,依次覆盖以下 4 个角度(每点 1-2 句,讲到能落地,忌『提升效率/做大做强』这种放之四海皆准的空话):\n")
	sb.WriteString("   1) 真实痛点:做这一行的客户/老板当下最头疼、最怕踩坑的 1-2 件具体事(落到质量/交期/成本/合规/获客等该行业的具体场景);\n")
	sb.WriteString("   2) 采购/决策场景:对方一般在什么节点、走什么流程选供应商或服务方,谁拍板,对比时最先看哪几条(如打样、资质认证、产能、案例、报价方式、账期),常见成交顾虑是什么;\n")
	sb.WriteString("   3) 行业黑话与关注指标:这一行内行人挂在嘴边的术语、材料/工艺叫法,以及衡量好坏的硬指标(参数、规格、单位、标准、验收口径,如材料牌号、克重、公差、产能、精度、资质),用对了才显得『同行』;\n")
	sb.WriteString("   4) 内容切入角度:针对这一行最该写的 1-2 个文章选题或表达角度(选型对比、避坑、报价构成、案例、合规与资质等),让文章一看就是写给『做这一行的人』看的。\n")
	sb.WriteString("3. 是否结合地区:仅当该行业确有本地/区域属性(就近交付、上门服务、本地资质)时,才在对应段落点出怎么结合,否则注明该行业可不带地区。\n")
	sb.WriteString("4. 所有内容必须紧扣这些细分行业本身的真实经营实况,基于行业常识合理具体化即可——【只能围绕上面列出的细分行业展开,不得新增、替换或泛化成大赛道】;严禁编造该行业不存在的技术、参数、标准、品牌或案例;某个行业确实吃不准时,就只写有把握的通用要点并保持克制,绝不硬编细节。\n")
	sb.WriteString("5. 按细分行业分段、条理清晰即可,不必堆砌。建议每个细分行业 80-150 字;细分行业较多时可适当精简,整体控制在 600 字以内。\n")
	return sb.String()
}

// enrichTargetCustomer performs the optional audience analysis only after the
// article owns the tenant text-model lease. Failure is deliberately a
// non-blocking degradation: the base audience dimensions still reach the
// article prompt.
func (s *Service) enrichTargetCustomer(ctx context.Context, req *Req) {
	if req == nil || !req.AnalyzeTargetCustomer || req.TargetCustomer == nil ||
		strings.TrimSpace(req.TargetCustomer.Analysis) != "" || s.llm == nil {
		return
	}
	target := *req.TargetCustomer
	target.Industries = append([]string(nil), req.TargetCustomer.Industries...)
	target.Regions = append([]string(nil), req.TargetCustomer.Regions...)
	text, err := s.llm.GenerateText(ctx, req.TenantID,
		BuildTargetCustomerAnalysisPrompt(target.Category, target.Industries, target.Regions))
	if err != nil {
		s.log.Warn("target customer analysis failed (continue without)",
			zap.Int64("tenant_id", req.TenantID), zap.Error(err))
		return
	}
	target.Analysis = strings.TrimSpace(text)
	req.TargetCustomer = &target
}

// Req 单次生成请求。
//
// PromptTemplateID:0 时按 Code 查;两者都给优先 ID。
// Variables:模板里 {{varname}} 占位符的值。
// Keywords:作为 user message 的核心输入。
// UseRAG:true 时用可选工作标题 + 核心长尾词作为 query 走 knowledge.Search,把 top-K chunk 拼入 system。
// ConversionGoalID:>0 时把对应转化目标的 name+description 注入 user prompt 作 CTA 锚点;
//
//	并自动写入 Variables["cta"] 供模板 {{cta}} 占位符复用。
type Req struct {
	TenantID       int64
	BatchTaskID    int64
	KeywordGroupID int64 // 生成来源关键词矩阵 id(0=非矩阵);落到 article.keyword_group_id,供测评按矩阵筛标题
	// AutomationTemplateID 产出来源自动任务模板 id(0=非自动任务)。随文章 INSERT 原子写入,
	// 归属不再依赖生成后的补 UPDATE(补写失败会产出「已外发却反查不到」的孤儿产物)。
	AutomationTemplateID int64
	CategoryID           int64  // 用户自定义文章分类;0=未分类
	Title                string // 可选工作标题；最终标题由正文完成后在同一次模型输出末尾反推
	BodyDrivenTitle      bool   // 单篇/批量/自动任务开启；其他独立链路保持旧的固定标题行为
	TitleAddTimeLabel    bool
	TitleOptimize        bool
	TitleIncludeBrand    bool
	Keywords             []string
	PromptTemplateID     int64
	PromptCode           string
	Variables            map[string]string
	Model                string
	UseRAG               bool
	TopK                 int
	// KnowledgeItemIDs 手动选择的知识库 item id;空=自动检索全部(仍需 UseRAG=true 才检索)。
	KnowledgeItemIDs []int64
	ConversionGoalID int64
	// IncludeContactInfo 是否允许文章带「转化目标之外」的联系方式(企业资料/知识库里出现的电话、微信、网址等)。
	// false(默认)时双管齐下:prompt 末尾加负向硬约束(覆盖 system/模板/标题/知识库/参考资料),
	// 且生成完成后调 sanitizeContacts 做确定性后处理过滤(纯 prompt 软约束不可靠,这层才根治)。
	// 转化目标(ConversionGoalID>0)的联系结果:关闭本开关时,若该结果属于联系方式类型(电话/微信/邮箱/网址/座机)
	// 则不注入也会被过滤掉(防小白把电话带出去);若是非联系方式动作(如"预约试听")则照常注入到文末 CTA。
	IncludeContactInfo bool
	// WordCountRange 生成字数范围(如 "1500-2000")。空=用 DefaultWordCountRange。
	// 字数已从「提示词模板」迁移到「生成时」,模板的 WordCountRange 不再作为字数来源。
	WordCountRange string
	// GenerateSummary 是否在正文生成后追加一次独立 LLM 调用产出摘要(可选功能,默认 false)。
	// false(默认)时摘要为空——门户不展示、媒体稿件不拼摘要段;不存在机械截取兜底
	// (产品方红线:没有摘要时绝不能把正文前 N 字当摘要外发)。手动摘要仍可在详情页随时添加。
	GenerateSummary bool
	CreatedBy       int64
	// SensitivePhrases 敏感话术禁用词(来自所选「敏感话术模板」,调用方已按租户校验归属并合并去重)。
	// 非空时双管齐下:prompt 末尾负向硬约束(【敏感话术硬约束】) + 生成完成后 ScrubSensitivePhrases
	// 确定性删除兜底(与联系方式过滤同哲学:纯 prompt 软约束不可靠)。摘要同样过滤。
	SensitivePhrases []string
	// TargetCustomer 面向客户语境(来自所选关键词矩阵):让文章站在具体细分行业客户视角写作。可空。
	TargetCustomer *TargetCustomerCtx
	// AnalyzeTargetCustomer 在取得文章级租约后生成客户分析，避免排队任务在 handler 阶段抢占模型。
	AnalyzeTargetCustomer bool
	// AutoInline true 时,user prompt 末尾追加"在合适位置插入 2-4 张插图"指令,
	// LLM 输出形如 `![描述](inline://1)` 的 markdown 占位符。saveArticle 后由调用方
	// (article handler / automationexec)扫描占位符并提交 imagejob.SceneArticleInline。
	// 与 AutoCover 解耦:可以两者都开,也可以只开插图不要封面。
	AutoInline bool
	// OptimizeForLLM enables the optional second pass for interactive single
	// article generation and explicitly enabled batch jobs. Automation/station
	// callers leave it false.
	OptimizeForLLM bool
	// RewritePromptSnapshot locks one platform prompt version across a batch.
	// Nil preserves realtime/single-background behavior: resolve the active
	// prompt when this generation begins.
	RewritePromptSnapshot *RewritePromptSnapshot
	// 计费(节点中心代理用):BillRefID 为「生成会话」级稳定 id(文章 id 流末才有,故由调用方
	// 预生成会话 id),经 llm 中心代理透传给中心,中心 serve-time 按 (BillAction,BillRefID) 幂等
	// 强制扣代理算力(白嫖根治:扣费与中心服务 LLM 原子绑定,不因成功后漏扣/重试竞态而白嫖)。
	// 成功后节点本地按同 id 扣客户 + fed 去重不双扣,失败按同 id 退款。中心模式留空(本地 LLM 不读)。
	BillAction string
	BillRefID  int64
	// SuppressArticleGeneratedNotify true 时跳过「文章生成成功」微信推送(自动任务路径置位:
	// 由 automation_done 汇总,避免单次自动任务双推刷屏)。
	SuppressArticleGeneratedNotify bool
	// StationGroupItemID 非零时，文章创建与 item 的唯一关联在同一 INSERT 落库；
	// worker 崩溃后可按 item 恢复，绝不重新生成。其余生成恢复字段仅内部使用。
	StationGroupItemID          int64
	GenerationAttempt           int
	GenerationBilledSegments    int
	GenerationAttemptedSegments int
}

// StreamCallback SSE 输出 + 落库的回调汇总。调用方实现这些方法把数据 forward 给前端。
type StreamCallback interface {
	OnStart(meta map[string]any) // 生成开始(provider/model/token estimate)
	OnDelta(text string)         // 每个 chunk
	OnFinish(reason string)      // LLM 端 finish 信号
	OnUsage(usage Usage)         // token 统计
}

// StreamStageCallback is optional so existing callback implementations remain
// source-compatible. The portal SSE callback implements it for two-pass UI.
type StreamStageCallback interface {
	OnStage(stage string, reset bool)
}

func emitStreamStage(cb StreamCallback, stage string, reset bool) {
	if staged, ok := cb.(StreamStageCallback); ok {
		staged.OnStage(stage, reset)
	}
}

// Usage 透传 LLM 统计。
type Usage struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
}

// Stream performs the normal first pass and, when explicitly requested, a
// platform-managed second rewrite pass. A failed rewrite falls back to the
// complete first draft and is persisted for manual review.
func (s *Service) Stream(ctx context.Context, req Req, cb StreamCallback) (*GenOutcome, error) {
	out := &GenOutcome{BaseBillRefID: req.BillRefID}
	if req.TenantID <= 0 {
		return out, errors.New("tenant_id required")
	}
	lease, err := s.tenantQueue.Acquire(ctx, req.TenantID)
	if err != nil {
		return out, fmt.Errorf("等待企业生成队列: %w", err)
	}
	defer lease.Release()
	ctx = lease.Context(ctx)
	s.enrichTargetCustomer(ctx, &req)
	tpl, err := s.resolveTemplate(req)
	if err != nil {
		return out, fmt.Errorf("template: %w", err)
	}
	var rewriteTpl *prompt.Template
	if req.OptimizeForLLM {
		rewriteTpl, err = s.resolveRewritePrompt(req)
		if err != nil {
			return out, errors.New("文章二次优化暂不可用，请稍后重试或关闭该选项")
		}
		out.RewritePromptVersion = rewriteTpl.Version
	}
	provider, err := s.selectLLMProvider(req)
	if err != nil {
		return out, err
	}
	draftReq := req
	if req.OptimizeForLLM {
		// Inline placeholders belong only to the final rewrite result.
		draftReq.AutoInline = false
	}
	sysPrompt, userPrompt, ragCtx, ragGrounded, encTpl, tplVars, diag, err := s.buildMessages(ctx, draftReq, tpl)
	if err != nil {
		return out, fmt.Errorf("build messages: %w", err)
	}
	if cb != nil {
		cb.OnStart(map[string]any{
			"provider_id":     provider.ID,
			"model":           firstNonEmpty(req.Model, provider.Model),
			"template_id":     tpl.ID,
			"rag_used":        ragGrounded, // 真有命中片段才 true(无命中只注入防编造约束,不算"已检索到知识")
			"rewrite_enabled": req.OptimizeForLLM,
		})
	}
	emitStreamStage(cb, "draft", false)
	var buf strings.Builder
	var usage Usage
	writer := newCallbackWriter(ctx, cb, &buf)
	streamErr := s.llm.Stream(ctx, domainllm.ChatReq{
		TenantID: req.TenantID,
		Messages: []infrallm.Message{
			{Role: "system", Content: sysPrompt},
			{Role: "user", Content: userPrompt},
		},
		Model:        req.Model,
		MaxTokens:    singleCallMaxTokensFor(req.WordCountRange),
		BillAction:   req.BillAction,
		BillRefID:    req.BillRefID,
		EncTemplate:  encTpl,
		TemplateVars: tplVars,
	}, writer, func(u domainllm.Usage) {
		usage.PromptTokens += u.PromptTokens
		usage.CompletionTokens += u.CompletionTokens
		usage.TotalTokens += u.TotalTokens
		if cb != nil {
			cb.OnUsage(usage)
		}
	})
	out.AttemptedSegments = 1
	draft, draftAssessment := s.finalizeAndAssess(draftReq, buf.String(), writer.finishReason, writer.partial, streamErr != nil || writer.errMsg != "")
	if draft == "" {
		s.log.Warn("generation: empty draft aborted",
			zap.Int64("tenant_id", req.TenantID), zap.Int64("automation_template_id", req.AutomationTemplateID),
			zap.Int64("provider_id", provider.ID), zap.String("model", firstNonEmpty(req.Model, provider.Model)),
			zap.String("finish_reason", writer.finishReason), zap.Bool("partial", writer.partial),
			zap.Int("raw_len", buf.Len()), zap.String("writer_err", writer.errMsg), zap.NamedError("stream_err", streamErr))
		switch {
		case streamErr != nil:
			return out, streamErr
		case writer.errMsg != "":
			return out, errors.New(writer.errMsg)
		default:
			return out, errors.New("生成内容为空")
		}
	}

	content := draft
	assessment := draftAssessment
	out.QualityWarnings = rewriteQualityWarnings(diag)
	promptSnapshot := sysPrompt + "\n\n" + userPrompt
	if req.OptimizeForLLM && draftAssessment.contentComplete {
		rewriteSystem, rewriteUser := s.buildRewriteMessages(req, rewriteTpl, draft, userPrompt, ragCtx, out.QualityWarnings)
		emitStreamStage(cb, "rewrite", true)
		var rewriteBuf strings.Builder
		rewriteWriter := newCallbackWriter(ctx, cb, &rewriteBuf)
		out.AttemptedSegments = 2 // once initiated, the fixed extra unit is due
		rewriteStreamErr := s.llm.Stream(ctx, domainllm.ChatReq{
			TenantID: req.TenantID,
			Messages: []infrallm.Message{
				{Role: "system", Content: rewriteSystem},
				{Role: "user", Content: rewriteUser},
			},
			Model:      req.Model,
			MaxTokens:  singleCallMaxTokensFor(req.WordCountRange),
			BillAction: req.BillAction,
			BillRefID:  req.BillRefID + 1,
		}, rewriteWriter, func(u domainllm.Usage) {
			usage.PromptTokens += u.PromptTokens
			usage.CompletionTokens += u.CompletionTokens
			usage.TotalTokens += u.TotalTokens
			if cb != nil {
				cb.OnUsage(usage)
			}
		})
		rewritten, rewriteAssessment := s.finalizeAndAssess(
			req,
			rewriteBuf.String(),
			rewriteWriter.finishReason,
			rewriteWriter.partial,
			rewriteStreamErr != nil || rewriteWriter.errMsg != "",
		)
		rewriteError := ""
		if rewritten != "" && rewriteStreamErr == nil && rewriteWriter.errMsg == "" && rewriteAssessment.contentComplete {
			if fidelityErr := validateRewriteFidelity(draft, rewritten, diag.CTAAllowance); fidelityErr != nil {
				rewriteError = "二次优化保真校验失败：" + fidelityErr.Error()
			} else {
				content = rewritten
				assessment = rewriteAssessment
				out.RewriteStatus = RewriteStatusSucceeded
			}
		}
		if out.RewriteStatus != RewriteStatusSucceeded {
			out.RewriteStatus = RewriteStatusFailed
			if rewriteError == "" {
				rewriteError = "二次优化调用失败或输出不完整"
			}
			assessment = forceAssessmentReview(draftAssessment, rewriteError+"，已保留初稿并转人工复核")
			s.log.Warn("article rewrite failed; preserving first draft",
				zap.Int64("tenant_id", req.TenantID),
				zap.String("rewrite_error", rewriteError),
				zap.Error(rewriteStreamErr),
				zap.String("stream_error", rewriteWriter.errMsg))
		}
		promptSnapshot = buildRewriteSnapshot(
			sysPrompt, userPrompt, draft, rewriteTpl,
			rewriteSystem, rewriteUser, out.RewriteStatus, rewriteError,
		)
	} else if req.OptimizeForLLM {
		out.RewriteStatus = RewriteStatusNotStarted
		promptSnapshot = buildRewriteSnapshot(
			sysPrompt, userPrompt, draft, rewriteTpl,
			"", "", out.RewriteStatus, "初稿输出不完整，未发起二次优化",
		)
	}
	applyAssessment(out, assessment)
	if req.OptimizeForLLM && out.AttemptedSegments >= 2 {
		out.BilledSegments++
	}
	req.Title = assessment.finalTitle
	// 摘要(可选):勾选才追加一次独立 LLM 调用概括【最终正文】(不向客户单独计费)。
	// 不勾/调用失败=摘要为空,无机械兜底;联系方式剔除由 saveArticle 单点无条件执行。
	var llmSummary string
	if req.GenerateSummary {
		llmSummary = s.scrubSensitive(s.summarizeArticle(ctx, req.TenantID, req.Title, content), req, "summary")
	}
	req.GenerationBilledSegments = out.BilledSegments
	req.GenerationAttemptedSegments = out.AttemptedSegments
	saved, err := s.saveArticle(req, tpl, provider.ID, firstNonEmpty(req.Model, provider.Model),
		content, llmSummary, usage, promptSnapshot, assessment)
	if err != nil {
		return out, fmt.Errorf("save article: %w", err)
	}
	out.Article = saved
	return out, nil
}

// Generate is the non-streaming counterpart used by the background worker for
// single and batch jobs. Callers that keep OptimizeForLLM=false retain the
// historical strict single-call flow.
func (s *Service) Generate(ctx context.Context, req Req) (*GenOutcome, error) {
	out := &GenOutcome{BaseBillRefID: req.BillRefID}
	if req.TenantID <= 0 {
		return out, errors.New("tenant_id required")
	}
	lease, err := s.tenantQueue.Acquire(ctx, req.TenantID)
	if err != nil {
		return out, fmt.Errorf("等待企业生成队列: %w", err)
	}
	defer lease.Release()
	ctx = lease.Context(ctx)
	s.enrichTargetCustomer(ctx, &req)
	tpl, err := s.resolveTemplate(req)
	if err != nil {
		return out, fmt.Errorf("template: %w", err)
	}
	var rewriteTpl *prompt.Template
	if req.OptimizeForLLM {
		rewriteTpl, err = s.resolveRewritePrompt(req)
		if err != nil {
			return out, errors.New("文章二次优化暂不可用，请稍后重试或关闭该选项")
		}
		out.RewritePromptVersion = rewriteTpl.Version
	}
	provider, err := s.selectLLMProvider(req)
	if err != nil {
		return out, err
	}
	draftReq := req
	if req.OptimizeForLLM {
		draftReq.AutoInline = false
	}
	sysPrompt, userPrompt, ragCtx, _, encTpl, tplVars, diag, err := s.buildMessages(ctx, draftReq, tpl)
	if err != nil {
		return out, fmt.Errorf("build messages: %w", err)
	}

	var usage Usage
	segCtx, segCancel := context.WithTimeout(ctx, singleCallTimeout)
	resp, completionErr := s.llm.Completion(segCtx, domainllm.ChatReq{
		TenantID: req.TenantID,
		Messages: []infrallm.Message{
			{Role: "system", Content: sysPrompt},
			{Role: "user", Content: userPrompt},
		},
		Model:        req.Model,
		MaxTokens:    singleCallMaxTokensFor(req.WordCountRange),
		BillAction:   req.BillAction,
		BillRefID:    req.BillRefID,
		EncTemplate:  encTpl,
		TemplateVars: tplVars,
	})
	segCancel()
	out.AttemptedSegments = 1
	var raw, finishReason string
	if resp != nil && len(resp.Choices) > 0 {
		choice := resp.Choices[0]
		raw = infrallm.ContentAsString(choice.Message.Content)
		finishReason = choice.FinishReason
	}
	draft, draftAssessment := s.finalizeAndAssess(draftReq, raw, finishReason, false, completionErr != nil)
	if draft == "" {
		s.log.Warn("generation: empty draft aborted",
			zap.Int64("tenant_id", req.TenantID), zap.Int64("automation_template_id", req.AutomationTemplateID),
			zap.Int64("provider_id", provider.ID), zap.String("model", firstNonEmpty(req.Model, provider.Model)),
			zap.String("finish_reason", finishReason), zap.Bool("partial", false),
			zap.Int("raw_len", len(raw)), zap.String("writer_err", ""), zap.NamedError("completion_err", completionErr))
		if completionErr != nil {
			return out, completionErr
		}
		if resp == nil || len(resp.Choices) == 0 {
			return out, errors.New("empty choices")
		}
		return out, errors.New("生成内容为空")
	}
	usage.PromptTokens = resp.Usage.PromptTokens
	usage.CompletionTokens = resp.Usage.CompletionTokens
	usage.TotalTokens = resp.Usage.TotalTokens

	content := draft
	assessment := draftAssessment
	out.QualityWarnings = rewriteQualityWarnings(diag)
	promptSnapshot := sysPrompt + "\n\n" + userPrompt
	if req.OptimizeForLLM && draftAssessment.contentComplete {
		rewriteSystem, rewriteUser := s.buildRewriteMessages(req, rewriteTpl, draft, userPrompt, ragCtx, out.QualityWarnings)
		out.AttemptedSegments = 2
		rewriteCtx, rewriteCancel := context.WithTimeout(ctx, singleCallTimeout)
		rewriteResp, rewriteErr := s.llm.Completion(rewriteCtx, domainllm.ChatReq{
			TenantID: req.TenantID,
			Messages: []infrallm.Message{
				{Role: "system", Content: rewriteSystem},
				{Role: "user", Content: rewriteUser},
			},
			Model:      req.Model,
			MaxTokens:  singleCallMaxTokensFor(req.WordCountRange),
			BillAction: req.BillAction,
			BillRefID:  req.BillRefID + 1,
		})
		rewriteCancel()
		rewriteError := ""
		if rewriteResp != nil {
			usage.PromptTokens += rewriteResp.Usage.PromptTokens
			usage.CompletionTokens += rewriteResp.Usage.CompletionTokens
			usage.TotalTokens += rewriteResp.Usage.TotalTokens
		}
		if rewriteErr == nil && rewriteResp != nil && len(rewriteResp.Choices) > 0 {
			rewriteChoice := rewriteResp.Choices[0]
			rewriteRaw := strings.TrimSpace(infrallm.ContentAsString(rewriteChoice.Message.Content))
			rewritten, rewriteAssessment := s.finalizeAndAssess(req, rewriteRaw, rewriteChoice.FinishReason, false, false)
			if rewritten != "" && rewriteAssessment.contentComplete {
				if fidelityErr := validateRewriteFidelity(draft, rewritten, diag.CTAAllowance); fidelityErr != nil {
					rewriteError = "二次优化保真校验失败：" + fidelityErr.Error()
				} else {
					content = rewritten
					assessment = rewriteAssessment
					out.RewriteStatus = RewriteStatusSucceeded
				}
			} else {
				rewriteError = "二次优化输出为空或不完整"
			}
		} else {
			rewriteError = "二次优化调用失败"
		}
		if out.RewriteStatus != RewriteStatusSucceeded {
			out.RewriteStatus = RewriteStatusFailed
			assessment = forceAssessmentReview(draftAssessment, rewriteError+"，已保留初稿并转人工复核")
			s.log.Warn("article rewrite failed; preserving first draft",
				zap.Int64("tenant_id", req.TenantID), zap.String("rewrite_error", rewriteError), zap.Error(rewriteErr))
		}
		promptSnapshot = buildRewriteSnapshot(
			sysPrompt, userPrompt, draft, rewriteTpl,
			rewriteSystem, rewriteUser, out.RewriteStatus, rewriteError,
		)
	} else if req.OptimizeForLLM {
		out.RewriteStatus = RewriteStatusNotStarted
		promptSnapshot = buildRewriteSnapshot(
			sysPrompt, userPrompt, draft, rewriteTpl,
			"", "", out.RewriteStatus, "初稿输出不完整，未发起二次优化",
		)
	}
	applyAssessment(out, assessment)
	if req.OptimizeForLLM && out.AttemptedSegments >= 2 {
		out.BilledSegments++
	}
	req.Title = assessment.finalTitle
	// 摘要(可选,与 Stream 同口径):勾选才生成,联系方式剔除统一在 saveArticle 单点执行。
	var llmSummary string
	if req.GenerateSummary {
		llmSummary = s.scrubSensitive(s.summarizeArticle(ctx, req.TenantID, req.Title, content), req, "summary")
	}
	req.GenerationBilledSegments = out.BilledSegments
	req.GenerationAttemptedSegments = out.AttemptedSegments
	saved, err := s.saveArticle(req, tpl, provider.ID, firstNonEmpty(req.Model, provider.Model),
		content, llmSummary, usage, promptSnapshot, assessment)
	if err != nil {
		return out, fmt.Errorf("save article: %w", err)
	}
	out.Article = saved
	return out, nil
}

func applyAssessment(out *GenOutcome, a contentAssessment) {
	out.BilledSegments = a.billingUnits
	out.VisibleWordCount = a.visibleWords
	out.MarkdownCharCount = a.markdownChars
	out.TargetMin = a.targetMin
	out.TargetMax = a.targetMax
	out.WithinRange = a.withinRange
	out.Complete = a.complete
	out.ContentComplete = a.contentComplete
	out.IncompleteReason = a.incompleteReason
	out.Warning = a.warning
	out.FinishReason = a.finishReason
	out.FinalTitle = a.finalTitle
	out.TitleSource = a.titleSource
}

// selectLLMProvider 取 LLM provider 元数据(provider_id/model 用于 OnStart 展示与文章落库)。
//
// 节点(独立部署)本地 provider 池为空——LLM 经 llm 中心代理在中心执行,真实 key/模型在中心、
// 节点不持有。此时 SelectActive 必失败;只要处于中心代理模式(s.llm.HasCentral)就用占位 provider
// 续跑(provider_id=0 表示「中心提供」,model 取用户所选或 "central"),否则才是真·未配置 provider 报错。
//
// 修复:此前直接 `return err` 会让节点文章生成在选 provider 这步就崩,中心代理 LLM 根本接不进生成流。
func (s *Service) selectLLMProvider(req Req) (*apiprovider.Provider, error) {
	if s.llm != nil && s.llm.HasCentral() {
		// Node requests always execute on the center provider pool. Do not let a
		// stale/accidental local provider row affect metadata or testability.
		return &apiprovider.Provider{Model: firstNonEmpty(req.Model, "central")}, nil
	}
	if s.providers == nil {
		return nil, errors.New("llm provider service unavailable")
	}
	provider, _, err := s.providers.SelectActive(req.TenantID, apiprovider.KindLLM)
	if err != nil {
		return nil, fmt.Errorf("select llm provider: %w", err)
	}
	return provider, nil
}

// resolveTemplate 优先 ID,其次 Code。Code 走平台共享(tenant_id=0)。
//
// 归属护栏(0160 顺手收口):按 id 只允许引用【本企业模板】或【平台共享模板(tenant_id=0 且
// owner_agent_id=0)】。别家企业的模板、代理自建模板(owner>0)一律拒绝 —— 代理模板必须经
// 模板中心拉取成本企业副本后使用,防止按 id 枚举蹭用未授权模板。
func (s *Service) resolveTemplate(req Req) (*prompt.Template, error) {
	var tpl *prompt.Template
	var err error
	switch {
	case req.PromptTemplateID > 0:
		tpl, err = s.prompts.Get(req.PromptTemplateID)
	case req.PromptCode != "":
		tpl, err = s.prompts.GetByCode(req.PromptCode) // GetByCode 自带 tenant_id=0 且 owner=0 过滤
	default:
		return nil, errors.New("prompt_template_id or prompt_code required")
	}
	if err != nil {
		return nil, err
	}
	if prompt.IsInternalCode(tpl.Code) {
		return nil, errors.New("internal prompt cannot be used as an article template")
	}
	if !s.prompts.CanUseForTenant(tpl, req.TenantID) {
		return nil, errors.New("提示词模板不可用或已停用,请重新选择提示词模板")
	}
	return tpl, nil
}

// buildMessages 拼 system + user。
//
// system 由模板内容 + (可选) RAG 上下文组成。
// user 由 keywords + title + 转化目标 构成。
// 模板里支持简单 {{var}} 替换;ConversionGoalID > 0 时自动注入本地拷贝的 Variables["cta"]。
//
// 副作用约束:绝不修改 req.Variables 这个 map(避免污染调用方在批量场景下复用的状态)。
//
// 防复刻(节点密文模板):当 tpl.ContentEncrypted==1 且处于节点中心代理模式时,本函数【不】在本地解密/插值
// (节点无中心 key 也不该接触明文),而是把密文模板与最终 vars 经返回值 encTpl/tplVars 上交调用方,
// 由 LLM 调用透传中心,在中心解密+插值后前置到 system message。此时本地 sys 只含 RAG 段(以 \n\n 开头),
// 中心拼接 decrypt(encTpl) 插值结果 + sys 即还原完整 system。非密文/中心自身仍走本地 interpolate。
func (s *Service) buildMessages(ctx context.Context, req Req, tpl *prompt.Template) (sys, user, ragCtx string, ragGrounded bool, encTpl string, tplVars map[string]string, diag messageDiagnostics, err error) {
	diag.RAGRequested = req.UseRAG
	// 防御:密文模板必须经中心代理解密(节点无中心 key)。理论不可达(中心库恒明文、节点恒有 central),
	// 但若误配触发(节点既拉了密文模板又配了本地 provider 且 central 未注入),下方 else 分支会把密文乱码
	// 当明文 Interpolate 喂本地 LLM 生成脏文。此处显式报错,把潜在脏文降级为干净失败。
	if tpl != nil && tpl.ContentEncrypted == 1 && !s.llm.HasCentral() {
		return "", "", "", false, "", nil, diag, errors.New("encrypted template requires central proxy")
	}
	inputs := s.resolveTemplateInputs(req)
	vars := inputs.vars
	diag.CTAAllowance = inputs.ctaSection + "\n" + vars["cta_contact"]
	focusKeyword := inputs.focusKeyword
	wordRange := inputs.wordRange
	ctaText := inputs.ctaText
	ctaSection := inputs.ctaSection
	if issues := validateTemplateInputs(tpl, vars); len(issues) > 0 {
		return "", "", "", false, "", nil, diag, &InputValidationError{Issues: issues}
	}

	// 模板 → system prompt(此时 vars["cta"] 已可能被填好)。
	// 密文模板(节点防复刻):不在本地解密/插值,把密文 + 最终 vars 上交调用方经 LLM 调用透传中心,
	// sys 留空待中心前置插值结果;非密文(中心系统模板/节点自建/中心自身)走本地 interpolate。
	if tpl.ContentEncrypted == 1 && s.llm.HasCentral() {
		encTpl = tpl.Content // 密文(base64),节点解不开
		tplVars = vars       // 最终变量(已注入 cta / 内建变量 / word_count_range 等)
	} else {
		sys = StripUnresolvedVars(Interpolate(tpl.Content, vars))
	}

	// RAG 拼接
	if req.UseRAG && s.knowledge != nil {
		// 最终标题要等正文写完后才能确定；检索阶段使用可选工作标题 + 当前文章的
		// 唯一核心长尾词，既保留用户方向，又不把尚不存在的最终标题当事实。
		query := strings.TrimSpace(strings.Join([]string{req.Title, focusKeyword}, " "))
		topK := req.TopK
		if topK <= 0 {
			topK = 5
		}
		hits, qerr := s.knowledge.SearchWithOptions(ctx, req.TenantID, query, knowledge.SearchOptions{
			TopK: topK,
			// 0.20 偏低会召回"表面词相似、语义无关"的片段当知识用,正是用户反馈"用了不是知识库该有的内容"的来源之一;
			// 上调到 0.25 收紧相关性(AI 客服更严用 0.30),配合下方强约束 prompt 一起治理"用假知识"。
			MinScore:            0.25,
			DedupByItem:         true,
			MaxPerItem:          2,
			CandidateMultiplier: 3,
			// 手动选择知识库:空=检索全部(自动);非空=只在选中的 item 范围内检索。
			ItemIDs: req.KnowledgeItemIDs,
		})
		if qerr != nil {
			// RAG 错误不致命:降级到无 RAG 继续生成。记 warn 让运维定位 provider/向量库问题。
			s.log.Warn("generation.buildMessages: RAG search failed (continuing without RAG)",
				zap.Int64("tenant_id", req.TenantID),
				zap.String("query", query),
				zap.Error(qerr))
		} else if len(hits) > 0 {
			// 强约束 grounding:涉及本企业的【具体事实】必须严格依据下列真实资料,不得编造/臆测/添加资料里没有的企业事实
			// (根治"用假知识")。同时是【内部写作依据】,正文绝不能出现"知识库/资料/未提供"等提及资料来源或其缺失的字样
			// ——用户明确要求:严格归一不能外露到文章里。
			var b strings.Builder
			b.WriteString("\n\n【企业知识库(真实资料 · 严格依据)】下列是本企业的真实资料。凡涉及本企业的具体事实")
			b.WriteString("(产品/服务名称、参数与数据、资质荣誉、客户案例、政策与价格等),必须严格依据下列资料,")
			b.WriteString("不得编造、臆测或添加资料中不存在的企业事实;资料未覆盖之处改用不涉及具体企业数据的通用表述。")
			b.WriteString("注意:这些仅是给你的写作依据,必须首先将知识库所有信息检索完成，不能只检索一部分,正文里【绝不能】出现\"知识库\"\"资料\"\"未提供\"\"缺乏相关\"等任何提及资料来源或其缺失的字样。\n")
			for i, h := range hits {
				fmt.Fprintf(&b, "\n[资料 %d](来源: %s)\n%s\n", i+1, h.ItemTitle, h.Content)
			}
			ragCtx = b.String()
			sys += ragCtx
			ragGrounded = true // 真有命中片段才算"已检索到知识"(供 rag_used 标志准确反映)
		}
		// 开启了知识库但检索失败/无匹配:不向正文泄漏任何"无资料"话术,只给 LLM 一条内部防编造约束,
		// 避免它凭训练知识编造本企业的具体事实(用户反馈"用假知识"的另一来源)。
		if ragCtx == "" {
			ragCtx = "\n\n【企业事实约束】本文不得编造任何关于本企业的具体事实(产品/服务名称、参数与数据、资质荣誉、客户案例、政策与价格等);" +
				"凡无确切依据的企业事实一律改用不涉及具体企业数据的通用表述。正文里【绝不能】出现\"知识库\"\"资料未提供\"\"缺乏相关资料\"等任何提及资料或其缺失的字样。\n"
			sys += ragCtx
		}
	}
	if req.UseRAG && s.knowledge == nil {
		ragCtx = "\n\n【企业事实约束】本文不得编造任何关于本企业的具体事实(产品/服务名称、参数与数据、资质荣誉、客户案例、政策与价格等);" +
			"凡无确切依据的企业事实一律改用不涉及具体企业数据的通用表述。正文里【绝不能】出现\"知识库\"\"资料未提供\"\"缺乏相关资料\"等任何提及资料或其缺失的字样。\n"
		sys += ragCtx
	}
	diag.RAGGrounded = ragGrounded

	if req.BodyDrivenTitle {
		// 放在 system prompt 最末尾，使正文驱动标题规则优先于模板中的标题骨架。
		// 标题标记仍由本次正文调用输出，不增加任何模型调用。
		sys += s.bodyDrivenTitlePrompt(req, focusKeyword, time.Now())
	}

	// user prompt
	var ub strings.Builder
	if req.Title != "" {
		if req.BodyDrivenTitle {
			fmt.Fprintf(&ub, "工作标题（可选，仅供选题方向）:%s\n", req.Title)
		} else {
			fmt.Fprintf(&ub, "标题方向:%s\n", req.Title)
		}
	}
	// 单篇聚焦:一篇文章只围绕【一个】核心长尾词展开(focusKeyword 已在内建变量段取 Keywords 首词),
	// 不把整组矩阵词全列出来 —— 这是根治「正文开头加粗堆一串关键词」的源头。
	if focusKeyword != "" {
		fmt.Fprintf(&ub, "核心长尾词:%s\n", focusKeyword)
	}
	// 面向客户语境:让文章站在具体细分行业客户视角写作;地区作为候选交给 LLM 智能辨别是否融入。
	if tc := req.TargetCustomer; tc != nil && (tc.Category != "" || len(tc.Industries) > 0 || strings.TrimSpace(tc.Analysis) != "") {
		ub.WriteString("面向客户:")
		ub.WriteString(tc.Category)
		if len(tc.Industries) > 0 {
			ub.WriteString("(细分行业:" + strings.Join(tc.Industries, "、") + ")")
		}
		ub.WriteString("\n请站在上述细分行业客户的视角与关切组织内容")
		if len(tc.Regions) > 0 {
			ub.WriteString(";如与地域相关,可自然融入这些地区:" + strings.Join(tc.Regions, "、") + "(按内容需要判断是否使用,不必每篇都带)")
		}
		ub.WriteString("。\n")
		if a := strings.TrimSpace(tc.Analysis); a != "" {
			ub.WriteString("【面向客户分析(供写作参考)】\n" + a + "\n")
		}
	}
	// 注:模板的「文章类型 / 行业」仅作 AI 生成模板时的元数据,【不】再写进 user prompt
	// (文章的行业/类型语境完全由所选关键词矩阵的 target_customer 决定,避免模板标签污染)。
	// 字数:生成时配置(默认 1500-2000),严格控制;模板不再决定字数。
	fmt.Fprintf(&ub, "字数要求:全文严格控制在 %s 字之间,不得明显低于下限或高于上限。\n", wordRange)
	lo, hi := wordRangeBounds(wordRange)
	target := (lo + hi) / 2
	fmt.Fprintf(&ub, "【一次成稿与完整性硬约束】本次只有一次正文生成机会。请先在内部规划章节和篇幅,不要输出规划过程;以约 %d 字为成稿目标,并预留约 15%% 篇幅用于完整结论和 CTA。", target)
	ub.WriteString("接近输出容量时,优先压缩案例、重复解释和次要章节,必须写完当前句子与结尾,严禁在半句、半个列表或未闭合的 markdown 结构处停止;")
	ub.WriteString("若字数与完整性确实冲突,宁可略短也必须交付结构完整、自然收束的文章。\n")
	if ctaSection != "" {
		ub.WriteString(ctaSection)
	}
	if ub.Len() == 0 {
		ub.WriteString("请按 system 中的角色与要求,生成一篇文章。")
	} else {
		ub.WriteString("\n请基于以上信息撰写文章,正文用 markdown 格式")
		if focusKeyword != "" {
			// 有核心长尾词:全文紧扣它,但禁止开头堆词。
			ub.WriteString(",全文紧扣上面的核心长尾词及其搜索意图展开;该长尾词在正文中自然出现 2-4 次即可,在合适位置融入,严禁在开头罗列或加粗堆砌一串关键词/同义变体")
		} else {
			// 无核心长尾词:回落到可选工作标题 + system 要求。
			ub.WriteString(",紧扣工作标题与 system 中的角色要求展开")
		}
		if ctaText != "" {
			ub.WriteString(";结尾段必须围绕\"" + ctaText + "\"给出明确的 CTA")
			if cr := strings.TrimSpace(vars["cta_contact"]); cr != "" {
				ub.WriteString(",并把『" + cr + "』原文写进 CTA 段,不允许用其它联系方式替代,不允许编造手机号 / 微信号 / 网址")
			}
		}
		ub.WriteString("。")
	}
	// 联系方式负向硬约束:关闭「带联系方式」总开关时,从根上禁止联系方式,并要求忽略知识库/资料里溜出来的联系方式
	// ——解决「没选转化目标但知识库带出联系方式」的泄露。但转化目标的联系结果与本开关解耦:
	// 若选了转化目标且带了联系结果(vars["cta_contact"] 已被注入),则豁免它(文末 CTA 必须原样保留),仅禁止其它联系方式。
	if !req.IncludeContactInfo {
		if cr := strings.TrimSpace(vars["cta_contact"]); cr != "" {
			ub.WriteString("\n\n【联系方式硬约束】除结尾 CTA 中指定的『" + cr + "』必须原样保留外,全文不得出现任何其它联系方式(手机号 / 座机 / 微信号 / QQ / 邮箱 / 网址 / 链接 / 二维码 / 门店地址 等);即使 system 角色设定、提示词模板、标题、知识库片段或参考资料里出现了联系方式,也必须忽略,严禁照抄、改写或编造。")
		} else {
			ub.WriteString("\n\n【联系方式硬约束】本文不得出现任何联系方式:手机号 / 座机 / 微信号 / QQ / 邮箱 / 网址 / 链接 / 二维码 / 具体门店地址 等一律不要输出;即使 system 角色设定、提示词模板、标题、知识库片段或参考资料里出现了联系方式,也必须忽略,严禁照抄、改写或编造。")
		}
	}
	// 敏感话术负向硬约束:所选「敏感话术模板」里的禁用词从根上禁止(出口 ScrubSensitivePhrases 再做确定性兜底)。
	// 只列词、不解释业务原因,避免 LLM 借题发挥把禁用词写进"我不能提及…"之类的元话语里。
	if words := normalizeSensitivePhrases(req.SensitivePhrases); len(words) > 0 {
		ub.WriteString("\n\n【敏感话术硬约束】全文(含标题、小标题、图片描述)严禁出现以下词语及其变体写法(加空格、加符号、繁体、拼音等均不允许):『" +
			strings.Join(words, "』『") + "』;即使 system 角色设定、提示词模板、知识库片段或参考资料里出现了这些词,也必须换用其它安全表述,严禁照抄;也不要在文中解释「为什么不能提这些词」。")
	}
	// 反寒暄/反元话语:把开场白扼杀在 prompt 层(出口再用 stripLLMPreamble 做确定性兜底剥除实际泄漏的)。
	// 针对图2「好的,作为一位…我将按照…严格遵循…约束条件。」这类被当成正文写出来的客服腔开场白。
	if req.BodyDrivenTitle {
		ub.WriteString("\n\n【开头硬约束】直接从第一段实质正文开始,不要先写主标题,严禁任何寒暄、自我介绍、复述本提示或承接指令的元话语开场白;")
	} else {
		ub.WriteString("\n\n【开头硬约束】直接从文章正文开始(首行就是标题或第一段实质内容),严禁任何寒暄、自我介绍、复述本提示或承接指令的元话语开场白;")
	}
	ub.WriteString("不得出现『好的』『作为一位/作为一名…』『我将按照…(为您)撰写』『(严格)遵循…要求/格式/约束(条件)』『以下是…』『希望对您有帮助』之类句子,第一句必须是有信息量的正文。")
	// 标题层级约束(出口 normalizeHeadings 再做确定性兜底):治线上实拍的「全文没有 ##、
	// 小节全写成 ###/####」层级塌陷,以及「引言:/必要性:」结构标签混进标题、孤行 "##" 空标题。
	if req.BodyDrivenTitle {
		ub.WriteString("\n\n【正文标题结构硬约束】正文阶段不得输出一级标题(#);各小节标题一律用二级标题(##),小节内的子标题用三级标题(###),严禁跳级(没有 ## 就直接用 ###/####);")
	} else {
		ub.WriteString("\n\n【标题结构硬约束】文章主标题用一级标题(#);正文各小节标题一律用二级标题(##),小节内的子标题用三级标题(###),严禁跳级(没有 ## 就直接用 ###/####);")
	}
	ub.WriteString("标题文字就是标题本身,不得带『引言:』『必要性:』『结语:』『总结:』之类的结构标签前缀;不得输出没有文字的空标题行(如孤零零的 ## )。")
	if !req.BodyDrivenTitle {
		if title := singleLineTitle(req.Title); title != "" {
			ub.WriteString("\n\n【主标题硬约束】文章第一行必须是用一级标题(#)写出的主标题,且主标题文字必须与下面这一行【完全一致、一字不差】,不得添加副标题、冒号扩写、改写或增删任何字:\n# " + title + "\n然后另起一行开始撰写正文。")
		}
	}

	if req.AutoInline {
		ub.WriteString("\n\n# 插图占位符\n")
		ub.WriteString("请在文章合适的小节里插入 2-4 处插图,用 markdown 图片语法:\n")
		ub.WriteString("`![一句话画面描述](inline://N)`\n")
		ub.WriteString("- N 从 1 开始顺序递增,不可重复;描述写中文,30 字以内,只描述画面,不要包含品牌名 / 政治 / 医疗 / 文字\n")
		ub.WriteString("- 插图必须分散在不同小节,首段后、结尾段前各放 1 张是好做法,不要全堆在开头\n")
		ub.WriteString("- 不要给出 https/http 形式的真实 URL,只用 inline://N,后续系统会自动替换为生成图\n")
	}
	user = ub.String()
	return sys, user, ragCtx, ragGrounded, encTpl, tplVars, diag, nil
}

// saveArticle 把生成结果落库。
//
// summary 入参是 summarizeArticle 独立 LLM 调用产出的摘要;摘要是可选功能,
// 没开 GenerateSummary 开关/LLM 失败时为空,落库就是空(无机械兜底)。
// 落库前 finalizeSummary 无条件剔除联系方式(摘要任何开关下都不带电话/微信/网址)。
func (s *Service) saveArticle(
	req Req, tpl *prompt.Template, providerID int64, model string,
	content, summary string, usage Usage, promptSnapshot string, assessment contentAssessment,
) (*article.Article, error) {
	reqTitle := strings.TrimSpace(req.Title)
	title := reqTitle
	if title == "" {
		title = extractTitleFromContent(content)
	}
	if title == "" {
		title = "未命名文章"
	}
	// 标题折叠成单行洁净文本后【同时】用于「标题字段」与正文主标题:二者必须是同一份文本,
	// 才能保证一字不差(标题里的内部换行会把正文 H1 截半、与字段分叉,见 singleLineTitle 注释)。
	title = singleLineTitle(title)
	// req.Title 此时已经由正文反推流程替换为最终标题；统一写入标题字段和正文 H1。
	// 旧调用的边缘场景仍由上面的正文首行兜底。
	content = enforceTitleHeading(title, content)
	summary = finalizeSummary(summary)
	initialStatus, reviewNote := initialArticleStatus(assessment)
	now := time.Now()
	keywordsJSON, _ := json.Marshal(req.Keywords)
	in := article.CreateInput{
		TenantID:                    req.TenantID,
		BatchTaskID:                 req.BatchTaskID,
		KeywordGroupID:              req.KeywordGroupID,
		AutomationTemplateID:        req.AutomationTemplateID,
		CategoryID:                  req.CategoryID,
		StationGroupItemID:          req.StationGroupItemID,
		GenerationBillRefID:         req.BillRefID,
		GenerationAttempt:           req.GenerationAttempt,
		GenerationBilledSegments:    req.GenerationBilledSegments,
		GenerationAttemptedSegments: req.GenerationAttemptedSegments,
		Title:                       title,
		Content:                     content, // 简单同步,后续可分 html/md 双格式
		ContentMD:                   content,
		Summary:                     summary,
		Keywords:                    keywordsJSON,
		PromptSnapshot:              promptSnapshot,
		ProviderID:                  providerID,
		ModelSnapshot:               model,
		TokenPrompt:                 usage.PromptTokens,
		TokenCompletion:             usage.CompletionTokens,
		GeneratedAt:                 &now,
		CreatedBy:                   req.CreatedBy,
		InitialStatus:               initialStatus,
		ReviewNote:                  reviewNote,
	}
	_ = tpl
	saved, err := s.articles.Create(in)
	if err == nil && saved != nil {
		s.logArticleAssessment(saved.ID, req, usage, assessment)
	}
	// 文章生成成功 → 微信推送(仅单篇/交互生成:批量由 batch_done 汇总、自动任务由 automation_done 覆盖,避免刷屏)。
	// best-effort 异步,绝不影响生成主流程。
	if err == nil && saved != nil && saved.Status == article.StatusApproved && s.wechat != nil && req.BatchTaskID == 0 && !req.SuppressArticleGeneratedNotify {
		title, id, tid := saved.Title, saved.ID, req.TenantID
		go func() {
			defer func() {
				if r := recover(); r != nil {
					s.log.Error("article generated notify panic recovered", zap.Any("panic", r))
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			s.wechat.NotifyArticleGenerated(ctx, tid, title, "文章生成", fmt.Sprintf("/articles/%d", id))
		}()
	}
	return saved, err
}

func (s *Service) logArticleAssessment(articleID int64, req Req, usage Usage, assessment contentAssessment) {
	fields := []zap.Field{
		zap.Int64("article_id", articleID),
		zap.Int64("tenant_id", req.TenantID),
		zap.Int64("batch_task_id", req.BatchTaskID),
		zap.Int64("automation_template_id", req.AutomationTemplateID),
		zap.String("title_source", assessment.titleSource),
		zap.String("title_fallback_reason", assessment.titleFallbackReason),
		zap.Bool("topic_covered", assessment.topicCovered),
		zap.Bool("content_complete", assessment.contentComplete),
		zap.String("incomplete_reason", assessment.incompleteReason),
		zap.String("finish_reason", assessment.finishReason),
		zap.Int("token_prompt", usage.PromptTokens),
		zap.Int("token_completion", usage.CompletionTokens),
		zap.Int("visible_words", assessment.visibleWords),
		zap.String("word_count_range", fmt.Sprintf("%d-%d", assessment.targetMin, assessment.targetMax)),
	}
	if !assessment.contentComplete {
		s.log.Warn("generation: incomplete article saved as draft", fields...)
	} else if assessment.titleFallbackReason == "" && assessment.topicCovered {
		s.log.Info("body-driven title resolved", fields...)
	} else {
		s.log.Warn("body-driven title used fallback or failed topic check", fields...)
	}
}

// extractTitleFromContent 从 markdown 首行提取 H1 / 普通首行作为标题。
func extractTitleFromContent(s string) string {
	lines := strings.Split(s, "\n")
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		// markdown H1/H2
		if strings.HasPrefix(ln, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(ln, "#"))
		}
		if strings.HasPrefix(ln, "## ") {
			return strings.TrimSpace(strings.TrimPrefix(ln, "##"))
		}
		// 普通首行,截短
		runes := []rune(ln)
		if len(runes) > 60 {
			return string(runes[:60])
		}
		return ln
	}
	return ""
}

// (extractSummary / markdownPlainText 机械截取摘要已删除:摘要改为可选功能,
// 没有 LLM 摘要时落库就是空,绝不把正文前 N 字当摘要外发 —— 产品方 2026-06-10 定。)

// unresolvedVarPattern 匹配插值后残留的 {{...}} 占位符(花括号内任意非花括号内容,60 字内)。
var unresolvedVarPattern = regexp.MustCompile(`\{\{[^{}]{0,60}\}\}`)

// StripUnresolvedVars 清除模板插值后残留的未解析 {{...}} 占位符。
//
// 模板作者可能使用系统不认识的变量名;若原样送进 LLM,模型面对「核心主体:{{company_name}}」
// 这类空槽位既不知道主体是谁、又常被模板要求"严禁把花括号写进正文",只能写匿名通稿(线上实拍:
// 代理模板中心 87 个模板全按"系统已填真实值"契约设计,而旧链路只填 cta/word_count_range)。
// 导出供中心侧复用:节点密文模板在中心解密+插值后同样清理(见 handlers.NodeFedHandler)。
func StripUnresolvedVars(s string) string {
	if !strings.Contains(s, "{{") {
		return s
	}
	return unresolvedVarPattern.ReplaceAllString(s, "")
}

// Interpolate 简单 {{var}} 替换。{{}} 内空白被 trim。
//
// 导出供中心侧复用:节点把「密文模板 + 变量」回传中心后,中心解密出明文再用本函数插值,
// 与节点本地路径用同一份替换逻辑,杜绝文案漂移(见 handlers.NodeFedHandler 的 LLM 内联解密)。
func Interpolate(tmpl string, vars map[string]string) string {
	if len(vars) == 0 {
		return tmpl
	}
	out := tmpl
	for k, v := range vars {
		out = strings.ReplaceAll(out, "{{"+k+"}}", v)
		out = strings.ReplaceAll(out, "{{ "+k+" }}", v)
	}
	return out
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}
