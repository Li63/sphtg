// knowledgeqnr.go 知识库「问卷问答」portal handlers(备语料)。
//
// 客户轻松答 → 运营(代入企业)补待补 → AI 拼装板块知识草稿 → 预览确认 → 入库进语料。
// AI 编排(按行业出选答题 / 按板块拼装草稿)在本文件;状态机与存取在 domain/knowledgeqnr。
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/aiprompt"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	"github.com/yuanxujie/geo-system/internal/domain/knowledgecategory"
	"github.com/yuanxujie/geo-system/internal/domain/knowledgeqnr"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

type KnowledgeQnrHandler struct {
	Svc        *knowledgeqnr.Service
	Knowledge  *knowledge.Service
	Categories *knowledgecategory.Service
	LLM        *domainllm.Service
	Tenants    *tenant.Service
	Log        *zap.Logger
}

// qnrView 对外输出:问卷 + 派生的进度信息(前端不用自己再算一遍规则①)。
func qnrView(q *knowledgeqnr.Questionnaire) gin.H {
	missing := q.UnprocessedRequired()
	missingKeys := make([]string, 0, len(missing))
	for _, m := range missing {
		missingKeys = append(missingKeys, m.Key)
	}
	pending := q.PendingItems()
	pendingKeys := make([]string, 0, len(pending))
	for _, p := range pending {
		pendingKeys = append(pendingKeys, p.Key)
	}
	return gin.H{
		"questionnaire":  q,
		"boards":         knowledgeqnr.Boards,
		"missing_keys":   missingKeys, // 必答区未处理(未答且未标待补)的题 key(规则①)
		"pending_keys":   pendingKeys, // 已标待补、等运营查证补齐的题 key
		"can_submit":     len(missingKeys) == 0 && q.Status == knowledgeqnr.StatusDraft,
		"required_total": len(q.Required),
		"required_done":  len(q.Required) - len(missingKeys),
	}
}

// Get GET /api/v1/portal/knowledge/questionnaire
// 取最近一轮问卷(含已入库的完成态,保持可回看);从未填过则自动开第一轮(行业初值取企业资料)。
// 上一轮已入库后要重新填/改填,走显式的 Renew,不再隐式开新轮。
func (h *KnowledgeQnrHandler) Get(c *gin.Context) {
	cl := middleware.MustClaims(c)
	q, err := h.Svc.GetOrCreate(cl.TenantID, cl.UserID, h.tenantIndustry(cl.TenantID))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, qnrView(q))
}

// Renew POST /api/v1/portal/knowledge/questionnaire/renew
// body: {"inherit": true|false}
// 上一轮已入库但生成效果不满意 → 开新一轮:inherit=true 改填(上一轮行业/选答题/答案带入,
// 在其基础上修改),false 从空白重新填。上一轮记录保留可回看;最近一轮尚未入库时幂等返回那一轮。
func (h *KnowledgeQnrHandler) Renew(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Inherit bool `json:"inherit"`
	}
	_ = c.ShouldBindJSON(&req)
	q, err := h.Svc.Renew(cl.TenantID, cl.UserID, h.tenantIndustry(cl.TenantID), req.Inherit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, qnrView(q))
}

// History GET /api/v1/portal/knowledge/questionnaire/history — 全部轮次倒序(历史轮保留,随时回看)。
func (h *KnowledgeQnrHandler) History(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rounds, err := h.Svc.List(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"rounds": rounds})
}

// GetOne GET /api/v1/portal/knowledge/questionnaire/:id — 指定轮次详情(历史轮只读回看)。
func (h *KnowledgeQnrHandler) GetOne(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	q, err := h.Svc.Get(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "问卷不存在"})
		return
	}
	c.JSON(http.StatusOK, qnrView(q))
}

// tenantIndustry 新开一轮时的行业初值(取企业资料;取不到给空,问卷里可改)。
func (h *KnowledgeQnrHandler) tenantIndustry(tenantID int64) string {
	if h.Tenants == nil {
		return ""
	}
	if o, err := h.Tenants.Get(tenantID); err == nil && o != nil {
		return o.Industry
	}
	return ""
}

