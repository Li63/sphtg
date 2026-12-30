// aihelper.go 通用 AI 辅助接口:基于企业资料+知识库一键产出短文案。
//
// 当前提供:
//
//	POST /api/v1/portal/ai-helpers/business-hint
//	  给"业务线索"类输入框(关键词矩阵 AI 生成、转化目标 AI 建议候选 等)
//	  做一键填充。后端把企业资料+知识库片段揉成一句 60-120 字的中文业务描述。
package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/aiprompt"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	domainsite "github.com/yuanxujie/geo-system/internal/domain/site"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// AIHelperHandler 通用 AI 辅助接口。
type AIHelperHandler struct {
	Knowledge *knowledge.Service
	LLM       *domainllm.Service
	Tenants   *tenant.Service
}

// BusinessHint POST /api/v1/portal/ai-helpers/business-hint
//
// body:
//
//	{
//	  "purpose": "keyword-matrix" | "conversion-goal" | "" (可选,影响措辞侧重)
//	  "extra":   "可选,用户已经填的半截内容,AI 会在此基础上补全/润色"
//	}
//
// 返回: {"text":"..."}
func (h *AIHelperHandler) BusinessHint(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Purpose string `json:"purpose"`
		Extra   string `json:"extra"`
	}
	_ = c.ShouldBindJSON(&req)

	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "LLM 未就绪"})
		return
	}

	orgCtx := aiprompt.LoadOrgContext(h.Tenants, cl.TenantID)
	orgSection := orgCtx.Section()
	// 知识库检索用企业名+行业+用户已填的 extra
	kbQuery := strings.TrimSpace(orgCtx.Name + " " + orgCtx.Industry + " " + req.Extra)
	kbSection := aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, kbQuery, 4)

	hasOrg := orgCtx.Name != "" || orgCtx.Industry != "" || orgCtx.Description != ""
	hasKB := strings.TrimSpace(kbSection) != ""
	hasExtra := strings.TrimSpace(req.Extra) != ""

	// 信息饥饿降级:三大信息源都为空 → 直接返回明确占位,不让 LLM 凭空编造行业。
	// 之前的 LLM 在三空时会编一段"我们专注于 XX 行业为客户提供 SaaS 服务"的通稿,
	// 用户拿去喂关键词矩阵就会产生跟自己业务无关的词。
	if !hasOrg && !hasKB && !hasExtra {
		c.JSON(http.StatusOK, gin.H{
			"text":    "请先在『企业资料』中填写行业 / 简介,或在『知识库』上传业务说明,再来生成业务线索。",
			"has_org": hasOrg,
			"has_kb":  hasKB,
			"warn":    "context-empty",
		})
		return
	}

	// 不同入口给一点侧重提示,默认通用
	focus := "一句话讲清楚企业是做什么的、目标客户是谁,以及希望通过内容覆盖的赛道。"
	switch req.Purpose {
	case "keyword-matrix":
		focus = "面向 SEO/GEO 关键词矩阵:讲清楚主营产品或服务、企业经营形态、目标客户、地区(若有),便于后续生成产品/服务词、商家类型词和地区词。"
	case "conversion-goal":
		focus = "面向转化目标:讲清楚业务、典型客户与现有联系方式形态(微信/电话/二维码哪种为主),便于后续生成 CTA 候选。"
	}

	extraSection := ""
	if hasExtra {
		extraSection = "【用户已填半截内容(在此基础上补全/润色,不要全推翻)】\n" + req.Extra + "\n\n"
	}

	systemPrompt := `# 角色
你是企业 marketing copywriter,擅长把零散的企业资料/知识库片段整合成一句"业务线索"短文,供后续 AI 模块使用。

# 任务
基于下方"企业资料 + 知识库片段"产出 1 段 60-120 字的中文业务描述,作为后续 AI 输入。

` + focus + `

` + orgSection + extraSection + kbSection + `
# 硬约束(违反任意一条等于失败)
1. 60-120 字一段,不要列表/换行/编号
2. **必须紧扣企业资料和知识库**,不要编造与企业无关的赛道、产品、客户群或数字
3. 不允许出现具体的电话号码 / 微信号 / 网址 / 价格;这些是结构化字段,不属于"业务线索"
4. 默认中文;少量行业惯用英文(SaaS / SOP / KOL 等)可保留
5. **只输出业务描述本体,不要任何前缀如"业务线索:"或代码围栏**`

	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, systemPrompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"text":    strings.TrimSpace(text),
		"has_org": hasOrg,
		"has_kb":  hasKB,
	})
}

// SiteCopy POST /api/v1/portal/ai-helpers/site-copy
//
// 给站点编辑器里每个文案 prop 提供"AI 帮我写"能力。
//
// body:
//
//	{
//	  "block_type":  "hero",
//	  "prop_key":    "title",
//	  "current":     "(可空,用户已填内容,作为底稿润色)",
//	  "block_props": { ... 当前 block 全部 props ... },
//	  "site_name":   "(可空,提示 LLM)",
//	}
//
// 返回 {"text":"..."} 直接填到对应 prop。
func (h *AIHelperHandler) SiteCopy(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		BlockType  string         `json:"block_type" binding:"required"`
		PropKey    string         `json:"prop_key" binding:"required"`
		Current    string         `json:"current"`
		BlockProps map[string]any `json:"block_props"`
		SiteName   string         `json:"site_name"`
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

	// 知识库检索:用更"语义化"的 query,而不是单纯 block_type + prop_key 这种英文 code。
	// 把 block_type 翻译成中文区块名,合并企业行业 + 描述 + 用户已填底稿 + 同区块其他文案,
	// 这样语义命中率高很多(否则 "hero title" 这种英文 query 在中文知识库里几乎搜不到)。
	kbQuery := buildSiteCopyKBQuery(req.BlockType, req.PropKey, req.Current, req.BlockProps, orgCtx)
	kbSection := aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, kbQuery, 5)

	guide := propGuide(req.BlockType, req.PropKey)

	currentSection := ""
	if strings.TrimSpace(req.Current) != "" {
		currentSection = "【用户已填(在此基础上润色,不要全推翻)】\n" + req.Current + "\n\n"
	}

	// 把同区块其他 props 一并塞进去做"区块上下文",让 LLM 知道当前 hero 的 title 配的是
	// 什么 subtitle、什么 cta,产出更连贯的文案。
	blockCtxSection := buildBlockContextSection(req.BlockProps, req.PropKey)

	// 信息饥饿降级:企业资料 + 知识库都空 → 给 LLM 明确占位指令,不要瞎编。
	hasOrg := orgCtx.Name != "" || orgCtx.Industry != "" || orgCtx.Description != ""
	hasKB := strings.TrimSpace(kbSection) != ""
	contextWarning := ""
	if !hasOrg && !hasKB {
		contextWarning = `# 信息不足提示
当前企业未填资料,知识库也为空。请基于该区块类型给一个**安全的通用占位文案**,
留出后续企业自行填写的空间,**不要编造具体业务**。
`
	}

	prompt := `# 角色
你是企业网站文案专家,正在帮一家具体的企业编辑其官方网站某个区块的具体文字。

# 任务
**严格基于**下方提供的"企业资料 + 知识库片段 + 当前区块上下文"产出一段中文文案。
绝不允许凭空编造企业身份/产品/客户群。

` + contextWarning + `
【区块类型】` + req.BlockType + `
【字段】` + req.PropKey + `
【字段写作规范】` + guide + `

` + orgCtx.Section() + blockCtxSection + currentSection + kbSection + `
# 硬约束(违反任意一条等于失败)
1. **必须紧扣**上方"企业资料"和"知识库片段"的具体内容(行业/服务/卖点/数字),
   不允许出现这两段没提到的具体公司名/产品名/客户名/价格/资质
2. **只输出最终文案本体**:不要任何前缀("以下是文案:"等)、不要引号、不要 markdown 围栏
3. 默认中文输出;少量行业惯用英文(SaaS / SOP / KOL 等)可保留
4. 长度严格按"字段写作规范"给的范围
5. 不要出现敏感词(医疗/金融/政治)中违规的表述`

	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, prompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"text":    strings.TrimSpace(text),
		"has_org": hasOrg,
		"has_kb":  hasKB,
	})
}

