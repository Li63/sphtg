// batchtask.go 批量任务 CRUD + 入队 handlers。
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/batchpublish"
	"github.com/yuanxujie/geo-system/internal/domain/batchtask"
	"github.com/yuanxujie/geo-system/internal/domain/generation"
	"github.com/yuanxujie/geo-system/internal/domain/keywordgroup"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/media"
	"github.com/yuanxujie/geo-system/internal/domain/meiti"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
	"github.com/yuanxujie/geo-system/internal/domain/sensitivephrase"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/infra/queue"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

type BatchTaskHandler struct {
	Selfmedia *selfmedia.Service
	Svc       *batchtask.Service
	Q         *queue.Client
	KwGroups  *keywordgroup.Service
	Gen       *generation.Service
	Pricing   *pricing.Service

	// LLM / Tenants 用于 BulkCreate 在入队前对每条 entry.title 做「带年月时间标签 + 二次优化」改写。
	// 为 nil 时 BulkCreate 自动跳过优化(回落到原始关键词词条),不影响接口可用性。
	LLM     *domainllm.Service
	Tenants *tenant.Service
	// Media 供「配图来源=图库分类」时校验所选分类非空(无图则提示先上传)。可为 nil(跳过校验)。
	Media *media.Service
	// Sensitive 敏感话术模板(迁移0154):入队前把 sensitive_template_ids 展开成词表快照。可为 nil。
	Sensitive *sensitivephrase.Service
	// Publish 供列表/详情附「自动发布」出箱汇总(已投/待发/跳过/失败)。可为 nil(不附)。
	Publish *batchpublish.Service
	// Articles / MediaSquare 供发布明细解析文章标题与每篇的媒体广场订单。可为 nil(明细退化为仅出箱状态)。
	Articles    *article.Service
	MediaSquare *meiti.Service
	Log         *zap.Logger
}

// batchTaskView 列表/详情返回项:批量任务字段 + 自动发布出箱汇总(仅 auto_publish 批附)。
type batchTaskView struct {
	batchtask.BatchTask
	// PublishConfig 覆盖嵌入模型的同名 JSON 字段。只读成员不接收媒体投放配置，
	// 所有者仍拿到完整快照。
	PublishConfig      json.RawMessage       `json:"publish_config,omitempty"`
	PublishSummary     *batchpublish.Summary `json:"publish_summary,omitempty"`
	FailedArticleCount int64                 `json:"failed_article_count"`
}

// attachPublishSummaries 给开了自动发布的批量任务附出箱汇总。Publish 未注入则原样返回(无汇总)。
func (h *BatchTaskHandler) attachPublishSummaries(tenantID int64, rows []batchtask.BatchTask, includePublishConfig bool) []batchTaskView {
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	autoPublishIDs := make([]int64, 0, len(rows))
	for _, r := range rows {
		if r.AutoPublish == 1 {
			autoPublishIDs = append(autoPublishIDs, r.ID)
		}
	}
	var summaries map[int64]*batchpublish.Summary
	if h.Publish != nil && len(autoPublishIDs) > 0 {
		summaries, _ = h.Publish.SummaryByBatchTasks(tenantID, autoPublishIDs)
	}
	var failedArticleCounts map[int64]int64
	if h.Articles != nil && len(ids) > 0 {
		failedArticleCounts, _ = h.Articles.FailedArticleCountsByBatchTaskIDs(tenantID, ids)
	}
	views := make([]batchTaskView, len(rows))
	for i, r := range rows {
		views[i] = batchTaskView{BatchTask: r, FailedArticleCount: failedArticleCounts[r.ID]}
		if includePublishConfig {
			views[i].PublishConfig = r.PublishConfig
		}
		if r.AutoPublish == 1 && summaries != nil {
			views[i].PublishSummary = summaries[r.ID]
		}
	}
	return views
}

// List GET /api/v1/portal/batch-tasks。
func (h *BatchTaskHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	// kind 默认只列批量任务(batch),避免「单篇后台生成」任务(kind=single)混进批量列表。
	// 前端如需查单篇后台任务,显式传 ?kind=single;传 ?kind=all 则不过滤(列全部)。
	kind := strings.TrimSpace(c.Query("kind"))
	if kind == "" {
		kind = batchtask.KindBatch
	} else if kind == "all" {
		kind = ""
	}
	opts := batchtask.ListOpts{
		TenantID: cl.TenantID,
		Status:   c.Query("status"),
		Keyword:  c.Query("keyword"),
		Kind:     kind,
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 20),
	}
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"items": h.attachPublishSummaries(cl.TenantID, rows, cl.Role != string(jwt.RoleOrgUser)),
		"total": total,
	})
}

// Get GET /api/v1/portal/batch-tasks/:id。
func (h *BatchTaskHandler) Get(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	t, err := h.Svc.Get(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, h.attachPublishSummaries(
		cl.TenantID,
		[]batchtask.BatchTask{*t},
		cl.Role != string(jwt.RoleOrgUser),
	)[0])
}

// publishDetailItem 发布明细的单篇:出箱状态 + 该篇投到的各媒体广场订单。
type publishDetailItem struct {
	ArticleID    int64            `json:"article_id"`
	ArticleTitle string           `json:"article_title"`
	Status       string           `json:"status"`        // 出箱状态:pending/placed/skipped/failed
	ErrorMessage string           `json:"error_message"` // 出箱错误(skipped/failed 时)
	PlacedAt     *time.Time       `json:"placed_at,omitempty"`
	Placements   []publish.Record `json:"placements"` // 该篇文章的媒体广场投放订单(媒体名在 extra.resource_name)
}

