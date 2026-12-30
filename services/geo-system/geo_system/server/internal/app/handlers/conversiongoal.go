// conversiongoal.go 转化目标 portal handlers + AI 生成。
package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/aiprompt"
	"github.com/yuanxujie/geo-system/internal/domain/conversiongoal"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

type ConversionGoalHandler struct {
	Svc       *conversiongoal.Service
	Knowledge *knowledge.Service
	LLM       *domainllm.Service
	Tenants   *tenant.Service
}

// List GET /api/v1/portal/conversion-goals
func (h *ConversionGoalHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Svc.List(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// Create POST /api/v1/portal/conversion-goals
func (h *ConversionGoalHandler) Create(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Name          string `json:"name" binding:"required"`
		Description   string `json:"description"`
		ContactResult string `json:"contact_result" binding:"required"`
		SortOrder     *int   `json:"sort_order"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	g, err := h.Svc.Create(c.Request.Context(), conversiongoal.CreateInput{
		TenantID:      cl.TenantID,
		Name:          req.Name,
		Description:   req.Description,
		ContactResult: req.ContactResult,
		SortOrder:     req.SortOrder,
		CreatedBy:     cl.UserID,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, g)
}

// Update PUT /api/v1/portal/conversion-goals/:id
func (h *ConversionGoalHandler) Update(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Name          *string `json:"name"`
		Description   *string `json:"description"`
		ContactResult *string `json:"contact_result"`
		SortOrder     *int    `json:"sort_order"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	g, err := h.Svc.Update(conversiongoal.UpdateInput{
		ID:            id,
		TenantID:      cl.TenantID,
		Name:          req.Name,
		Description:   req.Description,
		ContactResult: req.ContactResult,
		SortOrder:     req.SortOrder,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, g)
}

// Delete DELETE /api/v1/portal/conversion-goals/:id
func (h *ConversionGoalHandler) Delete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// BulkDelete POST /api/v1/portal/conversion-goals/bulk-delete
func (h *ConversionGoalHandler) BulkDelete(c *gin.Context) {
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

// Generate POST /api/v1/portal/conversion-goals/generate
// body: {"hint": "我们做企业培训"}
//
// 借助 LLM 结合企业资料 + 知识库,给出建议的转化目标列表(不会自动写入,
// 由前端展示后用户挑选导入)。
func (h *ConversionGoalHandler) Generate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Hint string `json:"hint"`
	}
	_ = c.ShouldBindJSON(&req)

	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "LLM 未就绪"})
		return
	}

	orgCtx := aiprompt.LoadOrgContext(h.Tenants, cl.TenantID)
	orgSection := orgCtx.Section()
	hintSection := aiprompt.HintLine(req.Hint)
	// 用 hint + 行业 + "转化 留资 加微信 体验" 这种通用关键词去捞知识库
	kbQuery := strings.TrimSpace(req.Hint + " " + orgCtx.Industry + " 客户 留资 体验")
	kbSection := aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, kbQuery, 5)

	prompt := `# 角色
你是一位 B 端营销漏斗顾问,擅长把"模糊的业务目标"翻译成"可在文章 CTA 直接出现的用户行为终点 + 落到现实的联系结果"。

# 任务
基于下方"企业资料 + 业务线索 + 知识库片段"产出 4-8 个候选转化目标,按从"弱"到"强"漏斗位置排序。
每条必须由两部分组成:
  - name:用户行为终点(4-12 字,动宾结构,例如"加创始人微信")
  - contact_result:**必须**从企业资料里的"联系方式"或知识库片段里**原样**摘录出对应的可联系结果。
    例如企业资料里写"微信:abc123"→ contact_result 就是"微信号 abc123";
    企业资料里写"电话:13800001234"→ contact_result 就是"电话 13800001234";
    知识库里出现"扫描公众号二维码: https://xx.com/qrcode.png"→ contact_result 就是"扫码关注:https://xx.com/qrcode.png"。
    **任何在上方上下文里找不到原文依据的联系方式都不允许出现**(不许编造手机号 / 不许伪造二维码 URL / 不许写"联系销售"这种空话)。

` + orgSection + hintSection + kbSection + `
# 漏斗分层(每层 1-2 个,总数 4-8 个)
- 弱(信任建立):关注公众号、加入社群、领白皮书、订阅资讯
- 中(意向沉淀):预约咨询、加微信、申请案例、试看 demo
- 强(成交临门):提交需求、上门测量、付费试用、立即下单

# 硬约束(违反任意一条等于失败)
1. **每条都必须有 contact_result;无法从企业资料/知识库找到对应联系结果的条目直接丢弃,不要勉强凑数**
2. name 4-12 字,动宾结构优先;不要 SEO/品牌词,只要"用户做了什么"
3. 必须紧扣企业资料中【明确提供的服务/产品/线索】来推断转化方式,**不要凭"企业属于某行业"就硬套固定转化**;凡上下文无依据的转化动作一律不给。资料不足时,宁可给 咨询/报价/留资 等更通用的转化,也不要猜测该行业"应该"有什么转化
4. 不要重复语义("加微信"和"添加微信"算同一条,只保留 1 个)
5. 默认中文;少量行业惯用英文(SaaS / SOP / KOL 等)可保留

# 示例输出(仅作格式参考,数值不要照抄)
[
  {"name":"加创始人微信","contact_result":"微信号 abc123"},
  {"name":"预约 1V1 咨询","contact_result":"电话 13800001234"},
  {"name":"领取行业白皮书","contact_result":"邮件 hello@example.com 索取"}
]

# Schema
Array<{ name: string; contact_result: string }>
` + aiprompt.JSONStrictTail

	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, prompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"text":    stripCodeFence(text),
		"has_org": orgCtx.HasAnyContact() || orgCtx.Name != "",
	})
}