// buildSiteCopyKBQuery 用更有语义的关键词从知识库捞片段。
//
// 比 "hero title" 这种英文 code,用 "我们的服务 行业 产品价值" 这样的中文短语命中率高。
// 信息来源优先级:用户当前文字 > 同区块其他 props 文字 > 企业行业/描述。
func buildSiteCopyKBQuery(blockType, propKey, current string, blockProps map[string]any, orgCtx aiprompt.OrgContext) string {
	parts := []string{}
	if s := strings.TrimSpace(current); s != "" {
		parts = append(parts, s)
	}
	// 区块语义提示
	parts = append(parts, blockTypeChineseName(blockType))
	// 同区块其他文本 prop
	for k, v := range blockProps {
		if k == propKey {
			continue
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" && len(s) < 80 {
			parts = append(parts, s)
		}
	}
	if orgCtx.Industry != "" {
		parts = append(parts, orgCtx.Industry)
	}
	if orgCtx.Description != "" {
		parts = append(parts, orgCtx.Description)
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

// blockTypeChineseName 把 block code 翻译成中文 query 关键词。
func blockTypeChineseName(t string) string {
	m := map[string]string{
		"hero":             "首屏 主标题 价值主张",
		"feature_grid":     "产品特性 核心优势 卖点",
		"feature_split":    "产品介绍 能力说明",
		"cta":              "行动号召 转化",
		"contact_form":     "联系我们 留资",
		"testimonial_list": "客户证言 评价",
		"stats_counter":    "实力数字 业绩",
		"faq":              "常见问题",
		"article_list":     "资讯 行业洞察",
		"header_nav":       "导航 品牌",
		"footer":           "底部 版权",
		"logo_cloud":       "合作伙伴 客户",
		"team_grid":        "团队 专家 人员介绍",
		"process_steps":    "服务流程 步骤",
		"case_gallery":     "案例 项目展示",
		"menu_showcase":    "菜单 招牌菜品",
		"product_grid":     "商品 产品 SKU",
		// F-1
		"pricing_table":    "价格 套餐 方案",
		"comparison_table": "对比 竞品 差异",
		"inline_lead":      "嵌入式留资 简单表单",
		"video_section":    "视频 介绍片",
		"timeline":         "历程 里程碑 大事记",
		// F-2
		"contact_map": "联系方式 地图 地址",
		"news_list":   "新闻 动态 资讯",
		"jobs_list":   "招聘 岗位 工作机会",
		"qr_group":    "二维码 公众号 社群",
		// F-3
		"credentials":       "资质 荣誉 证书",
		"course_list":       "课程 培训 课表",
		"integrations_grid": "集成 合作生态 生态伙伴",
		"factory_showcase":  "工厂 实力 生产",
		// F-4
		"announcement_bar": "公告 通知 横条",
		"spec_table":       "规格 参数 技术指标",
		"before_after":     "前后对比 效果",
		"award_showcase":   "媒体报道 荣誉 奖项",
	}
	if v, ok := m[t]; ok {
		return v
	}
	return t
}

// buildBlockContextSection 把同区块其他 props 拼成"上下文"段落,让 LLM 产出连贯文案。
func buildBlockContextSection(blockProps map[string]any, currentKey string) string {
	if len(blockProps) == 0 {
		return ""
	}
	pairs := []string{}
	for k, v := range blockProps {
		if k == currentKey {
			continue
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" && len(s) < 120 {
			pairs = append(pairs, "- "+k+": "+s)
		}
	}
	if len(pairs) == 0 {
		return ""
	}
	return "【同区块其他已填字段(请保持文案连贯性)】\n" + strings.Join(pairs, "\n") + "\n\n"
}

// propGuide 按 block_type + prop_key 给写作长度 / 风格指引。
// 没匹配则给通用兜底。
//
// 注意:URL / 图片 URL / 颜色 / 数字 等结构化字段在前端层面已经禁止 AI 改,
// 这里仍保留兜底规则(以防绕过),输出严格 ASCII 路径。
func propGuide(blockType, propKey string) string {
	// 整字段名级别的兜底:不论 block_type,以下后缀强制 ASCII 路径
	keyLow := strings.ToLower(propKey)
	if keyLow == "url" || keyLow == "link" || strings.HasSuffix(keyLow, "_url") || strings.HasSuffix(keyLow, "_link") {
		return "URL 路径或锚点。**只允许 ASCII**(字母/数字/-/_),禁止中文。允许的形式:/contact、/about、#contact、https://example.com 之一。绝对不要输出中文或空格"
	}
	if keyLow == "color" || strings.HasSuffix(keyLow, "_color") {
		return "CSS 颜色值。只允许 #rrggbb 或 rgb(...) 形式;不要文字描述"
	}
	if strings.HasSuffix(keyLow, "_image_url") || keyLow == "image_url" || keyLow == "logo_url" || keyLow == "background" || keyLow == "cover" || keyLow == "avatar_url" {
		return "图片 URL。只输出一个 URL,不要描述。若不确定就保留为空"
	}
	if keyLow == "lat" || keyLow == "lng" || keyLow == "zoom" {
		return "地理坐标 / 地图缩放:只允许 WGS84 十进制数字(纬度如 39.9042、经度如 116.4074、缩放 1~19 如 15)。拿不准就**留空**,绝不编造坐标(编错会把企业标到错误位置)"
	}
	key := blockType + ":" + propKey
	switch key {
	case "hero:title":
		return "10-20 字,有记忆点,讲清核心价值主张"
	case "hero:subtitle":
		return "20-50 字,补充说明 Hero 标题,可加上目标客户"
	case "hero:cta_label":
		return "4-8 字,动词开头,行动召唤力"
	case "cta:title":
		return "10-18 字,促使访客立即行动"
	case "cta:subtitle":
		return "15-30 字,降低决策成本"
	case "cta:button_label", "header_nav:cta_label":
		return "4-8 字,动词开头"
	case "feature_grid:title", "feature_split:title", "testimonial_list:title", "faq:title", "article_list:title":
		return "8-16 字,作小节标题"
	case "feature_grid:subtitle", "feature_split:desc", "article_list:subtitle":
		return "20-60 字,补充小节背景"
	case "footer:tagline":
		return "15-40 字,品牌价值口号"
	case "contact_form:subtitle":
		return "10-30 字,降低留资门槛"
	case "contact_form:success_message":
		return "12-25 字,告知后续动作,显得真诚"
	}
	// 兜底
	switch propKey {
	case "title":
		return "10-20 字,简明有力"
	case "subtitle", "desc", "description":
		return "20-60 字"
	case "label":
		return "4-8 字"
	default:
		return "贴合上下文的简洁文案"
	}
}

// Readiness GET /api/v1/portal/ai-helpers/readiness
//
// 给前端"AI 辅助上下文徽章"用 — 任何 AI 生图 / AI 写文案入口在按钮旁
// 显示企业资料 / 知识库的准备度,缺啥提示用户去补啥。
//
// 不暴露 LLM 模型名 / token 用量等技术细节,只回答企业可感知的"业务事实":
//   - 是否填了企业 logo / 行业 / 简介
//   - 是否填了联系方式(电话/微信/邮箱/地址 任一)
//   - 知识库有多少条命中(用一个轻量空 query 估算总条目数)
//
// 注:knowledge 检索成本不高,但每次进文章详情都查一遍会浪费;前端会把结果缓存到
// store / sessionStorage,只在用户改完企业资料后才主动重拉。
func (h *AIHelperHandler) Readiness(c *gin.Context) {
	cl := middleware.MustClaims(c)
	orgCtx := aiprompt.LoadOrgContext(h.Tenants, cl.TenantID)

	// 知识库条目数:用 knowledge.Service.CountItems 估算 — 检索打分太重,
	// 这里只想知道"有没有可用素材",空库时给用户引导去上传。
	kbItems := 0
	if h.Knowledge != nil && cl.TenantID > 0 {
		if n, err := h.Knowledge.CountItems(c.Request.Context(), cl.TenantID); err == nil {
			kbItems = n
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"has_logo":        orgCtx.LogoURL != "",
		"has_industry":    orgCtx.Industry != "",
		"has_description": orgCtx.Description != "",
		"has_contact":     orgCtx.HasAnyContact(),
		"display_name":    orgCtx.Name,
		"industry":        orgCtx.Industry,
		"knowledge_items": kbItems,
	})
}

// ─── 站点 block 整体 AI 填充 ────────────────────────────────────────────────

// SiteFillBlock POST /api/v1/portal/ai-helpers/site-fill-block
//
// 入参:
//
//	{
//	  "block_type":    "feature_grid",
//	  "current_props": { ... 用户已有的 props,作为底稿 ... },
//	  "site_name":     "(可空)"
//	}
//
// 出参:
//
//	{
//	  "props": { ... 按 schema 字段填好的 props,含 list ... },
//	  "has_org": bool, "has_kb": bool,
//	  "warn": "context-empty" | ""
//	}
//
// 设计与 SiteCopy 的区别:
//   - SiteCopy 仅产单个文本字段;SiteFillBlock 产整个 block(含 features / items / members 等 list)
//   - 输出 schema 严格约束:image 字段强制为空、URL 字段只允许内链 / 锚点、list 不超过 schema Max
//   - 不写 image — 让用户后续用图库或 AI 生图(独立链路,避免 LLM 编 URL)
func (h *AIHelperHandler) SiteFillBlock(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		BlockType    string         `json:"block_type" binding:"required"`
		CurrentProps map[string]any `json:"current_props"`
		SiteName     string         `json:"site_name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "AI 暂不可用"})
		return
	}

	schema := domainsite.BlockSchemaByType(req.BlockType)
	if schema == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未知区块类型:" + req.BlockType})
		return
	}

	orgCtx := aiprompt.LoadOrgContext(h.Tenants, cl.TenantID)
	hasOrg := orgCtx.Name != "" || orgCtx.Industry != "" || orgCtx.Description != ""
	kbQuery := strings.TrimSpace(orgCtx.Name + " " + orgCtx.Industry + " " + blockTypeChineseName(req.BlockType))
	kbSection := aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, kbQuery, 5)
	hasKB := strings.TrimSpace(kbSection) != ""

	// 信息饥饿降级:企业资料 + 知识库都空 → LLM 容易编造,返回保守占位
	warn := ""
	if !hasOrg && !hasKB {
		warn = "context-empty"
	}

	prompt := buildBlockFillPrompt(*schema, req.CurrentProps, orgCtx, kbSection, warn)
	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, prompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}

	props, parseErr := parseBlockFillJSON(text, *schema)
	if parseErr != nil {
		// 解析失败兜底 — 不阻断用户操作,把 raw 文本回去,前端会显示"AI 没生成有效内容,请重试"
		c.JSON(http.StatusOK, gin.H{
			"props":   map[string]any{},
			"has_org": hasOrg,
			"has_kb":  hasKB,
			"warn":    "parse-failed",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"props":   props,
		"has_org": hasOrg,
		"has_kb":  hasKB,
		"warn":    warn,
	})
}

// SiteFillList POST /api/v1/portal/ai-helpers/site-fill-list
//
// 只填某个 list 字段,不影响 block 的其他 props。前端在 list 字段头加按钮触发。
//
// 入参:
//
//	{
//	  "block_type":     "feature_grid",
//	  "list_key":       "features",
//	  "count":          6,
//	  "sibling_props":  { ... 同 block 其他已填字段,做语境 ... }
//	}
//
// 出参 { "items": [...] }
func (h *AIHelperHandler) SiteFillList(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		BlockType    string         `json:"block_type" binding:"required"`
		ListKey      string         `json:"list_key" binding:"required"`
		Count        int            `json:"count"`
		SiblingProps map[string]any `json:"sibling_props"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "AI 暂不可用"})
		return
	}

	schema := domainsite.BlockSchemaByType(req.BlockType)
	if schema == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未知区块类型:" + req.BlockType})
		return
	}
	var listField *domainsite.PropField
	for i := range schema.Fields {
		if schema.Fields[i].Key == req.ListKey && schema.Fields[i].Type == domainsite.FieldList {
			listField = &schema.Fields[i]
			break
		}
	}
	if listField == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "字段不是 list 类型:" + req.ListKey})
		return
	}

	// 数量约束:用户传 0 → schema 默认值兜底;超过 Max → 截断
	count := req.Count
	if count <= 0 {
		count = defaultListCount(req.BlockType, req.ListKey)
	}
	if listField.Max > 0 && count > listField.Max {
		count = listField.Max
	}

	orgCtx := aiprompt.LoadOrgContext(h.Tenants, cl.TenantID)
	hasOrg := orgCtx.Name != "" || orgCtx.Industry != "" || orgCtx.Description != ""
	kbQuery := strings.TrimSpace(orgCtx.Name + " " + orgCtx.Industry + " " + blockTypeChineseName(req.BlockType))
	kbSection := aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, kbQuery, 5)
	hasKB := strings.TrimSpace(kbSection) != ""

	prompt := buildListFillPrompt(*schema, *listField, count, req.SiblingProps, orgCtx, kbSection)
	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, prompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	items, parseErr := parseListFillJSON(text, *listField, count)
	if parseErr != nil {
		c.JSON(http.StatusOK, gin.H{"items": []any{}, "has_org": hasOrg, "has_kb": hasKB, "warn": "parse-failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "has_org": hasOrg, "has_kb": hasKB})
}

// ─── prompt 拼装 ──────────────────────────────────────────────────────────

// buildBlockFillPrompt 整 block 填充的 prompt。
//
// 关键约束:
//   - 输出严格 JSON,字段名严格按 schema
//   - 图片 / URL 字段:返回空字符串(让用户后续手动选)
//   - list 严格按 item_fields 给字段
//   - 长度按 propGuide
func buildBlockFillPrompt(schema domainsite.BlockSchema, current map[string]any, orgCtx aiprompt.OrgContext, kbSection, warn string) string {
	var b strings.Builder
	b.WriteString("# 角色\n你是企业官网编辑专家,正在帮一家具体的企业一次性填好一个区块的所有文案 / 列表项。\n\n")
	b.WriteString("# 任务\n严格基于下方「企业资料 + 知识库片段」一次性产出整个区块的 props JSON。绝不允许编造企业身份 / 产品 / 客户群 / 数字。\n\n")

	if warn == "context-empty" {
		b.WriteString("# 信息不足提示\n当前企业未填资料,知识库也为空。请基于该区块类型给一个**安全的通用占位**,留出后续企业自行填写空间,**不要编造具体业务**。\n\n")
	}

	b.WriteString("# 区块信息\n")
	b.WriteString("- 类型:" + schema.Type + "(" + schema.Label + ")\n")
	if schema.Description != "" {
		b.WriteString("- 用途:" + schema.Description + "\n")
	}
	b.WriteString("\n")

	b.WriteString(orgCtx.Section())
	if kbSection != "" {
		b.WriteString(kbSection)
	}

	if len(current) > 0 {
		if cur, err := json.Marshal(current); err == nil {
			b.WriteString("【用户已填底稿(作为基础润色 / 扩展,不要完全推翻)】\n")
			b.WriteString(string(cur))
			b.WriteString("\n\n")
		}
	}

	b.WriteString("# 输出 JSON schema(严格遵守)\n")
	b.WriteString(renderSchemaForPrompt(schema))

	b.WriteString("\n# 字段规则(逐字段必须满足)\n")
	for _, f := range schema.Fields {
		b.WriteString("- " + f.Key + ":")
		switch f.Type {
		case domainsite.FieldImage:
			b.WriteString("图片 URL — **务必返回空字符串**,由用户后续在图库选或 AI 生图\n")
		case domainsite.FieldURL:
			b.WriteString("链接 — 用 `#contact` / `/contact` / `/about` 之类站内路径,不要编外站\n")
		case domainsite.FieldColor:
			b.WriteString("颜色 — 留空字符串,不要编 #xxx\n")
		case domainsite.FieldBool:
			b.WriteString("布尔 — 推断后给 true / false\n")
		case domainsite.FieldNumber:
			b.WriteString("数字 — 0 或者基于业务推断\n")
		case domainsite.FieldSelect:
			if len(f.Options) > 0 {
				b.WriteString("枚举 — 只能从 [" + strings.Join(f.Options, ", ") + "] 选一个\n")
			} else {
				b.WriteString("枚举 — 留空字符串\n")
			}
		case domainsite.FieldList:
			max := f.Max
			if max <= 0 {
				max = 8
			}
			b.WriteString(fmt.Sprintf("列表 — 给 %d-%d 项,每项严格按 item_fields 描述的子字段;不要新增字段\n", minInt(3, max), max))
		default:
			b.WriteString(propGuide(schema.Type, f.Key) + "\n")
		}
	}

	b.WriteString(aiprompt.JSONStrictTail)
	return b.String()
}

// buildListFillPrompt 仅填 list 字段的 prompt。
func buildListFillPrompt(schema domainsite.BlockSchema, listField domainsite.PropField, count int, sibling map[string]any, orgCtx aiprompt.OrgContext, kbSection string) string {
	var b strings.Builder
	b.WriteString("# 角色\n你是企业官网编辑专家,正在帮一家具体的企业填好一个列表区块的若干条目。\n\n")
	b.WriteString("# 任务\n严格基于下方「企业资料 + 知识库片段 + 同区块已填字段」产出一个 JSON 数组,数组长度严格为 " + fmt.Sprintf("%d", count) + " 项。\n\n")

	b.WriteString("# 区块上下文\n")
	b.WriteString("- 区块类型:" + schema.Type + "(" + schema.Label + ")\n")
	b.WriteString("- 列表字段:" + listField.Key + "(" + listField.Label + ")\n\n")

	b.WriteString(orgCtx.Section())
	if kbSection != "" {
		b.WriteString(kbSection)
	}

	if len(sibling) > 0 {
		if cur, err := json.Marshal(sibling); err == nil {
			b.WriteString("【同区块其他已填字段(保持文案连贯)】\n")
			b.WriteString(string(cur))
			b.WriteString("\n\n")
		}
	}

	b.WriteString("# 每项 JSON 字段(严格遵守 item_fields,不要新增字段)\n")
	for _, sub := range listField.ItemFields {
		b.WriteString("- " + sub.Key + ":")
		switch sub.Type {
		case domainsite.FieldImage:
			b.WriteString("图片 URL — **返回空字符串**\n")
		case domainsite.FieldURL:
			b.WriteString("链接 — 用 `#xxx` / `/xxx` 之类站内路径\n")
		case domainsite.FieldList:
			b.WriteString("嵌套列表 — 给 2-4 项\n")
		default:
			b.WriteString(propGuide(schema.Type, sub.Key) + "\n")
		}
	}

	b.WriteString("\n# 输出格式\n")
	b.WriteString("只输出一个 JSON 数组(数组的每一项是一个对象),无任何额外文字。\n")
	b.WriteString(aiprompt.JSONStrictTail)
	return b.String()
}

// renderSchemaForPrompt 把 schema 写成 prompt 可读的简化 JSON 描述。
//
// 复杂 schema 直接 marshal 给 LLM 太长且嵌套深;只摘关键字段(key/type/item_fields)。
func renderSchemaForPrompt(schema domainsite.BlockSchema) string {
	out := map[string]any{}
	for _, f := range schema.Fields {
		if f.Type == domainsite.FieldList {
			items := []map[string]string{}
			for _, sub := range f.ItemFields {
				items = append(items, map[string]string{"key": sub.Key, "type": string(sub.Type)})
			}
			out[f.Key] = items
		} else {
			out[f.Key] = string(f.Type)
		}
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return string(b)
}

// ─── 输出解析 + schema 校验 ───────────────────────────────────────────────

// parseBlockFillJSON LLM 返回的 JSON 文本 → 按 schema 过滤后的 props map。
//
// 容错:
//   - 去掉前后空白与 markdown 围栏(```json ... ```)
//   - 未列在 schema 的字段丢弃
//   - image / color 字段强制为空字符串(LLM 偶尔仍会编 URL,这里兜底)
//   - list 超过 Max 时截断
func parseBlockFillJSON(raw string, schema domainsite.BlockSchema) (map[string]any, error) {
	cleaned := stripJSONFence(raw)
	var m map[string]any
	if err := json.Unmarshal([]byte(cleaned), &m); err != nil {
		return nil, err
	}
	return cleanFieldsBySchema(m, schema.Fields), nil
}

// cleanFieldsBySchema 按一组 PropField 过滤一个对象:
//   - 未列在 fields 的键直接丢弃;
//   - image / color 字段强制为空字符串(LLM 偶尔仍会编 URL,这里兜底);
//   - list 字段递归清洗(见 cleanListBySchema),**多层嵌套**的 image 也会被清空,
//     而不是只清一层 —— 否则像 menu_showcase 的 categories[].items[].image 这种二层图片字段
//     会把 LLM 编造的 URL 原样透传落库,违背"图片留空、由用户后续选图库/AI 生图"的契约。
//
// 顶层 props 填充(SiteFillBlock)、单 list 填充(SiteFillList)、整页布局(parseLayoutJSON)共用此函数。
func cleanFieldsBySchema(m map[string]any, fields []domainsite.PropField) map[string]any {
	out := map[string]any{}
	for _, f := range fields {
		v, ok := m[f.Key]
		if !ok {
			continue
		}
		switch f.Type {
		case domainsite.FieldImage, domainsite.FieldColor:
			out[f.Key] = ""
		case domainsite.FieldList:
			arr, ok := v.([]any)
			if !ok {
				continue
			}
			out[f.Key] = cleanListBySchema(arr, f)
		default:
			out[f.Key] = v
		}
	}
	return out
}

// cleanListBySchema 清洗一个 list 字段的值:按 f.Max 截断,逐项按 f.ItemFields 递归过滤。
func cleanListBySchema(arr []any, f domainsite.PropField) []any {
	if f.Max > 0 && len(arr) > f.Max {
		arr = arr[:f.Max]
	}
	cleanArr := make([]any, 0, len(arr))
	for _, it := range arr {
		obj, ok := it.(map[string]any)
		if !ok {
			continue
		}
		cleanArr = append(cleanArr, cleanFieldsBySchema(obj, f.ItemFields))
	}
	return cleanArr
}

// parseListFillJSON list 接口的解析,与 parseBlockFillJSON 类似但只处理一个 list。
// 数组长度按调用方传入的 count 截断(而非 f.Max),每项再走递归 schema 清洗。
func parseListFillJSON(raw string, listField domainsite.PropField, count int) ([]any, error) {
	cleaned := stripJSONFence(raw)
	var arr []any
	if err := json.Unmarshal([]byte(cleaned), &arr); err != nil {
		return nil, err
	}
	if len(arr) > count {
		arr = arr[:count]
	}
	out := make([]any, 0, len(arr))
	for _, it := range arr {
		obj, ok := it.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, cleanFieldsBySchema(obj, listField.ItemFields))
	}
	return out, nil
}

// stripJSONFence LLM 偶尔会以 ```json ... ``` 包裹输出,统一剥掉。
//
// 同时去掉前导 "json\n" 这种不规范但常见的格式。
func stripJSONFence(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		// 找到第一个换行
		nl := strings.Index(s, "\n")
		if nl > 0 {
			s = s[nl+1:]
		}
		// 去掉结尾 ```
		if idx := strings.LastIndex(s, "```"); idx >= 0 {
			s = s[:idx]
		}
	}
	s = strings.TrimSpace(s)
	if strings.HasPrefix(strings.ToLower(s), "json\n") {
		s = s[5:]
	}
	return strings.TrimSpace(s)
}

// defaultListCount 不同 block 的 list 字段"默认填几条"。
//
// 不在 schema 里改 —— Max 是"上限"(LLM 别超),DefaultCount 是"建议填多少",
// 两个语义不同。在这里集中定义,后续可调。
func defaultListCount(blockType, listKey string) int {
	key := blockType + ":" + listKey
	switch key {
	case "feature_grid:features":
		return 6
	case "testimonial_list:items":
		return 3
	case "faq:items":
		return 5
	case "team_grid:members":
		return 4
	case "process_steps:steps":
		return 4
	case "case_gallery:items":
		return 6
	case "product_grid:products":
		return 8
	case "stats_counter:items":
		return 4
	case "logo_cloud:logos":
		return 8
	}
	return 4
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// SiteSchema POST /api/v1/portal/ai-helpers/site-schema
//
// 基于企业资料 + 知识库 + 当前页面信息,生成一段 schema.org 结构化数据(JSON-LD),
// 供企业 AI 官网页面 <head> 注入,提升 GEO(AI 引擎理解/推荐)。
//
// 入参:
//
//	{
//	  "site_name":    "(可空)",
//	  "site_url":     "页面对外 URL(可空,作 WebPage.url / Organization.url)",
//	  "page_title":   "(可空)",
//	  "page_summary": "(可空)页面可见文案摘要(标题/副标/FAQ 等),用于 grounding",
//	  "current":      "(可空)已有 JSON-LD,作为底稿微调"
//	}
//
// 出参 { "schema": "<compact JSON-LD 字符串>", "has_org": bool, "has_kb": bool, "warn": "" }
//
// 白标不变量:只依据企业资料/知识库 grounding,绝不硬编码行业/编造企业身份;LLM 走租户配置模型计费。
func (h *AIHelperHandler) SiteSchema(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		SiteName    string `json:"site_name"`
		SiteURL     string `json:"site_url"`
		PageTitle   string `json:"page_title"`
		PageSummary string `json:"page_summary"`
		Current     string `json:"current"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "AI 暂不可用"})
		return
	}

	orgCtx := aiprompt.LoadOrgContext(h.Tenants, cl.TenantID)
	hasOrg := orgCtx.Name != "" || orgCtx.Industry != "" || orgCtx.Description != ""
	kbQuery := strings.TrimSpace(orgCtx.Name + " " + orgCtx.Industry + " " + req.PageTitle + " " + req.PageSummary)
	kbSection := aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, kbQuery, 5)
	hasKB := strings.TrimSpace(kbSection) != ""

	// 信息饥饿降级:企业资料 + 知识库都空 → LLM 易编造,返回明确占位,不硬出 schema。
	if !hasOrg && !hasKB {
		c.JSON(http.StatusOK, gin.H{
			"schema":  "",
			"has_org": hasOrg,
			"has_kb":  hasKB,
			"warn":    "context-empty",
		})
		return
	}

	prompt := buildSchemaJSONLDPrompt(req.SiteName, req.SiteURL, req.PageTitle, req.PageSummary, req.Current, orgCtx, kbSection)
	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, prompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}

	// 规整 + 校验:剥围栏 → unmarshal/marshal(Go 默认转义 < > &,贴 <script> 安全)→ 结构合法性校验。
	cleaned := stripJSONFence(text)
	var v any
	if jerr := json.Unmarshal([]byte(cleaned), &v); jerr != nil {
		c.JSON(http.StatusOK, gin.H{"schema": "", "has_org": hasOrg, "has_kb": hasKB, "warn": "parse-failed"})
		return
	}
	compact, _ := json.Marshal(v)
	if verr := domainsite.ValidateSchemaJSONLD(compact); verr != nil {
		c.JSON(http.StatusOK, gin.H{"schema": "", "has_org": hasOrg, "has_kb": hasKB, "warn": "invalid-schema"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"schema":  string(compact),
		"has_org": hasOrg,
		"has_kb":  hasKB,
	})
}

// buildSchemaJSONLDPrompt 拼出"生成 schema.org JSON-LD"的 prompt。
func buildSchemaJSONLDPrompt(siteName, siteURL, pageTitle, pageSummary, current string, orgCtx aiprompt.OrgContext, kbSection string) string {
	var b strings.Builder
	b.WriteString("# 角色\n你是 SEO / GEO 结构化数据工程师,为一家具体企业的官网页面产出 schema.org 的 JSON-LD。\n\n")
	b.WriteString("# 任务\n**严格基于**下方「企业资料 + 知识库片段 + 页面信息」产出一段 schema.org 结构化数据(JSON-LD)。\n")
	b.WriteString("目的:让 AI 搜索/生成引擎更准确地理解并推荐该企业与页面。绝不编造企业资料里没有的事实(电话/地址/价格/资质/数字)。\n\n")

	b.WriteString("# 页面信息\n")
	if siteName != "" {
		b.WriteString("- 站点名:" + siteName + "\n")
	}
	if siteURL != "" {
		b.WriteString("- 页面 URL:" + siteURL + "\n")
	}
	if pageTitle != "" {
		b.WriteString("- 页面标题:" + pageTitle + "\n")
	}
	if strings.TrimSpace(pageSummary) != "" {
		b.WriteString("- 页面可见文案摘要:" + strings.TrimSpace(pageSummary) + "\n")
	}
	b.WriteString("\n")

	b.WriteString(orgCtx.Section())
	if kbSection != "" {
		b.WriteString(kbSection)
	}
	if strings.TrimSpace(current) != "" {
		b.WriteString("【已有 JSON-LD 底稿(在此基础上修订/补全,不要全推翻)】\n" + strings.TrimSpace(current) + "\n\n")
	}

	b.WriteString(`# 输出规范(严格遵守)
1. 只输出**一个 JSON 对象**,形如 {"@context":"https://schema.org","@graph":[ ... ]}。
2. @graph 至少含一个 Organization(name 用企业名;有则带 url / logo / description);
   再视情况补 WebSite、WebPage(name 用页面标题、url 用页面 URL);
   若页面摘要里有明确的常见问答,可补一个 FAQPage(mainEntity 为 Question/Answer 数组)。
3. 所有字段值**必须来自上方企业资料/知识库/页面信息**;缺失的字段直接省略,**绝不编造**电话、邮箱、地址、价格、评分、客户名、资质。
4. @type 只用 schema.org 标准类型;不要自造类型或字段。
5. 默认中文文本;url 用给定的页面 URL,没有就省略 url 字段(不要编 example.com)。
`)
	b.WriteString(aiprompt.JSONStrictTail)
	return b.String()
}

// SiteSEO POST /api/v1/portal/ai-helpers/site-seo
//
// 给"页面设置"里的 SEO 标题 / SEO 描述做一键 AI 生成。与 SiteSchema 同源:基于
// 企业资料 + 知识库 + 当前页可见文案(page_summary)grounding,产出一段贴合本页的 SEO 文案。
//
// 入参:
//
//	{
//	  "field":        "title" | "description"(缺省按 title),
//	  "page_name":    "(可空)当前页面名,如「关于我们」",
//	  "page_summary": "(可空)页面可见文案摘要(标题/副标等),用于 grounding",
//	  "current":      "(可空)已填内容,作为底稿润色",
//	  "site_name":    "(可空)"
//	}
//
// 出参 { "text": "...", "has_org": bool, "has_kb": bool, "warn": "context-empty"|"" }
//
// 白标不变量:只依据企业资料/知识库/本页可见文案 grounding;三空则返回占位提示不编造行业。
// 不暴露任何 LLM 内部细节;走租户配置模型计费(与其它 ai-helpers 一致)。
func (h *AIHelperHandler) SiteSEO(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Field       string `json:"field"`
		PageName    string `json:"page_name"`
		PageSummary string `json:"page_summary"`
		Current     string `json:"current"`
		SiteName    string `json:"site_name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "AI 暂不可用"})
		return
	}
	// 只认 title / description,其它一律按 title 处理(防前端传错)。
	field := "title"
	if strings.TrimSpace(req.Field) == "description" {
		field = "description"
	}

	orgCtx := aiprompt.LoadOrgContext(h.Tenants, cl.TenantID)
	hasOrg := orgCtx.Name != "" || orgCtx.Industry != "" || orgCtx.Description != ""
	kbQuery := strings.TrimSpace(orgCtx.Name + " " + orgCtx.Industry + " " + req.PageName + " " + req.PageSummary)
	kbSection := aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, kbQuery, 5)
	hasKB := strings.TrimSpace(kbSection) != ""
	hasSummary := strings.TrimSpace(req.PageSummary) != ""

	// 信息饥饿降级:企业资料 + 知识库 + 本页可见文案三者皆空 → 不让 LLM 凭空编造,返回占位提示。
	if !hasOrg && !hasKB && !hasSummary {
		c.JSON(http.StatusOK, gin.H{
			"text":    "",
			"has_org": hasOrg,
			"has_kb":  hasKB,
			"warn":    "context-empty",
		})
		return
	}

	prompt := buildSEOPrompt(field, req.PageName, req.PageSummary, req.Current, orgCtx, kbSection)
	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, prompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	// 收口:剥围栏/引号/可能的前缀,SEO 字段是纯文本不需要 JSON。
	out := strings.TrimSpace(stripJSONFence(text))
	out = strings.Trim(out, "`\"' \t\r\n")
	c.JSON(http.StatusOK, gin.H{
		"text":    out,
		"has_org": hasOrg,
		"has_kb":  hasKB,
	})
}