// SaveAnswers PUT /api/v1/portal/knowledge/questionnaire/:id/answers
// body: {"industry": "...", "answers": {"<key>": {"answer":"...","pending":false}}}
// 部分保存友好(只更新提交的题);待补=answer 空 + pending=true。
func (h *KnowledgeQnrHandler) SaveAnswers(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Industry *string                        `json:"industry"`
		Answers  map[string]knowledgeqnr.Answer `json:"answers"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	q, err := h.Svc.SaveAnswers(cl.TenantID, id, req.Industry, req.Answers)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, qnrView(q))
}

// qnrOptionalSchema AI 出题的输出结构(选答区)。
type qnrOptionalQuestion struct {
	Board string `json:"board"`
	Text  string `json:"text"`
	Hint  string `json:"hint"`
}

// GenerateOptional POST /api/v1/portal/knowledge/questionnaire/:id/optional-questions
// body: {"force": false}
// 按客户行业动态出选答题(规则③一个行业一套):行业缓存命中且非 force 直接复用,否则 AI 出题并回写缓存。
func (h *KnowledgeQnrHandler) GenerateOptional(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Force bool `json:"force"`
	}
	_ = c.ShouldBindJSON(&req)

	q, err := h.Svc.Get(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "问卷不存在"})
		return
	}
	industry := strings.TrimSpace(q.Industry)
	if industry == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先在问卷顶部填写「所在行业」,选答题按行业动态生成"})
		return
	}

	// 行业缓存:一个行业一套(平台级共享),避免每个客户都烧一次出题调用。
	if !req.Force {
		if cached, cerr := h.Svc.IndustryQuestions(industry); cerr == nil && len(cached) > 0 {
			if err := h.Svc.SetOptionalQuestions(cl.TenantID, id, cached); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			fresh, _ := h.Svc.Get(cl.TenantID, id)
			c.JSON(http.StatusOK, qnrView(fresh))
			return
		}
	}
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "LLM 未就绪,请联系服务方配置 AI 模型"})
		return
	}

	// 必答区已答内容作为出题线索(帮 AI 理解这家企业具体做什么,而不是只看行业名)。
	var clues strings.Builder
	for _, qu := range q.Required {
		if a, ok := q.Answers[qu.Key]; ok && strings.TrimSpace(a.Answer) != "" {
			clues.WriteString("- " + qu.Text + " → " + a.Answer + "\n")
		}
	}
	boardKeys := make([]string, 0, len(knowledgeqnr.Boards))
	for _, b := range knowledgeqnr.Boards {
		boardKeys = append(boardKeys, b.Key+"("+b.Label+")")
	}
	prompt := `# 角色
你是企业知识库问卷设计师。现在给一家「` + industry + `」行业的企业出【选答区】问题,目的是补齐它的对外知识库。

# 已知信息(该企业必答区的回答,仅作背景,不要重复问)
` + clues.String() + `
# 出题要求
1. 出 6-10 道题,全部围绕「` + industry + `」这一行客户会关心、而通用必答区没覆盖的信息(按该行业实际情况出,例如涉及专业团队/设备设施/服务须知/收费方式/资质规范等,具体角度由行业决定,不要生搬硬套)。
2. 每道题必须是企业老板/店长【张嘴就能答】的(问事实、问做法),不要求写长文,不要问战略、愿景这类空题。
3. 每道题归入下列板块之一(board 字段只能取括号外的英文 key):` + strings.Join(boardKeys, "、") + `。
4. hint 给一句填写示例或提示(可空字符串)。
5. 不要与必答区重复;不要出需要查数据库才能答的题。

# 输出 Schema
Array<{ "board": string; "text": string; "hint": string }>
` + aiprompt.JSONStrictTail

	genCtx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
	defer cancel()
	text, err := h.LLM.GenerateText(genCtx, cl.TenantID, prompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "AI 出题失败:" + err.Error()})
		return
	}
	var raw []qnrOptionalQuestion
	if err := json.Unmarshal([]byte(stripCodeFence(text)), &raw); err != nil || len(raw) == 0 {
		c.JSON(http.StatusBadGateway, gin.H{"error": "AI 出题结果解析失败,请重试"})
		return
	}
	validBoard := map[string]bool{}
	for _, b := range knowledgeqnr.Boards {
		validBoard[b.Key] = true
	}
	questions := make([]knowledgeqnr.Question, 0, len(raw))
	for i, r := range raw {
		text := strings.TrimSpace(r.Text)
		if text == "" {
			continue
		}
		board := strings.TrimSpace(r.Board)
		if !validBoard[board] {
			board = "faq" // 越界板块兜底归入常见问题,不丢题
		}
		questions = append(questions, knowledgeqnr.Question{
			Key:   "opt_" + strconv.Itoa(i+1),
			Board: board,
			Text:  text,
			Hint:  strings.TrimSpace(r.Hint),
		})
		if len(questions) >= 12 {
			break
		}
	}
	if len(questions) == 0 {
		c.JSON(http.StatusBadGateway, gin.H{"error": "AI 出题结果为空,请重试"})
		return
	}
	if err := h.Svc.SetOptionalQuestions(cl.TenantID, id, questions); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 回写行业缓存(best-effort):同行业下一个客户直接复用这套题。
	if err := h.Svc.SaveIndustryQuestions(industry, questions); err != nil && h.Log != nil {
		h.Log.Warn("knowledgeqnr: 行业选答题缓存写入失败", zap.String("industry", industry), zap.Error(err))
	}
	fresh, _ := h.Svc.Get(cl.TenantID, id)
	c.JSON(http.StatusOK, qnrView(fresh))
}

// Submit POST /api/v1/portal/knowledge/questionnaire/:id/submit — 规则①校验后进入 submitted。
func (h *KnowledgeQnrHandler) Submit(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	q, err := h.Svc.Submit(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, qnrView(q))
}

// qnrDraftSchema AI 拼装单板块的输出结构。
type qnrDraftOut struct {
	Title   string `json:"title"`
	Content string `json:"content"`
}

// Assemble POST /api/v1/portal/knowledge/questionnaire/:id/assemble
// 把答案按板块拼装成知识内容草稿(每板块一条):有答案的板块只用答案里的事实改写;
// 没有可用答案的板块按行业常识生成通用默认内容并标注 fallback(规则②),供运营/客户核实。
func (h *KnowledgeQnrHandler) Assemble(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "LLM 未就绪,请联系服务方配置 AI 模型"})
		return
	}
	q, err := h.Svc.Get(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "问卷不存在"})
		return
	}
	if q.Status == knowledgeqnr.StatusDraft {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先提交必答区(全部作答或标记待补)再拼装"})
		return
	}
	if q.Status == knowledgeqnr.StatusConfirmed {
		c.JSON(http.StatusBadRequest, gin.H{"error": "本轮问卷已确认入库"})
		return
	}

	// 按板块聚合「题 → 答案」(跳过空答与待补;规则④按预定映射自动归板块)。
	type qa struct{ Q, A string }
	byBoard := map[string][]qa{}
	all := append(append([]knowledgeqnr.Question{}, q.Required...), q.Optional...)
	for _, qu := range all {
		if a, ok := q.Answers[qu.Key]; ok && strings.TrimSpace(a.Answer) != "" {
			byBoard[qu.Board] = append(byBoard[qu.Board], qa{Q: qu.Text, A: strings.TrimSpace(a.Answer)})
		}
	}
	orgName := ""
	if h.Tenants != nil {
		if o, oerr := h.Tenants.Get(cl.TenantID); oerr == nil && o != nil {
			if o.DisplayName != "" {
				orgName = o.DisplayName
			} else {
				orgName = o.Name
			}
		}
	}
	industry := strings.TrimSpace(q.Industry)

	// 逐板块拼装(8 次小调用,比一次大 JSON 稳:单板块解析失败只影响该板块,直接报错重试也便宜)。
	genCtx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Minute)
	defer cancel()
	drafts := make([]knowledgeqnr.Draft, 0, len(knowledgeqnr.Boards))
	for _, b := range knowledgeqnr.Boards {
		pairs := byBoard[b.Key]
		var prompt string
		fallback := len(pairs) == 0
		if !fallback {
			var sb strings.Builder
			for _, p := range pairs {
				sb.WriteString("问:" + p.Q + "\n答:" + p.A + "\n\n")
			}
			prompt = `# 任务
把下面这家企业问卷里「` + b.Label + `」板块的问答,整理成一条可直接入企业知识库的内容。

企业名称:` + orgName + `
所在行业:` + industry + `

# 问答原文
` + sb.String() + `
# 要求
1. 只能使用问答里出现的事实,严禁编造、夸大或补充任何问答之外的数字、资质、案例;口语可以润色成书面表达,事实一个都不能改。
2. 输出为条目式/小段落的 markdown(可用「【小标题】+ 要点」结构),300 字以内,信息密度优先。
3. title 用「` + b.Label + `」或更具体的短标题(10 字内);content 不要出现"根据问卷/以上问答"这类元话语。

# 输出 Schema
{ "title": string, "content": string }
` + aiprompt.JSONStrictTail
		} else {
			prompt = `# 任务
一家「` + industry + `」行业的企业(名称:` + orgName + `)的知识库缺「` + b.Label + `」板块内容,客户问卷里没有提供这部分信息。
请按该行业的普遍常识,写一条【通用默认内容】作占位兜底,供运营后续核实替换。

# 要求
1. 只写该行业普遍成立的通用说法,严禁编造该企业专属的数字、资质、案例、联系方式(此板块若通常需要企业专属信息,就写成「建议补充 XXX」的提纲式内容)。
2. 输出为条目式 markdown,200 字以内;content 第一行固定写:【行业通用内容,待核实替换】
3. title 用「` + b.Label + `」。

# 输出 Schema
{ "title": string, "content": string }
` + aiprompt.JSONStrictTail
		}
		text, gerr := h.LLM.GenerateText(genCtx, cl.TenantID, prompt)
		if gerr != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": "拼装「" + b.Label + "」板块失败:" + gerr.Error()})
			return
		}
		var out qnrDraftOut
		if err := json.Unmarshal([]byte(stripCodeFence(text)), &out); err != nil || strings.TrimSpace(out.Content) == "" {
			c.JSON(http.StatusBadGateway, gin.H{"error": "拼装「" + b.Label + "」板块的结果解析失败,请重试"})
			return
		}
		title := strings.TrimSpace(out.Title)
		if title == "" {
			title = b.Label
		}
		drafts = append(drafts, knowledgeqnr.Draft{
			Board:      b.Key,
			BoardLabel: b.Label,
			Title:      title,
			Content:    strings.TrimSpace(out.Content),
			Fallback:   fallback,
		})
	}
	if err := h.Svc.SaveDrafts(cl.TenantID, id, drafts); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	fresh, _ := h.Svc.Get(cl.TenantID, id)
	c.JSON(http.StatusOK, qnrView(fresh))
}

// SaveDrafts PUT /api/v1/portal/knowledge/questionnaire/:id/drafts
// 预览页人工修订草稿(标题/正文);body: {"drafts":[{board,title,content,fallback}]}
func (h *KnowledgeQnrHandler) SaveDrafts(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Drafts []knowledgeqnr.Draft `json:"drafts"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Drafts) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "drafts required"})
		return
	}
	if err := h.Svc.SaveDrafts(cl.TenantID, id, req.Drafts); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	fresh, _ := h.Svc.Get(cl.TenantID, id)
	c.JSON(http.StatusOK, qnrView(fresh))
}

