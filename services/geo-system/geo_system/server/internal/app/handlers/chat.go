// chat.go AI 客服 widget 公开接口 + portal 管理接口。
//
// 公开(无需登录,严格限流):
//
//	POST /api/v1/public/sites/:slug/chat/init           初始化会话(取 settings + 拿 session_id)
//	POST /api/v1/public/sites/:slug/chat/send           发问 + SSE 流式回答
//	POST /api/v1/public/sites/:slug/chat/feedback       给消息点赞/踩
//	POST /api/v1/public/sites/:slug/chat/lead           把访客留资写入 leads
//
// portal(已登录):
//
//	GET  /api/v1/portal/sites/:id/chat-settings         读配置
//	PUT  /api/v1/portal/sites/:id/chat-settings         保存配置
//	GET  /api/v1/portal/chat-sessions                   会话列表
//	GET  /api/v1/portal/chat-sessions/:sid/messages     单会话消息流水
//
// 安全要点(对应 Q7-Q10 决策):
//   - 知识库可见性:只检索 knowledge_chunks.visibility='site_public' 的
//   - widget 默认关闭,settings.enabled=true 才回 init 成功
//   - LLM provider 走平台 tenant_id=0 公用池
//   - AI 主动识别意向 → 系统 prompt 引导给手机号留资
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/aiprompt"
	"github.com/yuanxujie/geo-system/internal/domain/chat"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	"github.com/yuanxujie/geo-system/internal/domain/lead"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/site"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
	"github.com/yuanxujie/geo-system/internal/pkg/contacts"
)

// ChatHandler 持有依赖。
type ChatHandler struct {
	Chat      *chat.Service
	Sites     *site.Service
	Tenants   *tenant.Service
	Knowledge *knowledge.Service
	LLM       *domainllm.Service
	Leads     *lead.Service
}

// ─── 公开:Init ────────────────────────────────────────────────────────────

// PublicInit POST /api/v1/public/sites/:slug/chat/init
//
// body: { visitor_id, locale, referer, path }
// 返回: { enabled, agent_name, welcome_message, session_id, agent_avatar, monthly_used, monthly_limit }
func (h *ChatHandler) PublicInit(c *gin.Context) {
	slug := c.Param("slug")
	st, err := h.Sites.GetSiteForPublic(slug)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}
	settings, err := h.Chat.GetOrInitSettings(st.TenantID, st.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if settings.Enabled == 0 {
		c.JSON(http.StatusOK, gin.H{"enabled": false})
		return
	}

	var req struct {
		VisitorID string `json:"visitor_id"`
		Locale    string `json:"locale"`
		Referer   string `json:"referer"`
		Path      string `json:"path"`
	}
	_ = c.ShouldBindJSON(&req)

	// trigger_pages 白名单(若设置了)
	if !pathMatchTriggers(settings.TriggerPages, req.Path) {
		c.JSON(http.StatusOK, gin.H{"enabled": false, "reason": "page_not_triggered"})
		return
	}

	sess := &chat.Session{
		TenantID:  st.TenantID,
		SiteID:    st.ID,
		VisitorID: req.VisitorID,
		VisitorIP: c.ClientIP(),
		UserAgent: c.Request.UserAgent(),
		Locale:    req.Locale,
		Referer:   req.Referer,
	}
	if err := h.Chat.CreateSession(sess); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 解析预设问题
	var presets []string
	if settings.ShowPresetQuestions == 1 && len(settings.PresetQuestions) > 0 {
		_ = json.Unmarshal(settings.PresetQuestions, &presets)
	}
	c.JSON(http.StatusOK, gin.H{
		"enabled":          true,
		"session_id":       sess.ID,
		"agent_name":       settings.AgentName,
		"agent_avatar":     settings.AgentAvatarURL,
		"welcome_message":  settings.WelcomeMessage,
		"preset_questions": presets,
		"monthly_used":     settings.MonthlyUsed,
		"monthly_limit":    settings.MonthlyMessageLimit,
	})
}

// ─── 公开:Send (SSE) ──────────────────────────────────────────────────────

