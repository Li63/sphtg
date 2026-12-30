// site.go 企业 AI 官网 portal handlers(M1 骨架)。
//
// 路由(在 app.go 装配):
//
//	GET    /api/v1/portal/sites                      列表
//	POST   /api/v1/portal/sites                      新建(M4 接 AI 一键生成)
//	GET    /api/v1/portal/sites/:id                  单查
//	PUT    /api/v1/portal/sites/:id                  更新
//	DELETE /api/v1/portal/sites/:id                  软删
//	GET    /api/v1/portal/sites/:id/pages            列出页面
//	POST   /api/v1/portal/sites/:id/pages            新建页面
//	PUT    /api/v1/portal/sites/:id/pages/:page_id   更新页面(M7 编辑器保存)
//	DELETE /api/v1/portal/sites/:id/pages/:page_id   软删页面
//	GET    /api/v1/portal/themes                     主题池(系统级 + 本租户)
//	GET    /api/v1/portal/sites/:id/collections      文章集合列表
//	POST   /api/v1/portal/sites/:id/collections      新建集合
//	PUT    /api/v1/portal/collections/:cid           更新集合
//	DELETE /api/v1/portal/collections/:cid           删除集合
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/aiprompt"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/site"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	renderengine "github.com/yuanxujie/geo-system/internal/render/site"
)

// SiteHandler 持有 site 域服务依赖。
type SiteHandler struct {
	Svc      *site.Service
	Tenants  *tenant.Service
	LLM      *domainllm.Service
	Engine   *renderengine.Engine
	Renderer SitePreviewRenderer // 复用 SiteRenderHandler 同款 RouteBase / Theme / Org 解析
}

// SitePreviewRenderer 抽象出预览渲染所需能力,避免 handler 互相引用。
// SiteRenderHandler 实现此接口(在 siterender.go 里加 RenderPreview 方法)。
type SitePreviewRenderer interface {
	RenderPreview(ctx context.Context, st *site.Site, virtualPage *site.Page, eng *renderengine.Engine) (string, error)
}

// ─── Site CRUD ─────────────────────────────────────────────────────────────

