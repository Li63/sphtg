// keywordtarget.go 关键词矩阵 portal handlers + AI 生成。
package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/aiprompt"
	"github.com/yuanxujie/geo-system/internal/domain/keywordtarget"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

type KeywordTargetHandler struct {
	Svc       *keywordtarget.Service
	Knowledge *knowledge.Service
	LLM       *domainllm.Service
	Tenants   *tenant.Service
}

// List GET /api/v1/portal/keyword-targets
func (h *KeywordTargetHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	opts := keywordtarget.ListOpts{
		TenantID: cl.TenantID,
		Kind:     c.Query("kind"),
		Keyword:  c.Query("keyword"),
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 50),
	}
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// Create POST /api/v1/portal/keyword-targets
func (h *KeywordTargetHandler) Create(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Name        string `json:"name" binding:"required"`
		Kind        string `json:"kind"`
		TargetCount uint   `json:"target_count"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	t, err := h.Svc.Create(keywordtarget.CreateInput{
		TenantID:    cl.TenantID,
		Name:        req.Name,
		Kind:        req.Kind,
		TargetCount: req.TargetCount,
		CreatedBy:   cl.UserID,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, t)
}

// BatchCreate POST /api/v1/portal/keyword-targets/batch
// 批量导入(AI 生成结果或粘贴的列表)。
func (h *KeywordTargetHandler) BatchCreate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Kind        string   `json:"kind"`
		TargetCount uint     `json:"target_count"`
		Names       []string `json:"names" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	created := 0
	skipped := 0
	errs := make([]string, 0)
	for _, n := range req.Names {
		_, err := h.Svc.Create(keywordtarget.CreateInput{
			TenantID:    cl.TenantID,
			Name:        n,
			Kind:        req.Kind,
			TargetCount: req.TargetCount,
			CreatedBy:   cl.UserID,
		})
		if err != nil {
			if strings.Contains(err.Error(), "已存在") {
				skipped++
				continue
			}
			errs = append(errs, n+": "+err.Error())
			continue
		}
		created++
	}
	c.JSON(http.StatusOK, gin.H{"created": created, "skipped": skipped, "errors": errs})
}

// Update PUT /api/v1/portal/keyword-targets/:id
func (h *KeywordTargetHandler) Update(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Name        *string `json:"name"`
		Kind        *string `json:"kind"`
		TargetCount *uint   `json:"target_count"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	t, err := h.Svc.Update(keywordtarget.UpdateInput{
		ID:          id,
		TenantID:    cl.TenantID,
		Name:        req.Name,
		Kind:        req.Kind,
		TargetCount: req.TargetCount,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, t)
}

// Delete DELETE /api/v1/portal/keyword-targets/:id
func (h *KeywordTargetHandler) Delete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// BulkDelete POST /api/v1/portal/keyword-targets/bulk-delete
func (h *KeywordTargetHandler) BulkDelete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		IDs []int64 `json:"ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	n, err := h.Svc.BulkDelete(cl.TenantID, req.IDs)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "deleted": n})
}

// Generate POST /api/v1/portal/keyword-targets/generate
// body: {"hint":"做企业培训", "kind":"main", "count": 20}
// 调 LLM 结合知识库,返回候选关键词列表(不直接写入数据库,前端确认后再批量导入)。
func (h *KeywordTargetHandler) Generate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Hint  string `json:"hint"`
		Kind  string `json:"kind"`
		Count int    `json:"count"`
	}
	_ = c.ShouldBindJSON(&req)
	if req.Count <= 0 || req.Count > 80 {
		req.Count = 30
	}
	if req.Kind == "" {
		req.Kind = "main"
	}

	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "LLM 未就绪"})
		return
	}

	orgCtx := aiprompt.LoadOrgContext(h.Tenants, cl.TenantID)
	orgSection := orgCtx.Section()
	hintSection := aiprompt.HintLine(req.Hint)
	kbQuery := strings.TrimSpace(req.Hint + " " + orgCtx.Industry)
	kbSection := aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, kbQuery, 6)

	var policy string
	switch req.Kind {
	case "sub":
		policy = `# 词型策略:副词(长尾)
- 在企业主营业务基础上做"长尾延伸",每条 6-18 字
- 偏向真实搜索意图,常见前缀/后缀:地区、价格、对比、教程、推荐、品牌
- 示例(仅看句式结构,领域完全由企业真实业务决定,绝不照抄/不套用任何预设行业):"[城市][服务]哪家好"、"[产品A] vs [产品B] 怎么选"、"[核心服务]多少钱"
`
	default:
		policy = `# 词型策略:主词
- 用户主动搜索能直接命中你业务的"商业意图词",每条 4-12 字
- 覆盖业务、需求、痛点;少修饰词,多名词短语
- 示例(仅看结构,领域完全由企业真实业务决定,绝不照抄/不套用任何预设行业):"[企业核心服务/产品]"、"[细分品类名]"、"[课程或服务名]"
`
	}

	count := req.Count
	prompt := `# 角色
你是一位资深 SEO 关键词策划,擅长把企业业务拆成可被搜索引擎/生成式引擎直接命中的关键词清单。

# 任务
基于"企业资料 + 业务线索 + 知识库片段"产出 ` + itoa(count) + ` 个候选关键词。

` + orgSection + hintSection + kbSection + policy + `
# 硬约束
1. 必须紧扣企业【真实提供的业务/产品/服务】;不要给与企业完全无关的方向(系统对所有领域一视同仁:做培训别混进制造/维修词、做医疗别混进电商零售词、做本地餐饮别混进 to-B 软件词……一切以企业真实业务为准,不套任何预设行业)
2. 不允许重复(把意思相同的视为重复,只保留 1 条)
3. 不要"我们"、"专业服务"这类空泛词
4. 全部用简体中文

# 输出 Schema
string[]   // 数量恰好 ` + itoa(count) + `,顺序无所谓

# 示例输出格式(只看结构,不要照抄)
["关键词1","关键词2","关键词3"]
` + aiprompt.JSONStrictTail

	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, prompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"text": text})
}

func itoa(n int) string { return strconv.Itoa(n) }

func kindLabel(k string) string {
	if k == "sub" {
		return "副词(长尾)"
	}
	return "主词(主关键词)"
}