// PublicSend POST /api/v1/public/sites/:slug/chat/send
//
// body: { session_id, message, page_path }
// SSE 事件:
//
//	data: {"type":"start","citations":[...]}
//	data: {"type":"delta","text":"..."}
//	data: {"type":"finish","reason":"stop"}
//	data: {"type":"done","message_id":N}
//	data: {"type":"error","message":"..."}
func (h *ChatHandler) PublicSend(c *gin.Context) {
	slug := c.Param("slug")
	st, err := h.Sites.GetSiteForPublic(slug)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}
	settings, err := h.Chat.GetOrInitSettings(st.TenantID, st.ID)
	if err != nil || settings.Enabled == 0 {
		c.JSON(http.StatusForbidden, gin.H{"error": "chat disabled"})
		return
	}

	var req struct {
		SessionID int64  `json:"session_id" binding:"required"`
		Message   string `json:"message" binding:"required"`
		PagePath  string `json:"page_path"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	req.Message = strings.TrimSpace(req.Message)
	if len(req.Message) > 2000 {
		req.Message = req.Message[:2000]
	}

	sess, err := h.Chat.GetSession(req.SessionID)
	if err != nil || sess.SiteID != st.ID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid session"})
		return
	}

	// 月度上限检查
	_, _, over, _ := h.Chat.IncMonthlyUsed(st.ID)
	if over {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "本月对话次数已达上限,请稍后联系人工"})
		return
	}

	// 写 user message
	userMsg := &chat.Message{
		Role: chat.RoleUser, Content: req.Message,
	}
	if err := h.Chat.AppendMessage(sess.ID, userMsg); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// R11:自动识别访客消息里的联系方式并入库(企业开了 auto_capture_lead 且命中才走)。
	// 同步快速短路 + DB 错误只 log 不阻断对话(绝不因落客资失败影响回复)。
	h.maybeCaptureLeadFromMessage(c, st.TenantID, sess, settings, req.Message, req.PagePath)

	// SSE 头
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	flusher, _ := c.Writer.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	sink := &chatSink{w: c.Writer, flusher: flusher}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
	defer cancel()

	// 1. 检索知识库(只取 site_public 的 chunk)
	org := h.loadOrg(st.TenantID)
	// 改写 query:短问/含指代词的情况下,用最近对话让 LLM 输出一个独立检索词。
	// 失败回退原文,不阻塞对话。
	history12, _ := h.Chat.RecentMessages(sess.ID, 12)
	searchQuery := h.rewriteQueryForRAG(ctx, history12, req.Message, userMsg.ID)
	citations := h.searchPublicKnowledge(ctx, st.TenantID, searchQuery, settings.RAGTopK)
	sink.emit("start", map[string]any{
		"citations": citations,
		"agent":     settings.AgentName,
	})

	// 2. 拼 prompt(系统 + 历史 + 当前)
	systemPrompt := buildChatSystemPrompt(settings, org, citations, req.PagePath)
	messages := []infrallm.Message{{Role: "system", Content: systemPrompt}}
	for _, m := range history12 {
		if m.ID == userMsg.ID {
			continue // 当前 user msg 单独拼最后
		}
		messages = append(messages, infrallm.Message{Role: m.Role, Content: m.Content})
	}
	messages = append(messages, infrallm.Message{Role: "user", Content: req.Message})

	// 3. 流式调 LLM
	var fullBuf strings.Builder
	writer := newChatLLMWriter(ctx, sink, &fullBuf)
	// 传企业 tenant_id:让 AI 客服尊重企业在门户选定的 LLM 模型(org.llm_provider_id);
	// 企业未选(=0)时 modelResolver 返 0 → 回落平台默认池,行为与之前一致。
	// 不设 MaxTokens(=0):按所选模型 provider 配置的输出上限走(见 llm.resolveMaxTokens),长答复不被截断。
	llmReq := domainllm.ChatReq{TenantID: st.TenantID, Messages: messages}
	streamErr := h.LLM.Stream(ctx, llmReq, writer, func(u domainllm.Usage) {
		// usage 不发给前端(避免暴露 token 消耗细节)
		_ = u
	})

	final := strings.TrimSpace(fullBuf.String())
	if final == "" && streamErr != nil {
		sink.emit("error", map[string]any{"message": streamErr.Error()})
		return
	}

	// 4. 写 assistant message
	citJSON, _ := json.Marshal(citations)
	asstMsg := &chat.Message{
		Role:      chat.RoleAssistant,
		Content:   final,
		Citations: citJSON,
	}
	_ = h.Chat.AppendMessage(sess.ID, asstMsg)

	sink.emit("done", map[string]any{
		"message_id": asstMsg.ID,
		"finish":     "stop",
	})
}

// ─── 公开:Feedback / Lead ─────────────────────────────────────────────────

// PublicFeedback POST /api/v1/public/sites/:slug/chat/feedback
func (h *ChatHandler) PublicFeedback(c *gin.Context) {
	var req struct {
		MessageID int64  `json:"message_id" binding:"required"`
		Value     string `json:"value"` // up / down / ''
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Chat.SetFeedback(req.MessageID, req.Value); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PublicChatLead POST /api/v1/public/sites/:slug/chat/lead
//
// AI 客服中识别意向后,前端提交访客留资数据,写入 leads 表(source=chat),同时关联 session。
func (h *ChatHandler) PublicChatLead(c *gin.Context) {
	slug := c.Param("slug")
	st, err := h.Sites.GetSiteForPublic(slug)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}
	var req struct {
		SessionID int64  `json:"session_id"`
		Name      string `json:"name"`
		Phone     string `json:"phone"`
		Email     string `json:"email"`
		Message   string `json:"message"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Phone == "" && req.Email == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "phone 或 email 至少一项"})
		return
	}

	// 顺手补会话上下文(闭合 chat_sessions.lead_id 此前从不写入的 latent bug):
	// 表单留资也按 session 取 visitor_id,落库后回填 session.lead_id,让「已留资」徽标能亮。
	var visitorID string
	if req.SessionID > 0 {
		if sess, serr := h.Chat.GetSession(req.SessionID); serr == nil && sess.SiteID == st.ID {
			visitorID = sess.VisitorID
		}
	}
	l := &lead.Lead{
		TenantID:  st.TenantID,
		SiteID:    st.ID,
		Source:    lead.SourceChat,
		Name:      req.Name,
		Phone:     req.Phone,
		Email:     req.Email,
		Message:   req.Message,
		VisitorID: visitorID,
		SourceIP:  c.ClientIP(),
		UserAgent: c.Request.UserAgent(),
		Referer:   c.Request.Referer(),
	}
	if err := h.Leads.Create(l); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.SessionID > 0 {
		_ = h.Chat.SetSessionLead(req.SessionID, l.ID, st.TenantID)
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "id": l.ID})
}