// Confirm POST /api/v1/portal/knowledge/questionnaire/:id/confirm
// 确认无误后正式入库:每条草稿一条 knowledge_items(source_type='questionnaire',
// 分类按板块中文名自动创建/复用),入库即切片向量化进入现有语料。
// 重新填的核心语义:上一轮已入库的同板块条目被本轮内容【原条目覆盖更新】(旧内容既然不满意,
// 留着只会被 RAG 继续引用);旧条目已被手动删除则降级新建。失败可重试:已处理板块幂等跳过。
func (h *KnowledgeQnrHandler) Confirm(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if h.Knowledge == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "知识库服务未就绪"})
		return
	}
	q, err := h.Svc.Get(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "问卷不存在"})
		return
	}
	if q.Status != knowledgeqnr.StatusAssembled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先拼装出草稿并预览确认"})
		return
	}
	drafts := q.Drafts
	if len(drafts) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "没有可入库的草稿"})
		return
	}
	// 上一轮已入库的 board → knowledge_id 映射(confirmed 轮的草稿必然全部带 id)。
	prevIDs := map[string]int64{}
	if prev, perr := h.Svc.LatestConfirmedBefore(cl.TenantID, id); perr == nil && prev != nil {
		for _, d := range prev.Drafts {
			if d.KnowledgeID > 0 {
				prevIDs[d.Board] = d.KnowledgeID
			}
		}
	}
	fail := func(boardLabel string, kerr error, done int) {
		// 部分成功:把已处理板块的 id 存回草稿(assembled 态保留),让用户重试只补缺失板块。
		_ = h.Svc.SaveDrafts(cl.TenantID, id, drafts)
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "「" + boardLabel + "」入库失败:" + kerr.Error() + ";已处理 " + strconv.Itoa(done) + " 条,修复后可重试(不会重复入库)",
		})
	}
	created, replaced := 0, 0
	for i := range drafts {
		if drafts[i].KnowledgeID > 0 {
			continue // 上次部分失败重试:已处理板块幂等跳过
		}
		catID := int64(0)
		if h.Categories != nil {
			if cid, cerr := h.Categories.EnsureByName(cl.TenantID, cl.UserID, drafts[i].BoardLabel); cerr == nil {
				catID = cid
			}
		}
		if oldID := prevIDs[drafts[i].Board]; oldID > 0 {
			cat := catID
			_, uerr := h.Knowledge.Update(c.Request.Context(), knowledge.UpdateInput{
				ID:          oldID,
				TenantID:    cl.TenantID,
				Title:       drafts[i].Title,
				Content:     drafts[i].Content,
				ContentType: "markdown",
				Source:      "问卷问答",
				CategoryID:  &cat,
			})
			if uerr == nil {
				drafts[i].KnowledgeID = oldID
				replaced++
				continue
			}
			if !errors.Is(uerr, gorm.ErrRecordNotFound) {
				fail(drafts[i].BoardLabel, uerr, created+replaced)
				return
			}
			// 旧条目已被手动删除 → 降级新建。
		}
		item, kerr := h.Knowledge.Create(c.Request.Context(), knowledge.CreateInput{
			TenantID:    cl.TenantID,
			Title:       drafts[i].Title,
			Content:     drafts[i].Content,
			ContentType: "markdown",
			Source:      "问卷问答",
			SourceType:  "questionnaire",
			CategoryID:  catID,
			CreatedBy:   cl.UserID,
		})
		if kerr != nil {
			fail(drafts[i].BoardLabel, kerr, created+replaced)
			return
		}
		drafts[i].KnowledgeID = item.ID
		created++
	}
	if err := h.Svc.Confirm(cl.TenantID, id, drafts); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	fresh, _ := h.Svc.Get(cl.TenantID, id)
	c.JSON(http.StatusOK, gin.H{"created": created, "replaced": replaced, "detail": qnrView(fresh)})
}
