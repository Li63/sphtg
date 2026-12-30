// knowledge.go 持有知识库 CRUD + RAG 检索 handlers。
//
// 路由规划:
//
//	/api/v1/portal/knowledge        org_admin / org_user 维护本租户知识库
//	/api/v1/portal/knowledge/search RAG 检索接口
//	/api/v1/admin/knowledge         super_admin 只读 + 必须指定 ?tenant_id
//
// 强制隔离:
//   - portal 路径强制 cl.TenantID,不允许指定其他租户
//   - admin 路径必须显式传 tenant_id 查询参数
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/errcode"
	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	"github.com/yuanxujie/geo-system/internal/domain/knowledgecategory"
	"github.com/yuanxujie/geo-system/internal/infra/vector"
)

type KnowledgeHandler struct {
	Svc        *knowledge.Service
	Categories *knowledgecategory.Service // 校验上传/新建时所选分类是否属于本租户(可为 nil:不校验)
}

// validateCategory 校验 category_id 是否属于该租户(0=默认分类恒合法)。Categories 为 nil 时跳过。
func (h *KnowledgeHandler) validateCategory(tenantID, categoryID int64) error {
	if h.Categories == nil || categoryID == 0 {
		return nil
	}
	ok, err := h.Categories.Exists(tenantID, categoryID)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("所选分类不存在")
	}
	return nil
}

// ── portal ─────────────────────────────────────────────────────────────────