// maybeCaptureLeadFromMessage 从访客消息确定性抽取联系方式并落客资(R11)。
//
// 去重三级:① 本会话已关联客资 → 补充(enrich)不新建;② 同访客/同号码已有客资 → 复用并关联本会话;
// ③ 否则新建 source=chat_auto。任何 DB 错误只 log 不阻断对话(它跑在发消息热路径上)。
func (h *ChatHandler) maybeCaptureLeadFromMessage(c *gin.Context, tenantID int64, sess *chat.Session, settings *chat.Settings, message, pagePath string) {
	if h.Leads == nil || settings == nil || settings.AutoCaptureLead != 1 {
		return
	}
	if !contacts.HasContact(message) {
		return // 快速短路:无联系方式不抽取
	}
	r := contacts.Extract(message)
	phone := contacts.First(r.Phones)
	email := contacts.First(r.Emails)
	wechat := contacts.First(r.Wechats)
	if phone == "" && email == "" && wechat == "" {
		return
	}

	// ① 本会话已绑客资 → enrich
	if sess.LeadID > 0 {
		if err := h.Leads.EnrichFromChat(tenantID, sess.LeadID, phone, email, message); err != nil {
			log.Printf("[chat] enrich lead from message failed: %v", err)
		}
		return
	}
	// ② 同访客/同号码已有客资 → 复用 + 关联本会话
	if existing, err := h.Leads.FindRecentByVisitorOrContact(tenantID, sess.VisitorID, phone, email); err == nil && existing != nil {
		_ = h.Leads.EnrichFromChat(tenantID, existing.ID, phone, email, message)
		_ = h.Chat.SetSessionLead(sess.ID, existing.ID, tenantID)
		return
	}
	// ③ 新建
	extra, _ := json.Marshal(map[string]any{"auto": true, "from": "chat", "session_id": sess.ID, "wechat": wechat})
	l := &lead.Lead{
		TenantID:  tenantID,
		SiteID:    sess.SiteID,
		PagePath:  pagePath,
		GoalID:    settings.ConversionGoalID,
		Source:    lead.SourceChatAuto,
		Phone:     phone,
		Email:     email,
		Message:   message,
		Extra:     extra,
		VisitorID: sess.VisitorID,
		SourceIP:  c.ClientIP(),
		UserAgent: c.Request.UserAgent(),
		Referer:   c.Request.Referer(),
	}
	if err := h.Leads.Create(l); err != nil {
		log.Printf("[chat] auto-create lead from message failed: %v", err)
		return
	}
	_ = h.Chat.SetSessionLead(sess.ID, l.ID, tenantID)
}

