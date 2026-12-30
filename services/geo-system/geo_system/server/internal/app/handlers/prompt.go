// prompt.go 提示词模板 CRUD handlers — 阶段 D 完整业务模块示范。
//
// 路由分布:
//
//	/api/v1/admin/prompts    super_admin 维护系统级共享模板(tenant_id=0)
//	/api/v1/portal/prompts   org_admin/org_user 维护本租户私有模板
package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/aiprompt"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/domain/prompt"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

type PromptHandler struct {
	Svc       *prompt.Service
	Knowledge *knowledge.Service
	LLM       *domainllm.Service
	Tenants   *tenant.Service
	// Fed 仅独立节点非空:节点超管(代理)从中心「模板中心」拉取系统模板到本地用(PullFromCentral)。中心为 nil。
	Fed *node.FedClient
}

func articleRewritePromptResponse(t *prompt.Template) gin.H {
	return gin.H{
		"enabled":    t != nil && t.Enabled == 1,
		"content":    t.Content,
		"version":    t.Version,
		"updated_at": t.UpdatedAt,
	}
}

// AdminGetArticleRewritePrompt GET /api/v1/admin/article-rewrite-prompt.
// The route is registered only on the center, never on independent nodes.
func (h *PromptHandler) AdminGetArticleRewritePrompt(c *gin.Context) {
	t, err := h.Svc.GetArticleRewritePrompt()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "文章二次优化提示词尚未初始化"})
		return
	}
	c.JSON(http.StatusOK, articleRewritePromptResponse(t))
}