// PortalList GET /api/v1/portal/knowledge。
func (h *KnowledgeHandler) PortalList(c *gin.Context) {
	cl := middleware.MustClaims(c)
	opts := knowledge.ListOpts{
		TenantID:   cl.TenantID,
		Keyword:    c.Query("keyword"),
		Status:     c.Query("status"),
		CategoryID: parseOptionalCategoryID(c.Query("category_id")),
		SortBy:     c.Query("sort_by"),
		SortOrder:  c.Query("sort_order"),
		Page:       atoiDefault(c.Query("page"), 1),
		PageSize:   atoiDefault(c.Query("page_size"), 20),
	}
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// PortalGet GET /api/v1/portal/knowledge/:id。
func (h *KnowledgeHandler) PortalGet(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	it, err := h.Svc.Get(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, it)
}

// PortalCreate POST /api/v1/portal/knowledge。
func (h *KnowledgeHandler) PortalCreate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Title       string `json:"title" binding:"required"`
		Content     string `json:"content" binding:"required"`
		ContentType string `json:"content_type"`
		Source      string `json:"source"`
		CategoryID  int64  `json:"category_id"`
		Tags        any    `json:"tags"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.validateCategory(cl.TenantID, req.CategoryID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	in := knowledge.CreateInput{
		TenantID:    cl.TenantID,
		Title:       req.Title,
		Content:     req.Content,
		ContentType: req.ContentType,
		Source:      req.Source,
		CategoryID:  req.CategoryID,
		Tags:        marshalTags(req.Tags),
		CreatedBy:   cl.UserID,
	}
	item, err := h.Svc.Create(c.Request.Context(), in)
	if err != nil {
		// 即使 embed 失败,item 已建,前端可看 embedding_status=failed 并触发 retry。
		if item != nil {
			c.JSON(http.StatusOK, gin.H{
				"item":  item,
				"error": err.Error(),
				"note":  "item created but embedding failed; check provider config",
			})
			return
		}
		errcode.JSON(c, http.StatusBadRequest, err) // DB 约束错(如超长)译成友好提示
		return
	}
	c.JSON(http.StatusOK, item)
}

// PortalSeedDefaults POST /api/v1/portal/knowledge/seed-defaults。
//
// 一键为当前企业插入默认知识库模板(7 份白标模板,含 {{预留变量}} 占位符,客户插入后自行编辑填真)。
// 主要给「新企业知识库为空」时用,但任何时候都可点:已存在同名条目会被跳过(幂等,见 Svc.SeedDefaults)。
// 先把模板涉及的分类(品牌/案例/服务)解析/创建出来,再逐条建条目并归入对应分类。
func (h *KnowledgeHandler) PortalSeedDefaults(c *gin.Context) {
	cl := middleware.MustClaims(c)
	// 解析/创建模板分类 → category_id 映射。分类创建失败不致命:落默认分类(0)即可。
	catIDByName := make(map[string]int64)
	if h.Categories != nil {
		for _, name := range knowledge.DefaultCategoryNames {
			if id, err := h.ensureCategory(cl.TenantID, cl.UserID, name); err == nil && id > 0 {
				catIDByName[name] = id
			}
		}
	}
	created, skipped, embedFailed, err := h.Svc.SeedDefaults(c.Request.Context(), cl.TenantID, cl.UserID, catIDByName)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"created": created, "skipped": skipped, "embed_failed": embedFailed})
}

// ensureCategory 取(或创建)指定名称的知识库分类,返回其 id。
// 复用 knowledgecategory.Service.EnsureByName(与「新建企业自动播种默认知识库」同一份取/建逻辑,
// 避免在 handler 与 app 两处复制粘贴);并发缺口与轻量取舍见 EnsureByName 文档。
func (h *KnowledgeHandler) ensureCategory(tenantID, userID int64, name string) (int64, error) {
	return h.Categories.EnsureByName(tenantID, userID, name)
}

// PortalUpdate PUT /api/v1/portal/knowledge/:id。
func (h *KnowledgeHandler) PortalUpdate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Title       string `json:"title" binding:"required"`
		Content     string `json:"content" binding:"required"`
		ContentType string `json:"content_type"`
		Source      string `json:"source"`
		CategoryID  *int64 `json:"category_id"`
		Tags        any    `json:"tags"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.CategoryID != nil {
		if err := h.validateCategory(cl.TenantID, *req.CategoryID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	item, err := h.Svc.Update(c.Request.Context(), knowledge.UpdateInput{
		ID:          id,
		TenantID:    cl.TenantID,
		Title:       req.Title,
		Content:     req.Content,
		ContentType: req.ContentType,
		Source:      req.Source,
		CategoryID:  req.CategoryID,
		Tags:        marshalTags(req.Tags),
	})
	if err != nil {
		if item != nil {
			c.JSON(http.StatusOK, gin.H{
				"item":  item,
				"error": err.Error(),
				"note":  "item updated but embedding failed",
			})
			return
		}
		errcode.JSON(c, http.StatusBadRequest, err) // DB 约束错(如超长)译成友好提示
		return
	}
	c.JSON(http.StatusOK, item)
}

// PortalUpload POST /api/v1/portal/knowledge/upload
//
// multipart/form-data:
//
//	file:    要解析的文档(.txt / .md / .docx)
//	title:   可选,留空时用文件名(去扩展)
//	source:  可选
//
// 解析成功后调用与"手动新建"完全相同的 Service.Create,因此上传后可在列表
// 直接进入"编辑"做二次修改。
func (h *KnowledgeHandler) PortalUpload(c *gin.Context) {
	cl := middleware.MustClaims(c)
	fileHdr, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择要上传的文档"})
		return
	}
	if fileHdr.Size > knowledge.MaxUploadBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "单个文档不能超过 10 MB"})
		return
	}
	f, err := fileHdr.Open()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, knowledge.MaxUploadBytes+1))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 解析:Go 原生(.txt/.md/.docx/.pdf电子版);扫描件 PDF 抽不到文字时回落 pybrowser OCR(需求5)。
	// OCR 可能耗时(逐页栅格+识别),给较宽超时。
	parseCtx, parseCancel := context.WithTimeout(c.Request.Context(), 200*time.Second)
	defer parseCancel()
	parsed, err := h.Svc.ParseUpload(parseCtx, fileHdr.Filename, raw)
	if err != nil {
		if errors.Is(err, knowledge.ErrUnsupportedFormat) {
			c.JSON(http.StatusUnsupportedMediaType, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	title := c.PostForm("title")
	if title == "" {
		title = parsed.Title
	}
	source := c.PostForm("source")
	if source == "" {
		source = fileHdr.Filename
	}

	contentType := parsed.ContentType
	if contentType == "" {
		contentType = "markdown"
	}
	categoryID := derefCategoryID(parseOptionalCategoryID(c.PostForm("category_id")))
	if err := h.validateCategory(cl.TenantID, categoryID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	item, err := h.Svc.Create(c.Request.Context(), knowledge.CreateInput{
		TenantID:    cl.TenantID,
		Title:       title,
		Content:     parsed.Content,
		ContentType: contentType,
		Source:      source,
		SourceType:  "file",
		CategoryID:  categoryID,
		CreatedBy:   cl.UserID,
	})
	if err != nil {
		// 与 PortalCreate 一致:即便 embed 失败也把 item 返回给前端
		if item != nil {
			c.JSON(http.StatusOK, gin.H{"item": item, "warning": err.Error()})
			return
		}
		errcode.JSON(c, http.StatusBadRequest, err) // DB 约束错(如文件名过长撑爆 source)译成友好提示
		return
	}
	c.JSON(http.StatusOK, gin.H{"item": item}) // 与 embed 失败分支同形状 {item, warning?},前端类型统一
}

// PortalImportURL POST /api/v1/portal/knowledge/import-url
//
// 网页导入(需求5):抓取网址正文 → 与上传/手动同口径 Create(source_type=web)。
// 带 SSRF 防护(见 knowledge.FetchURLContent);SPA/公众号等动态页抓不到正文时返回友好提示。
func (h *KnowledgeHandler) PortalImportURL(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		URL        string `json:"url" binding:"required"`
		Title      string `json:"title"`
		CategoryID int64  `json:"category_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.validateCategory(cl.TenantID, req.CategoryID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 抓取给较宽超时(含 DNS + 下载 + 解析 + 可能的浏览器渲染回落)。
	ctx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
	defer cancel()
	parsed, err := h.Svc.FetchURL(ctx, req.URL)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = parsed.Title
	}
	item, err := h.Svc.Create(c.Request.Context(), knowledge.CreateInput{
		TenantID:    cl.TenantID,
		Title:       title,
		Content:     parsed.Content,
		ContentType: parsed.ContentType,
		Source:      req.URL,
		SourceType:  "web",
		CategoryID:  req.CategoryID,
		CreatedBy:   cl.UserID,
	})
	if err != nil {
		if item != nil {
			c.JSON(http.StatusOK, gin.H{"item": item, "warning": err.Error()})
			return
		}
		errcode.JSON(c, http.StatusBadRequest, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"item": item}) // 与 embed 失败分支同形状 {item, warning?},前端类型统一
}

// PortalDelete DELETE /api/v1/portal/knowledge/:id。
func (h *KnowledgeHandler) PortalDelete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(c.Request.Context(), cl.TenantID, id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PortalBulkDelete POST /api/v1/portal/knowledge/bulk-delete。
func (h *KnowledgeHandler) PortalBulkDelete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		IDs []int64 `json:"ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	n, err := h.Svc.BulkDelete(c.Request.Context(), cl.TenantID, req.IDs)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "deleted": n})
}

// PortalMoveCategory POST /api/v1/portal/knowledge/move-category
//
// body: { ids: [..], category_id: N }。把选中的知识条目批量移动到目标分类(0=默认分类),
// 仅改归档分类、不重新 embed。
func (h *KnowledgeHandler) PortalMoveCategory(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		IDs        []int64 `json:"ids" binding:"required"`
		CategoryID int64   `json:"category_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	if err := h.validateCategory(cl.TenantID, req.CategoryID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	n, err := h.Svc.SetCategory(cl.TenantID, req.IDs, req.CategoryID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "moved": n})
}

// PortalSetVisibility PATCH /api/v1/portal/knowledge/:id/visibility
//
// body: { visibility: "site_public" | "internal_only" }
//
// 把该 knowledge_item 下所有 chunks 的 visibility 一次性切换。
// 用于 portal「AI 客服 → 知识库可见性」开关。
func (h *KnowledgeHandler) PortalSetVisibility(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Visibility string `json:"visibility" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Visibility != knowledge.VisibilityInternal && req.Visibility != knowledge.VisibilitySitePublic {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid visibility"})
		return
	}
	if err := h.Svc.SetItemVisibility(c.Request.Context(), cl.TenantID, id, req.Visibility); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PortalSearch POST /api/v1/portal/knowledge/search。
//
// 入参 {q, k}。返回 topK 命中 chunk(包含 item_id / chunk_index / content / similarity / item_title)。
//
// 错误码:
//   - 409 + {code:"dim_mismatch"}: chromem 检测到该租户向量维度与当前 embedding 模型不一致,
//     前端应引导用户点"重建向量库"。这种情况通常是切了 embedding provider/model 后
//     旧 chunks 没重建。
func (h *KnowledgeHandler) PortalSearch(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Q string `json:"q" binding:"required"`
		K int    `json:"k"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.K <= 0 {
		req.K = 5
	}
	hits, err := h.Svc.Search(c.Request.Context(), cl.TenantID, req.Q, req.K)
	if err != nil {
		if errors.Is(err, vector.ErrDimensionMismatch) || errors.Is(err, knowledge.ErrDimensionMismatch) {
			c.JSON(http.StatusConflict, gin.H{
				"code":  "dim_mismatch",
				"error": "知识库向量维度与当前 Embedding 模型不一致,请点击「重建向量库」一键修复",
			})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": hits})
}

// PortalRebuildVectors POST /api/v1/portal/knowledge/rebuild
//
// 企业管理员/成员对自家租户的向量库做"清空 + 全量重新 embed",异步。
// 立即返回 RebuildJob snapshot,前端轮询 /knowledge/rebuild/status 拿进度。
//
// 已有 running 任务时返回 200 + 当前 job(便于前端继续接力),不报错。
func (h *KnowledgeHandler) PortalRebuildVectors(c *gin.Context) {
	cl := middleware.MustClaims(c)
	job, err := h.Svc.StartRebuild(cl.TenantID)
	if err != nil && !errors.Is(err, knowledge.ErrRebuildAlreadyRunning) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, job)
}

// PortalRebuildVectorsStatus GET /api/v1/portal/knowledge/rebuild/status
//
// 取自家租户最近一次重建任务状态。无任务时 {status: "idle"}。
func (h *KnowledgeHandler) PortalRebuildVectorsStatus(c *gin.Context) {
	cl := middleware.MustClaims(c)
	job := h.Svc.GetRebuildStatus(cl.TenantID)
	if job == nil {
		c.JSON(http.StatusOK, gin.H{"status": "idle"})
		return
	}
	c.JSON(http.StatusOK, job)
}

// ── admin(super_admin 只读) ────────────────────────────────────────────────

// PortalListEvalCases GET /api/v1/portal/knowledge/eval-cases
func (h *KnowledgeHandler) PortalListEvalCases(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Svc.ListEvalCases(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// PortalSaveEvalCase POST /api/v1/portal/knowledge/eval-cases (新建/更新)
//
// body: { id?, question, expected_items: [item_id,...], note? }
func (h *KnowledgeHandler) PortalSaveEvalCase(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		ID            int64   `json:"id"`
		Question      string  `json:"question" binding:"required"`
		ExpectedItems []int64 `json:"expected_items"`
		Note          string  `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	raw, _ := json.Marshal(req.ExpectedItems)
	row, err := h.Svc.SaveEvalCase(knowledge.EvalCase{
		ID:            req.ID,
		TenantID:      cl.TenantID,
		Question:      req.Question,
		ExpectedItems: raw,
		Note:          req.Note,
		CreatedBy:     cl.UserID,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, row)
}

// PortalDeleteEvalCase DELETE /api/v1/portal/knowledge/eval-cases/:id
func (h *KnowledgeHandler) PortalDeleteEvalCase(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.DeleteEvalCase(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PortalRunEval POST /api/v1/portal/knowledge/eval-run
//
// body: { top_k?, min_score?, dedup?, max_per_item? }
// 返回 recall@k / MRR@k 汇总 + 每条命中明细。
func (h *KnowledgeHandler) PortalRunEval(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		TopK       int     `json:"top_k"`
		MinScore   float32 `json:"min_score"`
		Dedup      bool    `json:"dedup"`
		MaxPerItem int     `json:"max_per_item"`
		Visibility string  `json:"visibility"`
		Multiplier int     `json:"candidate_multiplier"`
	}
	_ = c.ShouldBindJSON(&req)
	opts := knowledge.SearchOptions{
		TopK:                req.TopK,
		MinScore:            req.MinScore,
		DedupByItem:         req.Dedup,
		MaxPerItem:          req.MaxPerItem,
		WhereVisibility:     req.Visibility,
		CandidateMultiplier: req.Multiplier,
	}
	res, err := h.Svc.RunEval(c.Request.Context(), cl.TenantID, opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

// AdminResetVectors POST /api/v1/admin/knowledge/reset?tenant_id=N。
//
// 用途:embedding provider 切换导致向量维度不一致时,super_admin 用本接口清空
// 该 tenant 的 chromem collection、knowledge_chunks 表、knowledge_vector_meta 表,
// 并把所有 knowledge_items 标 pending(后续用户在 portal 重新触发 embed)。
//
// 危险动作:幂等但不可撤销。前端需要二次确认。
//
// 一般情况下建议直接用 AdminRebuildVectors,reset+重 embed 一步到位。
func (h *KnowledgeHandler) AdminResetVectors(c *gin.Context) {
	tid, err := strconv.ParseInt(c.Query("tenant_id"), 10, 64)
	if err != nil || tid <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "tenant_id required (>0)"})
		return
	}
	if err := h.Svc.ResetVectorStore(c.Request.Context(), tid); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AdminRebuildVectors POST /api/v1/admin/knowledge/rebuild?tenant_id=N
//
// super_admin 对指定 tenant 触发异步重建,立即返回 RebuildJob snapshot。
// 前端轮询 /admin/knowledge/rebuild/status?tenant_id=N 拿进度。
//
// 已有 running 任务时返回 200 + 当前 job,便于前端接力。
func (h *KnowledgeHandler) AdminRebuildVectors(c *gin.Context) {
	tid, err := strconv.ParseInt(c.Query("tenant_id"), 10, 64)
	if err != nil || tid <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "tenant_id required (>0)"})
		return
	}
	job, err := h.Svc.StartRebuild(tid)
	if err != nil && !errors.Is(err, knowledge.ErrRebuildAlreadyRunning) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, job)
}

// AdminRebuildVectorsStatus GET /api/v1/admin/knowledge/rebuild/status?tenant_id=N
//
// 取指定 tenant 最近一次重建任务状态。无任务时 {status: "idle"}。
func (h *KnowledgeHandler) AdminRebuildVectorsStatus(c *gin.Context) {
	tid, err := strconv.ParseInt(c.Query("tenant_id"), 10, 64)
	if err != nil || tid <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "tenant_id required (>0)"})
		return
	}
	job := h.Svc.GetRebuildStatus(tid)
	if job == nil {
		c.JSON(http.StatusOK, gin.H{"status": "idle"})
		return
	}
	c.JSON(http.StatusOK, job)
}

// AdminList GET /api/v1/admin/knowledge?tenant_id=N。
//
// super_admin 看任何 tenant 的列表都要显式传 tenant_id,避免误展示全量。
func (h *KnowledgeHandler) AdminList(c *gin.Context) {
	tid, err := strconv.ParseInt(c.Query("tenant_id"), 10, 64)
	if err != nil || tid <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "tenant_id required (>0)"})
		return
	}
	opts := knowledge.ListOpts{
		TenantID:  tid,
		Keyword:   c.Query("keyword"),
		Status:    c.Query("status"),
		SortBy:    c.Query("sort_by"),
		SortOrder: c.Query("sort_order"),
		Page:      atoiDefault(c.Query("page"), 1),
		PageSize:  atoiDefault(c.Query("page_size"), 20),
	}
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}