// PublishDetail GET /api/v1/portal/batch-tasks/:id/publish-detail
//
// 返回某批量任务每篇文章的自动发布出箱状态 + 投到的各媒体订单(媒体名/状态/审核态/链接)。
// 仅开了 auto_publish 的批有内容;Publish 未注入则返回空。
func (h *BatchTaskHandler) PublishDetail(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	// 校验该批属于本租户(顺带 404 防越权探测他人 batch)。
	if _, err := h.Svc.Get(cl.TenantID, id); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在"})
		return
	}
	if h.Publish == nil {
		c.JSON(http.StatusOK, gin.H{"items": []publishDetailItem{}})
		return
	}
	intents, err := h.Publish.ListJobsByBatch(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	articleIDs := make([]int64, 0, len(intents))
	for _, j := range intents {
		articleIDs = append(articleIDs, j.ArticleID)
	}
	// 文章标题。
	var titles map[int64]string
	if h.Articles != nil && len(articleIDs) > 0 {
		titles, _ = h.Articles.TitlesByIDs(cl.TenantID, articleIDs)
	}
	// 每篇的媒体广场订单,按 article_id 归组。
	ordersByArticle := make(map[int64][]publish.Record)
	if h.MediaSquare != nil && len(articleIDs) > 0 {
		if orders, oerr := h.MediaSquare.ListOrdersByArticles(cl.TenantID, articleIDs); oerr == nil {
			for _, o := range orders {
				ordersByArticle[o.ArticleID] = append(ordersByArticle[o.ArticleID], o)
			}
		}
	}
	items := make([]publishDetailItem, 0, len(intents))
	for _, j := range intents {
		placements := ordersByArticle[j.ArticleID]
		if placements == nil {
			placements = []publish.Record{}
		}
		if cl.Role == string(jwt.RoleOrgUser) {
			placements = redactMediaOrderPrices(placements)
		}
		items = append(items, publishDetailItem{
			ArticleID:    j.ArticleID,
			ArticleTitle: titles[j.ArticleID],
			Status:       j.Status,
			ErrorMessage: j.ErrorMessage,
			PlacedAt:     j.PlacedAt,
			Placements:   placements,
		})
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// BatchCreateReq 新建批量任务入参。
//
// titles:              待生成文章的标题方向列表(由前端按 keyword 组合好,后端不再拆)。
// keywords:            该 batch 共享的关键词集(用于 RAG 检索 / 文章 keywords 字段)。
// prompt_template_ids: 模板列表(每篇随机/轮询挑一个);MVP 阶段固定取第一个,后续扩。
type BatchCreateReq struct {
	Name              string   `json:"name" binding:"required"`
	Titles            []string `json:"titles" binding:"required,min=1"`
	Keywords          []string `json:"keywords"`
	KeywordGroupID    int64    `json:"keyword_group_id"`
	PromptTemplateIDs []int64  `json:"prompt_template_ids" binding:"required,min=1"`
	Model             string   `json:"model"`
	UseRAG            bool     `json:"use_rag"`
}

// Create POST /api/v1/portal/batch-tasks。
//
// 创建任务 + 把 N 个 job LPUSH 到队列(由 worker goroutine 异步消费)。
func (h *BatchTaskHandler) Create(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req BatchCreateReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if h.Gen == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "文章生成预检服务不可用，请稍后重试"})
		return
	}
	promptID := pickTpl(req.PromptTemplateIDs)
	var inputIssues []generation.InputIssue
	for _, title := range req.Titles {
		issues, verr := h.Gen.ValidateInput(generation.Req{
			TenantID:         cl.TenantID,
			KeywordGroupID:   req.KeywordGroupID,
			Title:            title,
			Keywords:         req.Keywords,
			PromptTemplateID: promptID,
			Model:            req.Model,
		})
		if verr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": verr.Error()})
			return
		}
		inputIssues = append(inputIssues, issues...)
	}
	inputIssues = dedupeInputIssues(inputIssues)
	if len(inputIssues) > 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":  generation.FormatInputIssues(inputIssues),
			"issues": inputIssues,
		})
		return
	}
	if h.Pricing != nil {
		units := int64(generation.EstimatedGenerationBillingUnits("", false)) * int64(len(req.Titles))
		if writeCreditPreflightError(c, h.Pricing.EnsureCreditEnough(cl.TenantID, pricing.ActionArticle, units)) {
			return
		}
	}
	tplIDsJSON, _ := json.Marshal(req.PromptTemplateIDs)
	bt, err := h.Svc.Create(batchtask.CreateInput{
		TenantID:          cl.TenantID,
		Name:              req.Name,
		KeywordGroupID:    req.KeywordGroupID,
		PromptTemplateIDs: tplIDsJSON,
		Model:             req.Model,
		Total:             len(req.Titles),
		CreatedBy:         cl.UserID,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// 入队
	jobs := make([]queue.GenerateJob, 0, len(req.Titles))
	now := time.Now()
	for _, title := range req.Titles {
		jobs = append(jobs, queue.GenerateJob{
			BatchTaskID:      bt.ID,
			TenantID:         cl.TenantID,
			Title:            title,
			Keywords:         req.Keywords,
			PromptTemplateID: promptID,
			Model:            req.Model,
			UseRAG:           req.UseRAG,
			CreatedBy:        cl.UserID,
			EnqueuedAt:       now,
			// 入队即定会话计费 id(与 BulkCreate 同):缺它会让本批所有 job 共用 refID=0,
			// node 模式下 nodeChargeAlreadySettled 按 ("article",0) 碰撞 → 除首篇外全部漏扣=白嫖。
			BillRefID: pricing.NewBillRefID(),
		})
	}
	// 入队脱离请求 ctx:用 context.Background(),避免客户端断开 / 超时 abort 掉 enqCtx
	// 导致 LPUSH 一建即 canceled、0 job 入队却把任务误判为失败(根因 R12)。
	enqCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.Q.EnqueueGenerate(enqCtx, jobs); err != nil {
		// 入队失败:任务无法被 worker 消费 → 直接标 failed,前端不会看到永远 pending 的悬挂任务。
		_ = h.Svc.MarkFailed(bt.ID)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "enqueue: " + err.Error(), "batch_task": bt})
		return
	}
	c.JSON(http.StatusOK, bt)
}