// ─── portal:配置 ──────────────────────────────────────────────────────────

// PortalGetSettings GET /api/v1/portal/sites/:id/chat-settings
func (h *ChatHandler) PortalGetSettings(c *gin.Context) {
	cl := middleware.MustClaims(c)
	siteID, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if _, err := h.Sites.GetSite(cl.TenantID, siteID); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}
	s, err := h.Chat.GetOrInitSettings(cl.TenantID, siteID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, s)
}

// PortalGeneratePresets POST /api/v1/portal/sites/:id/chat-settings/generate-presets
//
// 让 LLM 基于企业资料 + 知识库片段产出 4-6 个高价值预设问题(访客常问的)。
// 不直接落库,前端拿到后用户可挑/改/再生成。
func (h *ChatHandler) PortalGeneratePresets(c *gin.Context) {
	cl := middleware.MustClaims(c)
	siteID, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if _, err := h.Sites.GetSite(cl.TenantID, siteID); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "LLM 未就绪"})
		return
	}

	org := h.loadOrg(cl.TenantID)
	orgCtx := aiprompt.OrgContext{}
	if org != nil {
		orgCtx = aiprompt.OrgContext{
			Name:     firstNonEmptyStr(org.DisplayName, org.Name),
			Industry: org.Industry, Description: org.Description,
		}
	}
	kbQuery := orgCtx.Industry + " " + orgCtx.Description
	kbSection := aiprompt.LoadKnowledgeSnippets(c.Request.Context(), h.Knowledge, cl.TenantID, kbQuery, 6)

	prompt := `# 角色
你是企业「` + orgCtx.Name + `」AI 客服策略师。

# 任务
基于"企业资料 + 知识库片段",产出 4-6 个【访客在官网最可能问的问题】,放在客服 widget 首次打开时作快捷按钮。
` + orgCtx.Section() + kbSection + `
# 硬约束
1. 每条 6-18 个汉字,**疑问句**,口语化,真实访客视角(不是企业内部话术)
2. 覆盖不同意图:基础信息 / 价格 / 试用 / 联系 / 服务范围 / 案例 等,不要全集中在一个维度
3. 不要重复语义
4. 输出 JSON 数组,严格如:["你们能做什么?","价格多少?","可以试用吗?"]
5. **只输出 JSON 数组,不要任何前缀、解释、围栏**
` + aiprompt.JSONStrictTail

	text, err := h.LLM.GenerateText(c.Request.Context(), cl.TenantID, prompt)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	text = strings.TrimSpace(text)
	// 去 code fence
	for _, pre := range []string{"```json", "```JSON", "```"} {
		text = strings.TrimPrefix(text, pre)
	}
	text = strings.TrimSuffix(text, "```")
	text = strings.TrimSpace(text)

	var items []string
	if err := json.Unmarshal([]byte(text), &items); err != nil {
		c.JSON(http.StatusOK, gin.H{"items": []string{}, "raw": text, "error": "AI 输出非 JSON 数组"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// PortalSaveSettings PUT /api/v1/portal/sites/:id/chat-settings
func (h *ChatHandler) PortalSaveSettings(c *gin.Context) {
	cl := middleware.MustClaims(c)
	siteID, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if _, err := h.Sites.GetSite(cl.TenantID, siteID); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}
	var req chat.Settings
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	req.SiteID = siteID
	req.TenantID = cl.TenantID
	if err := h.Chat.SaveSettings(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PortalListSessions GET /api/v1/portal/chat-sessions
func (h *ChatHandler) PortalListSessions(c *gin.Context) {
	cl := middleware.MustClaims(c)
	opts := chat.SessionListOpts{
		TenantID: cl.TenantID,
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 20),
	}
	if s := c.Query("site_id"); s != "" {
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			opts.SiteID = v
		}
	}
	rows, total, err := h.Chat.ListSessions(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// PortalSessionMessages GET /api/v1/portal/chat-sessions/:sid/messages
func (h *ChatHandler) PortalSessionMessages(c *gin.Context) {
	cl := middleware.MustClaims(c)
	sid, _ := strconv.ParseInt(c.Param("sid"), 10, 64)
	sess, err := h.Chat.GetSession(sid)
	if err != nil || sess.TenantID != cl.TenantID {
		c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
		return
	}
	msgs, err := h.Chat.RecentMessages(sid, 200)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"session": sess, "messages": msgs})
}

// ─── 内部辅助 ─────────────────────────────────────────────────────────────

func (h *ChatHandler) loadOrg(tenantID int64) *tenant.Organization {
	if h.Tenants == nil {
		return nil
	}
	o, _ := h.Tenants.Get(tenantID)
	return o
}

// rewriteQueryForRAG 在用户当前消息"短/含指代词"时,让 LLM 把它改写成独立检索词。
//
// 触发条件:
//   - 字符数 < 6 (rune),如"价格?""试试""能不能"
//   - 含中文指代词("它""这个""那个""刚才""上面""前面")
//   - 含英文指代词("it ""this ""that ""prev ")
//
// 失败/超时/输出非法 → 返回原文,绝不阻塞对话。
// 5s 超时硬上限,避免 RAG 改写拖慢首字延迟。
func (h *ChatHandler) rewriteQueryForRAG(ctx context.Context, history []chat.Message, current string, currentID int64) string {
	current = strings.TrimSpace(current)
	if current == "" || h.LLM == nil {
		return current
	}
	if !needRewrite(current) {
		return current
	}
	// 收集最近最多 3 轮非当前消息作为上下文
	turns := make([]chat.Message, 0, 6)
	for i := len(history) - 1; i >= 0 && len(turns) < 6; i-- {
		m := history[i]
		if m.ID == currentID {
			continue
		}
		turns = append([]chat.Message{m}, turns...)
	}
	if len(turns) == 0 {
		return current
	}

	var b strings.Builder
	b.WriteString("# 任务\n")
	b.WriteString("基于以下最近对话上下文,把【最后一条用户问题】改写成可用于知识库语义检索的独立检索词。\n\n")
	b.WriteString("# 改写要求\n")
	b.WriteString("1. 必须自含完整意思,任何代词(它/这个/那个/前面)都要换成具体实体\n")
	b.WriteString("2. 5-30 个字,中文为主,只输出检索词本身,不要解释、不要标点、不要前缀\n")
	b.WriteString("3. 若上下文不足以判断指代,直接原样返回最后一条用户问题\n\n")
	b.WriteString("# 最近对话\n")
	for _, m := range turns {
		role := m.Role
		if role == chat.RoleUser {
			role = "用户"
		} else {
			role = "客服"
		}
		fmt.Fprintf(&b, "%s:%s\n", role, truncateRune(m.Content, 200))
	}
	fmt.Fprintf(&b, "用户:%s\n\n# 检索词", current)

	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := h.LLM.GenerateText(rctx, 0, b.String())
	if err != nil {
		return current
	}
	out = strings.TrimSpace(out)
	// 去掉常见多余字符与围栏
	out = strings.TrimPrefix(out, "检索词:")
	out = strings.TrimPrefix(out, "检索词：")
	out = strings.Trim(out, "`\"' \n")
	if out == "" || runeLen(out) > 80 {
		return current
	}
	return out
}

// needRewrite 判断 query 是否需要改写。
func needRewrite(q string) bool {
	if runeLen(q) < 6 {
		return true
	}
	deictics := []string{"它", "他", "她", "这个", "那个", "这", "那", "刚才", "刚刚", "上面", "前面",
		"上一个", "上次", "之前", "支持吗", " it ", " this ", " that ", "prev"}
	lo := strings.ToLower(q)
	for _, d := range deictics {
		if strings.Contains(lo, d) {
			return true
		}
	}
	return false
}

func runeLen(s string) int { return len([]rune(s)) }

// searchPublicKnowledge 检索知识库,严格按 visibility='site_public' 过滤。
//
// 流程:
//  1. svc.SearchWithOptions 不带 WhereVisibility,先取候选(TopK*3),只设 MinScore + DedupByItem
//     —— 这样做是为了向后兼容:升级前的 chunks 在 chromem 里没有 visibility metadata,
//     若直接用 chromem where 过滤会把它们误杀。等所有数据 reembed 之后才能切到 chromem 主路径。
//  2. SQL FilterPublicChunks 二次过滤,把 internal_only 的剔掉(主路径,可靠)
//  3. 截到 topK 返回
//
// 这是 AI 客服安全边界的核心:企业未明确标记 site_public 的资料绝不进 LLM 上下文。
func (h *ChatHandler) searchPublicKnowledge(ctx context.Context, tenantID int64, query string, topK int) []map[string]any {
	if h.Knowledge == nil || query == "" {
		return nil
	}
	if topK <= 0 || topK > 10 {
		topK = 5
	}
	hits, err := h.Knowledge.SearchWithOptions(ctx, tenantID, query, knowledge.SearchOptions{
		TopK:                topK,
		MinScore:            0.30,
		DedupByItem:         true,
		MaxPerItem:          2,
		CandidateMultiplier: 3,
	})
	if err != nil || len(hits) == 0 {
		return nil
	}
	itemIDs := make([]int64, 0, len(hits))
	chunkIdxs := make([]int, 0, len(hits))
	for _, hit := range hits {
		itemIDs = append(itemIDs, hit.ItemID)
		chunkIdxs = append(chunkIdxs, hit.ChunkIndex)
	}
	allowMap, ferr := h.Knowledge.FilterPublicChunks(tenantID, itemIDs, chunkIdxs)
	if ferr != nil {
		// 过滤失败:严格策略,直接拒掉所有 hit(防错杀,但保隐私)
		return nil
	}
	out := make([]map[string]any, 0, topK)
	idx := 1
	for _, hit := range hits {
		if len(out) >= topK {
			break
		}
		if inner := allowMap[hit.ItemID]; inner == nil || !inner[hit.ChunkIndex] {
			continue
		}
		out = append(out, map[string]any{
			"index":   idx,
			"title":   hit.ItemTitle,
			"snippet": truncateRune(hit.Content, 200),
		})
		idx++
	}
	return out
}

// buildChatSystemPrompt 拼 AI 客服 system prompt。
func buildChatSystemPrompt(settings *chat.Settings, org *tenant.Organization, citations []map[string]any, pagePath string) string {
	orgCtx := aiprompt.OrgContext{}
	if org != nil {
		orgCtx = aiprompt.OrgContext{
			Name:     firstNonEmptyStr(org.DisplayName, org.Name),
			Industry: org.Industry, Description: org.Description, LogoURL: org.LogoURL,
		}
	}

	var citSection strings.Builder
	if len(citations) > 0 {
		citSection.WriteString("\n【可引用的知识库片段】(回答时尽量带上 [编号] 标注来源)\n")
		for _, ct := range citations {
			fmt.Fprintf(&citSection, "[%v] %v:%v\n", ct["index"], ct["title"], ct["snippet"])
		}
	}

	extra := strings.TrimSpace(settings.SystemPromptExtra)
	if extra != "" {
		extra = "\n【企业自定义指令】\n" + extra + "\n"
	}

	return `# 角色
你是企业「` + orgCtx.Name + `」的官方 AI 客服(代号 ` + settings.AgentName + `)。

# 任务
基于"企业资料 + 知识库片段 + 对话历史"回答访客的问题。

` + orgCtx.Section() + extra + citSection.String() + `

# 当前访客上下文
- 浏览路径:` + pagePath + `

# 硬约束
1. 必须基于上方"企业资料"和"知识库片段"作答,不要编造资料中没有的信息
2. 若问题超出能回答的范围,礼貌承认,然后引导留资
3. 回答时尽量引用 [1][2] 标注来源
4. 永远不要伪装成真人。被问"你是不是真人?"时,坦率回答"我是 AI 助手"
5. 不输出 markdown 围栏,纯文本即可
6. 默认中文;访客用什么语言,你就用什么语言

# 转化目标(主动贪婪)
如果访客表现出"想了解价格 / 想试用 / 想方案 / 想联系人工"等高意向,回答完问题后**主动**邀请留下联系方式:
"如果您希望我们的顾问为您准备一份具体方案,能留个手机号吗?"
**只在确认高意向时这么做,不要每条回复都问。**`
}

// pathMatchTriggers 判断 pagePath 是否在 trigger_pages 白名单内。
// triggerPages 空 → 全站匹配。
func pathMatchTriggers(triggerPages json.RawMessage, pagePath string) bool {
	if len(triggerPages) == 0 {
		return true
	}
	var patterns []string
	if err := json.Unmarshal(triggerPages, &patterns); err != nil || len(patterns) == 0 {
		return true
	}
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.HasSuffix(p, "/*") {
			if strings.HasPrefix(pagePath, strings.TrimSuffix(p, "/*")) {
				return true
			}
		} else if p == pagePath {
			return true
		}
	}
	return false
}

// ─── SSE Sink + LLM Writer 适配 ──────────────────────────────────────────

type chatSink struct {
	w       io.Writer
	flusher http.Flusher
	mu      sync.Mutex
}

func (s *chatSink) emit(typ string, payload map[string]any) {
	if payload == nil {
		payload = map[string]any{}
	}
	payload["type"] = typ
	b, _ := json.Marshal(payload)
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.w, "data: %s\n\n", string(b))
	if s.flusher != nil {
		s.flusher.Flush()
	}
}

