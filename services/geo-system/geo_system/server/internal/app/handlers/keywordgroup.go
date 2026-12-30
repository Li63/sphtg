// keywordgroup.go 关键词矩阵(词组) handlers + AI 生成。
package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/errcode"
	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/aiprompt"
	"github.com/yuanxujie/geo-system/internal/domain/keywordgroup"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

type KeywordGroupHandler struct {
	Svc       *keywordgroup.Service
	Knowledge *knowledge.Service
	LLM       *domainllm.Service
	Tenants   *tenant.Service
}

// List GET /api/v1/portal/keyword-groups
func (h *KeywordGroupHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Svc.List(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// Get GET /api/v1/portal/keyword-groups/:id
func (h *KeywordGroupHandler) Get(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	g, err := h.Svc.Get(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, g)
}

// Create POST /api/v1/portal/keyword-groups
func (h *KeywordGroupHandler) Create(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Name            string                       `json:"name" binding:"required"`
		Description     string                       `json:"description"`
		Dimensions      *keywordgroup.Dimensions     `json:"dimensions"`
		PrimaryKeywords []string                     `json:"primary_keywords"`
		SubKeywords     []string                     `json:"sub_keywords"`
		CombineMode     string                       `json:"combine_mode"`
		TargetCustomer  *keywordgroup.TargetCustomer `json:"target_customer"`
		ExpandMode      string                       `json:"expand_mode"`      // ai / mechanical / manual
		CombineModes    [][]string                   `json:"combine_modes"`    // 机械模式多组组合
		AIKeywordCount  int                          `json:"ai_keyword_count"` // AI 拓词目标条数(0=默认)
		ManualKeywords  []string                     `json:"manual_keywords"`  // 手动拓词清单(manual 模式)
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	g, err := h.Svc.Create(c.Request.Context(), keywordgroup.CreateInput{
		TenantID:        cl.TenantID,
		Name:            req.Name,
		Description:     req.Description,
		Dimensions:      req.Dimensions,
		PrimaryKeywords: req.PrimaryKeywords,
		SubKeywords:     req.SubKeywords,
		CombineMode:     req.CombineMode,
		TargetCustomer:  req.TargetCustomer,
		ExpandMode:      req.ExpandMode,
		CombineModes:    req.CombineModes,
		AIKeywordCount:  req.AIKeywordCount,
		ManualKeywords:  req.ManualKeywords,
		CreatedBy:       cl.UserID,
	})
	if err != nil {
		// 友好翻译底层错误(如超长/重名),避免 MySQL 原始报错直弹前端。
		errcode.JSON(c, http.StatusBadRequest, err)
		return
	}
	c.JSON(http.StatusOK, g)
}

// Update PUT /api/v1/portal/keyword-groups/:id
func (h *KeywordGroupHandler) Update(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Name            *string                      `json:"name"`
		Description     *string                      `json:"description"`
		Dimensions      *keywordgroup.Dimensions     `json:"dimensions"`
		PrimaryKeywords *[]string                    `json:"primary_keywords"`
		SubKeywords     *[]string                    `json:"sub_keywords"`
		CombineMode     *string                      `json:"combine_mode"`
		TargetCustomer  *keywordgroup.TargetCustomer `json:"target_customer"`
		ExpandMode      *string                      `json:"expand_mode"`
		CombineModes    *[][]string                  `json:"combine_modes"`
		AIKeywordCount  *int                         `json:"ai_keyword_count"`
		ManualKeywords  *[]string                    `json:"manual_keywords"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	g, err := h.Svc.Update(keywordgroup.UpdateInput{
		ID:              id,
		TenantID:        cl.TenantID,
		Name:            req.Name,
		Description:     req.Description,
		Dimensions:      req.Dimensions,
		PrimaryKeywords: req.PrimaryKeywords,
		SubKeywords:     req.SubKeywords,
		CombineMode:     req.CombineMode,
		TargetCustomer:  req.TargetCustomer,
		ExpandMode:      req.ExpandMode,
		CombineModes:    req.CombineModes,
		AIKeywordCount:  req.AIKeywordCount,
		ManualKeywords:  req.ManualKeywords,
	})
	if err != nil {
		errcode.JSON(c, http.StatusBadRequest, err)
		return
	}
	c.JSON(http.StatusOK, g)
}

// Delete DELETE /api/v1/portal/keyword-groups/:id
func (h *KeywordGroupHandler) Delete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// BulkDelete POST /api/v1/portal/keyword-groups/bulk-delete
func (h *KeywordGroupHandler) BulkDelete(c *gin.Context) {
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

// Expand POST /api/v1/portal/keyword-groups/:id/expand
// body: {"max": 200}
func (h *KeywordGroupHandler) Expand(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Max int `json:"max"`
	}
	_ = c.ShouldBindJSON(&req)
	r, err := h.Svc.Expand(cl.TenantID, id, req.Max)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, r)
}

// RefreshExpand POST /api/v1/portal/keyword-groups/:id/refresh-expand
//
// 【异步】触发一次后台 AI 拓词:立即返回 generating,真正生成在后台跑(不占用 HTTP 连接,杜绝超时)。
// 前端拿到 generating 后轮询 GET .../expand-status 直到完成。用于编辑/查看页的「生成/重新生成拓词」。
func (h *KeywordGroupHandler) RefreshExpand(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "LLM 未就绪,暂时无法 AI 拓词"})
		return
	}
	var req struct {
		Count int `json:"count"` // 本次目标条数(0=用矩阵上存的;>0 覆盖并持久化),仍受矩阵自动上限约束
	}
	_ = c.ShouldBindJSON(&req)
	started, err := h.Svc.KickAIExpand(cl.TenantID, id, req.Count)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// started=false 表示已有任务在跑(不重复派发);两种情况前端都进入轮询。
	c.JSON(http.StatusOK, gin.H{"generating": true, "started": started})
}

// ExpandStatus GET /api/v1/portal/keyword-groups/:id/expand-status
//
// 供前端轮询后台 AI 拓词进度:generating=是否在生成;words=当前 ai_keywords(完成后即新词);
// error=上次失败原因(若有);auto_cap=按词量推导的自动上限。
func (h *KeywordGroupHandler) ExpandStatus(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	generating, words, autoCap, errMsg, err := h.Svc.AIExpandStatus(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"generating": generating, "words": words, "total": len(words),
		"auto_cap": autoCap, "error": errMsg,
	})
}

// Generate POST /api/v1/portal/keyword-groups/ai-generate
//
// body:
//
//	{"hint":"...", "save":true, "name":"自动产出 1"}
//
// 调 LLM 根据 hint + 知识库片段返回 {primary_keywords:[], sub_keywords:[]} JSON,
// save=true 时直接落库为一个新词组。
func (h *KeywordGroupHandler) Generate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Hint string `json:"hint"`
		Save bool   `json:"save"`
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "LLM 未就绪"})
		return
	}

	orgCtx := aiprompt.LoadOrgContext(h.Tenants, cl.TenantID)
	orgSection := orgCtx.Section()
	hintSection := aiprompt.HintLine(req.Hint)
	// 拿企业行业作为知识库查询补充,提升相关性
	queryForKB := strings.TrimSpace(req.Hint + " " + orgCtx.Industry)
	kbSection := aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, queryForKB, 6)

	hasOrg := orgCtx.Name != "" || orgCtx.Industry != "" || orgCtx.Description != ""
	hasKB := strings.TrimSpace(kbSection) != ""
	hasHint := strings.TrimSpace(req.Hint) != ""

	// 信息饥饿降级:三大信息源都为空 → 直接拒绝生成,避免 LLM 自由发挥编出与企业无关的赛道。
	if !hasOrg && !hasKB && !hasHint {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "信息不足:请填写『业务线索』,或先在『企业资料』/『知识库』补充企业行业、产品、客户群等信息",
			"has_org": hasOrg,
			"has_kb":  hasKB,
		})
		return
	}

	prompt := `# 角色
你是一位资深 SEO / GEO(生成式引擎优化) 关键词策划,擅长把企业业务拆成"地区词 × 前缀词 × 产品/服务词 × 商家类型词 × 后缀词"的搜索词矩阵。

# 任务
基于下方"企业资料 + 业务线索 + 知识库片段"产出一份 5 维关键词矩阵。
**只允许从这些信息里推断业务**,不允许凭空编造与企业完全无关的赛道。

` + orgSection + hintSection + kbSection + `
# 5 维定义(每一维都【只能从上面的企业真实信息取词】,严禁套用任何预设行业 / 产品 / 客户类型)
- region (地区词,可空,0-10 个):想覆盖的地理区域(国家 / 省 / 市 / 区 / 商圈);企业不限地域就给空数组 []。
- prefix (前缀词,可空,0-10 个):放在产品/服务词前的修饰定语,描述口碑 / 资质 / 品质 / 时效 / 价位档次等;要能自然接在产品或服务名称前面。
- core (产品/服务词,必填,3-6 个):客户会直接搜索的企业主营产品或服务名称,是整组搜索词的中心主体;取自企业真实主营。
- industry (商家类型词,必填,3-6 个):放在产品/服务词后,表示客户希望寻找的经营主体或供给方类型,如品牌 / 公司 / 厂家 / 供应商 / 服务商 / 机构;必须选择与企业真实业务形态相符的类型。
- suffix (后缀词,可空,0-10 个):放在整组搜索词末尾的搜索问题或决策意图,如选购决策类、了解学习类、价格咨询类等意图。
- target_customer (面向客户,推荐填):这套词最终写给"哪一类真实存在的甲方/采购方"看,供后续写文章、向 AI 提问时直接成句发问。它**不参与关键词笛卡尔组合**,只供个性化。
    ⚠ 领域无关、严禁预设:本企业服务的客户可能来自【任意领域】,**必须完全按该企业的真实业务推断它面向谁**,它真做哪行就给哪行,绝不套用任何默认行业。
    category = 客户大类,只给 1 个最贴切的;大类名也【由企业真实业务决定】,不要套预设。
    industries = 该大类下的【细分客户 / 细分行业】2-8 个。**唯一的粒度标准**:细到"我是做{它}的"能成一句人话、对方一听就懂你具体卖什么/服务谁,而不是听完还要追问"那你具体做啥"。
    【粒度不够 = 再拆一层】凡满足下面任一条的都太粗,必须继续往下拆,直到能成句"我是做{它}的":
      ① 还停在某个【行业大门类 / 大赛道】层级(说出来对方还要追问"具体做啥");
      ② 停在描述企业的【规模 / 形态 / 性质】(说的是这家企业长什么样,而不是它具体做什么 / 服务谁)。
    【从业务反推(必须照做)】只从上面【企业资料/业务线索/知识库片段】里挑出具体的产品名、服务项目、典型客户、行业或专业用词,据此推断细分——它真实做什么领域就给什么领域,绝不硬套任何预设行业。
    【自检】把每个候选填进"我是做____的"念一遍:像真人介绍自己干哪行就合格;还要追问就再拆一层。

# 硬约束
1. core(产品/服务词)与 industry(商家类型词)各至少 3 条,**不允许重合**(同一个词不能同时出现在两维)
2. 每条 2-14 个汉字;不要"我们"、"专业服务"这种空泛词
3. region/prefix/suffix 没有合适词就给空数组 [],不要硬填
4. 跨维度去重:同一个词只能出现在一个维度里
5. 必须紧扣企业资料和业务线索,**不要编造与企业无关的赛道**
6. target_customer 必须【从上方企业资料/业务线索/知识库片段找到依据后】推断,**领域完全跟随该企业真实业务(任意领域均可,绝不套用任何预设行业)**:category 给 1 个大类,industries 给 2-8 个能成句"我是做{X}的"的具体细分。**不要停在行业大门类 / 大赛道,也不要停在企业的规模 / 形态 / 性质(都要再往下拆一层),更不要编造资料里没提到的行业凑数**;逐条"我是做____的"自检。宁可只给 1-2 个可溯源的,推不出就整个省略或给空,绝不用大门类或臆造顶替。

# 输出格式(下面是【占位结构示意】,大括号都是占位符;严禁照抄占位符,所有取值必须来自上方企业真实信息)
{"region":["{目标地区,没有则整个空数组}"],"prefix":["{放在产品/服务词前的自然修饰,没有则空}"],"core":["{企业主营产品或服务名}","…"],"industry":["{与主营业务匹配的商家类型}","…"],"suffix":["{放在句尾的搜索问题或意图,没有则空}"],"target_customer":{"category":"{由真实业务定的客户大类}","industries":["{能成句『我是做它的』的细分客户1}","{细分客户2}"]}}
# 关键:industries 的每一项都要细到能成句"我是做{它}的"、对方一听就懂;粒度统一、领域完全随企业真实业务而定,切勿停在大门类、切勿硬套任何预设行业。

# Schema
{"region":[string], "prefix":[string], "core":[string], "industry":[string], "suffix":[string], "target_customer":{"category":string,"industries":[string]}}
` + aiprompt.JSONStrictTail

	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, prompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	text = stripCodeFence(text)

	var parsed struct {
		Core           []string                     `json:"core"`
		Industry       []string                     `json:"industry"`
		Region         []string                     `json:"region"`
		Prefix         []string                     `json:"prefix"`
		Suffix         []string                     `json:"suffix"`
		TargetCustomer *keywordgroup.TargetCustomer `json:"target_customer"`
	}
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"raw":     text,
			"error":   "LLM 输出不是合法 JSON,请手动解析",
			"has_org": hasOrg,
			"has_kb":  hasKB,
		})
		return
	}
	dims := keywordgroup.Dimensions{
		Core: parsed.Core, Industry: parsed.Industry, Region: parsed.Region,
		Prefix: parsed.Prefix, Suffix: parsed.Suffix,
	}
	// 上下文不足时 LLM 容易输出空的产品/服务词或商家类型词;此时直接报错让用户先补企业资料,
	// 避免落库一个空矩阵,后面批量任务展开为 0 篇。
	if len(dims.Core) == 0 || len(dims.Industry) == 0 {
		c.JSON(http.StatusOK, gin.H{
			"raw":             text,
			"dimensions":      dims,
			"target_customer": parsed.TargetCustomer,
			"error":           "AI 因信息不足未给出可靠的产品/服务词或商家类型词,请补充业务线索或企业资料后重试",
			"has_org":         hasOrg,
			"has_kb":          hasKB,
		})
		return
	}

	if req.Save {
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = "AI · " + truncate(req.Hint, 32)
		}
		g, err := h.Svc.Create(c.Request.Context(), keywordgroup.CreateInput{
			TenantID:       cl.TenantID,
			Name:           name,
			Description:    "AI 生成,基于:" + req.Hint,
			Dimensions:     &dims,
			TargetCustomer: parsed.TargetCustomer,
			CombineMode:    keywordgroup.CombineCartesian,
			CreatedBy:      cl.UserID,
		})
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"dimensions":      dims,
				"target_customer": parsed.TargetCustomer,
				"save_error":      err.Error(),
				"has_org":         hasOrg,
				"has_kb":          hasKB,
			})
			return
		}
		c.JSON(http.StatusOK, gin.H{"group": g, "dimensions": dims, "target_customer": parsed.TargetCustomer, "has_org": hasOrg, "has_kb": hasKB})
		return
	}
	c.JSON(http.StatusOK, gin.H{"dimensions": dims, "target_customer": parsed.TargetCustomer, "has_org": hasOrg, "has_kb": hasKB})
}

// stripCodeFence 去除 ```json ... ``` 围栏(LLM 有时会加)。
func stripCodeFence(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```JSON")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}
