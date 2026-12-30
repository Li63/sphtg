// prompt_agent.go 中心代理的「提示词模板中心」handlers(/api/v1/agent/prompts*,迁移 0160)。
//
// 对齐独立节点代理的模板中心能力(节点上是 node 版 admin-web 的 PromptsView):
//   - 自建模板:可见可编辑可删,存 tenant_id=0 + owner_agent_id=代理id,仅进入
//     该代理名下企业的「模板中心」(PortalMarketplaceList/CopyToTenant 按归属过滤)。
//   - 平台模板:只读浏览元数据;可逐个「拉取」为本代理的副本(AgentPull,对齐节点的
//     「从中心拉取」)——副本正文固定锁定,只供服务端生成使用;名称/类型/行业/
//     描述/上下架归代理自管,其名下企业从模板中心看到并拉取的是代理的这份副本。
//
// 代理身份 = cl.TenantID(代理是 org_type=agent 的组织,客户 orgs.parent_agent_id 指向它)。
package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/prompt"
)

// agentOwnedTemplate 取模板并校验归属:必须是「本代理自建」(tenant_id=0 且 owner_agent_id=me)。
func (h *PromptHandler) agentOwnedTemplate(c *gin.Context) *prompt.Template {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	t, err := h.Svc.Get(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "模板不存在"})
		return nil
	}
	if t.TenantID != 0 || t.OwnerAgentID != cl.TenantID {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权操作该模板"})
		return nil
	}
	return t
}

// AgentList GET /api/v1/agent/prompts — 本代理模板列表:自建 + 从平台拉取的上游副本。
// 自建模板正文可见可编辑;上游副本正文固定屏蔽,与 portal/admin 同口径。
func (h *PromptHandler) AgentList(c *gin.Context) {
	cl := middleware.MustClaims(c)
	zero := int64(0)
	opts := prompt.ListOpts{
		TenantID:     &zero,
		OwnerAgentIn: []int64{cl.TenantID},
		Category:     c.Query("category"),
		Keyword:      c.Query("keyword"),
		Page:         atoiDefault(c.Query("page"), 1),
		PageSize:     atoiDefault(c.Query("page_size"), 20),
	}
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 所有锁定副本统一屏蔽正文与变量定义;正文仍保留在服务端供生成使用。
	for i := range rows {
		maskLockedPrompt(&rows[i])
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// AgentMarketplaceList GET /api/v1/agent/prompts/marketplace — 平台模板只读浏览(元数据)。
// 供代理了解平台模板库、指导客户选用;「拉取」成本代理副本后正文仍保持锁定。
func (h *PromptHandler) AgentMarketplaceList(c *gin.Context) {
	zero := int64(0)
	enabled := int8(1)
	opts := prompt.ListOpts{
		TenantID:     &zero,
		OwnerAgentIn: []int64{0},
		Enabled:      &enabled,
		ExcludeCodes: prompt.InternalPromptCodes(),
		Category:     c.Query("category"),
		Keyword:      c.Query("keyword"),
		Page:         atoiDefault(c.Query("page"), 1),
		PageSize:     atoiDefault(c.Query("page_size"), 20),
	}
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	for i := range rows {
		rows[i].Content = ""
		rows[i].Variables = nil
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// AgentCreate POST /api/v1/agent/prompts — 代理自建模板。
// 归属/形态全部服务端强制,防 body 伪造:tenant_id=0、owner=me、可删可编辑、非上游、无 code。
func (h *PromptHandler) AgentCreate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var t prompt.Template
	if err := c.ShouldBindJSON(&t); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	t.TenantID = 0
	t.OwnerAgentID = cl.TenantID
	t.IsSystem = 0
	t.ContentLocked = 0
	t.ContentEncrypted = 0
	t.SourceSystemID = 0
	t.Code = "" // code 是平台系统模板的稳定标识,代理模板不允许携带(GetByCode 亦按 owner=0 过滤)
	t.CreatedBy = cl.UserID
	if err := h.Svc.Create(&t); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, t)
}

// AgentUpdate PUT /api/v1/agent/prompts/:id — 仅本代理名下模板(自建 + 拉取的上游副本)。
func (h *PromptHandler) AgentUpdate(c *gin.Context) {
	existing := h.agentOwnedTemplate(c)
	if existing == nil {
		return
	}
	var t prompt.Template
	if err := c.ShouldBindJSON(&t); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	t.ID = existing.ID
	// 锁定副本的正文和占位符定义不下发,也不允许经编辑覆盖;元数据仍可编辑(与 portal/admin 同口径)。
	if prompt.IsContentProtected(existing) {
		t.Content = existing.Content
		t.Variables = existing.Variables
	}
	// service.Update 白名单不含 owner_agent_id / content_locked / source_system_id,归属不可被改写。
	if err := h.Svc.Update(&t); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AgentSetEnabled PATCH /api/v1/agent/prompts/:id/enabled — 上下架(下架后客户模板中心不再可见/可拉)。
func (h *PromptHandler) AgentSetEnabled(c *gin.Context) {
	existing := h.agentOwnedTemplate(c)
	if existing == nil {
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SetEnabled(existing.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AgentDelete DELETE /api/v1/agent/prompts/:id — 仅本代理自建模板(软删;客户已拉取的副本不受影响)。
func (h *PromptHandler) AgentDelete(c *gin.Context) {
	existing := h.agentOwnedTemplate(c)
	if existing == nil {
		return
	}
	if err := h.Svc.Delete(existing.ID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AgentPull POST /api/v1/agent/prompts/:id/pull — 把一个平台模板拉取为本代理的锁定副本
// (对齐节点代理的「从中心拉取」,见 prompt.CopyToAgent;正文仅供服务端生成使用)。
// 幂等:已拉取过同源模板则刷新正文/版本而不新建。响应只回元数据。
func (h *PromptHandler) AgentPull(c *gin.Context) {
	if h.Svc.IsCenter() {
		c.JSON(http.StatusGone, gin.H{"error": "平台公共提示词已自动共享给企业,无需拉取"})
		return
	}
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	t, refreshed, err := h.Svc.CopyToAgent(id, cl.TenantID, cl.UserID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	t.Content = ""
	t.Variables = nil
	c.JSON(http.StatusOK, gin.H{"ok": true, "template": t, "refreshed": refreshed})
}

// AgentAIGenerate POST /api/v1/agent/prompts/ai-generate — AI 产出代理自建模板。
// 与超管 AdminAIGenerate 共用「共享模板」prompt(通用、占位符化、不绑定单一企业语料);
// save 时落为代理自建(owner=me,可删可编辑)。
func (h *PromptHandler) AgentAIGenerate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Purpose     string `json:"purpose" binding:"required"`
		Reference   string `json:"reference"`
		Category    string `json:"category"`
		ArticleType string `json:"article_type"`
		Industry    string `json:"industry"`
		Save        bool   `json:"save"`
		Name        string `json:"name"`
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

	// LLM 计费主体:代理没有企业租户语境,与超管入口同口径走平台(tenantID=0,不计费)。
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
		t := &prompt.Template{
			TenantID:     0,
			OwnerAgentID: cl.TenantID,
			Name:         name,
			Category:     req.Category,
			ArticleType:  req.ArticleType,
			Industry:     req.Industry,
			Content:      text,
			Description:  "由 AI 生成,目的:" + req.Purpose,
			IsSystem:     0,
			Enabled:      1,
			CreatedBy:    cl.UserID,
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