// chatLLMWriter 把 LLM 流式 chunk 转发到 chatSink + 同步累积到 buf。
//
// LLM Service 的 StreamWriter 协议:WriteChunk 接收 SSE chunk 原始字符串(通常是 JSON
// {"delta":"...", "finish":"..."}),我们这里 unmarshal 后转发到前端 SSE。
type chatLLMWriter struct {
	ctx  context.Context
	sink *chatSink
	buf  *strings.Builder
}

func newChatLLMWriter(ctx context.Context, sink *chatSink, buf *strings.Builder) *chatLLMWriter {
	return &chatLLMWriter{ctx: ctx, sink: sink, buf: buf}
}

type chatChunkPayload struct {
	Delta  string `json:"delta,omitempty"`
	Finish string `json:"finish,omitempty"`
}

func (w *chatLLMWriter) WriteChunk(data string) error {
	s := strings.TrimSpace(data)
	if s == "" || s == "[DONE]" || strings.HasPrefix(s, ":") {
		return nil
	}
	var p chatChunkPayload
	if err := json.Unmarshal([]byte(s), &p); err != nil {
		// 解析失败兜底:把原文当 delta(避免完全丢失)
		w.buf.WriteString(s)
		w.sink.emit("delta", map[string]any{"text": s})
		return nil
	}
	if p.Delta != "" {
		w.buf.WriteString(p.Delta)
		w.sink.emit("delta", map[string]any{"text": p.Delta})
	}
	if p.Finish != "" {
		w.sink.emit("finish", map[string]any{"reason": p.Finish})
	}
	return nil
}

func (w *chatLLMWriter) Flush()                {}
func (w *chatLLMWriter) Done() <-chan struct{} { return w.ctx.Done() }

// ─── utils ───────────────────────────────────────────────────────────────

func firstNonEmptyStr(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// truncateRune 按 rune 截断中文友好。
// 历史上定义在 article.go,自动配图代码搬到 domain/articlecover 后这里收纳实现。
func truncateRune(s string, n int) string {
	if n <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}