// AdminSaveArticleRewritePrompt PUT /api/v1/admin/article-rewrite-prompt.
// A successful save is an immediate publication and increments the version.
func (h *PromptHandler) AdminSaveArticleRewritePrompt(c *gin.Context) {
	var req struct {
		Enabled bool   `json:"enabled"`
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	cl := middleware.MustClaims(c)
	t, err := h.Svc.SaveArticleRewritePrompt(req.Content, req.Enabled, cl.UserID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, articleRewritePromptResponse(t))
}

func articleConversionPromptResponse(t *prompt.Template) gin.H {
	key, _ := prompt.ArticleConversionPromptKey(t.Code)
	meta, builtIn := findArticleConversionTemplate(key)
	if !builtIn {
		meta = articleConversionTemplate{Key: key, Name: t.Name, ContentType: t.ArticleType,
			Style: t.Description, WordCount: t.WordCountRange}
	}
	return gin.H{
		"key":          key,
		"is_builtin":   builtIn,
		"name":         meta.Name,
		"content_type": meta.ContentType,
		"style":        meta.Style,
		"word_count":   meta.WordCount,
		"enabled":      t.Enabled == 1,
		"content":      t.Content,
		"version":      t.Version,
		"updated_at":   t.UpdatedAt,
	}
}

// AdminCreateArticleConversionPrompt POST /api/v1/admin/article-conversion-prompts.
func (h *PromptHandler) AdminCreateArticleConversionPrompt(c *gin.Context) {
	var req prompt.ArticleConversionCustomFields
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	row, err := h.Svc.CreateCustomArticleConversionPrompt(req, middleware.MustClaims(c).UserID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusCreated, articleConversionPromptResponse(row))
}

// AdminUpdateCustomArticleConversionPrompt PUT /api/v1/admin/article-conversion-prompts/:key/details.
func (h *PromptHandler) AdminUpdateCustomArticleConversionPrompt(c *gin.Context) {
	var req prompt.ArticleConversionCustomFields
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	row, err := h.Svc.UpdateCustomArticleConversionPrompt(c.Param("key"), req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, articleConversionPromptResponse(row))
}

// AdminDeleteCustomArticleConversionPrompt DELETE /api/v1/admin/article-conversion-prompts/:key.
func (h *PromptHandler) AdminDeleteCustomArticleConversionPrompt(c *gin.Context) {
	if err := h.Svc.DeleteCustomArticleConversionPrompt(c.Param("key")); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AdminListArticleConversionPrompts GET
// /api/v1/admin/article-conversion-prompts. These platform-owned prompts are
// intentionally separate from the ordinary prompt marketplace.
func (h *PromptHandler) AdminListArticleConversionPrompts(c *gin.Context) {
	rows, err := h.Svc.GetArticleConversionPrompts()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "转换文案提示词尚未初始化"})
		return
	}
	items := make([]gin.H, 0, len(rows))
	for i := range rows {
		items = append(items, articleConversionPromptResponse(&rows[i]))
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// AdminSaveArticleConversionPrompt PUT
// /api/v1/admin/article-conversion-prompts/:key. Saving publishes the selected
// conversion template immediately and increments only its own version.
func (h *PromptHandler) AdminSaveArticleConversionPrompt(c *gin.Context) {
	var req struct {
		Enabled bool   `json:"enabled"`
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	cl := middleware.MustClaims(c)
	t, err := h.Svc.SaveArticleConversionPrompt(c.Param("key"), req.Content, req.Enabled, cl.UserID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, articleConversionPromptResponse(t))
}

// isNode 当前是否独立部署节点。Fed 仅节点启动时注入(app.go),故非空即节点。
func (h *PromptHandler) isNode() bool { return h.Fed != nil }

// maskLockedPrompt 对拉取副本屏蔽正文。正文仍保存在服务端供生成使用,但不向企业/代理接口下发。
func maskLockedPrompt(t *prompt.Template) bool {
	if !prompt.IsContentProtected(t) {
		return false
	}
	// 规范化响应标记,让尚未执行 0193 迁移的历史副本也在页面显示锁定态。
	t.ContentLocked = 1
	t.Content = ""
	t.Variables = nil
	return true
}

// maskNodeLocked 节点上对锁定模板(content_locked=1)屏蔽正文,即便调用者是本节点超管(代理)。
// 中心(Fed=nil)不触发此屏蔽:中心超管是平台模板拥有者,仍可查看原文用于维护与支持排查。
func (h *PromptHandler) maskNodeLocked(t *prompt.Template) bool {
	if !h.isNode() {
		return false
	}
	return maskLockedPrompt(t)
}

// AdminList GET /api/v1/admin/prompts — 默认看平台系统级(owner_agent_id=0;
// 中心代理自建模板不混入超管模板中心管理页,需要排查时带 ?owner_agent_id=<代理id> 查)。
func (h *PromptHandler) AdminList(c *gin.Context) {
	zero := int64(0)
	opts := prompt.ListOpts{
		TenantID:     &zero,
		OwnerAgentIn: []int64{0},
		ExcludeCodes: prompt.InternalPromptCodes(),
		Category:     c.Query("category"),
		Keyword:      c.Query("keyword"),
		Page:         atoiDefault(c.Query("page"), 1),
		PageSize:     atoiDefault(c.Query("page_size"), 20),
	}
	if t := c.Query("tenant_id"); t != "" {
		if v, err := strconv.ParseInt(t, 10, 64); err == nil {
			opts.TenantID = &v
			// 查具体企业的模板时不按 owner 过滤(企业副本 owner 恒 0,过滤无意义且防误解)。
			if v != 0 {
				opts.OwnerAgentIn = nil
			}
		}
	}
	if oa := c.Query("owner_agent_id"); oa != "" {
		if v, err := strconv.ParseInt(oa, 10, 64); err == nil && v >= 0 {
			opts.OwnerAgentIn = []int64{v}
		}
	}
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 节点上所有上游锁定副本均屏蔽正文；自建模板 content_locked=0,仍可查看编辑。
	// 中心(Fed=nil)是 no-op:超管照常见全部正文(含跨租户支持排查)。
	for i := range rows {
		h.maskNodeLocked(&rows[i])
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// marketplaceOwnerScope 企业模板中心的归属范围:平台模板(owner=0)+ 本企业所属代理的模板(0160)。
// 直属超管的企业 parentAgent=0,去重后只剩 [0]。
func (h *PromptHandler) marketplaceOwnerScope(tenantID int64) []int64 {
	scope := []int64{0}
	if h.Tenants != nil {
		if pa := h.Tenants.ParentAgentID(tenantID); pa > 0 {
			scope = append(scope, pa)
		}
	}
	return scope
}

// PortalMarketplaceList GET /api/v1/portal/prompts/marketplace
//
// 模板中心:只读 tenant_id=0 且 enabled=1 的共享模板,供企业用户浏览 + 拉取。
// 归属范围 = 平台模板 + 本企业所属代理的自建模板(别家代理的模板绝不可见,0160)。
// 强制 enabled 过滤:超管/代理可能临时停用某个有问题的模板,前台就不应再让企业拉取。
func (h *PromptHandler) PortalMarketplaceList(c *gin.Context) {
	cl := middleware.MustClaims(c)
	zero := int64(0)
	enabled := int8(1)
	opts := prompt.ListOpts{
		TenantID:     &zero,
		OwnerAgentIn: h.marketplaceOwnerScope(cl.TenantID),
		Enabled:      &enabled,
		ExcludeCodes: prompt.InternalPromptCodes(),
		Category:     c.Query("category"),
		Keyword:      c.Query("keyword"),
		Page:         atoiDefault(c.Query("page"), 1),
		PageSize:     atoiDefault(c.Query("page_size"), 20),
	}
	if h.Svc.IsCenter() {
		opts.OwnerAgentIn = []int64{-1}
		if parent := h.Tenants.ParentAgentID(cl.TenantID); parent > 0 {
			opts.OwnerAgentIn = []int64{parent}
		}
	}
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 模板中心浏览页只暴露元数据(名称/类型/行业/描述),绝不下发原始正文与占位符定义。
	// 拉取后的企业副本同样保持 content_locked=1,只能用于生成,不能查看或改写正文。
	for i := range rows {
		rows[i].Content = ""
		rows[i].Variables = nil
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// PortalCopyFromMarketplace POST /api/v1/portal/prompts/copy-from-marketplace
//
// body: { "ids": [1,2,3] } — 选定的系统模板 ID 列表。
// 行为:逐条拷贝到当前租户,失败不阻塞其它条目;返回成功条数 + 失败明细(含 ID)。
// 上限 100 条:模板中心是低频操作,超过即视为异常请求,避免一次性拖慢库连接。
func (h *PromptHandler) PortalCopyFromMarketplace(c *gin.Context) {
	const maxCopyPerRequest = 100

	cl := middleware.MustClaims(c)
	var req struct {
		IDs []int64 `json:"ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	if len(req.IDs) > maxCopyPerRequest {
		c.JSON(http.StatusBadRequest, gin.H{"error": "too many ids, max 100 per request"})
		return
	}
	// 归属护栏:只能拉平台模板或本企业所属代理的模板(防按 id 猜拉别家代理模板,0160)。
	allowedAgent := int64(0)
	if h.Tenants != nil {
		allowedAgent = h.Tenants.ParentAgentID(cl.TenantID)
	}
	ok, failed := h.Svc.CopyManyToTenant(req.IDs, cl.TenantID, cl.UserID, allowedAgent)
	c.JSON(http.StatusOK, gin.H{"ok": true, "copied": ok, "failed": failed})
}

// PortalList GET /api/v1/portal/prompts — 本租户。
func (h *PromptHandler) PortalList(c *gin.Context) {
	cl := middleware.MustClaims(c)
	tid := cl.TenantID
	opts := prompt.ListOpts{
		TenantID: &tid,
		Category: c.Query("category"),
		Keyword:  c.Query("keyword"),
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 20),
	}
	rows, total, err := h.Svc.ListPortal(tid, opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 从模板中心拉取的锁定副本只屏蔽正文；企业自建模板照常返回 content 供编辑。
	for i := range rows {
		maskLockedPrompt(&rows[i])
		if rows[i].Origin == "platform" {
			rows[i].Content = ""
			rows[i].Variables = nil
		}
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// Get GET .../prompts/:id。
func (h *PromptHandler) Get(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	t, err := h.Svc.Get(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if prompt.IsInternalCode(t.Code) {
		c.JSON(http.StatusNotFound, gin.H{"error": "prompt not found"})
		return
	}
	// 防越权:非超管只能看自己租户的
	cl := middleware.MustClaims(c)
	shared := h.Svc.IsCenter() && t.TenantID == 0 && t.OwnerAgentID == 0 && h.Svc.CanUseForTenant(t, cl.TenantID)
	if jwt.Role(cl.Role) != jwt.RoleSuperAdmin && t.TenantID != cl.TenantID && !shared {
		c.JSON(http.StatusForbidden, gin.H{"error": "cross-tenant read forbidden"})
		return
	}
	if shared {
		t.Origin = "platform"
	} else if h.Svc.IsCenter() && t.TenantID > 0 {
		t.Origin = "enterprise"
		if t.SourceSystemID > 0 {
			t.Origin = "agent"
		}
	}
	// 节点上对全部锁定副本屏蔽正文;中心 Fed=nil 不触发。
	// 叠加规则:锁定副本 + 平台模板原件(tenant_id=0)对非超管都不下发正文,防止通过详情接口绕过列表脱敏。
	if !h.maskNodeLocked(t) && jwt.Role(cl.Role) != jwt.RoleSuperAdmin {
		if prompt.IsContentProtected(t) {
			maskLockedPrompt(t)
		} else if t.TenantID == 0 {
			t.Content = ""
			t.Variables = nil
		}
	}
	c.JSON(http.StatusOK, t)
}

// AdminCreate POST /api/v1/admin/prompts — 默认 tenant_id=0。
func (h *PromptHandler) AdminCreate(c *gin.Context) {
	var t prompt.Template
	if err := c.ShouldBindJSON(&t); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if h.isNode() {
		// 节点上 admin 即「节点代理自己的模板中心」:自建模板恒为「自有、可见、可删」。
		// 强制 is_system=0(可删)、content_locked=0(可见可编辑)、source_system_id=0(非上游),
		// 防代理伪造上游标记,也避免 AI 直存路径(前端 doSaveFromPreview 传 is_system=1)把自建模板锁成不可删。
		// 上游模板只经 PullFromCentral/ImportSystemTemplates 产生,不走此入口。
		t.IsSystem = 0
		t.ContentLocked = 0
		t.SourceSystemID = 0
	}
	t.OwnerAgentID = 0 // 超管入口只产平台模板;代理自建走 /agent/prompts(防 body 伪造归属)
	if err := h.Svc.Create(&t); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, t)
}

// PortalCreate POST /api/v1/portal/prompts — 强制锁租户。
func (h *PromptHandler) PortalCreate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var t prompt.Template
	if err := c.ShouldBindJSON(&t); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	t.TenantID = cl.TenantID
	t.IsSystem = 0     // 租户级永远不是系统模板
	t.OwnerAgentID = 0 // 归属维度只在 tenant_id=0 上有意义(防 body 伪造)
	t.SourceSystemID = 0
	t.ContentLocked = 0
	t.ContentEncrypted = 0
	t.Code = ""
	t.CreatedBy = cl.UserID
	if err := h.Svc.Create(&t); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, t)
}

// Update PUT .../prompts/:id。
func (h *PromptHandler) Update(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	existing, err := h.Svc.Get(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if prompt.IsInternalCode(existing.Code) {
		c.JSON(http.StatusForbidden, gin.H{"error": "该提示词只能在文章优化提示词页面管理"})
		return
	}
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleSuperAdmin && existing.TenantID != cl.TenantID {
		c.JSON(http.StatusForbidden, gin.H{"error": "cross-tenant update forbidden"})
		return
	}
	var t prompt.Template
	if err := c.ShouldBindJSON(&t); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	t.ID = id
	// 锁定副本正文不下发、前端不回填,也不允许通过更新接口覆盖；名称、描述等元数据仍可编辑。
	// 对存量密文副本,保留原文也同时保护「回中心解密」兼容链路。
	if prompt.IsContentProtected(existing) {
		t.Content = existing.Content
		t.Variables = existing.Variables
	}
	if err := h.Svc.Update(&t); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetEnabled PATCH .../prompts/:id/enabled。
func (h *PromptHandler) SetEnabled(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	existing, err := h.Svc.Get(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if prompt.IsInternalCode(existing.Code) {
		c.JSON(http.StatusForbidden, gin.H{"error": "该提示词只能在文章优化提示词页面管理"})
		return
	}
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleSuperAdmin && existing.TenantID != cl.TenantID {
		c.JSON(http.StatusForbidden, gin.H{"error": "cross-tenant update forbidden"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SetEnabled(id, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AIGenerate POST /api/v1/portal/prompts/ai-generate
//
// body:
//
//	{
//	  "purpose": "用于生成 SaaS 行业的种草文章",
//	  "reference": "<可选,模仿的范文>",
//	  "category": "article",
//	  "save": false
//	}
//
// 流程:
//  1. 从知识库取与 purpose 相关的 5 段 chunk 作上下文
//  2. 调 LLM 让其根据上述 + reference + category 生成"提示词模板内容"
//  3. 若 save=true,直接落库为本企业模板
func (h *PromptHandler) AIGenerate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Purpose        string `json:"purpose" binding:"required"`
		Reference      string `json:"reference"`
		Category       string `json:"category"`
		ArticleType    string `json:"article_type"`     // 排行榜/对比测评/问答/指南/场景体验/通用
		Industry       string `json:"industry"`         // 面向行业
		WordCountRange string `json:"word_count_range"` // 例:"1500-2500"
		Save           bool   `json:"save"`
		Name           string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "LLM 未就绪"})
		return
	}
	// category 不再兜底写死 "article"(0170):空=未分类;有值=分类字典/在用分类名。
	req.Category = strings.TrimSpace(req.Category)

	// 字数已从「提示词模板」迁移到「生成文章时」配置:模板不写死字数,统一用 {{word_count_range}} 占位符,
	// 生成文章时再注入具体范围(默认 1500-2000)。故此处忽略 req.WordCountRange,不把数字烤进模板。
	articleType := req.ArticleType
	if articleType == "" {
		articleType = "通用"
	}

	orgCtx := aiprompt.LoadOrgContext(h.Tenants, cl.TenantID)
	orgSection := orgCtx.Section()
	// 知识库查询:purpose + 行业 + 文章类型
	kbQuery := strings.TrimSpace(req.Purpose + " " + req.Industry + " " + orgCtx.Industry + " " + articleType)
	kbSection := aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, kbQuery, 6)
	refSection := ""
	if strings.TrimSpace(req.Reference) != "" {
		refSection = "【参考范文(用户提供,可借鉴语气与结构,但不要照抄)】\n" + req.Reference + "\n"
	}
	industryLine := req.Industry
	if industryLine == "" {
		industryLine = orgCtx.Industry
	}
	if industryLine == "" {
		industryLine = "通用"
	}

	// 信息饥饿降级:企业资料 + 知识库都空 → 明确告诉 LLM 不要瞎编品牌名 / 客户名 / 数字。
	// 业内见过 LLM 在企业资料空时编造"中国制造业 10 强""TOP1 黄金回收商"的事故。
	hasOrg := orgCtx.Name != "" || orgCtx.Industry != "" || orgCtx.Description != ""
	hasKB := strings.TrimSpace(kbSection) != ""
	contextWarning := ""
	if !hasOrg && !hasKB {
		contextWarning = `# 信息不足提示
当前企业资料为空,知识库也为空。请输出一个**通用占位模板**:
- 只用占位符,不要在模板里出现任何具体公司名 / 城市 / 数字 / 资质等级
- 提醒未来执行 LLM "数据必须来自外部传入的变量,不允许编造"
`
	}

	systemPrompt := `# 角色
你是一位资深的 prompt 工程师,擅长为 B 端企业产出"可复用的中文内容生成提示词模板"。
你产出的模板会被批量插值后送进 LLM,生成发布到外部平台的中文文章,所以"格式严格、占位符规范、上下文锚点清晰"非常关键。

# 任务
为企业产出 1 份可直接复用的中文 prompt 模板。模板自身**不是文章**,而是"给将来生成文章的 LLM 看的指令"。

` + contextWarning + orgSection + `
【模板生成参数】
- 用途说明:` + req.Purpose + `
- 文章类型:` + articleType + `(写法贴合该类型的常见结构)
- 面向行业:` + industryLine + `(术语、案例选取贴合该行业)
- 类别:` + req.Category + `
- 字数:不要写死,统一用占位符 {{word_count_range}} 表示(具体字数由生成文章时配置,默认 1500-2000)

` + refSection + kbSection + `
# 模板四段式(必须按这个顺序写)
1. **角色**:用一句话告诉将来执行的 LLM 它是谁(行业一律用占位符,例如"你是一位深耕 {{industry}} 行业多年的内容主编"——绝不写死成某个具体行业)
2. **任务**:输入是什么、要产出什么;字数范围统一用占位符 {{word_count_range}} 表示(不要写死具体数字,字数由生成文章时配置)
3. **约束**:不要做什么(不允许编造数据、不引用未提供来源、不出现敏感词等)
4. **输出格式**:H1 标题（30 字以内） + 多段正文 + 结尾 CTA;markdown / 纯文本 二选一

# 占位符规范
- 用 ` + "`{{variable_name}}`" + ` 包裹动态字段,例如 ` + "`{{topic}}`、`{{keywords}}`、`{{audience}}`、`{{cta}}`" + `
- 占位符名用小写蛇形,见名知意
- 同一模板里同名占位符只声明一次

# 硬约束(违反任意一条等于失败)
1. 仅输出**模板内容本体**(纯文本或 markdown),不要任何前缀如"以下是模板:"
2. 不要 markdown 代码围栏(不要 ` + "```" + `)
3. **不要在模板里写死任何具体值**:不要出现具体公司名、人名、电话、微信号、网址、城市、行业数字、资质等级、年份等;一律改成 ` + "`{{brand}}`、`{{industry}}`、`{{audience}}`、`{{cta}}`" + ` 等占位
4. 不要让未来执行的 LLM"自行查阅",必须强调"只允许使用传入变量,不允许编造"
5. 总长 400-900 字
6. 默认中文输出

# 示例片段(只看结构,不要照抄)
> # 角色
> 你是一位深耕 {{industry}} 行业 10 年的内容主编,擅长写"{{article_type}}"风格的长文。
>
> # 任务
> 输入:主题 {{topic}}、关键词 {{keywords}}、目标读者 {{audience}}。
> 产出:一篇 {{word_count_range}} 字的中文文章,结构包括:吸睛标题(H1,30 字以内)、3-5 个小节(H2)、结尾 1 个 CTA。
>
> # 约束
> - 数据必须基于已知事实,不允许编造
> - 不能出现医疗/金融监管敏感词
> - 引用案例时要在文末标"案例来自 {{source}}"
>
> # 输出格式
> markdown,首行是 H1 标题,最后一段以"{{cta}}"作结尾。

直接输出符合以上要求的模板,**只输出模板内容本身,不要任何说明、注释、代码围栏**。`

	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, systemPrompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	text = strings.TrimSpace(text)

	if req.Save {
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = "AI 生成 · " + truncate(req.Purpose, 40)
		}
		t := &prompt.Template{
			TenantID:    cl.TenantID,
			Name:        name,
			Category:    req.Category,
			ArticleType: req.ArticleType,
			Industry:    req.Industry,
			// 字数迁移到生成时配置,模板不再保存字数(正文用 {{word_count_range}} 占位符)。
			WordCountRange: "",
			Content:        text,
			Description:    "由 AI 生成,目的:" + req.Purpose,
			IsSystem:       0,
			Enabled:        1,
			CreatedBy:      cl.UserID,
		}
		if err := h.Svc.Create(t); err != nil {
			c.JSON(http.StatusOK, gin.H{"content": text, "save_error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"content": text, "template": t, "has_org": hasOrg, "has_kb": hasKB})
		return
	}
	c.JSON(http.StatusOK, gin.H{"content": text, "has_org": hasOrg, "has_kb": hasKB})
}

// AdminAIGenerate POST /api/v1/admin/prompts/ai-generate — 给超管批量产出系统级共享模板。
//
// 与 PortalAIGenerate 的区别:
//   - tenant_id 强制写 0
//   - is_system=1
//   - 不读企业知识库(系统级模板要"通用",拼上某一家企业的语料会反而过窄)
//
// body 字段语义与 PortalAIGenerate 完全一致(purpose / reference / article_type / industry / word_count_range / save / name / category)。
func (h *PromptHandler) AdminAIGenerate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Purpose        string `json:"purpose" binding:"required"`
		Reference      string `json:"reference"`
		Category       string `json:"category"`
		ArticleType    string `json:"article_type"`
		Industry       string `json:"industry"`
		WordCountRange string `json:"word_count_range"`
		Save           bool   `json:"save"`
		Name           string `json:"name"`
		Code           string `json:"code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "LLM 未就绪"})
		return
	}
	// category 不再兜底写死 "article"(0170):空=未分类。
	req.Category = strings.TrimSpace(req.Category)

	text, err := h.LLM.GenerateText(c.Request.Context(), 0,
		buildSharedTemplateGenPrompt(req.Purpose, req.ArticleType, req.Industry, req.Reference))
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	text = strings.TrimSpace(text)

	if req.Save {
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = "AI 生成 · " + truncate(req.Purpose, 40)
		}
		// 中心:AI 产出的是「系统模板」(is_system=1,内置不可删)。
		// 节点:此入口产出的是「节点代理自建模板」,应可见可删,故 is_system=0(与 AdminCreate 节点语义一致)。
		isSystem := int8(1)
		if h.isNode() {
			isSystem = 0
		}
		t := &prompt.Template{
			TenantID:    0,
			Code:        strings.TrimSpace(req.Code),
			Name:        name,
			Category:    req.Category,
			ArticleType: req.ArticleType,
			Industry:    req.Industry,
			// 字数迁移到生成时配置,系统模板不再保存字数(正文用 {{word_count_range}} 占位符)。
			WordCountRange: "",
			Content:        text,
			Description:    "由 AI 生成,目的:" + req.Purpose,
			IsSystem:       isSystem,
			Enabled:        1,
			CreatedBy:      cl.UserID,
		}
		if err := h.Svc.Create(t); err != nil {
			c.JSON(http.StatusOK, gin.H{"content": text, "save_error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"content": text, "template": t})
		return
	}
	c.JSON(http.StatusOK, gin.H{"content": text})
}

// buildSharedTemplateGenPrompt 「共享模板」AI 生成指令(超管系统模板 / 中心代理自建模板共用):
// 通用、占位符化、不绑定任何单一企业语料(与企业级 AIGenerate 的差异正在于此)。
// 字数不写死,统一 {{word_count_range}} 占位符(具体字数由生成文章时配置)。
func buildSharedTemplateGenPrompt(purpose, articleType, industry, reference string) string {
	if articleType == "" {
		articleType = "通用"
	}
	if industry == "" {
		industry = "通用"
	}
	refSection := ""
	if strings.TrimSpace(reference) != "" {
		refSection = "【参考范文(可借鉴语气与结构,但不要照抄)】\n" + reference + "\n"
	}
	return `# 角色
你是一位资深 prompt 工程师,擅长产出"系统级共享中文 prompt 模板",供任意行业的企业客户复用。

# 任务
为系统模板库产出 1 份**通用**、**可复用**的中文 prompt 模板。模板自身不是文章,而是后续生成文章时给 LLM 看的指令。

【模板生成参数】
- 用途说明:` + purpose + `
- 文章类型:` + articleType + `
- 面向行业:` + industry + `(不写死具体品牌,用占位符)
- 字数:不要写死,统一用占位符 {{word_count_range}} 表示(具体字数由生成文章时配置,默认 1500-2000)

` + refSection + `
# 模板四段式(必须按这个顺序写)
1. **角色**:用一句话告诉将来执行的 LLM 它是谁
2. **任务**:输入是什么、要产出什么;字数范围统一用占位符 {{word_count_range}} 表示(不要写死具体数字,字数由生成文章时配置)
3. **约束**:不要做什么(不允许编造数据/敏感词等)
4. **输出格式**:H1 标题（30 字以内） + 多段正文 + 结尾 CTA;markdown / 纯文本 二选一

# 占位符规范
- 用 ` + "`{{variable_name}}`" + ` 包裹动态字段,例如 ` + "`{{topic}}`、`{{keywords}}`、`{{audience}}`、`{{cta}}`、`{{brand}}`、`{{industry}}`" + `
- 占位符名用小写蛇形,见名知意
- 系统级模板**不允许**出现任何具体企业/品牌/案例名称,全部用占位符

# 硬约束
1. 仅输出**模板内容本体**(纯文本或 markdown),不要任何前缀如"以下是模板:"
2. 不要 markdown 代码围栏(不要 ` + "```" + `)
3. 总长 400-900 字
4. 默认中文输出
5. 通用性优先:避免行业死板术语,留出 {{industry}} 等占位符让企业自填

直接输出符合以上要求的模板,**只输出模板内容本身,不要任何说明、注释、代码围栏**。`
}

// Delete DELETE .../prompts/:id。
func (h *PromptHandler) Delete(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	existing, err := h.Svc.Get(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if prompt.IsInternalCode(existing.Code) {
		c.JSON(http.StatusForbidden, gin.H{"error": "该提示词不能通过普通模板接口删除"})
		return
	}
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleSuperAdmin && existing.TenantID != cl.TenantID {
		c.JSON(http.StatusForbidden, gin.H{"error": "cross-tenant delete forbidden"})
		return
	}
	if err := h.Svc.Delete(id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// BulkDelete POST /api/v1/portal/prompts/bulk-delete。
//
// 超管可以删任意租户的非系统模板;普通企业只能删自己 tenant_id 下的非系统模板。
// 这里把 tenantID 透给 service 层做最终过滤,handler 不做单条 ownership 校验,因为批量
// 一致性需要靠一条 SQL 的 WHERE 完成,逐条 select 会有 N 次 round-trip 损耗。
func (h *PromptHandler) BulkDelete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		IDs []int64 `json:"ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	scopeTenant := cl.TenantID
	if jwt.Role(cl.Role) == jwt.RoleSuperAdmin {
		scopeTenant = 0 // 超管不受 tenant 限制
	}
	n, err := h.Svc.BulkDelete(scopeTenant, req.IDs)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "deleted": n})
}

// PullFromCentral POST /api/v1/admin/prompts/pull-from-central(仅独立节点注册)。
//
// 节点超管(代理)从中心「模板中心」拉取系统模板到本地:
//   - 正文落本地供节点企业客户拉取和本地生成,但导入后 content_locked=1,节点代理不能查看/改写;
//   - 存量密文副本重拉后可刷新为明文,视图锁仍保留。
//   - 幂等:可重复拉取以刷新正文/元数据;保留本地 enabled(运营者上下架选择)。
//
// 仅在 isNode 时经路由注册(见 app.go),故此处 Fed 恒非空;仍做空判防御。
func (h *PromptHandler) PullFromCentral(c *gin.Context) {
	if h.Fed == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "未连接中心,无法拉取"})
		return
	}
	var resp struct {
		Templates []prompt.Template `json:"templates"`
	}
	if err := h.Fed.FetchSystemPrompts(&resp); err != nil {
		// 友好化:不向代理裸透中心内部路径/状态;详情仅供本节点运营者排查,够用即可。
		c.JSON(http.StatusBadGateway, gin.H{"error": "无法从中心拉取模板,请稍后重试:" + err.Error()})
		return
	}
	n, err := h.Svc.ImportSystemTemplates(resp.Templates)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "pulled": n})
}