// buildSEOPrompt 拼出"生成 SEO 标题 / 描述"的 prompt。
func buildSEOPrompt(field, pageName, pageSummary, current string, orgCtx aiprompt.OrgContext, kbSection string) string {
	var b strings.Builder
	b.WriteString("# 角色\n你是 SEO / GEO 文案专家,为一家具体企业的官网某个页面撰写搜索引擎与 AI 引擎友好的元信息。\n\n")

	var task, rule string
	if field == "description" {
		task = "为该页面撰写 1 段 SEO 描述(meta description),写进页面 <head>,既给搜索引擎也给访客摘要看。"
		rule = `# 字段规范(SEO 描述)
1. 50-120 字中文一段,不要换行/列表/编号。
2. 概括本页核心内容与企业价值,自然融入 1-2 个本页关键主题词,不堆砌关键词。
3. 有行动引导意味(让用户想点进来),但不要出现"点击""立即"等口水词堆叠。`
	} else {
		task = "为该页面撰写 1 个 SEO 标题(写进 <title>),精准概括本页主题并带企业/品牌识别度。"
		rule = `# 字段规范(SEO 标题)
1. 10-30 字中文,精准概括本页主题;可用「·」「-」「|」连接"页面主题 + 企业/品牌名"。
2. 突出本页核心价值与识别度,有搜索点击吸引力,但不要关键词堆砌、不要夸大违规表述。
3. 不要加书名号/引号包裹整句。`
	}

	b.WriteString("# 任务\n**严格基于**下方「企业资料 + 知识库片段 + 本页信息」" + task + "\n绝不编造企业资料里没有的事实(电话/地址/价格/资质/数字)。\n\n")

	b.WriteString("# 本页信息\n")
	if strings.TrimSpace(pageName) != "" {
		b.WriteString("- 页面名称:" + strings.TrimSpace(pageName) + "\n")
	}
	if strings.TrimSpace(pageSummary) != "" {
		b.WriteString("- 页面可见文案摘要:" + strings.TrimSpace(pageSummary) + "\n")
	}
	b.WriteString("\n")

	b.WriteString(orgCtx.Section())
	if kbSection != "" {
		b.WriteString(kbSection)
	}
	if strings.TrimSpace(current) != "" {
		b.WriteString("【用户已填(在此基础上润色,不要全推翻)】\n" + strings.TrimSpace(current) + "\n\n")
	}

	b.WriteString(rule)
	b.WriteString("\n# 硬约束\n**只输出文案本体**:不要任何前缀(如「SEO 标题:」)、不要引号、不要 markdown 围栏、不要解释。")
	return b.String()
}

