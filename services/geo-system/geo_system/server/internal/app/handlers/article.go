// article.go 持有文章 CRUD + SSE 流式生成 handlers。
//
// 路由分布(全部 portal):
//
//	GET    /api/v1/portal/articles              列表
//	GET    /api/v1/portal/articles/:id          单查
//	PUT    /api/v1/portal/articles/:id          编辑(任何状态)
//	DELETE /api/v1/portal/articles/:id          删除(任何状态;已发布会提示)
//	POST   /api/v1/portal/articles/:id/submit   提交审核(保留兼容,UI 不再触发)
//	POST   /api/v1/portal/articles/:id/approve  通过(保留兼容,UI 不再触发)
//	POST   /api/v1/portal/articles/:id/reject   退回(保留兼容,UI 不再触发)
//	POST   /api/v1/portal/articles/:id/revert   回退到 draft(保留兼容,UI 不再触发)
//	POST   /api/v1/portal/articles/:id/confirm-generation 人工确认批量失败产物
//	POST   /api/v1/portal/articles/generate     SSE 流式单篇生成
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/aiprompt"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/articlecategory"
	"github.com/yuanxujie/geo-system/internal/domain/articleshortvideo"
	"github.com/yuanxujie/geo-system/internal/domain/batchtask"
	"github.com/yuanxujie/geo-system/internal/domain/generation"
	"github.com/yuanxujie/geo-system/internal/domain/imagejob"
	"github.com/yuanxujie/geo-system/internal/domain/keywordgroup"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/media"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/prompt"
	"github.com/yuanxujie/geo-system/internal/domain/sensitivephrase"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/infra/queue"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

type ArticleHandler struct {
	Svc *article.Service
	Gen *generation.Service
	Log *zap.Logger

	// ImageJob 负责"生成完成后异步配图"。可为 nil(测试场景),为 nil 时跳过。
	// 走任务表 + 后台 worker,不阻塞 SSE 流。
	ImageJob *imagejob.Service
	// Media 供「配图来源=图库分类」时校验所选分类非空(无图则提示先上传)。可为 nil(跳过校验)。
	Media *media.Service
	// ArticleCategories 供「给文章设/改分类」时校验所选分类属于本租户。可为 nil(跳过校验,与 Create 现状一致)。
	ArticleCategories *articlecategory.Service
	// ShortVideos manages the one-to-one derived short-video copy for each article.
	ShortVideos *articleshortvideo.Service

	// 以下字段供 GenerateTitle 走"关键词矩阵 + 提示词模板 + 知识库"产出候选标题。
	// 任一为 nil 时,GenerateTitle 会按可用资源降级:缺关键词矩阵就只用 prompt + 知识库等。
	KeywordGroups *keywordgroup.Service
	Prompts       *prompt.Service
	Knowledge     *knowledge.Service
	LLM           *domainllm.Service
	Tenants       *tenant.Service
	Pricing       *pricing.Service // 算力值扣费 + 三方分账(可为 nil)
	// Sensitive 敏感话术模板(迁移0154):把请求里的 sensitive_template_ids 展开成禁用词表
	// 注入 generation.Req.SensitivePhrases。可为 nil(未装配时忽略该参数)。
	Sensitive *sensitivephrase.Service

	// BatchTasks / Q 供「单篇后台生成」复用批量基础设施(队列 + worker + 状态机 + 幂等计费)。
	// 任一为 nil 时 GenerateAsync 返回 503(功能未装配),不影响同步 SSE 生成。
	BatchTasks *batchtask.Service
	Q          *queue.Client
	// enqueueArticleGenerationFn 仅作为 handler 单元测试接缝；生产保持 nil，走真实任务表与 Redis 队列。
	enqueueArticleGenerationFn func(
		tenantID, userID int64,
		req articleGenReq,
		title string,
		addTimeLabel, optimizeTitle, includeBrand bool,
		coverSource, inlineSource string,
		tcCtx *generation.TargetCustomerCtx,
	) (int64, error)

	// kwRotateCursor 单篇生成「轮询」取词的进程内游标(key=tenant:group → *int64),
	// 用 atomic 自增跨多次生成推进,使连续生成轮流覆盖矩阵不同长尾词。进程重启归零(best-effort 轮询)。
	kwRotateCursor sync.Map
}

// resolveSensitivePhrases 把请求携带的「敏感话术模板」id 展开成禁用词表(迁移0154)。
// 服务未装配/未选模板返回 nil;展开失败只 warn 不阻断生成(best-effort:prompt 约束与出口
// 过滤都在 generation 侧按词表生效,词表为空时二者自然跳过)。
func (h *ArticleHandler) resolveSensitivePhrases(tenantID int64, ids []int64) []string {
	if h.Sensitive == nil || len(ids) == 0 {
		return nil
	}
	phrases, err := h.Sensitive.PhrasesForTemplates(tenantID, ids)
	if err != nil {
		h.Log.Warn("article: 展开敏感话术模板失败(本次生成不注入禁用词)",
			zap.Int64("tenant_id", tenantID), zap.Error(err))
		return nil
	}
	return phrases
}

// resolveFocusKeyword 决定单篇文章聚焦的【那一个】长尾词。
//
//	explicit 非空(老前端/手动指定)→ 原样返回。
//	否则按 keyword_pick 从所选矩阵的展开词里挑一个:rotate=轮询(进程内游标推进)/ random(默认)=随机。
//
// 返回单元素切片(或 explicit 兜底);取不到词时返回 explicit(可能为空,由生成侧按标题方向兜底)。
func (h *ArticleHandler) resolveFocusKeyword(tenantID, groupID int64, pick string, explicit []string) []string {
	if firstNonEmptyKeyword(explicit) != "" {
		return focusKeywordsFromSources(explicit, nil, 0)
	}
	if groupID <= 0 || h.KeywordGroups == nil {
		return explicit
	}
	exp, err := h.KeywordGroups.Expand(tenantID, groupID, keywordgroup.MaxExpandLimit)
	if err != nil || exp == nil || len(exp.Words) == 0 {
		return explicit
	}
	words := exp.Words
	var idx int
	if pick == "rotate" {
		cur, _ := h.kwRotateCursor.LoadOrStore(fmt.Sprintf("%d:%d", tenantID, groupID), new(int64))
		next := atomic.AddInt64(cur.(*int64), 1) - 1 // 取当前值后自增,下次 +1
		idx = int(next % int64(len(words)))
	} else { // random(默认)
		idx = rand.Intn(len(words))
	}
	return focusKeywordsFromSources(explicit, words, idx)
}

func firstNonEmptyKeyword(keywords []string) string {
	for _, keyword := range keywords {
		if s := strings.TrimSpace(keyword); s != "" {
			return s
		}
	}
	return ""
}

// focusKeywordsFromSources 实现单篇关键词来源的纯选择规则,便于独立覆盖测试:
// 一次性自定义词(explicit)优先;否则从矩阵展开词(expanded)按调用方给定下标取一个;
// 两边都没有有效内容时返回空。矩阵下标会安全折回范围内。
func focusKeywordsFromSources(explicit, expanded []string, idx int) []string {
	if firstNonEmptyKeyword(explicit) != "" {
		return explicit
	}
	words := make([]string, 0, len(expanded))
	for _, word := range expanded {
		if s := strings.TrimSpace(word); s != "" {
			words = append(words, s)
		}
	}
	if len(words) == 0 {
		return nil
	}
	idx %= len(words)
	if idx < 0 {
		idx += len(words)
	}
	return []string{words[idx]}
}

func parseArticleListOpts(c *gin.Context, tenantID int64) article.ListOpts {
	opts := article.ListOpts{
		TenantID:         tenantID,
		Status:           strings.TrimSpace(c.Query("status")),
		GenerationStatus: strings.TrimSpace(c.Query("generation_status")),
		Keyword:          c.Query("keyword"),
		Page:             atoiDefault(c.Query("page"), 1),
		PageSize:         atoiDefault(c.Query("page_size"), 20),
	}
	if cat := c.Query("category_id"); cat != "" {
		if v, err := strconv.ParseInt(cat, 10, 64); err == nil {
			opts.CategoryID = v
		}
	}
	if b := c.Query("batch_task_id"); b != "" {
		if v, err := strconv.ParseInt(b, 10, 64); err == nil {
			opts.BatchTaskID = v
		}
	}
	return opts
}