// Cancel POST /api/v1/portal/batch-tasks/:id/cancel。
func (h *BatchTaskHandler) Cancel(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Cancel(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// pickTpl 简版策略:取列表首个。多模板轮询/随机由后续阶段扩展。
func pickTpl(ids []int64) int64 {
	if len(ids) == 0 {
		return 0
	}
	return ids[0]
}

// BulkCreateReq 高级批量生成入参 —— 关键词矩阵 + 提示词模板均支持多选。
//
// 新版后端展开规则(与自动任务模板对齐):
//   - TotalCount 决定本批文章总数。
//   - 每一篇按 KeywordGroupStrategy(random / round_robin / first) 先挑一组矩阵,
//     再从该矩阵的完整展开词池随机取词,词池用尽前不重复。
//   - 提示词模板按 PromptStrategy 在每篇上做一次选择。
//
// 兼容老前端:若未提供 TotalCount(<=0)且提供了 PerGroupCount,则走老的
// "每组随机取 N 个不重复关键词,矩阵数 × N 篇" 展开;此分支会被前端逐步弃用。
type BulkCreateReq struct {
	Name            string  `json:"name" binding:"required"`
	KeywordGroupIDs []int64 `json:"keyword_group_ids" binding:"required,min=1"`
	// PerGroupCount 老字段:每组矩阵生成几篇。前端新版已不再下发,保留以兼容老调用。
	PerGroupCount int `json:"per_group_count"`
	// TotalCount 新字段:本批文章总数(1~1000)。优先级高于 PerGroupCount。
	TotalCount int `json:"total_count"`
	// KeywordGroupStrategy 多矩阵分发策略:random / round_robin / first;TotalCount 模式下生效。
	KeywordGroupStrategy string  `json:"keyword_group_strategy"`
	PromptTemplateIDs    []int64 `json:"prompt_template_ids" binding:"required,min=1"`
	PromptStrategy       string  `json:"prompt_strategy"` // random / round_robin / first
	Model                string  `json:"model"`
	UseRAG               bool    `json:"use_rag"`
	// 与单篇生成同语义,但在 batch 维度统一应用:
	//   ConversionGoalID — 全批次共用同一 CTA(>0 时注入 user prompt 的 cta 锚点;<=0 跳过)
	//   CategoryID       — 全批次落同一个文章分类(0 = 未分类)
	//   AutoCover        — JSON 缺省/false 跳过封面图任务,true 异步触发(口径与 ArticleHandler 一致但用 bool,
	//                      新前端默认勾选时需显式传 true;不像单篇用 *bool 兼容老前端,因为 BulkCreate 是新接口)
	//   AutoInline       — 缺省 false,true 时 LLM 在正文输出 inline 占位符并异步生图替换;
	//                      启用后单篇多消耗 2~4 次生图额度
	ConversionGoalID int64 `json:"conversion_goal_id"`
	CategoryID       int64 `json:"category_id"`
	AutoCover        bool  `json:"auto_cover"`
	AutoInline       bool  `json:"auto_inline"`
	// 配图来源(封面 / 正文插图各自独立):"gallery"=从图库分类随机选已有图片,空/"ai"=AI 生图。
	// 全批统一应用,与单篇生成同语义。
	CoverImageSource        string `json:"cover_image_source"`
	CoverGalleryCategoryID  int64  `json:"cover_gallery_category_id"`
	InlineImageSource       string `json:"inline_image_source"`
	InlineGalleryCategoryID int64  `json:"inline_gallery_category_id"`
	// 与单篇生成同语义,batch 维度全批统一应用:
	//   KnowledgeItemIDs   — 手动选择的知识库 item id(空=自动检索全部,需 UseRAG=true)
	//   IncludeContactInfo — 是否带联系方式(默认 false,抑制企业资料/转化目标/知识库泄露的联系方式)
	//   GenerateSummary    — 是否 AI 生成摘要(可选;默认 false,摘要为空、无机械兜底)
	//   WordCountRange     — 生成字数范围(如 1500-2000;空=用系统默认 1500-2000)
	KnowledgeItemIDs   []int64 `json:"knowledge_item_ids"`
	IncludeContactInfo bool    `json:"include_contact_info"`
	GenerateSummary    bool    `json:"generate_summary"`
	WordCountRange     string  `json:"word_count_range"`
	// SensitiveTemplateIDs 所选「敏感话术模板」id(迁移0154);空=不启用。
	// 入队前展开成词表快照,全批统一应用(prompt 硬约束 + 出口确定性删除双保险)。
	SensitiveTemplateIDs []int64 `json:"sensitive_template_ids"`
	// AddTimeLabel / OptimizeTitle 两个独立开关,入队前对每条 entry.title (关键词词条) 改写;
	// 均用 *bool 区分「未传」与「显式 false」,未传等价 true (新接口默认行为):
	//   AddTimeLabel  — 时间标签:加「YYYY年M月」(确定性字符串拼接,不调用 LLM)
	//   OptimizeTitle — 二次优化:改写为更具传播力的完整中文标题
	//                   (先按关键词矩阵隔离,再在矩阵内按 20 条一批;失败的矩阵/批次回落为原词条)
	AddTimeLabel  *bool `json:"add_time_label"`
	OptimizeTitle *bool `json:"optimize_title"`
	// OptimizeWithTime 旧字段,兼容老前端:仅当上面两个新字段都未传时,用它同步两者。
	OptimizeWithTime *bool `json:"optimize_with_time"`
	// IncludeBrandInTitle 标题是否带企业品牌词。独立可选开关,默认【关闭】(标题不带品牌词);
	// 仅显式 true 才在二次优化时允许把品牌名嵌入标题(*bool 区分未传/显式)。
	IncludeBrandInTitle *bool `json:"include_brand_in_title"`
	// AnalyzeTargetCustomer 是否对每个所选矩阵的「面向客户」做一次二次分析(每矩阵一次,组内复用),
	// 让该组文章更贴合细分行业客户;默认 false,避免额外 token。
	AnalyzeTargetCustomer bool `json:"analyze_target_customer"`
	// OptimizeForLLM 对本批每篇文章执行平台托管的第二阶段全文重写。
	// 缺省 false，保持历史单次生成行为。
	OptimizeForLLM bool `json:"optimize_for_llm"`
	// AutoPublish 生成 + 配图完成后自动发布(每篇独立触发)。默认 false。
	AutoPublish bool `json:"auto_publish"`
	// PublishConfig 发布配置:媒体广场字段平铺(结构同自动任务模板的 media_square)+
	// 可选自媒体通道 selfmedia:{enabled,account_ids}。AutoPublish=true 时至少配置一个渠道。
	PublishConfig *batchpublish.Config `json:"publish_config"`
}

// bulkBatchMaxTotal 单次批量任务的总篇数硬上限。
// 1000 是按"worker 16 并发 × 单篇 30s ≈ 30 分钟内跑完"的运维体感选的;
// 超出此值的需求建议拆成多次提交,避免 Redis 一次性入队过多 JSON 把内存撑高。
const bulkBatchMaxTotal = 1000

type bulkKeywordBucket struct {
	gid   int64
	words []string
}

type bulkKeywordSelection struct {
	gid  int64
	word string
}

// selectBulkKeywords 先按既有策略分配矩阵,再在每个矩阵内独立随机取词。
// TotalCount 模式用完一轮完整词池才重新洗牌;旧 PerGroupCount 模式只抽取一轮。
// rng 由调用方提供,以便测试精确复现抽样结果。
func selectBulkKeywords(groups []bulkKeywordBucket, totalCount, perGroupCount int, groupStrategy string, rng *rand.Rand) []bulkKeywordSelection {
	if len(groups) == 0 || (totalCount <= 0 && perGroupCount <= 0) {
		return nil
	}
	selections := make([]bulkKeywordSelection, 0)
	if totalCount <= 0 {
		for _, group := range groups {
			limit := perGroupCount
			if limit > len(group.words) {
				limit = len(group.words)
			}
			order := rng.Perm(len(group.words))
			for _, pos := range order[:limit] {
				selections = append(selections, bulkKeywordSelection{gid: group.gid, word: group.words[pos]})
			}
		}
		return selections
	}

	groupIDs := make([]int64, len(groups))
	groupByID := make(map[int64]int, len(groups))
	for i, group := range groups {
		groupIDs[i] = group.gid
		groupByID[group.gid] = i
	}
	// 完成矩阵分配后再抽词,使矩阵分发策略不受每个词池的大小或洗牌影响。
	assigned := make([]int, totalCount)
	for i := range assigned {
		assigned[i] = groupByID[selectKeywordGroupID(groupIDs, groupStrategy, i)]
	}
	type drawState struct {
		order  []int
		cursor int
	}
	states := make([]drawState, len(groups))
	for _, groupIndex := range assigned {
		group := groups[groupIndex]
		state := &states[groupIndex]
		if state.cursor == len(state.order) {
			state.order = rng.Perm(len(group.words))
			state.cursor = 0
		}
		pos := state.order[state.cursor]
		state.cursor++
		selections = append(selections, bulkKeywordSelection{gid: group.gid, word: group.words[pos]})
	}
	return selections
}

// bulkTitleGroupError 记录某个关键词矩阵的标题优化降级原因。
// BulkCreate 会继续处理其他矩阵,仅把该矩阵的错误写日志,不阻塞整批入队。
type bulkTitleGroupError struct {
	GID int64
	Err error
}

// buildBulkTitleTCHint 把单个关键词矩阵的客户信息整理成标题提示词片段。
// 每次标题优化只接收当前矩阵的片段,避免多个矩阵的行业信息在同一 prompt 中串题。
func buildBulkTitleTCHint(category string, industries []string) string {
	parts := make([]string, 0, 2)
	if s := strings.TrimSpace(category); s != "" {
		parts = append(parts, "客户大类:"+s)
	}
	cleanedIndustries := make([]string, 0, len(industries))
	seen := make(map[string]bool, len(industries))
	for _, industry := range industries {
		if s := strings.TrimSpace(industry); s != "" && !seen[s] {
			seen[s] = true
			cleanedIndustries = append(cleanedIndustries, s)
		}
	}
	if len(cleanedIndustries) > 0 {
		parts = append(parts, "细分行业:"+strings.Join(cleanedIndustries, "、"))
	}
	return strings.Join(parts, "\n")
}

// optimizeBulkTitlesByGroup 对批量任务标题执行「按矩阵隔离」的优化。
// titles/gids 按位置一一对应;返回结果保持原顺序。仅补时间标签时走一次确定性处理,
// 只有启用 LLM 标题优化时才按 gid 分组,每组内部仍由 optimizeTitles 按 20 条切批。
func optimizeBulkTitlesByGroup(
	ctx context.Context,
	llm *domainllm.Service,
	tenants *tenant.Service,
	tenantID int64,
	titles []string,
	gids []int64,
	tcHintByGID map[int64]string,
	now time.Time,
	addTimeLabel bool,
	optimizeTitle bool,
	includeBrand bool,
) ([]string, []bulkTitleGroupError) {
	out := append([]string(nil), titles...)
	if len(titles) == 0 || (!addTimeLabel && !optimizeTitle) {
		return out, nil
	}
	if len(gids) != len(titles) {
		return out, []bulkTitleGroupError{{
			Err: fmt.Errorf("标题与关键词矩阵数量不一致: titles=%d gids=%d", len(titles), len(gids)),
		}}
	}

	// 仅时间标签不依赖矩阵语境,一次确定性处理即可,避免无意义拆组。
	if !optimizeTitle {
		optimized, err := optimizeTitles(ctx, llm, tenants, tenantID, titles, now, addTimeLabel, false, includeBrand, "")
		if len(optimized) == len(out) {
			copy(out, optimized)
		}
		if err != nil {
			return out, []bulkTitleGroupError{{Err: err}}
		}
		return out, nil
	}

	type titleGroup struct {
		gid     int64
		indices []int
		titles  []string
	}
	groups := make([]titleGroup, 0)
	groupIndex := make(map[int64]int)
	for i, gid := range gids {
		idx, ok := groupIndex[gid]
		if !ok {
			idx = len(groups)
			groupIndex[gid] = idx
			groups = append(groups, titleGroup{gid: gid})
		}
		groups[idx].indices = append(groups[idx].indices, i)
		groups[idx].titles = append(groups[idx].titles, titles[i])
	}

	groupErrs := make([]bulkTitleGroupError, 0)
	for _, group := range groups {
		optimized, err := optimizeTitles(
			ctx,
			llm,
			tenants,
			tenantID,
			group.titles,
			now,
			addTimeLabel,
			true,
			includeBrand,
			tcHintByGID[group.gid],
		)
		if len(optimized) == len(group.indices) {
			for i, originalIndex := range group.indices {
				out[originalIndex] = optimized[i]
			}
		} else {
			// 理论上 optimizeTitles 恒等长;防御性回落确保时间标签开关仍兑现。
			fallback, _ := optimizeTitles(ctx, nil, tenants, tenantID, group.titles, now, addTimeLabel, false, includeBrand, "")
			if len(fallback) == len(group.indices) {
				for i, originalIndex := range group.indices {
					out[originalIndex] = fallback[i]
				}
			}
			lengthErr := fmt.Errorf("标题优化结果数量不一致: got=%d want=%d", len(optimized), len(group.indices))
			if err == nil {
				err = lengthErr
			} else {
				err = fmt.Errorf("%v; %w", err, lengthErr)
			}
		}
		if err != nil {
			groupErrs = append(groupErrs, bulkTitleGroupError{GID: group.gid, Err: err})
		}
	}
	return out, groupErrs
}

// BulkCreate POST /api/v1/portal/batch-tasks/bulk
//
// 把"多组关键词矩阵 × 多个提示词模板"展开成一批 GenerateJob,落库 + 入队。
// 一次请求只创建 1 个 batch_task 记录,total 字段为最终入队的文章总数。
func (h *BatchTaskHandler) BulkCreate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req BulkCreateReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if req.AutoPublish && req.PublishConfig != nil && req.PublishConfig.Selfmedia.Active() &&
		!allowSelfmediaChannel(c, h.Selfmedia, cl.TenantID, req.PublishConfig.SelfmediaExecutionChannel) {
		return
	}

	// 批量二次优化在提交时锁定提示词快照。必须在任何标题/客户分析 LLM
	// 调用、任务落库和入队之前完成；不可用时整批拒绝且不产生模型费用。
	var rewriteSnapshot *generation.RewritePromptSnapshot
	if req.OptimizeForLLM {
		if h.Gen == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "文章二次优化暂不可用，请稍后重试或关闭该选项"})
			return
		}
		var snapshotErr error
		rewriteSnapshot, snapshotErr = h.Gen.ActiveRewritePromptSnapshot()
		if snapshotErr != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "文章二次优化暂不可用，请稍后重试或关闭该选项"})
			return
		}
	}
	// 转化目标为可选:>0 时全批共用该 CTA(注入 user prompt),<=0 则本批文章结尾不带转化引导。
	// generation.buildMessages 已对 ConversionGoalID<=0 安全降级,无需在此强制。
	if h.KwGroups == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "keyword group service not wired"})
		return
	}

	// 配图来源校验:选了「图库随机选图」但分类无图 → 直接 400 提示先上传(不创建任务、不入队)。
	coverSource := resolveImageSource(req.CoverImageSource)
	inlineSource := resolveImageSource(req.InlineImageSource)
	// 企业级「AI 生图」开关(默认关闭):关闭时 'ai' 一律降级 'gallery'(生成 worker 处另有同口径兜底)。
	coerceImageSourcesForTenant(h.Tenants, cl.TenantID, &coverSource, &inlineSource)
	if req.AutoCover {
		if err := validateGalleryCategoryNonEmpty(h.Media, cl.TenantID, coverSource, req.CoverGalleryCategoryID, "封面"); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	if req.AutoInline {
		if err := validateGalleryCategoryNonEmpty(h.Media, cl.TenantID, inlineSource, req.InlineGalleryCategoryID, "正文插图"); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}

	// 自动发布配置:开启则校验至少配置一个渠道,并固化为快照随 batch_task 持久化(对账 loop 消费)。
	var publishConfigJSON json.RawMessage
	if req.AutoPublish {
		if req.PublishConfig == nil ||
			(!req.PublishConfig.MediaSquareActive() && !req.PublishConfig.Selfmedia.Active()) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "开启自动发布后,请至少配置一个发布渠道(媒体广场媒体或自媒体账号)"})
			return
		}
		b, mErr := json.Marshal(req.PublishConfig)
		if mErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "发布配置序列化失败: " + mErr.Error()})
			return
		}
		publishConfigJSON = b
	}

	// 1. 逐组展开关键词。
	//
	// 不论新老分支都先展开每个矩阵的可用词,后续按需挑选。
	// Expand 第二参数是"最多取多少个词":读取完整可用词池,由拓词服务统一控制上限。
	groups := make([]bulkKeywordBucket, 0, len(req.KeywordGroupIDs))
	seenGIDs := make(map[int64]struct{}, len(req.KeywordGroupIDs))
	for _, gid := range req.KeywordGroupIDs {
		if gid <= 0 {
			continue
		}
		if _, exists := seenGIDs[gid]; exists {
			continue
		}
		seenGIDs[gid] = struct{}{}
		exp, err := h.KwGroups.Expand(cl.TenantID, gid, keywordgroup.MaxExpandLimit)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("矩阵 #%d 展开失败: %v", gid, err)})
			return
		}
		if exp == nil || len(exp.Words) == 0 {
			continue
		}
		// 清洗词并去重:空白差异不能让同一词在本批的同一轮中重复出现。
		cleaned := make([]string, 0, len(exp.Words))
		seen := make(map[string]struct{}, len(exp.Words))
		for _, w := range exp.Words {
			t := strings.TrimSpace(w)
			if t == "" {
				continue
			}
			if _, exists := seen[t]; !exists {
				seen[t] = struct{}{}
				cleaned = append(cleaned, t)
			}
		}
		if len(cleaned) == 0 {
			continue
		}
		groups = append(groups, bulkKeywordBucket{gid: gid, words: cleaned})
	}
	if len(groups) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "所选关键词矩阵展开后均为空,请检查矩阵配置"})
		return
	}

	// 2. 决定本批总篇数与展开方式。
	type entry struct {
		title    string
		keywords []string
		gid      int64 // 该篇所属关键词矩阵,用于附加对应「面向客户」语境
		promptID int64 // 展开后只分配一次,预检与最终入队必须复用
	}
	var entries []entry
	if req.TotalCount > 0 {
		// 新分支:用户给定总篇数,按矩阵分发策略分配矩阵,再在每组词池内随机取词。
		if req.TotalCount > bulkBatchMaxTotal {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": fmt.Sprintf("总篇数过多(%d > 上限 %d),请拆成多次提交", req.TotalCount, bulkBatchMaxTotal),
			})
			return
		}
	} else {
		// 老分支兼容:每组随机取 PerGroupCount 个不重复词,矩阵 × 每组篇数 = 总数。
		if req.PerGroupCount <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请提供 total_count(总篇数)或 per_group_count(每组篇数)"})
			return
		}
	}
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	for _, selected := range selectBulkKeywords(groups, req.TotalCount, req.PerGroupCount, req.KeywordGroupStrategy, rng) {
		// 单篇聚焦:每篇只围绕它自己的那个长尾词(= 标题词),保留关键词快照与矩阵归属。
		entries = append(entries, entry{title: selected.word, keywords: []string{selected.word}, gid: selected.gid})
	}
	if len(entries) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "展开后没有可生成的标题方向,请检查矩阵 / 总篇数配置"})
		return
	}
	if len(entries) > bulkBatchMaxTotal {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": fmt.Sprintf("一次入队篇数过多(%d > 上限 %d),请拆成多次提交", len(entries), bulkBatchMaxTotal),
		})
		return
	}
	for i := range entries {
		entries[i].promptID = selectPromptID(req.PromptTemplateIDs, req.PromptStrategy, i)
	}

	// 1.5 面向客户基础语境:只读解析,供生成预检与后续标题优化复用。
	// 预检通过之前不得调用分析/标题 LLM,避免配置无效时仍产生模型费用。
	type tcInfo struct {
		category   string
		industries []string
		regions    []string
		analysis   string
	}
	tcByGID := make(map[int64]*tcInfo, len(groups))
	for _, b := range groups {
		g, gerr := h.KwGroups.Get(cl.TenantID, b.gid)
		if gerr != nil || g == nil {
			if gerr != nil && h.Log != nil {
				h.Log.Warn("bulk: load keyword group for target-customer failed (skip)",
					zap.Int64("tenant_id", cl.TenantID), zap.Int64("group_id", b.gid), zap.Error(gerr))
			}
			continue
		}
		tc := keywordgroup.ParseTargetCustomer(g.TargetCustomer)
		if tc == nil {
			continue
		}
		info := &tcInfo{category: tc.Category, industries: tc.Industries}
		if dims := keywordgroup.ParseDimensions(g.Dimensions); dims != nil {
			info.regions = dims.Region
		}
		tcByGID[b.gid] = info
	}

	if h.Gen == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "文章生成预检服务不可用，请稍后重试"})
		return
	}
	var inputIssues []generation.InputIssue
	validatedPairs := make(map[string]struct{})
	for _, e := range entries {
		pairKey := fmt.Sprintf("%d:%d", e.promptID, e.gid)
		if _, ok := validatedPairs[pairKey]; ok {
			continue
		}
		validatedPairs[pairKey] = struct{}{}
		var target *generation.TargetCustomerCtx
		if tc := tcByGID[e.gid]; tc != nil {
			target = &generation.TargetCustomerCtx{
				Category: tc.category, Industries: tc.industries, Regions: tc.regions,
			}
		}
		issues, verr := h.Gen.ValidateInput(generation.Req{
			TenantID:           cl.TenantID,
			KeywordGroupID:     e.gid,
			Title:              e.title,
			BodyDrivenTitle:    true,
			Keywords:           e.keywords,
			PromptTemplateID:   e.promptID,
			Model:              req.Model,
			ConversionGoalID:   req.ConversionGoalID,
			IncludeContactInfo: req.IncludeContactInfo,
			WordCountRange:     req.WordCountRange,
			TargetCustomer:     target,
		})
		if verr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": verr.Error()})
			return
		}
		inputIssues = append(inputIssues, issues...)
	}
	inputIssues = dedupeInputIssues(inputIssues)
	if len(inputIssues) > 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":  generation.FormatInputIssues(inputIssues),
			"issues": inputIssues,
		})
		return
	}
	if h.Pricing != nil {
		perArticle := generation.EstimatedGenerationBillingUnits(req.WordCountRange, req.OptimizeForLLM)
		units := int64(perArticle) * int64(len(entries))
		if writeCreditPreflightError(c, h.Pricing.EnsureCreditEnough(cl.TenantID, pricing.ActionArticle, units)) {
			return
		}
	}

	// 可选的客户二次分析随每篇文章入队，取得企业文章租约后独立执行。
	if h.Log != nil {
		h.Log.Info("bulk: target customer resolved",
			zap.Int64("tenant_id", cl.TenantID),
			zap.Int("groups", len(groups)),
			zap.Int("with_target_customer", len(tcByGID)),
			zap.Bool("analyze", req.AnalyzeTargetCustomer))
	}
	// 每个矩阵单独一份标题语境;没有面向客户配置的矩阵保持空串,不注入该段。
	tcHintByGID := make(map[int64]string, len(tcByGID))
	for gid, info := range tcByGID {
		if info != nil {
			tcHintByGID[gid] = buildBulkTitleTCHint(info.category, info.industries)
		}
	}

	// 2.0 时间标签 + 二次优化:两个开关独立改写每条 entry.title。
	//
	// 均默认开启 (两个新字段未传等价 true,兼容旧 optimize_with_time)。
	// 二次优化依赖 LLM:LLM 未就绪时自动降级为「仅时间标签」(确定性,不调用 LLM)。
	// optimizeBulkTitlesByGroup 先按矩阵隔离、再在矩阵内按 20 条一批调用 LLM;
	// 失败的矩阵/批次回落为原词条 (仍补时间标签),
	// 整体不阻塞入队;只把 partial 错误写日志便于运维排查。
	addTimeLabel, optimizeTitle := resolveTitleToggles(req.AddTimeLabel, req.OptimizeTitle, req.OptimizeWithTime)
	includeBrand := resolveBrandToggle(req.IncludeBrandInTitle) // 默认不带品牌词
	if optimizeTitle && h.LLM == nil {
		optimizeTitle = false
	}
	if addTimeLabel || optimizeTitle {
		rawTitles := make([]string, len(entries))
		entryGIDs := make([]int64, len(entries))
		for i, e := range entries {
			rawTitles[i] = e.title
			entryGIDs[i] = e.gid
		}
		// 给优化一段独立 timeout:按矩阵隔离会产生分组边界,但仍共用 6 分钟总预算兜底。
		// 用 context.Background() 而非请求 ctx:大批量优化耗时可逼近前端 300s 超时,客户端
		// abort 不应中断已在进行的优化 + 入队,否则任务被 MarkFailed 且用户重试会重复扣费(根因 R12)。
		optCtx, optCancel := context.WithTimeout(context.Background(), 6*time.Minute)
		optimizedTitles, groupErrs := optimizeBulkTitlesByGroup(
			optCtx,
			h.LLM,
			h.Tenants,
			cl.TenantID,
			rawTitles,
			entryGIDs,
			tcHintByGID,
			time.Now(),
			addTimeLabel,
			optimizeTitle,
			includeBrand,
		)
		optCancel()
		if h.Log != nil {
			for _, groupErr := range groupErrs {
				h.Log.Warn("bulk title optimize group fallback",
					zap.Int64("tenant_id", cl.TenantID),
					zap.Int64("keyword_group_id", groupErr.GID),
					zap.Int("total", len(entries)),
					zap.Error(groupErr.Err))
			}
		}
		if len(optimizedTitles) == len(entries) {
			for i := range entries {
				if t := strings.TrimSpace(optimizedTitles[i]); t != "" {
					entries[i].title = t
				}
			}
		}
	}

	// 2. 落 batch_task 记录(total 为最终条数)
	tplIDsJSON, _ := json.Marshal(req.PromptTemplateIDs)
	rewritePromptVersion := 0
	rewritePromptContent := ""
	if rewriteSnapshot != nil {
		rewritePromptVersion = rewriteSnapshot.Version
		rewritePromptContent = rewriteSnapshot.Content
	}
	bt, err := h.Svc.Create(batchtask.CreateInput{
		TenantID:             cl.TenantID,
		Name:                 req.Name,
		KeywordGroupID:       req.KeywordGroupIDs[0], // 兼容老字段
		PromptTemplateIDs:    tplIDsJSON,
		Model:                req.Model,
		OptimizeForLLM:       req.OptimizeForLLM,
		RewritePromptVersion: rewritePromptVersion,
		RewritePromptContent: rewritePromptContent,
		Total:                len(entries),
		AutoPublish:          req.AutoPublish,
		PublishConfig:        publishConfigJSON,
		CreatedBy:            cl.UserID,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// 3. 入队:按 PromptStrategy 给每条 job 分配 prompt_template_id
	// (面向客户语境 tcByGID 已在 1.5 节解析,此处直接消费。)
	// 敏感话术模板:入队前展开一次成词表快照(全批口径一致;worker 消费零查库)。
	// 展开失败只 warn 不阻断(与单篇同口径 best-effort)。
	var sensitivePhrases []string
	if h.Sensitive != nil && len(req.SensitiveTemplateIDs) > 0 {
		var serr error
		sensitivePhrases, serr = h.Sensitive.PhrasesForTemplates(cl.TenantID, req.SensitiveTemplateIDs)
		if serr != nil && h.Log != nil {
			h.Log.Warn("batchtask: 展开敏感话术模板失败(本批不注入禁用词)",
				zap.Int64("tenant_id", cl.TenantID), zap.Error(serr))
		}
	}
	now := time.Now()
	jobs := make([]queue.GenerateJob, 0, len(entries))
	for _, e := range entries {
		j := queue.GenerateJob{
			BatchTaskID:           bt.ID,
			TenantID:              cl.TenantID,
			KeywordGroupID:        e.gid,
			Title:                 e.title,
			BodyDrivenTitle:       true,
			TitleAddTimeLabel:     addTimeLabel,
			TitleOptimize:         optimizeTitle,
			TitleIncludeBrand:     includeBrand,
			Keywords:              e.keywords,
			PromptTemplateID:      e.promptID,
			Model:                 req.Model,
			UseRAG:                req.UseRAG,
			KnowledgeItemIDs:      req.KnowledgeItemIDs,
			ConversionGoalID:      req.ConversionGoalID,
			IncludeContactInfo:    req.IncludeContactInfo,
			GenerateSummary:       req.GenerateSummary,
			AnalyzeTargetCustomer: req.AnalyzeTargetCustomer,
			SensitivePhrases:      sensitivePhrases,
			WordCountRange:        req.WordCountRange,
			CategoryID:            req.CategoryID,
			AutoCover:             req.AutoCover,
			AutoInline:            req.AutoInline,
			OptimizeForLLM:        req.OptimizeForLLM,
			// 配图来源:全批统一(封面/插图各自独立)。worker 据此从图库分类随机选图或走 AI 生图。
			CoverImageSource:        coverSource,
			CoverGalleryCategoryID:  req.CoverGalleryCategoryID,
			InlineImageSource:       inlineSource,
			InlineGalleryCategoryID: req.InlineGalleryCategoryID,
			CreatedBy:               cl.UserID,
			EnqueuedAt:              now,
			// 入队即定会话计费 id:与手动/自动生成同口径计费。固定在 job 上 → 重投/重试复用同 ref,
			// 中心 serve-time 预扣幂等不双扣。rand 失败返 0 时 worker 会按"无 ref"跳过 serve-time(限流兜底)。
			BillRefID: pricing.NewBillRefID(),
		}
		if tc := tcByGID[e.gid]; tc != nil {
			j.TargetCustomerCategory = tc.category
			j.TargetCustomerIndustries = tc.industries
			j.TargetCustomerRegions = tc.regions
			j.TargetCustomerAnalysis = tc.analysis
		}
		jobs = append(jobs, j)
	}
	// 入队脱离请求 ctx(同 Create):避免客户端 abort 掉入队(根因 R12)。
	enqCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.Q.EnqueueGenerate(enqCtx, jobs); err != nil {
		_ = h.Svc.MarkFailed(bt.ID)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "enqueue: " + err.Error(), "batch_task": bt})
		return
	}
	c.JSON(http.StatusOK, gin.H{"batch_task": bt, "enqueued": len(jobs)})
}