// SiteLayout POST /api/v1/portal/ai-helpers/site-layout
//
// 基于企业资料 + 知识库 + 一句业务/页面目标描述,让 LLM 生成"整页区块布局"——
// 一个有序的 BlockNode 数组({type, variant, props}),供前端预览后整页应用。
//
// 入参:
//
//	{
//	  "description": "(可空)一句话描述这个页面/这家企业要表达什么",
//	  "page_kind":   "(可空)home / about / service / contact 等,仅作风格提示",
//	  "site_name":   "(可空)"
//	}
//
// 出参 { "blocks": [ {type, variant, props}... ], "has_org": bool, "has_kb": bool, "warn": "" }
//
// 白标不变量:区块文案只依据企业资料/知识库 grounding;图片字段一律空(留给图库/AI 生图);
// 链接只用站内路径;type/variant 严格限定在 BlockSchemas 目录内,props 逐块按 schema 过滤。
func (h *AIHelperHandler) SiteLayout(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Description string `json:"description"`
		PageKind    string `json:"page_kind"`
		PageName    string `json:"page_name"` // 当前页面名称(如「关于我们」),作为 grounding;描述留空时也能按页名+知识库生成
		SiteName    string `json:"site_name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "AI 暂不可用"})
		return
	}

	orgCtx := aiprompt.LoadOrgContext(h.Tenants, cl.TenantID)
	hasOrg := orgCtx.Name != "" || orgCtx.Industry != "" || orgCtx.Description != ""
	// 知识库检索把页面名也纳入(如「关于我们」「服务介绍」),让空描述时也能按页名定向检索片段。
	kbQuery := strings.TrimSpace(orgCtx.Name + " " + orgCtx.Industry + " " + req.PageName + " " + req.Description)
	kbSection := aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, kbQuery, 6)
	hasKB := strings.TrimSpace(kbSection) != ""

	warn := ""
	if !hasOrg && !hasKB {
		warn = "context-empty"
	}

	prompt := buildLayoutPrompt(req.Description, req.PageKind, req.PageName, orgCtx, kbSection, warn)
	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, prompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}

	blocks, perr := parseLayoutJSON(text)
	if perr != nil || len(blocks) == 0 {
		c.JSON(http.StatusOK, gin.H{"blocks": []any{}, "has_org": hasOrg, "has_kb": hasKB, "warn": "parse-failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"blocks":  blocks,
		"has_org": hasOrg,
		"has_kb":  hasKB,
		"warn":    warn,
	})
}

// SiteLayoutHint POST /api/v1/portal/ai-helpers/site-layout-hint
//
// 给「AI 生成整页布局」弹窗的描述框做一键起草:用户不必自己想"这个页面要表达什么",
// 后端基于 当前页面名 + 企业资料 + 知识库 产出一句 60-120 字的页面目标描述草稿,
// 用户可在此基础上微调再去生成布局。
//
// body: { "page_name": "(可空)关于我们/首页…", "page_kind": "(可空)home/about/service/contact" }
// 返回: { "text": "...", "has_org": bool, "has_kb": bool, "warn": "" }
//
// 白标不变量:草稿严格基于企业资料/知识库 grounding,三空时直接返回占位不编造行业。
func (h *AIHelperHandler) SiteLayoutHint(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		PageName string `json:"page_name"`
		PageKind string `json:"page_kind"`
	}
	_ = c.ShouldBindJSON(&req)

	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "AI 暂不可用"})
		return
	}

	orgCtx := aiprompt.LoadOrgContext(h.Tenants, cl.TenantID)
	orgSection := orgCtx.Section()
	kbQuery := strings.TrimSpace(orgCtx.Name + " " + orgCtx.Industry + " " + req.PageName)
	kbSection := aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, kbQuery, 4)

	hasOrg := orgCtx.Name != "" || orgCtx.Industry != "" || orgCtx.Description != ""
	hasKB := strings.TrimSpace(kbSection) != ""

	// 三空降级:不编造业务,引导用户先补资料。
	if !hasOrg && !hasKB {
		c.JSON(http.StatusOK, gin.H{
			"text":    "请先在『企业资料』中填写行业 / 简介,或在『知识库』上传业务说明,AI 才能为该页面起草目标描述。",
			"has_org": hasOrg,
			"has_kb":  hasKB,
			"warn":    "context-empty",
		})
		return
	}

	pageLine := "一个企业官网页面"
	if strings.TrimSpace(req.PageName) != "" {
		pageLine = "企业官网的「" + strings.TrimSpace(req.PageName) + "」页面"
	}

	systemPrompt := `# 角色
你是企业官网策划,擅长把企业资料/知识库片段提炼成一句"页面目标描述",供 AI 自动生成整页布局使用。

# 任务
为 ` + pageLine + ` 起草 1 段 60-120 字的中文页面目标描述:这个页面要突出什么、面向谁、引导访客做什么(如了解服务、查看案例、留资咨询)。

` + orgSection + kbSection + `
# 硬约束(违反任意一条等于失败)
1. 60-120 字一段,不要列表/换行/编号
2. **必须紧扣企业自身资料和知识库**,不要编造与企业无关的行业、产品、客户群或数字
3. 不允许出现具体的电话号码 / 微信号 / 网址 / 价格
4. 默认中文;少量行业惯用英文可保留
5. **只输出描述本体,不要任何前缀如"页面目标:"或代码围栏**`

	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, systemPrompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	// 走到这里 hasOrg||hasKB 必为真(三空已提前返回),warn 恒空。
	c.JSON(http.StatusOK, gin.H{
		"text":    strings.TrimSpace(text),
		"has_org": hasOrg,
		"has_kb":  hasKB,
	})
}

// maxLayoutBlocks 单页 AI 生成区块数上限(防 LLM 堆砌过长页面)。
const maxLayoutBlocks = 14

// buildLayoutPrompt 拼出"生成整页区块布局"的 prompt:给出区块目录 + 企业资料 + 业务描述。
func buildLayoutPrompt(description, pageKind, pageName string, orgCtx aiprompt.OrgContext, kbSection, warn string) string {
	var b strings.Builder
	b.WriteString("# 角色\n你是企业官网信息架构师,为一家具体企业规划并填充一个完整页面的区块布局。\n\n")
	b.WriteString("# 任务\n从下方「区块目录」里挑选并排序合适的区块,组成一个有逻辑的页面(通常:顶部导航→首屏→特性/服务→证言/案例→行动号召→留资→页脚),")
	b.WriteString("并为每个区块**严格基于企业资料/知识库**填好文案。绝不编造企业身份/产品/客户/数字。\n\n")

	if warn == "context-empty" {
		b.WriteString("# 信息不足提示\n企业资料与知识库均为空。请给一个**安全通用的占位页面骨架**(区块选取合理即可),文案留白或写通用占位,**不要编造具体业务**。\n\n")
	}

	if strings.TrimSpace(pageName) != "" {
		b.WriteString("# 页面名称\n" + strings.TrimSpace(pageName) + "\n\n")
	}
	if strings.TrimSpace(description) != "" {
		b.WriteString("# 页面目标(用户描述)\n" + strings.TrimSpace(description) + "\n\n")
	}
	if strings.TrimSpace(pageKind) != "" {
		b.WriteString("# 页面类型\n" + strings.TrimSpace(pageKind) + "\n\n")
	}

	b.WriteString(orgCtx.Section())
	if kbSection != "" {
		b.WriteString(kbSection)
	}

	b.WriteString("# 区块目录(只能从这里选 type;variant 只能选该区块列出的值)\n")
	b.WriteString(renderBlockCatalog())
	b.WriteString("\n")

	b.WriteString(fmt.Sprintf(`# 输出规范(严格遵守)
1. 只输出一个 JSON 数组,每项是 {"type": "...", "variant": "...", "props": { ... }}。
2. type 必须来自上方目录;variant 必须是该 type 列出的值之一(拿不准用第一个)。
3. 区块数量 %d 个以内,按页面阅读顺序排列;首块通常是 header_nav,末块通常是 footer。
4. props 里:文本字段按企业资料/知识库填具体中文;**图片字段一律给空字符串**;链接字段只用站内路径(如 /about、#contact);
   列表字段(features/items/members 等)给 3 项以上、每项严格按该区块的列表子字段。
5. 不允许编造目录里没有的 type/字段;不允许编造企业资料里没有的电话/地址/价格/客户名/资质。
`, maxLayoutBlocks))
	b.WriteString(aiprompt.JSONStrictTail)
	return b.String()
}

// renderBlockCatalog 把全部 BlockSchemas 渲染成紧凑目录(type/label/variants/字段键),供 LLM 选块填块。
func renderBlockCatalog() string {
	var b strings.Builder
	for _, s := range domainsite.BlockSchemas() {
		keys := make([]string, 0, len(s.Fields))
		for _, f := range s.Fields {
			if strings.HasPrefix(f.Key, "_override_") {
				continue // 配色覆盖字段不让 AI 填
			}
			keys = append(keys, f.Key)
		}
		b.WriteString("- " + s.Type + "(" + s.Label + "):" + s.Description + "\n")
		if len(s.Variants) > 0 {
			b.WriteString("  variants: " + strings.Join(s.Variants, " | ") + "\n")
		}
		b.WriteString("  字段: " + strings.Join(keys, ", ") + "\n")
	}
	return b.String()
}

// parseLayoutJSON 解析 LLM 输出的整页布局数组,逐块按 schema 过滤后产出干净 BlockNode 列表。
//
// 复用 parseBlockFillJSON 做单块 props 的 schema 过滤(图片/颜色清空、list 截断、未知字段丢弃)。
func parseLayoutJSON(raw string) ([]map[string]any, error) {
	cleaned := stripJSONFence(raw)
	var arr []struct {
		Type    string         `json:"type"`
		Variant string         `json:"variant"`
		Props   map[string]any `json:"props"`
	}
	if err := json.Unmarshal([]byte(cleaned), &arr); err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(arr))
	for _, blk := range arr {
		if len(out) >= maxLayoutBlocks {
			break
		}
		schema := domainsite.BlockSchemaByType(blk.Type)
		if schema == nil {
			continue // 未知 type 丢弃
		}
		node := map[string]any{"type": blk.Type}
		// variant 必须在该区块的 variants 内,否则不带(渲染端回落第一个)
		if blk.Variant != "" && slices.Contains(schema.Variants, blk.Variant) {
			node["variant"] = blk.Variant
		}
		// props 走与 SiteFillBlock 同款 schema 过滤(re-marshal 后复用 parseBlockFillJSON)
		if len(blk.Props) > 0 {
			if pb, err := json.Marshal(blk.Props); err == nil {
				if cleanProps, perr := parseBlockFillJSON(string(pb), *schema); perr == nil {
					node["props"] = cleanProps
				}
			}
		}
		out = append(out, node)
	}
	return out, nil
}