func scopeArticleListOptsForRole(opts article.ListOpts, role string) article.ListOpts {
	if jwt.Role(role) == jwt.RoleOrgUser {
		opts.ExcludeGenerationStatus = article.GenerationStatusNeedsReview
	}
	return opts
}

func articleVisibleForRole(a *article.Article, role string) bool {
	if a == nil {
		return false
	}
	if jwt.Role(role) == jwt.RoleOrgUser && a.GenerationStatus == article.GenerationStatusNeedsReview {
		return false
	}
	return true
}

// List GET /api/v1/portal/articles。
func (h *ArticleHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	opts := scopeArticleListOptsForRole(parseArticleListOpts(c, cl.TenantID), cl.Role)
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	ids := make([]int64, 0, len(rows))
	for i := range rows {
		rows[i].ShortVideoScriptStatus = "none"
		ids = append(ids, rows[i].ID)
	}
	if h.ShortVideos != nil && len(ids) > 0 {
		if statuses, statusErr := h.ShortVideos.Statuses(cl.TenantID, ids); statusErr == nil {
			for i := range rows {
				if info := statuses[rows[i].ID]; info.Status != "" {
					rows[i].ShortVideoScriptStatus = info.Status
					rows[i].ConversionTemplateKey = info.TemplateKey
					rows[i].ConversionContentType = info.ContentType
				}
			}
		} else if h.Log != nil {
			h.Log.Warn("article: load short-video script statuses failed", zap.Error(statusErr))
		}
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// Get GET /api/v1/portal/articles/:id。
func (h *ArticleHandler) Get(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	a, err := h.Svc.Get(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if !articleVisibleForRole(a, cl.Role) {
		c.JSON(http.StatusNotFound, gin.H{"error": "article not found"})
		return
	}
	// 人工放行属于审核动作：只对终态批量任务里的质量待确认稿开放，且仅企业管理员可操作。
	// 权限与任务状态由服务端计算，前端不自行拼条件；确认接口仍会在事务里再次校验。
	if jwt.Role(cl.Role) == jwt.RoleOrgAdmin &&
		a.GenerationStatus == article.GenerationStatusNeedsReview &&
		a.Status == article.StatusDraft && a.BatchTaskID > 0 && h.BatchTasks != nil {
		if task, taskErr := h.BatchTasks.Get(cl.TenantID, a.BatchTaskID); taskErr == nil {
			a.CanConfirmGeneration = task.Kind == batchtask.KindBatch && batchtask.IsTerminal(task.Status) && task.Failed > 0
		}
	}
	c.JSON(http.StatusOK, a)
}

// ConfirmGeneration POST /api/v1/portal/articles/:id/confirm-generation。
//
// 企业管理员检查保留稿后，可将质量检查误判的 needs_review 稿件人工放行为 approved；
// 计费暂缓稿、运行中批次及非批量文章均拒绝。文章状态与批次计数由 batchtask service
// 在同一事务内更新，本 handler 只负责权限和 HTTP 错误映射。
func (h *ArticleHandler) ConfirmGeneration(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleOrgAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅企业管理员可以确认生成成功"})
		return
	}
	if h.BatchTasks == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "批量任务服务未装配"})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": batchtask.ErrConfirmNotFound.Error()})
		return
	}
	confirmed, task, err := h.BatchTasks.ConfirmGenerationResult(cl.TenantID, id, cl.UserID)
	if err != nil {
		switch {
		case errors.Is(err, batchtask.ErrConfirmNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		case errors.Is(err, batchtask.ErrConfirmNotBatchArticle),
			errors.Is(err, batchtask.ErrConfirmTaskNotTerminal),
			errors.Is(err, batchtask.ErrConfirmBillingHold),
			errors.Is(err, batchtask.ErrConfirmNotReviewable),
			errors.Is(err, batchtask.ErrConfirmCounterMismatch):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		default:
			if h.Log != nil {
				h.Log.Error("article: confirm generation failed", zap.Int64("article_id", id), zap.Error(err))
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "确认生成状态失败"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":                true,
		"article_id":        confirmed.ID,
		"article_status":    confirmed.Status,
		"generation_status": confirmed.GenerationStatus,
		"batch_task_id":     task.ID,
		"batch_succeeded":   task.Succeeded,
		"batch_failed":      task.Failed,
		"batch_status":      task.Status,
	})
}

// Create POST /api/v1/portal/articles。
//
// 企业手动撰写文章入口:不走生成 pipeline,不消耗 LLM token,
// 直接落库 status=draft。可手动指定 cover_url / keywords / category_id。
// model_snapshot / provider_id / token 字段在手动文章上留空,便于列表区分。
func (h *ArticleHandler) Create(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Title      string   `json:"title" binding:"required"`
		ContentMD  string   `json:"content_md" binding:"required"`
		Content    string   `json:"content"`
		Summary    string   `json:"summary"`
		CoverURL   string   `json:"cover_url"`
		Keywords   []string `json:"keywords"`
		CategoryID int64    `json:"category_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// Markdown 同时存 content_md 和 content,与 SSE 流程对齐;后续渲染端可以选 md 或 html
	if strings.TrimSpace(req.Content) == "" {
		req.Content = req.ContentMD
	}
	kwJSON := json.RawMessage("[]")
	if len(req.Keywords) > 0 {
		if b, err := json.Marshal(req.Keywords); err == nil {
			kwJSON = b
		}
	}
	a, err := h.Svc.Create(article.CreateInput{
		TenantID:   cl.TenantID,
		CategoryID: req.CategoryID,
		Title:      strings.TrimSpace(req.Title),
		Content:    req.Content,
		ContentMD:  req.ContentMD,
		Summary:    strings.TrimSpace(req.Summary),
		CoverURL:   strings.TrimSpace(req.CoverURL),
		Keywords:   kwJSON,
		CreatedBy:  cl.UserID,
		// ProviderID / ModelSnapshot / Token* 全部留空(默认 0/""),
		// 这是"手动"与"AI 生成"的天然区分
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, a)
}

// Update PUT /api/v1/portal/articles/:id。
//
// category_id 用指针:nil=不改分类;传值(含 0=移出分类)才调整;落库前校验目标分类属于本租户。
// 编辑弹窗是整篇的权威保存,正文与分类合并进 UpdateContent 的同一条 UPDATE ——
// 以前拆成"UpdateContent + 独立 SetCategory"两条 UPDATE,会把秒精度的 updated_at 顶到同一秒,
// 使"分类未变"的第二条 UPDATE 无字段变化(RowsAffected=0)被误判成 article not found
// (表现为"有分类的文章必须先清空分类才能保存")。详见 article.Service.UpdateContent 注释。
func (h *ArticleHandler) Update(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Title      string `json:"title" binding:"required"`
		ContentMD  string `json:"content_md" binding:"required"`
		Content    string `json:"content"`
		Summary    string `json:"summary"`
		CategoryID *int64 `json:"category_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 分类先校验:避免出现"正文已写、分类却非法"的半完成状态。
	if req.CategoryID != nil {
		if err := h.validateArticleCategory(cl.TenantID, *req.CategoryID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	if req.Content == "" {
		req.Content = req.ContentMD
	}
	// 正文与分类合并进一条 UPDATE(req.CategoryID 为指针:nil=不动分类),
	// 规避两条 UPDATE 把秒精度 updated_at 顶到同一秒导致的 RowsAffected=0 误判。
	if err := h.Svc.UpdateContent(cl.TenantID, id, req.Title, req.ContentMD, req.Content, req.Summary, req.CategoryID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// BulkSetCategory POST /api/v1/portal/articles/set-category。
//
// 批量把文章移动到某分类。请求体 {"ids":[1,2,3], "category_id":5};category_id=0=移出分类(未分类)。
// 返回实际更新条数 moved。这是"把文章加进分类"最直觉的入口(文章列表勾选后批量移动)。
func (h *ArticleHandler) BulkSetCategory(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		IDs        []int64 `json:"ids" binding:"required"`
		CategoryID int64   `json:"category_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	if err := h.validateArticleCategory(cl.TenantID, req.CategoryID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	moved, err := h.Svc.BulkSetCategory(cl.TenantID, req.CategoryID, req.IDs)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "moved": moved})
}

// validateArticleCategory 校验目标分类属于本租户;categoryID=0(未分类)直接放行。
// ArticleCategories 未装配时跳过校验(与 Create 当前不校验现状一致,不阻断主流程)。
func (h *ArticleHandler) validateArticleCategory(tenantID, categoryID int64) error {
	if categoryID == 0 || h.ArticleCategories == nil {
		return nil
	}
	if _, err := h.ArticleCategories.Get(tenantID, categoryID); err != nil {
		if articlecategory.IsErrNotFound(err) {
			return errors.New("所选分类不存在")
		}
		return err
	}
	return nil
}

// SetSummary POST /api/v1/portal/articles/:id/summary。
//
// 仅更新摘要(允许清空)。摘要就地编辑专用:绝不整篇回传 content_md,
// 避免与后台 inline:// 插图替换的 lost-update 竞态(详见 article.Service.SetSummary 注释)。
func (h *ArticleHandler) SetSummary(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Summary string `json:"summary"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	req.Summary = strings.TrimSpace(req.Summary)
	if len([]rune(req.Summary)) > 500 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "摘要最长 500 字"})
		return
	}
	if err := h.Svc.SetSummary(cl.TenantID, id, req.Summary); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCover POST /api/v1/portal/articles/:id/cover。
//
// 单独更新封面图。允许任何状态(包括 published);封面不影响内容审核流程。
// URL 可来自:图库选图、AI 生图(成功后入图库返回 url)、外部 URL 粘贴。
func (h *ArticleHandler) SetCover(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		CoverURL string `json:"cover_url" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SetCover(cl.TenantID, id, strings.TrimSpace(req.CoverURL)); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Delete DELETE /api/v1/portal/articles/:id。
func (h *ArticleHandler) Delete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// BulkDelete POST /api/v1/portal/articles/bulk-delete。
//
// 批量软删。请求体 {"ids": [1,2,3]}。返回实际删除的条数。
func (h *ArticleHandler) BulkDelete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		IDs []int64 `json:"ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	deleted, err := h.Svc.BulkDelete(cl.TenantID, req.IDs)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "deleted": deleted})
}

// Submit POST /api/v1/portal/articles/:id/submit。
func (h *ArticleHandler) Submit(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Submit(cl.TenantID, id, cl.UserID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Approve POST /api/v1/portal/articles/:id/approve(仅 org_admin)。
func (h *ArticleHandler) Approve(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleOrgAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "only org_admin can approve"})
		return
	}
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Note string `json:"note"`
	}
	_ = c.ShouldBindJSON(&req)
	if err := h.Svc.Approve(cl.TenantID, id, cl.UserID, req.Note); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Reject POST /api/v1/portal/articles/:id/reject(仅 org_admin)。
func (h *ArticleHandler) Reject(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleOrgAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "only org_admin can reject"})
		return
	}
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Note string `json:"note" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.Reject(cl.TenantID, id, cl.UserID, req.Note); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Revert POST /api/v1/portal/articles/:id/revert。
func (h *ArticleHandler) Revert(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Revert(cl.TenantID, id, cl.UserID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AutoInlineImages POST /api/v1/portal/articles/:id/auto-inline-images。
//
// 一键给已有文章按段落均匀插入 N 张 AI 配图。复用 generation 同一套占位符 + 异步任务链路。
//
// 流程:
//  1. 校验 ImageJob 装配齐全
//  2. 先看文章里还有几个未完成的 inline://N 占位符(上次失败留下的),按需补足到 count
//  3. service 在文章正文里插入需要新增的占位符并写回 content/content_md
//  4. 复用 submitInlineImageJobs 为每个占位符(含历史 + 新增)提交一个 imagejob 任务
//  5. 立即返回 {jobs_submitted, new_placeholders, resubmitted};前端轮询自动看到图替换上去
//
// 失败语义:占位符已落库但任务提交失败 → 占位符留在正文里(前端渲染"生成中"卡),
// 用户再次点击此按钮时会被识别为"未完成"并重新提交任务,不会重复新增占位符。
func (h *ArticleHandler) AutoInlineImages(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	if h.ImageJob == nil || !h.ImageJob.Ready() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "AI 配图服务未就绪,请联系超管在 API 提供商页配置 image 类型"})
		return
	}
	var req struct {
		Count int `json:"count"`
		// 配图来源:同生成时,"gallery"=从图库分类随机选,默认 ai。
		ImageSource       string `json:"image_source"`
		GalleryCategoryID int64  `json:"gallery_category_id"`
	}
	_ = c.ShouldBindJSON(&req)
	if req.Count <= 0 {
		req.Count = 4
	}
	if req.Count > MaxInlineImagesPerArticle {
		req.Count = MaxInlineImagesPerArticle
	}
	inlineSource := resolveImageSource(req.ImageSource)
	// 企业级「AI 生图」开关(默认关闭):关闭时不允许 AI 生成插图;图库选图模式不受影响。
	if inlineSource == imagejob.SourceModeAI && !h.ImageJob.ImageGenAllowed(cl.TenantID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "AI 生图功能未开通,请联系服务方开启", "code": "image_gen_disabled"})
		return
	}
	if err := validateGalleryCategoryNonEmpty(h.Media, cl.TenantID, inlineSource, req.GalleryCategoryID, "正文插图"); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// 先看现有文章里还有多少未完成的占位符;够数就直接复用,不再新增
	art, err := h.Svc.Get(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	source := art.ContentMD
	if source == "" {
		source = art.Content
	}
	existing := article.ExtractInlinePlaceholders(source)
	if inlineSource == imagejob.SourceModeAI && h.Pricing != nil {
		requested := req.Count
		if len(existing) > requested {
			requested = len(existing)
		}
		if requested > MaxInlineImagesPerArticle {
			requested = MaxInlineImagesPerArticle
		}
		if requested > 0 && writeCreditPreflightError(c, h.Pricing.EnsureCreditEnough(cl.TenantID, pricing.ActionImage, int64(requested))) {
			return
		}
	}
	var newlyAdded []article.InlinePlaceholder
	if len(existing) < req.Count {
		need := req.Count - len(existing)
		newlyAdded, err = h.Svc.PrepareInlineImageSlots(cl.TenantID, id, need)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		// 重新拉一次 article,把新增占位符纳入扫描
		art, err = h.Svc.Get(cl.TenantID, id)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}
	// 用 context.Background:HTTP 请求结束不影响后续 worker
	submitInlineImageJobs(context.Background(), h.ImageJob, h.Svc, h.Log, art, cl.UserID, inlineSource, req.GalleryCategoryID)
	c.JSON(http.StatusOK, gin.H{
		"ok":             true,
		"jobs_submitted": len(existing) + len(newlyAdded),
		"new_added":      len(newlyAdded),
		"reused":         len(existing),
	})
}

// GenerateStream POST /api/v1/portal/articles/generate。
//
// SSE 输出格式(每行 "data: ...\n\n"):
//
//	data: {"type":"start","provider_id":..,"model":..,"template_id":..,"rag_used":..}
//	data: {"type":"delta","text":"..."}
//	data: {"type":"finish","reason":"stop"}
//	data: {"type":"usage","prompt":N,"completion":M,"total":T}
//	data: {"type":"done","article_id":123}
//	data: {"type":"error","message":"..."}
//
// 请求体的 `auto_cover` 字段控制是否在生成成功后异步触发 AI 配图:
//   - 未传或显式 true:走旧行为(自动生图,失败不影响本次生成结果)
//   - 显式 false:跳过自动配图,用户可后续在文章详情页手动选图 / 触发 AI 生图
//
// buildTargetCustomerCtx 从所选关键词矩阵装配「面向客户」语境(供文章站在细分行业客户视角写作)。
// GenerationCapabilities GET /api/v1/portal/articles/generation-capabilities.
func (h *ArticleHandler) GenerationCapabilities(c *gin.Context) {
	available := h.Gen != nil && h.Gen.RewriteAvailable()
	c.JSON(http.StatusOK, gin.H{"llm_rewrite_available": available})
}

// buildTargetCustomerCtx resolves the selected keyword matrix audience.
// groupID<=0 / 矩阵未设面向客户 / 取不到 时返回 nil(不注入)。analyze=true 且 LLM 可用时,额外跑一次
// 「服务内容 × 行业 × 地区 × 面向客户」多维度分析,产出参考短文塞进 Analysis(失败降级,不阻断生成)。
func (h *ArticleHandler) buildTargetCustomerCtx(ctx context.Context, tenantID, groupID int64, analyze bool) *generation.TargetCustomerCtx {
	if groupID <= 0 || h.KeywordGroups == nil {
		return nil
	}
	g, err := h.KeywordGroups.Get(tenantID, groupID)
	if err != nil || g == nil {
		return nil
	}
	tc := keywordgroup.ParseTargetCustomer(g.TargetCustomer)
	if tc == nil {
		return nil // 该矩阵没设面向客户,不注入
	}
	out := &generation.TargetCustomerCtx{Category: tc.Category, Industries: tc.Industries}
	if dims := keywordgroup.ParseDimensions(g.Dimensions); dims != nil {
		out.Regions = dims.Region
	}
	if analyze && h.LLM != nil {
		if txt, aerr := h.LLM.GenerateText(ctx, tenantID, generation.BuildTargetCustomerAnalysisPrompt(out.Category, out.Industries, out.Regions)); aerr != nil {
			h.Log.Warn("article: target customer analysis failed (continue without)",
				zap.Int64("tenant_id", tenantID), zap.Int64("group_id", groupID), zap.Error(aerr))
		} else {
			out.Analysis = strings.TrimSpace(txt)
		}
	}
	return out
}

func (h *ArticleHandler) GenerateStream(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req articleGenReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// 标题现在是可选工作标题。真正的最终标题由同一次正文调用在完成正文后反推；
	// 但选题仍必须有来源，所以没有工作标题时必须能从矩阵/keywords 解析出核心长尾词。
	req.Title = strings.TrimSpace(req.Title)
	req.Keywords = h.resolveFocusKeyword(cl.TenantID, req.KeywordGroupID, req.KeywordPick, req.Keywords)
	if req.Title == "" && firstNonEmptyKeyword(req.Keywords) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请填写工作标题或选择包含有效词条的关键词矩阵"})
		return
	}
	addTimeLabel, optimizeTitle := resolveTitleToggles(req.TitleAddTimeLabel, req.TitleOptimize, nil)
	includeBrand := resolveBrandToggle(req.TitleIncludeBrand)
	if req.OptimizeForLLM && (h.Gen == nil || !h.Gen.RewriteAvailable()) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "文章二次优化暂不可用，请稍后重试或关闭该选项"})
		return
	}

	// 配图来源校验:选了「图库随机选图」但该分类没有图片 → 直接 400 提示先上传(不进入生成)。
	coverSource := resolveImageSource(req.CoverImageSource)
	inlineSource := resolveImageSource(req.InlineImageSource)
	// 企业级「AI 生图」开关(默认关闭):关闭时 'ai' 来源一律降级 'gallery'(前端已隐藏 AI 选项,
	// 这里兜底老前端缓存/直连 API 仍传 'ai' 的情况,生成主链路不报错)。
	if h.ImageJob != nil {
		coverSource = h.ImageJob.EffectiveSourceMode(cl.TenantID, coverSource)
		inlineSource = h.ImageJob.EffectiveSourceMode(cl.TenantID, inlineSource)
	}
	if err := validateGalleryCategoryNonEmpty(h.Media, cl.TenantID, coverSource, req.CoverGalleryCategoryID, "封面"); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := validateGalleryCategoryNonEmpty(h.Media, cl.TenantID, inlineSource, req.InlineGalleryCategoryID, "正文插图"); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// 单次生成:生成前按目标上限估算最终 Markdown 的计费档位;成稿后再按实际字符数权威结算。
	estimatedUnits := generation.EstimatedGenerationBillingUnits(req.WordCountRange, req.OptimizeForLLM)
	// 算力值预检:不足则拦截,不进入生成。
	if h.Pricing != nil {
		if writeCreditPreflightError(c, h.Pricing.EnsureCreditEnough(cl.TenantID, pricing.ActionArticle, int64(estimatedUnits))) {
			return
		}
	}
	if h.Gen == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "文章生成服务暂不可用"})
		return
	}
	// 空闲企业保留实时 SSE；已有正文/分析/优化调用时立即转后台 FIFO，避免浏览器长时间占线。
	lease, acquired, err := h.Gen.TryAcquireTenant(c.Request.Context(), cl.TenantID)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "企业生成队列暂不可用: " + err.Error()})
		return
	}
	if !acquired {
		tcCtx := h.buildTargetCustomerCtx(c.Request.Context(), cl.TenantID, req.KeywordGroupID, false)
		batchTaskID, enqueueErr := h.enqueueArticleGeneration(
			cl.TenantID, cl.UserID, req, req.Title,
			addTimeLabel, optimizeTitle, includeBrand, coverSource, inlineSource, tcCtx,
		)
		if enqueueErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": enqueueErr.Error()})
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"code": "queued", "batch_task_id": batchTaskID})
		return
	}
	defer lease.Release()
	requestCtx := lease.Context(c.Request.Context())

	// 白嫖根治:预生成「生成会话」级稳定计费 id。文章 id 要流末落库才有,故先生成一个会话 id,
	// 经中心代理透传给中心——中心在「服务 LLM」时即按它幂等强扣代理算力(扣费与服务原子绑定,
	// 不会因成功后漏扣/重试竞态被白嫖);成功后下方本地扣费复用同 id → 中心 fed 去重不双扣,
	// 失败时按同 id 退中心预扣。须在写 SSE 头前生成(失败还能回 JSON 错误)。中心模式该 id 仅本地用。
	billRefID := pricing.NewBillRefID()
	if billRefID == 0 {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "生成会话初始化失败,请重试"})
		return
	}

	// SSE 头
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no") // 关 nginx buffering(双保险,Nginx 还需 proxy_buffering off)

	// 立刻 flush headers,让前端尽快进入"开始接收"状态。
	flusher, _ := c.Writer.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	sink := &sseSink{
		w:       c.Writer,
		flusher: flusher,
	}
	cb := &sseCallback{sink: sink}

	// 单阶段模型调用上限 240s;开启二次优化时给两阶段留足约 9 分钟总预算,
	// 并继续靠 keepalive 抗中间层断流。
	ctx, cancel := context.WithTimeout(requestCtx, generation.GenerationTimeout(req.OptimizeForLLM, 30*time.Minute))
	defer cancel()

	// 面向客户语境:先装配基础维度；可选分析在 generation 内、租约持有期间执行。
	// 失败/未设时返回 nil,不阻断生成。
	tcCtx := h.buildTargetCustomerCtx(ctx, cl.TenantID, req.KeywordGroupID, false)

	// 独立 keepalive ticker:每 15s 发 ": keepalive" 注释行,防 nginx/浏览器中间层 60s 断流。
	// 注释行(以 : 开头)对浏览器 SSE 解析器透明,但保证 TCP/HTTP 层一直有数据流。
	keepStop := make(chan struct{})
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-keepStop:
				return
			case <-t.C:
				sink.writeRaw(": keepalive\n\n")
			}
		}
	}()
	defer close(keepStop)

	res, err := h.Gen.Stream(ctx, generation.Req{
		TenantID:              cl.TenantID,
		CategoryID:            req.CategoryID,
		KeywordGroupID:        req.KeywordGroupID,
		Title:                 req.Title,
		BodyDrivenTitle:       true,
		TitleAddTimeLabel:     addTimeLabel,
		TitleOptimize:         optimizeTitle,
		TitleIncludeBrand:     includeBrand,
		Keywords:              req.Keywords,
		PromptTemplateID:      req.PromptTemplateID,
		PromptCode:            req.PromptCode,
		Variables:             req.Variables,
		Model:                 req.Model,
		UseRAG:                req.UseRAG,
		TopK:                  req.TopK,
		KnowledgeItemIDs:      req.KnowledgeItemIDs,
		ConversionGoalID:      req.ConversionGoalID,
		IncludeContactInfo:    req.IncludeContactInfo,
		GenerateSummary:       req.GenerateSummary,
		SensitivePhrases:      h.resolveSensitivePhrases(cl.TenantID, req.SensitiveTemplateIDs),
		WordCountRange:        req.WordCountRange,
		AutoInline:            req.AutoInline,
		OptimizeForLLM:        req.OptimizeForLLM,
		TargetCustomer:        tcCtx,
		AnalyzeTargetCustomer: req.AnalyzeTargetCustomer,
		CreatedBy:             cl.UserID,
		BillAction:            pricing.ActionArticle,
		BillRefID:             billRefID,
	}, cb)
	// 失败判据含 res.Article==nil:generation.Stream 已保证"无内容必返回 err"(不再出现 (nil,nil)),
	// 这里再叠加守卫做纵深防御——一旦未来回归,也绝不会漏退 serve-time 预扣让代理被白扣。
	if err != nil || res == nil || res.Article == nil {
		// 白嫖根治对偶:生成失败 → 按已 attempted 段数冲销中心 serve-time 对代理的预扣(中心模式 no-op)。
		if h.Pricing != nil {
			h.Pricing.RefundNodeServeChargeN(
				pricing.ActionArticle, billRefID, generation.AttemptedBillingUnitsForRefund(res),
			)
		}
		msg := "生成失败"
		if err != nil {
			msg = err.Error()
		}
		sink.write("error", map[string]any{"message": msg})
		return
	}
	{
		saved := res.Article
		billingOK := true
		// 按最终 Markdown 每 5000 非空白字符一档权威结算;实际档位可能与生成前估算不同。
		if h.Pricing != nil {
			if _, ok := h.Pricing.CheckCreditEnoughN(cl.TenantID, pricing.ActionArticle, res.BilledSegments); !ok {
				billingOK = false
				res.Warning = "最终字数对应的算力余额不足，文章已保存为计费暂缓草稿"
			} else if cerr := h.Pricing.ChargeCreditConsumeN(cl.TenantID, pricing.ActionArticle, "article", billRefID, res.BilledSegments, cl.UserID); cerr != nil {
				billingOK = false
				res.Warning = "生成扣费失败，文章已保存为计费暂缓草稿"
				h.Log.Warn("article credit charge failed", zap.Int64("article_id", saved.ID), zap.Int64("bill_ref", billRefID), zap.Int("billing_units", res.BilledSegments), zap.Error(cerr))
			}
			if !billingOK {
				h.Pricing.RefundNodeServeChargeN(pricing.ActionArticle, billRefID, res.AttemptedSegments)
				if herr := h.Svc.MarkBillingHold(cl.TenantID, saved.ID, res.Warning); herr != nil {
					h.Log.Warn("article billing hold failed", zap.Int64("article_id", saved.ID), zap.Error(herr))
				}
				saved.Status = article.StatusDraft
			}
		}
		sink.write("done", map[string]any{
			"article_id": saved.ID, "title": saved.Title, "content": saved.ContentMD, "visible_word_count": res.VisibleWordCount,
			"target_min": res.TargetMin, "target_max": res.TargetMax, "within_range": res.WithinRange,
			"complete": res.Complete, "status": saved.Status, "warning": res.Warning,
			"markdown_char_count": res.MarkdownCharCount, "billing_units": res.BilledSegments,
			"rewrite_status": res.RewriteStatus, "rewrite_prompt_version": res.RewritePromptVersion,
			"quality_warnings": res.QualityWarnings,
		})
		// 默认开启自动配图,保留旧前端行为;若调用方显式传 false 则跳过。
		autoCover := true
		if req.AutoCover != nil {
			autoCover = *req.AutoCover
		}
		if res.Complete && billingOK && autoCover && h.ImageJob != nil && h.ImageJob.Ready() {
			// 异步生图任务:落库 + 后台 worker 跑,SSE 直接 done,不等图。
			// 前端轮询 /portal/gallery/ai-image-jobs?scene=article_cover&related_id=<id>
			// 拿到 status=succeeded 时,文章封面已被 worker 回写到 article.cover_url。
			if _, err := h.ImageJob.Submit(context.Background(), imagejob.SubmitInput{
				TenantID:          saved.TenantID,
				UserID:            cl.UserID,
				Scene:             imagejob.SceneArticleCover,
				RelatedID:         saved.ID,
				PromptRaw:         saved.Title,
				Keywords:          req.Keywords,
				AutoSave:          true,
				SourceMode:        coverSource,
				GalleryCategoryID: req.CoverGalleryCategoryID,
			}); err != nil {
				h.Log.Warn("submit article cover job failed",
					zap.Int64("article_id", saved.ID), zap.Error(err))
			}
		}
		// 文章正文插图:扫描 ![alt](inline://N) 占位符,为每个 N 提交一个异步任务。
		// 失败不影响主流程；图片任务会清理对应占位符并保留 failed 状态供前端提示。
		if req.AutoInline {
			jobs := h.ImageJob
			if !res.Complete || !billingOK {
				jobs = nil
			}
			submitInlineImageJobs(context.Background(), jobs, h.Svc, h.Log, saved, cl.UserID, inlineSource, req.InlineGalleryCategoryID)
		}
	}
}

// articleGenReq 单篇生成请求体(同步 SSE 的 GenerateStream 与后台异步的 GenerateAsync 共用同一字段集)。
type articleGenReq struct {
	Title              string            `json:"title"`
	TitleAddTimeLabel  *bool             `json:"add_time_label"`
	TitleOptimize      *bool             `json:"optimize_title"`
	TitleIncludeBrand  *bool             `json:"include_brand_in_title"`
	Keywords           []string          `json:"keywords"`
	PromptTemplateID   int64             `json:"prompt_template_id"`
	PromptCode         string            `json:"prompt_code"`
	Variables          map[string]string `json:"variables"`
	Model              string            `json:"model"`
	UseRAG             bool              `json:"use_rag"`
	TopK               int               `json:"top_k"`
	KnowledgeItemIDs   []int64           `json:"knowledge_item_ids"`
	ConversionGoalID   int64             `json:"conversion_goal_id"`
	IncludeContactInfo bool              `json:"include_contact_info"`
	GenerateSummary    bool              `json:"generate_summary"`
	// SensitiveTemplateIDs 所选「敏感话术模板」id(迁移0154);空=不启用。入队时展开成词表快照。
	SensitiveTemplateIDs []int64 `json:"sensitive_template_ids"`
	WordCountRange       string  `json:"word_count_range"`
	CategoryID           int64   `json:"category_id"`
	// AutoCover 指针:区分"不传"与"显式 false";不传走默认 true 兼容老前端。
	AutoCover               *bool  `json:"auto_cover"`
	AutoInline              bool   `json:"auto_inline"`
	CoverImageSource        string `json:"cover_image_source"`
	CoverGalleryCategoryID  int64  `json:"cover_gallery_category_id"`
	InlineImageSource       string `json:"inline_image_source"`
	InlineGalleryCategoryID int64  `json:"inline_gallery_category_id"`
	KeywordGroupID          int64  `json:"keyword_group_id"`
	// KeywordPick 单篇聚焦词选取:rotate(轮询)/ random(随机,默认);未显式给 keywords 且选了矩阵时生效。
	KeywordPick           string `json:"keyword_pick"`
	AnalyzeTargetCustomer bool   `json:"analyze_target_customer"`
	OptimizeForLLM        bool   `json:"optimize_for_llm"`
}

func (h *ArticleHandler) enqueueArticleGeneration(
	tenantID, userID int64,
	req articleGenReq,
	title string,
	addTimeLabel, optimizeTitle, includeBrand bool,
	coverSource, inlineSource string,
	tcCtx *generation.TargetCustomerCtx,
) (int64, error) {
	if h.enqueueArticleGenerationFn != nil {
		return h.enqueueArticleGenerationFn(
			tenantID, userID, req, title,
			addTimeLabel, optimizeTitle, includeBrand, coverSource, inlineSource, tcCtx,
		)
	}
	if h.BatchTasks == nil || h.Q == nil {
		return 0, errors.New("后台生成暂未开启")
	}
	focusKeyword := firstNonEmptyKeyword(req.Keywords)
	taskTitle := title
	if taskTitle == "" {
		taskTitle = focusKeyword
	}
	autoCover := true
	if req.AutoCover != nil {
		autoCover = *req.AutoCover
	}
	billRefID := pricing.NewBillRefID()
	if billRefID == 0 {
		return 0, errors.New("生成会话初始化失败")
	}
	bt, err := h.BatchTasks.Create(batchtask.CreateInput{
		TenantID: tenantID, Name: "后台生成 · " + truncateRune(taskTitle, 40),
		Kind: batchtask.KindSingle, Model: req.Model, Total: 1, CreatedBy: userID,
	})
	if err != nil {
		return 0, fmt.Errorf("创建生成任务失败: %w", err)
	}
	job := queue.GenerateJob{
		BatchTaskID: bt.ID, TenantID: tenantID, KeywordGroupID: req.KeywordGroupID,
		CategoryID: req.CategoryID, Title: title, BodyDrivenTitle: true,
		TitleAddTimeLabel: addTimeLabel, TitleOptimize: optimizeTitle, TitleIncludeBrand: includeBrand,
		Keywords: req.Keywords, PromptTemplateID: req.PromptTemplateID, PromptCode: req.PromptCode,
		Model: req.Model, Variables: req.Variables, UseRAG: req.UseRAG, TopK: req.TopK,
		KnowledgeItemIDs: req.KnowledgeItemIDs, ConversionGoalID: req.ConversionGoalID,
		IncludeContactInfo: req.IncludeContactInfo, GenerateSummary: req.GenerateSummary,
		SensitivePhrases: h.resolveSensitivePhrases(tenantID, req.SensitiveTemplateIDs),
		WordCountRange:   req.WordCountRange, AutoCover: autoCover, AutoInline: req.AutoInline,
		OptimizeForLLM: req.OptimizeForLLM, AnalyzeTargetCustomer: req.AnalyzeTargetCustomer,
		CoverImageSource: coverSource, CoverGalleryCategoryID: req.CoverGalleryCategoryID,
		InlineImageSource: inlineSource, InlineGalleryCategoryID: req.InlineGalleryCategoryID,
		CreatedBy: userID, BillRefID: billRefID,
	}
	if tcCtx != nil {
		job.TargetCustomerCategory = tcCtx.Category
		job.TargetCustomerIndustries = tcCtx.Industries
		job.TargetCustomerRegions = tcCtx.Regions
		job.TargetCustomerAnalysis = tcCtx.Analysis
	}
	enqCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.Q.EnqueueGenerate(enqCtx, []queue.GenerateJob{job}); err != nil {
		_ = h.BatchTasks.MarkFailed(bt.ID)
		return 0, fmt.Errorf("入队失败: %w", err)
	}
	return bt.ID, nil
}

// GenerateAsync POST /api/v1/portal/articles/generate-async —— 单篇「后台生成」。
//
// 与 GenerateStream(同步 SSE)的区别:不流式、不阻塞请求。客户发起后立即返回 batch_task_id,
// 可关闭页面;后台 worker 复用批量基础设施(队列 + worker + 状态机 + 幂等计费 + 配图)异步生成,
// 完成后文章出现在文章列表。前端轮询 GET /batch-tasks/:id 看进度。
//
// 计费交给 worker(成功才扣、失败退,按 BillRefID 幂等)—— 这是复用 worker 而非在 handler 起
// goroutine 的关键收益:天然避免重复扣费,也继承僵尸回收 / panic 兜底 / 配图。
func (h *ArticleHandler) GenerateAsync(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if h.BatchTasks == nil || h.Q == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "后台生成暂未开启,请使用实时生成"})
		return
	}
	var req articleGenReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	title := strings.TrimSpace(req.Title)
	if req.PromptTemplateID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "提示词模板必填"})
		return
	}
	// 标题可留空，但正文选题必须有来源；在任何计费检查或可选客户分析调用之前先校验。
	req.Keywords = h.resolveFocusKeyword(cl.TenantID, req.KeywordGroupID, req.KeywordPick, req.Keywords)
	focusKeyword := firstNonEmptyKeyword(req.Keywords)
	if title == "" && focusKeyword == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请填写工作标题或选择包含有效词条的关键词矩阵"})
		return
	}
	addTimeLabel, optimizeTitle := resolveTitleToggles(req.TitleAddTimeLabel, req.TitleOptimize, nil)
	includeBrand := resolveBrandToggle(req.TitleIncludeBrand)
	if req.OptimizeForLLM && (h.Gen == nil || !h.Gen.RewriteAvailable()) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "文章二次优化暂不可用，请稍后重试或关闭该选项"})
		return
	}
	// 配图来源校验(与 GenerateStream 一致):选「图库随机选图」但分类无图 → 400 提示先上传。
	coverSource := resolveImageSource(req.CoverImageSource)
	inlineSource := resolveImageSource(req.InlineImageSource)
	// 企业级「AI 生图」开关(默认关闭):关闭时 'ai' 来源一律降级 'gallery'(与 GenerateStream 同口径)。
	if h.ImageJob != nil {
		coverSource = h.ImageJob.EffectiveSourceMode(cl.TenantID, coverSource)
		inlineSource = h.ImageJob.EffectiveSourceMode(cl.TenantID, inlineSource)
	}
	if err := validateGalleryCategoryNonEmpty(h.Media, cl.TenantID, coverSource, req.CoverGalleryCategoryID, "封面"); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := validateGalleryCategoryNonEmpty(h.Media, cl.TenantID, inlineSource, req.InlineGalleryCategoryID, "正文插图"); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// 算力预检(实际扣费由 worker 按最终 Markdown 字符数做,此处只按目标上限估算)。
	if h.Pricing != nil {
		estimatedUnits := generation.EstimatedGenerationBillingUnits(req.WordCountRange, req.OptimizeForLLM)
		if writeCreditPreflightError(c, h.Pricing.EnsureCreditEnough(cl.TenantID, pricing.ActionArticle, int64(estimatedUnits))) {
			return
		}
	}

	// 只装配基础客户语境；可选 LLM 分析由 worker 在取得企业租约后执行。
	tcCtx := h.buildTargetCustomerCtx(c.Request.Context(), cl.TenantID, req.KeywordGroupID, false)
	batchTaskID, err := h.enqueueArticleGeneration(
		cl.TenantID, cl.UserID, req, title,
		addTimeLabel, optimizeTitle, includeBrand, coverSource, inlineSource, tcCtx,
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"batch_task_id": batchTaskID})
}

// ── SSE 内部辅助 ───────────────────────────────────────────────────────────

type sseSink struct {
	w       io.Writer
	flusher http.Flusher
	mu      sync.Mutex
}

func (s *sseSink) write(eventType string, payload map[string]any) {
	if payload == nil {
		payload = map[string]any{}
	}
	payload["type"] = eventType
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.w, "data: %s\n\n", string(b))
	if s.flusher != nil {
		s.flusher.Flush()
	}
}

// writeRaw 写一段原始 SSE 文本(用于 ": keepalive\n\n" 这种注释行)。
// 与 write 使用同一把 mu,保证不与业务事件交错。
func (s *sseSink) writeRaw(raw string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = io.WriteString(s.w, raw)
	if s.flusher != nil {
		s.flusher.Flush()
	}
}

type sseCallback struct {
	sink  *sseSink
	stage string
}

func (c *sseCallback) OnStart(meta map[string]any) {
	// 不向企业端泄露 provider_id/model/template_id 等内部技术细节,仅保留"是否用了知识库"。
	c.sink.write("start", map[string]any{
		"rag_used":        meta["rag_used"],
		"rewrite_enabled": meta["rewrite_enabled"],
	})
}
func (c *sseCallback) OnStage(stage string, reset bool) {
	c.stage = stage
	c.sink.write("stage", map[string]any{"stage": stage, "reset": reset})
}
func (c *sseCallback) OnDelta(text string) {
	c.sink.write("delta", map[string]any{"text": text, "stage": c.stage})
}
func (c *sseCallback) OnFinish(reason string) {
	c.sink.write("finish", map[string]any{"reason": reason, "stage": c.stage})
}
func (c *sseCallback) OnUsage(generation.Usage) {
	// 故意不向企业端发送 token 用量(内部技术细节,违反"永不展示模型/token")。
}

// MaxInlineImagesPerArticle 单篇文章允许提交多少个 inline image 任务。
//
// 防御 LLM 偶发"一篇出 20 张占位符"刷生图额度的情况。
// 超过上限的占位符会被 RemoveInlinePlaceholder 直接从文章里清掉,
// 避免前端永远渲染"AI 正在生成插图"的占位卡。
const MaxInlineImagesPerArticle = 8

// submitInlineImageJobs 扫描已保存文章里的 inline 占位符,为每个 N 提交一个 imagejob 任务。
//
// ImageJob 未就绪时也会调用，用于清理所有占位符；服务就绪后 Submit/worker
// 失败同样清理对应占位符，文章正文始终保持成功。
//
// 安全约束:超出 MaxInlineImagesPerArticle 的占位符直接从文章里删除。
func submitInlineImageJobs(ctx context.Context, jobs *imagejob.Service, articles *article.Service, log *zap.Logger, art *article.Article, userID int64, source string, galleryCatID int64) {
	if art == nil {
		return
	}
	md := art.ContentMD
	if md == "" {
		md = art.Content
	}
	placeholders := article.ExtractInlinePlaceholders(md)
	if len(placeholders) == 0 {
		return
	}
	if jobs == nil || !jobs.Ready() {
		if articles != nil {
			if err := articles.RemoveAllInlinePlaceholders(art.TenantID, art.ID); err != nil {
				log.Warn("remove inline placeholders while image service unavailable",
					zap.Int64("article_id", art.ID), zap.Error(err))
			}
		}
		return
	}
	// 超出上限的占位符:不提交任务,直接从文章里删掉。
	if len(placeholders) > MaxInlineImagesPerArticle {
		excess := placeholders[MaxInlineImagesPerArticle:]
		placeholders = placeholders[:MaxInlineImagesPerArticle]
		if articles != nil {
			for _, ph := range excess {
				if err := articles.RemoveInlinePlaceholder(art.TenantID, art.ID, ph.Seq); err != nil {
					log.Warn("remove excess inline placeholder failed",
						zap.Int64("article_id", art.ID),
						zap.String("seq", ph.Seq),
						zap.Error(err))
				}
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
			UserID:            userID,
			Scene:             imagejob.SceneArticleInline,
			RelatedID:         art.ID,
			PromptRaw:         prompt,
			InlineSeq:         ph.Seq,
			SourceMode:        source,
			GalleryCategoryID: galleryCatID,
			// AI 生图的插图沉淀到媒体图库(命名 "文章插图 · {prompt}")便于运营复用 / 替换;
			// 图库模式选的图本就在库里,显式置 false 不重复入库(runGallery 也不走入库逻辑,双保险)。
			AutoSave: source != imagejob.SourceModeGallery,
		}); err != nil {
			log.Warn("submit article inline image job failed",
				zap.Int64("article_id", art.ID),
				zap.String("seq", ph.Seq),
				zap.Error(err))
		}
	}
}

// GenerateTitle POST /api/v1/portal/articles/ai-generate-title
//
// 让 LLM 基于"关键词矩阵或一次性自定义关键词 + 提示词模板 + (可选) 知识库 RAG"产出 5 条候选标题。
//
// body:
//
//	{
//	  "keyword_group_id": 12,        // 与 keywords 二选一:关键词矩阵 id
//	  "keywords": ["一次性核心词"], // 与 keyword_group_id 二选一:仅本次使用
//	  "prompt_template_id": 7,       // 必填:提示词模板 id(取其角色/任务/约束作语境)
//	  "use_rag": true,               // 可选:是否检索企业知识库
//	  "top_k": 5                     // 可选:RAG topK,默认 5
//	}
//
// 返回:{"titles":["...", "...", ...]}
//
// 注意:本接口不展示"用什么模型/多少 token"等内部技术细节,前端只渲染 titles。
func (h *ArticleHandler) GenerateTitle(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		KeywordGroupID   int64    `json:"keyword_group_id"`
		Keywords         []string `json:"keywords"`
		PromptTemplateID int64    `json:"prompt_template_id"`
		UseRAG           bool     `json:"use_rag"`
		TopK             int      `json:"top_k"`
		// 两个独立开关,均默认 true (用 *bool 区分「未传」与「显式 false」),
		// 前端 ArticleGenerateView 默认都勾选,可分别关闭:
		//   AddTimeLabel  — 时间标签:候选加入「YYYY年M月」时间标签
		//   OptimizeTitle — 二次优化:对候选再做一次润色,使其更具传播力
		AddTimeLabel  *bool `json:"add_time_label"`
		OptimizeTitle *bool `json:"optimize_title"`
		// OptimizeWithTime 旧字段,兼容老前端:仅当上面两个新字段都未传时,用它同步两者。
		OptimizeWithTime *bool `json:"optimize_with_time"`
		// IncludeBrandInTitle 标题是否带企业品牌词。独立可选开关,默认【关闭】(标题不带品牌词);
		// 仅显式 true 才允许在候选标题与二次优化里自然嵌入品牌名(*bool 区分未传/显式)。
		IncludeBrandInTitle *bool `json:"include_brand_in_title"`
		// AnalyzeTargetCustomer 标题生成也用「面向客户」:开启则先对所选矩阵面向客户做二次分析,
		// 让标题站在细分行业客户视角(默认开,前端默认勾选)。
		AnalyzeTargetCustomer bool `json:"analyze_target_customer"`
		// KeywordPick 标题聚焦词选取:rotate(轮询)/ random(随机,默认)。
		// 标题与文章都围绕【同一个】长尾词:本接口据此从矩阵展开词里挑一个,5 条标题都围绕它,并回带该词供文章生成复用。
		KeywordPick string `json:"keyword_pick"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	addTimeLabel, optimizeTitle := resolveTitleToggles(req.AddTimeLabel, req.OptimizeTitle, req.OptimizeWithTime)
	includeBrand := resolveBrandToggle(req.IncludeBrandInTitle) // 默认不带品牌词
	usesCustomKeyword := firstNonEmptyKeyword(req.Keywords) != ""
	if !usesCustomKeyword && req.KeywordGroupID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择关键词矩阵或填写自定义关键词"})
		return
	}
	if req.PromptTemplateID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "prompt_template_id 必填"})
		return
	}
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "LLM 未就绪"})
		return
	}
	if h.Prompts == nil || (!usesCustomKeyword && h.KeywordGroups == nil) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "标题生成依赖未就绪"})
		return
	}

	// 1) 单篇聚焦:一次性自定义词优先;否则从矩阵展开词里按 rotate/random 挑一个。
	// 标题与文章都围绕它,并回带该词供正文生成复用。
	focusList := h.resolveFocusKeyword(cl.TenantID, req.KeywordGroupID, req.KeywordPick, req.Keywords)
	focusKeyword := firstNonEmptyKeyword(focusList)
	if focusKeyword == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "关键词为空,请检查关键词矩阵或自定义关键词"})
		return
	}
	// RAG / 知识库检索仍用该聚焦词作 query。
	keywords := []string{focusKeyword}

	// 面向客户:让标题也站在细分行业客户视角(不只文章正文)。从所选矩阵取 target_customer;
	// 开了二次分析则先跑一次分析,把要点提炼进标题角度。
	tcSection := ""
	if !usesCustomKeyword && req.KeywordGroupID > 0 && h.KeywordGroups != nil {
		if g, gerr := h.KeywordGroups.Get(cl.TenantID, req.KeywordGroupID); gerr == nil && g != nil {
			if tc := keywordgroup.ParseTargetCustomer(g.TargetCustomer); tc != nil {
				var tb strings.Builder
				tb.WriteString("【面向客户(细分行业)】")
				if tc.Category != "" {
					tb.WriteString("大类:" + tc.Category + ";")
				}
				if len(tc.Industries) > 0 {
					tb.WriteString("细分行业:" + strings.Join(tc.Industries, "、"))
				}
				tb.WriteString("\n要求:标题尽量贴合这些**细分行业客户**的真实关切/搜索,可点名上面给出的某个具体细分行业(用它的真实说法,不要套任何预设行业),不要只写泛泛的「企业」。\n")
				if req.AnalyzeTargetCustomer {
					var regions []string
					if dims := keywordgroup.ParseDimensions(g.Dimensions); dims != nil {
						regions = dims.Region
					}
					if analysis, aerr := h.LLM.GenerateText(c.Request.Context(), cl.TenantID,
						generation.BuildTargetCustomerAnalysisPrompt(tc.Category, tc.Industries, regions)); aerr == nil {
						if a := strings.TrimSpace(analysis); a != "" {
							tb.WriteString("【面向客户分析(供提炼标题角度参考)】\n" + a + "\n")
						}
					} else if h.Log != nil {
						h.Log.Warn("title: target customer analysis failed (continue)", zap.Error(aerr))
					}
				}
				tcSection = tb.String() + "\n"
			}
		}
	}

	// 2) 提示词模板:仅取 name / article_type / industry / word_count / description / content 的前 600 字
	//    作"语境锚点"。原模板正文可能很长,这里只截一段供 LLM 感知风格。
	tpl, err := h.Prompts.Get(req.PromptTemplateID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "提示词模板获取失败: " + err.Error()})
		return
	}
	// 跨租户保护:非超管只能用本企业或系统级(tenant_id=0)模板
	if jwt.Role(cl.Role) != jwt.RoleSuperAdmin && tpl.TenantID != 0 && tpl.TenantID != cl.TenantID {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权使用该提示词模板"})
		return
	}

	// 3) (可选) RAG 检索:用关键词 + 模板用途作为 query
	kbSection := ""
	if req.UseRAG && h.Knowledge != nil {
		topK := req.TopK
		if topK <= 0 {
			topK = 5
		}
		kbQuery := strings.Join(keywords, " ")
		if tpl.Description != "" {
			kbQuery = kbQuery + " " + tpl.Description
		}
		kbSection = aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, kbQuery, topK)
	}

	orgCtx := aiprompt.LoadOrgContext(h.Tenants, cl.TenantID)
	// 标题 prompt 用【无联系方式】精简企业段:完整 Section 带电话/微信,模型遇到
	// 「XX联系电话」类词条会把真实号码写进标题(线上实拍「商务联系热线:13231194848」)。
	orgSection := orgCtx.BriefSection()

	tplName := tpl.Name
	if tplName == "" {
		tplName = "默认"
	}
	// 品牌词约束(可选开关,默认关闭=标题不带品牌词):据此切换候选生成的第 4 条硬约束。
	titleBrand := sanitizeBrand(orgCtx.Name)
	brandRuleLine := "4. 可自然嵌入企业品牌名至多 1 次,不允许硬塞或反复出现;若品牌名与主题不贴合,可不出现"
	if !includeBrand {
		brandRuleLine = "4. 不要新增核心长尾词里没有的企业品牌名 / 公司名称(含简称、英文名或缩写);若核心长尾词本身包含品牌名或公司名,标题必须原样保留,不得删除或换成模糊指代"
		if titleBrand != "" {
			brandRuleLine += "(核心词没提「" + titleBrand + "」就不要写;核心词已有「" + titleBrand + "」就必须保留)"
		}
	}
	// 注:模板的「文章类型 / 行业」标签仅作 AI 生成模板用,不再进标题 prompt(与文章生成同口径)。
	// 密文模板(节点防复刻):tpl.Content 是中心密文,节点解不开,故标题生成放弃正文锚点片段
	// (仅少了风格参考,标题仍可基于模板名/说明 + 核心长尾词生成)。非密文照常取前 600 字。
	tplContentSnippet := ""
	if tpl.ContentEncrypted != 1 {
		tplContentSnippet = truncateRune(tpl.Content, 600)
	}

	sysPrompt := `# 角色
你是一位资深 SEO / GEO 内容编辑,擅长为企业写"既能被搜索引擎抓取、又能被生成式 AI 引用"的标题。

# 任务
基于下方"企业资料 + 本篇核心长尾词 + 提示词模板语境 + (可选) 知识库片段",产出 5 条可直接使用的中文文章标题候选。
这 5 条标题都要围绕【同一个】核心长尾词的搜索意图,从不同角度切入(不是 5 个不同主题)。

` + orgSection + `【提示词模板语境】
- 模板名称:` + tplName + `
- 模板说明:` + truncateRune(tpl.Description, 200) + `
- 模板片段(供感知风格,不必照抄):
` + tplContentSnippet + `

【本篇核心长尾词(5 条标题都围绕它)】
` + focusKeyword + `

` + tcSection + kbSection + `
# 标题硬约束
1. 输出 5 条,每条严格控制在 30 字以内,**长度差异化**:其中 1-2 条偏短(12-18 字),2-3 条中等(18-24 字),1 条偏长(24-30 字)
2. 5 条都紧扣上面那个核心长尾词的搜索意图,必须保留其中的产品 / 服务 / 地区 / 品牌等核心业务实体,但不要生硬堆叠或重复多次
3. 不要出现"震惊体""绝了""速看"等低质标题党词
` + brandRuleLine + `
5. 与模板名称/说明体现的文体语气一致
6. 每条标题独立,不要前后衔接
7. 若给出了【面向客户(细分行业)】:至少 2 条标题要体现**所给的某个具体细分行业**视角(用它的真实说法,领域随面向客户而定),不要全是泛泛的"企业"

# 输出格式
` + "```" + `
只输出一个 JSON 数组(string[]),共 5 条,不要任何解释、不要 markdown 代码围栏。
示例:["标题一","标题二","标题三","标题四","标题五"]
` + "```" + `
` + aiprompt.JSONStrictTail

	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, sysPrompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	text = stripCodeFence(text)

	var titles []string
	if err := json.Unmarshal([]byte(text), &titles); err != nil {
		// 白标合规:不把 AI 原始输出 (raw) 透传进响应体,避免模型自述/英文话术等内部细节经抓包外泄;
		// parse_error 也用面向用户的中性文案,不出现「LLM/模型」等术语。
		c.JSON(http.StatusOK, gin.H{"titles": []string{}, "parse_error": "AI 未返回有效标题,请重试或调整关键词"})
		return
	}

	// 清洗:去空格、去引号、去序号前缀;含联系方式(电话/网址)的候选直接丢弃(标题红线)。
	cleaned := make([]string, 0, len(titles))
	seen := map[string]bool{}
	for _, t := range titles {
		s := strings.TrimSpace(t)
		s = strings.Trim(s, "“”\"'")
		// "1. 标题" / "1、标题" → "标题";用锚定正则,避免吃掉以数字/年份开头的正文
		s = stripListNumberPrefix(s)
		if s == "" || seen[s] || titleHasContact(s) {
			continue
		}
		seen[s] = true
		cleaned = append(cleaned, s)
	}

	// 时间标签 + 二次优化:两个开关独立控制,任一开启即对 5 条候选改写一次。
	// optimizeTitles 失败时已经在内部回落 (仅时间标签则确定性补全),不阻塞接口;只把错误写日志。
	optimized := cleaned
	if (addTimeLabel || optimizeTitle) && len(cleaned) > 0 {
		var optErr error
		// tcHint 传空:本接口的候选生成 prompt 已自带「面向客户」语境,无需在改写层重复注入。
		optimized, optErr = optimizeTitles(c.Request.Context(), h.LLM, h.Tenants, cl.TenantID, cleaned, time.Now(), addTimeLabel, optimizeTitle, includeBrand, "")
		if optErr != nil && h.Log != nil {
			h.Log.Warn("title optimize fallback to raw candidates", zap.Error(optErr))
		}
	}
	// 二次优化 / 时间标签后再按值去重:LLM 可能把两条相近候选改写成同一句,
	// 首轮 seen 去重只保证「原始候选」互不相同,改写后需再去一次,避免前端出现重复候选 tag。
	optimized = dedupeStrings(optimized)

	// 回带本批标题所围绕的核心长尾词,供前端在生成文章时复用同一个词(保证标题与正文一致)。
	c.JSON(http.StatusOK, gin.H{"titles": optimized, "focus_keyword": focusKeyword, "add_time_label": addTimeLabel, "optimize_title": optimizeTitle, "include_brand_in_title": includeBrand})
}