// List GET /api/v1/portal/sites
func (h *SiteHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	opts := site.SiteListOpts{
		TenantID: cl.TenantID,
		Status:   c.Query("status"),
		Keyword:  c.Query("keyword"),
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 20),
	}
	rows, total, err := h.Svc.ListSites(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// Get GET /api/v1/portal/sites/:id
func (h *SiteHandler) Get(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	st, err := h.Svc.GetSite(cl.TenantID, id)
	if err != nil {
		if site.IsErrNotFound(err) {
			c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, st)
}

// Create POST /api/v1/portal/sites
//
// 占位实现:接收 name/slug/template_code/theme_id 等最小字段。
// M4 把 "AI 一键生成站点" 接到此入口。
func (h *SiteHandler) Create(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		// slug 可空:留空则由 CreateSite 自动生成「全局唯一」访问路径(企业零感知,不再手填)。
		Slug         string          `json:"slug"`
		Name         string          `json:"name" binding:"required"`
		TemplateCode string          `json:"template_code"`
		ThemeID      int64           `json:"theme_id"`
		Settings     json.RawMessage `json:"settings"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	st := &site.Site{
		TenantID:     cl.TenantID,
		Slug:         req.Slug,
		Name:         req.Name,
		TemplateCode: req.TemplateCode,
		ThemeID:      req.ThemeID,
		Settings:     req.Settings,
		CreatedBy:    cl.UserID,
	}
	if err := h.Svc.CreateSite(st); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, st)
}

// Update PUT /api/v1/portal/sites/:id
func (h *SiteHandler) Update(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req map[string]any
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.UpdateSite(cl.TenantID, id, req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PatchSettings PATCH /api/v1/portal/sites/:id/settings
//
// body: {"style_preset": "tech_blue", "article_layout": "wide", ...} 任意子集
//
// 现有 Site.Settings 是 JSON 字段,常会存多个 key(style_preset / article_layout / 等)。
// 这里"读出来 → merge → 写回",避免前端覆盖整个 settings 时丢掉其他 key。
//
// 已知 key 白名单(只接受这些,挡掉前端意外塞进来的字段):
//   - style_preset:    站点级风格(tech_blue / business_gray / minimal / warm / illustration)
//   - article_layout:  文章页布局(narrow / wide / sidebar_right / magazine / card_stack)
//   - article_style_override: 文章页风格覆盖(同 style_preset 取值或空)
func (h *SiteHandler) PatchSettings(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var patch map[string]any
	if err := c.ShouldBindJSON(&patch); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	allowed := map[string]bool{
		"style_preset":           true,
		"article_layout":         true,
		"article_style_override": true,
	}
	cleaned := make(map[string]any, len(patch))
	for k, v := range patch {
		if !allowed[k] {
			continue
		}
		// 进一步限制:长度上限 32 char(挡超长/注入);取值合法性不在此强校验 ——
		// 未知的 style_preset / article_layout 在渲染端会回落默认(见 tokens.go ApplyStylePreset 的 noop 兜底),不会破坏页面。
		if s, ok := v.(string); ok {
			if len(s) > 32 {
				continue
			}
			cleaned[k] = s
		} else if v == nil {
			// 显式 null = 清掉该 key(允许"恢复默认")
			cleaned[k] = ""
		}
	}
	if len(cleaned) == 0 {
		c.JSON(http.StatusOK, gin.H{"ok": true, "applied": 0})
		return
	}
	st, err := h.Svc.GetSite(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}
	// merge:读旧 settings → 合并 cleaned → 序列化写回
	current := map[string]any{}
	if len(st.Settings) > 0 {
		_ = json.Unmarshal(st.Settings, &current)
	}
	for k, v := range cleaned {
		if s, ok := v.(string); ok && s == "" {
			delete(current, k)
		} else {
			current[k] = v
		}
	}
	merged, _ := json.Marshal(current)
	if err := h.Svc.UpdateSite(cl.TenantID, id, map[string]any{"settings": json.RawMessage(merged)}); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "applied": len(cleaned), "settings": current})
}

// Publish POST /api/v1/portal/sites/:id/publish
//
// body(可选): {"note":"本次发布说明"}
//
// 比 PUT /sites/:id 安全:不让前端塞 published_at 字符串(MySQL TIMESTAMP 不收 ISO 8601)。
func (h *SiteHandler) Publish(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Note string `json:"note"`
	}
	_ = c.ShouldBindJSON(&req)
	st, err := h.Svc.PublishSite(cl.TenantID, id, cl.UserID, req.Note)
	if err != nil {
		if site.IsErrNotFound(err) {
			c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "site": st})
}

// Unpublish POST /api/v1/portal/sites/:id/unpublish
//
// body(可选): {"status":"draft" | "suspended"} (默认 draft)
func (h *SiteHandler) Unpublish(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Status string `json:"status"`
	}
	_ = c.ShouldBindJSON(&req)
	if req.Status == "" {
		req.Status = site.StatusDraft
	}
	if err := h.Svc.SuspendSite(cl.TenantID, id, req.Status); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Delete DELETE /api/v1/portal/sites/:id
func (h *SiteHandler) Delete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.DeleteSite(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ─── Theme(只读列表) ──────────────────────────────────────────────────────

// ListThemes GET /api/v1/portal/themes
func (h *SiteHandler) ListThemes(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Svc.ListThemesForTenant(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// ─── Pages CRUD ────────────────────────────────────────────────────────────

// 占位:辅助函数 — 校验该 site 属于当前租户,防止 site_id 越权。
func (h *SiteHandler) ensureSiteBelongsTenant(c *gin.Context, siteID int64) (*site.Site, bool) {
	cl := middleware.MustClaims(c)
	st, err := h.Svc.GetSite(cl.TenantID, siteID)
	if err != nil {
		if site.IsErrNotFound(err) {
			c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return nil, false
	}
	return st, true
}

// ListPages GET /api/v1/portal/sites/:id/pages
func (h *SiteHandler) ListPages(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if _, ok := h.ensureSiteBelongsTenant(c, id); !ok {
		return
	}
	rows, err := h.Svc.ListPages(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// GetPage GET /api/v1/portal/sites/:id/pages/:page_id
func (h *SiteHandler) GetPage(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if _, ok := h.ensureSiteBelongsTenant(c, id); !ok {
		return
	}
	pageID, _ := strconv.ParseInt(c.Param("page_id"), 10, 64)
	p, err := h.Svc.GetPage(id, pageID)
	if err != nil {
		if site.IsErrNotFound(err) {
			c.JSON(http.StatusNotFound, gin.H{"error": "page not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, p)
}

// CreatePage POST /api/v1/portal/sites/:id/pages
func (h *SiteHandler) CreatePage(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if _, ok := h.ensureSiteBelongsTenant(c, id); !ok {
		return
	}
	var req struct {
		Path         string          `json:"path" binding:"required"`
		Name         string          `json:"name" binding:"required"`
		TemplateCode string          `json:"template_code"`
		Layout       json.RawMessage `json:"layout"`
		SortOrder    int             `json:"sort_order"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	p := &site.Page{
		SiteID:       id,
		Path:         req.Path,
		Name:         req.Name,
		TemplateCode: req.TemplateCode,
		Layout:       req.Layout,
		SortOrder:    req.SortOrder,
	}
	if err := h.Svc.CreatePage(p); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, p)
}

// UpdatePage PUT /api/v1/portal/sites/:id/pages/:page_id
func (h *SiteHandler) UpdatePage(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if _, ok := h.ensureSiteBelongsTenant(c, id); !ok {
		return
	}
	pageID, _ := strconv.ParseInt(c.Param("page_id"), 10, 64)
	var req map[string]any
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.UpdatePage(id, pageID, req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// DeletePage DELETE /api/v1/portal/sites/:id/pages/:page_id
func (h *SiteHandler) DeletePage(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if _, ok := h.ensureSiteBelongsTenant(c, id); !ok {
		return
	}
	pageID, _ := strconv.ParseInt(c.Param("page_id"), 10, 64)
	if err := h.Svc.DeletePage(id, pageID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ─── ArticleCollection CRUD ────────────────────────────────────────────────

// ListCollections GET /api/v1/portal/sites/:id/collections
func (h *SiteHandler) ListCollections(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if _, ok := h.ensureSiteBelongsTenant(c, id); !ok {
		return
	}
	rows, err := h.Svc.ListCollections(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// CreateCollection POST /api/v1/portal/sites/:id/collections
func (h *SiteHandler) CreateCollection(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if _, ok := h.ensureSiteBelongsTenant(c, id); !ok {
		return
	}
	var req struct {
		Name        string          `json:"name" binding:"required"`
		Description string          `json:"description"`
		Filter      json.RawMessage `json:"filter"`
		ManualIDs   json.RawMessage `json:"manual_ids"`
		Sort        string          `json:"sort"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	cc := &site.ArticleCollection{
		TenantID:    cl.TenantID,
		SiteID:      id,
		Name:        req.Name,
		Description: req.Description,
		Filter:      req.Filter,
		ManualIDs:   req.ManualIDs,
		Sort:        req.Sort,
	}
	if err := h.Svc.CreateCollection(cc); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, cc)
}

// UpdateCollection PUT /api/v1/portal/collections/:cid
func (h *SiteHandler) UpdateCollection(c *gin.Context) {
	cl := middleware.MustClaims(c)
	cid, _ := strconv.ParseInt(c.Param("cid"), 10, 64)
	var req map[string]any
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.UpdateCollection(cl.TenantID, cid, req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// DeleteCollection DELETE /api/v1/portal/collections/:cid
func (h *SiteHandler) DeleteCollection(c *gin.Context) {
	cl := middleware.MustClaims(c)
	cid, _ := strconv.ParseInt(c.Param("cid"), 10, 64)
	if err := h.Svc.DeleteCollection(cl.TenantID, cid); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ─── AI 一键生成站点 ───────────────────────────────────────────────────────

// AIGenerate POST /api/v1/portal/sites/ai-generate
//
// body:
//
//	{
//	  "hint":          "可空,补充业务线索",
//	  "template_code": "可空,显式指定模板;为空由 LLM 自选",
//	  "name":          "可空,站点名称",
//	  "slug":          "可空,自动生成",
//	  "goal_id":       0
//	}
//
// 流程:
//  1. 加载企业资料
//  2. 若 template_code 为空 → LLM 在 12 套模板里选最贴近的
//  3. 调 ForkFromTemplate 创建 site + pages
//  4. 返回创建好的 site
//
// 失败兜底:LLM 选错或不可用时 default 用 "general" 模板。
func (h *SiteHandler) AIGenerate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Hint         string `json:"hint"`
		TemplateCode string `json:"template_code"`
		Name         string `json:"name"`
		Slug         string `json:"slug"`
		GoalID       int64  `json:"goal_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// 1. 加载企业资料(用于 brand_name + LLM 选模板的语境)
	var org *tenant.Organization
	if h.Tenants != nil {
		if o, err := h.Tenants.Get(cl.TenantID); err == nil {
			org = o
		}
	}

	// 2. 选模板
	tmplCode := strings.TrimSpace(req.TemplateCode)
	if tmplCode == "" {
		tmplCode = h.pickTemplateByAI(c, org, req.Hint)
	}
	// 校验:必须是已知 12 套之一
	if _, ok := site.SystemTemplates()[tmplCode]; !ok {
		tmplCode = "general"
	}

	// 3. brand 名兜底
	brand := req.Name
	if brand == "" && org != nil {
		brand = org.DisplayName
		if brand == "" {
			brand = org.Name
		}
	}

	// 4. fork
	st, err := h.Svc.ForkFromTemplate(site.ForkOptions{
		TenantID:     cl.TenantID,
		UserID:       cl.UserID,
		TemplateCode: tmplCode,
		Slug:         req.Slug,
		Name:         req.Name,
		BrandName:    brand,
		GoalID:       req.GoalID,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "template_code": tmplCode})
		return
	}
	c.JSON(http.StatusOK, gin.H{"site": st, "template_code": tmplCode})
}

// pickTemplateByAI 让 LLM 在 12 套模板里选一个最贴企业的。失败 / 异常 → general 兜底。
//
// 注:即使 AI 选了某个模板,fork 后用户进编辑器还能切 hero variant、加任何新区块
// (含 menu_showcase / case_gallery / team_grid / process_steps / product_grid 等)。
func (h *SiteHandler) pickTemplateByAI(c *gin.Context, org *tenant.Organization, hint string) string {
	if h.LLM == nil {
		return "general"
	}
	orgCtx := aiprompt.OrgContext{}
	tenantID := int64(0)
	if org != nil {
		orgCtx = aiprompt.OrgContext{
			Name: org.Name, Industry: org.Industry, Description: org.Description,
		}
		tenantID = org.ID
	}
	prompt := `# 角色
你是企业建站顾问。我们有 12 套现成站点模板,每套都已经按行业精心编排了区块组合
(餐饮用菜单展示、医美用案例画廊+医师团队+流程步骤、电商用商品网格、律所/咨询/医疗/金融用团队栅格等)。
请基于"企业资料 + 业务线索"选最贴的一个。

# 12 套模板适用场景
- saas:           B2B SaaS / 软件 / 科技服务
- manufacturing:  制造业 / 工业 / 实体生产
- training:       教育培训 / 内训 / 考试机构
- restaurant:     餐饮 / 茶饮 / 烘焙(自带菜单展示区块)
- lawfirm:        律所 / 法律顾问(自带律师团队区块)
- consulting:     战略咨询 / 管理咨询 / 行业研究(自带顾问团队)
- ecommerce:      品牌官网型电商 / 零售(自带商品网格)
- beauty:         医美 / 美容 / SPA(自带案例画廊 + 医师团队 + 流程步骤)
- healthcare:     诊所 / 体检 / 健康管理(自带科室 + 专家团队)
- logistics:      物流 / 仓储 / 快递 / 供应链
- finance:        财富管理 / 私募 / 投资顾问(自带投顾团队)
- general:        通用骨架,业态不明确时用

# 选模板规则
1. 优先按企业行业精确命中(如做医美的企业一定选 beauty,做菜的选 restaurant)
2. 行业不明确或跨行业 → general
3. 一定不要为了"看起来高级"乱选(比如做茶饮选 finance 显然错)

` + orgCtx.Section() + aiprompt.HintLine(hint) + `

# 硬约束
**只输出模板 code 一个英文小写词**(必须是上述 12 个之一)。
不要解释、不要引号、不要其他字符。`
	text, err := h.LLM.GenerateText(c.Request.Context(), tenantID, prompt)
	if err != nil {
		return "general"
	}
	code := strings.ToLower(strings.TrimSpace(text))
	code = strings.Trim(code, "`\"' \t\r\n")
	if _, ok := site.SystemTemplates()[code]; !ok {
		return "general"
	}
	return code
}

// PreviewPage POST /api/v1/portal/sites/:id/preview-page
//
// 编辑器用:接受前端正在编辑的 layout(未保存),直接 render 出 HTML 返回。
// 不写数据库 — 用户改完仍需点保存才入库,但预览能立刻看到效果。
//
// body:
//
//	{
//	  "path":   "/about" (可空,默认首页),
//	  "layout": [{"type":"hero","props":{...},"variant":"..."}],
//	  "seo_title": "可空"
//	}
//
// 返回:text/html;前端用 iframe.srcdoc 注入。
func (h *SiteHandler) PreviewPage(c *gin.Context) {
	if h.Renderer == nil || h.Engine == nil {
		c.String(http.StatusServiceUnavailable, "renderer not configured")
		return
	}
	cl := middleware.MustClaims(c)
	siteID, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	st, err := h.Svc.GetSite(cl.TenantID, siteID)
	if err != nil {
		c.String(http.StatusNotFound, "site not found")
		return
	}
	var req struct {
		Path     string          `json:"path"`
		Layout   json.RawMessage `json:"layout"`
		SEOTitle string          `json:"seo_title"`
		SEODesc  string          `json:"seo_description"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.String(http.StatusBadRequest, "bad body: "+err.Error())
		return
	}
	if len(req.Layout) == 0 {
		req.Layout = json.RawMessage("[]")
	}
	path := strings.TrimSpace(req.Path)
	if path == "" {
		path = "/"
	}
	// 构造虚拟 page,不入库
	virtualPage := &site.Page{
		SiteID:         siteID,
		Path:           path,
		Name:           path,
		Layout:         req.Layout,
		SEOTitle:       req.SEOTitle,
		SEODescription: req.SEODesc,
		Status:         site.StatusDraft,
	}
	html, err := h.Renderer.RenderPreview(c.Request.Context(), st, virtualPage, h.Engine)
	if err != nil {
		c.String(http.StatusInternalServerError, "render: "+err.Error())
		return
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	// iframe srcdoc 安全:走站点同源,无 cookie 风险;且 Layout 来源是已登录企业自己,
	// 不存在跨企业越权(handler 入口 cl.TenantID 已 gate)
	c.String(http.StatusOK, html)
}

// ListBlockSchemas GET /api/v1/portal/block-schemas
//
// 返回所有 block 的属性 schema(字段清单 + 类型 + 默认值 + 说明),供 portal 编辑器
// 右侧属性面板按 schema 渲染。
func (h *SiteHandler) ListBlockSchemas(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"items": site.BlockSchemas()})
}

// ListTemplates GET /api/v1/portal/site-templates
//
// 返回 12 套模板的"卡片元数据"(code/name/industry/desc/theme_code),portal 端展示给用户选。
func (h *SiteHandler) ListTemplates(c *gin.Context) {
	specs := site.SystemTemplates()
	items := make([]map[string]any, 0, len(specs))
	for _, sp := range specs {
		items = append(items, map[string]any{
			"code":        sp.Code,
			"name":        sp.Name,
			"industry":    sp.Industry,
			"description": sp.Description,
			"theme_code":  sp.ThemeCode,
			"page_count":  len(sp.Pages),
		})
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// 占位:让编译器不抱怨未用的 fmt 包(若未来日志打开则放开)
var _ = fmt.Sprintf