// selectPromptID 按 strategy 在多提示词模板里选一个。
//   - "random":     伪随机(种子 = idx,保证同次请求可复现)
//   - "round_robin": 按 idx 取模
//   - 其他/缺省:   总是第一个
func selectPromptID(ids []int64, strategy string, idx int) int64 {
	return selectByStrategy(ids, strategy, idx)
}

func dedupeInputIssues(issues []generation.InputIssue) []generation.InputIssue {
	seen := make(map[string]struct{}, len(issues))
	out := make([]generation.InputIssue, 0, len(issues))
	for _, issue := range issues {
		key := fmt.Sprintf("%d:%s:%s", issue.TemplateID, issue.Code, issue.Message)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, issue)
	}
	return out
}

// selectKeywordGroupID 按 strategy 在多关键词矩阵 ID 列表里选一个。
//
// 与 selectPromptID 共享 selectByStrategy 实现:统一语义,
// 避免一边按 idx 随机一边按 idx 取模出现细微不一致。
func selectKeywordGroupID(ids []int64, strategy string, idx int) int64 {
	return selectByStrategy(ids, strategy, idx)
}

func selectByStrategy(ids []int64, strategy string, idx int) int64 {
	if len(ids) == 0 {
		return 0
	}
	if len(ids) == 1 {
		return ids[0]
	}
	switch strategy {
	case "random":
		r := rand.New(rand.NewSource(int64(idx) + 1))
		return ids[r.Intn(len(ids))]
	case "round_robin":
		i := idx % len(ids)
		if i < 0 {
			i += len(ids)
		}
		return ids[i]
	}
	return ids[0]
}
