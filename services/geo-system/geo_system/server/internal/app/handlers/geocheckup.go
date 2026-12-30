// geocheckup.go GEO 体检报告 handlers(售前:给还不是客户的公司做严格版 AI 体检)。
//
// 产品定调(2026-07-09):体检是【售前】动作 —— 对象尚未入驻,没有企业资料、没有已登录的
// 测评账号、更不该消耗任何企业的算力。因此:
//   - 体检对象 = 发起方手填的「公司/品牌词 + 行业」,不选企业;
//   - 执行账号 = 发起方【自己】登录维护的 AI 账号池(账号管理与交互式登录经
//     /admin|/agent 的 metric-ops 路由复用 metric 的同一批 handler);
//   - metric 任务建在发起方的操作租户名下,跳过企业认证门禁且不计费(见 metric.StartTask)。
//
// 双入口:
//   - 中心代理(agent 端,/api/v1/agent/geo-checkup*):须超管授予 geo_checkup_enabled 能力位;
//     操作租户 = 代理自己的组织(org_type=agent)。
//   - 节点代理/中心超管(admin 端,/api/v1/admin/geo-checkup*):super_admin 即放行;
//     操作租户 = 懒创建的内部售前工作台组织(org_type=internal,tenant.EnsureOperatorOrg)。
//
// 0172 双轨对齐(对齐 sale 版客户 GEO 分析报告):一次体检 = 两个并行 metric 任务 ——
//   - 曝光轨:LLM 生成【不含品牌名】的求推荐型搜索词(unbranded+direct),测 AI 会不会主动推荐;
//   - 口碑轨:5 道带品牌名的严格负面探针(branded+direct,原有逻辑不变),测负面风险。
// 两轨都终态后,后台把全部真实回答 + 确定性统计交给 LLM 产出体检综合报告(6 维度锚点评分/
// 竞品识别/优化建议/结构化汇总),落 geo_checkups.report_json;负面三期定级仍为确定性词表扫描。
// 完整报告经体检专属 PDF 导出(封面/汇总/两轨明细/附录截图,白标按归属解析)。
package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/branding"
	"github.com/yuanxujie/geo-system/internal/domain/geocheckup"
	"github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

type GeoCheckupHandler struct {
	Tenants  *tenant.Service
	Metric   *metric.Service
	Checkups *geocheckup.Service
	LLM      *llm.Service
	// Settings/Branding 供体检 PDF 白标(出品方名/logo/联系方式),口径同 MetricHandler.pdfBranding。
	Settings *systemsettings.Service
	Branding *branding.Service
	Log      *zap.Logger
}

// resolveOperator 双入口共用的「操作租户」解析+鉴权:
// agentMode=true(agent 端):调用方须是已获 geo_checkup_enabled 授权的代理 → 操作租户=代理自己;
// agentMode=false(admin 端):super_admin 即放行 → 操作租户=内部售前工作台组织(懒创建)。
func (h *GeoCheckupHandler) resolveOperator(c *gin.Context, agentMode bool) (int64, bool) {
	cl := middleware.MustClaims(c)
	if !agentMode {
		if jwt.Role(cl.Role) != jwt.RoleSuperAdmin {
			c.JSON(http.StatusForbidden, gin.H{"error": "仅超级管理员可操作"})
			return 0, false
		}
		id, err := h.Tenants.EnsureOperatorOrg()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "初始化售前体检工作台失败:" + err.Error()})
			return 0, false
		}
		return id, true
	}
	ag, err := h.Tenants.Get(cl.TenantID)
	if err != nil || ag == nil || ag.OrgType != "agent" || ag.GeoCheckupEnabled != 1 {
		c.JSON(http.StatusForbidden, gin.H{"error": "GEO 体检报告功能未对本代理开通,请联系平台开通", "code": "geo_checkup_disabled"})
		return 0, false
	}
	return cl.TenantID, true
}

// runReq 发起体检请求体(售前:公司资料全部手填,没有企业可回落)。
type runReq struct {
	// BrandName 体检对象的公司/品牌词,必填。
	BrandName string `json:"brand_name"`
	// Industry 行业(可空):曝光轨出题提示 +「和同行比」探针的问法限定。
	Industry string `json:"industry"`
	// KeywordCount 曝光轨求推荐搜索词数(1~10,默认 5;档位与 sale 版一致)。
	KeywordCount int `json:"keyword_count"`
}

// runFor 双入口共用的发起逻辑:LLM 出题 → 建曝光/口碑两个任务 → 双双启动 → 落记录。
func (h *GeoCheckupHandler) runFor(c *gin.Context, agentMode bool) {
	cl := middleware.MustClaims(c)
	operator, ok := h.resolveOperator(c, agentMode)
	if !ok {
		return
	}
	var req runReq
	_ = c.ShouldBindJSON(&req)
	brand := strings.TrimSpace(req.BrandName)
	if brand == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请填写体检对象的公司/品牌词"})
		return
	}
	industry := strings.TrimSpace(req.Industry)
	kwCount := geocheckup.ClampKeywordCount(req.KeywordCount)

	// 平台预检:发起方自己已登录(未过期)的测评平台账号;没有就明确提示先在本页登录。
	accounts, err := h.Metric.ListAccounts(c.Request.Context(), operator)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取自有测评账号失败:" + err.Error()})
		return
	}
	seen := map[string]bool{}
	platforms := make([]string, 0, 4)
	for _, a := range accounts {
		if a.Status == "expired" || seen[a.PlatformCode] {
			continue
		}
		seen[a.PlatformCode] = true
		platforms = append(platforms, a.PlatformCode)
	}
	if len(platforms) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "还没有可用的 AI 测评账号。请先在本页「AI 账号管理」登录或粘贴 Cookie 添加至少一个平台账号,再发起体检",
			"code":  "no_metric_accounts",
		})
		return
	}

	// 0) 曝光轨出题:LLM 按品牌+行业生成【不含品牌名】的求推荐型搜索词(对齐 sale 版方法论)。
	//    出题最长可到几十秒,单独给 90s 超时;失败直接拒绝发起(不出半截体检)。
	kwCtx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
	defer cancel()
	plan, err := geocheckup.GenerateKeywords(kwCtx, h.LLM, operator, brand, industry, kwCount)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "曝光轨 AI 出题失败:" + err.Error() + ";请确认平台已配置可用的大模型(API 服务商)后重试"})
		return
	}
	// 行业以运营方手填优先;没填则采纳 LLM 识别结果落快照(仅影响展示与「和同行比」问法)。
	if industry == "" && plan.Industry != "" && plan.Industry != "未识别" {
		industry = plan.Industry
	}

	// 1) 建曝光轨任务(unbranded+direct):BrandName 仍传品牌 —— metric 的提及检测
	//    (prober/insights)靠它判断"回答是否提到了本品牌",这是提及率统计的数据源。
	visTask, err := h.Metric.CreateTask(c.Request.Context(), metric.CreateTaskInput{
		TenantID:      operator,
		UserID:        cl.UserID,
		Name:          "GEO体检·曝光 · " + brand + " · " + time.Now().Format("2006-01-02"),
		BrandName:     brand,
		Platforms:     platforms,
		QuestionCount: len(plan.Keywords),
		QuestionMode:  "direct", // 搜索词已由体检出题生成,不再走 metric 出题
		EvalKind:      metric.EvalKindUnbranded,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "创建曝光轨任务失败:" + err.Error()})
		return
	}
	cleanup := func(reason string, taskIDs ...int64) {
		for _, id := range taskIDs {
			if id <= 0 {
				continue
			}
			if derr := h.Metric.DeleteTask(context.Background(), operator, id); derr != nil && h.Log != nil {
				h.Log.Warn("geocheckup: 发起失败清理任务未成功", zap.Int64("task_id", id), zap.String("reason", reason), zap.Error(derr))
			}
		}
	}
	visQuestions := make([]*metric.Question, 0, len(plan.Keywords))
	for _, kw := range plan.Keywords {
		visQuestions = append(visQuestions, &metric.Question{
			Question:  kw,
			Intent:    "GEO体检 · 曝光求推荐探针",
			Dimension: "geo_checkup_visibility",
		})
	}
	if err := h.Metric.UpdateQuestions(c.Request.Context(), operator, visTask.ID, visQuestions); err != nil {
		cleanup("write vis questions failed", visTask.ID)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "写入曝光轨搜索词失败:" + err.Error()})
		return
	}

	// 2) 建口碑轨任务(branded+direct):固定 5 道严格负面探针,原有逻辑不变。
	probes := geocheckup.ProbeQuestions(brand, industry)
	repTask, err := h.Metric.CreateTask(c.Request.Context(), metric.CreateTaskInput{
		TenantID:      operator,
		UserID:        cl.UserID,
		Name:          "GEO体检·口碑 · " + brand + " · " + time.Now().Format("2006-01-02"),
		BrandName:     brand,
		Platforms:     platforms,
		QuestionCount: len(probes),
		QuestionMode:  "direct",
		EvalKind:      metric.EvalKindBranded,
	})
	if err != nil {
		cleanup("create rep task failed", visTask.ID)
		c.JSON(http.StatusBadRequest, gin.H{"error": "创建口碑轨任务失败:" + err.Error()})
		return
	}
	repQuestions := make([]*metric.Question, 0, len(probes))
	for _, qtext := range probes {
		repQuestions = append(repQuestions, &metric.Question{
			Question:  qtext,
			Intent:    "GEO体检 · 口碑负面探针",
			Dimension: "geo_checkup",
		})
	}
	if err := h.Metric.UpdateQuestions(c.Request.Context(), operator, repTask.ID, repQuestions); err != nil {
		cleanup("write rep questions failed", visTask.ID, repTask.ID)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "写入体检提问词失败:" + err.Error()})
		return
	}

	// 3) 双双启动(运营方租户在 metric 内跳过企业门禁与计费;失败清理后原样回给发起方)。
	if err := h.Metric.StartTask(c.Request.Context(), operator, visTask.ID); err != nil {
		cleanup("start vis failed", visTask.ID, repTask.ID)
		c.JSON(http.StatusBadRequest, gin.H{"error": "启动曝光轨失败:" + err.Error()})
		return
	}
	if err := h.Metric.StartTask(c.Request.Context(), operator, repTask.ID); err != nil {
		// 曝光轨已在跑:口碑轨启动失败仍整单拒绝,避免出「半截体检」;曝光轨任务一并清理。
		cleanup("start rep failed", visTask.ID, repTask.ID)
		c.JSON(http.StatusBadRequest, gin.H{"error": "启动口碑轨失败:" + err.Error()})
		return
	}

	// 4) 落发起记录(列史/看结果用)。
	patterns, _ := json.Marshal(plan.SearchPatterns)
	rec := &geocheckup.Record{
		AgentTenantID:    operator,
		CustomerTenantID: 0, // 售前:无目标企业
		TaskID:           repTask.ID,
		VisibilityTaskID: visTask.ID,
		BrandName:        brand,
		Industry:         industry,
		KeywordCount:     len(plan.Keywords),
		IndustryAnalysis: plan.IndustryAnalysis,
		SearchPatterns:   string(patterns),
		CreatedBy:        cl.UserID,
	}
	if err := h.Checkups.Create(rec); err != nil && h.Log != nil {
		// 任务已在跑,记录失败只影响列史;warn 留痕不回滚。
		h.Log.Warn("geocheckup: 落发起记录失败", zap.Int64("task_id", repTask.ID), zap.Error(err))
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":                 true,
		"checkup":            rec,
		"task_id":            repTask.ID,
		"visibility_task_id": visTask.ID,
		"platforms":          platforms,
		"plan": gin.H{
			"industry":          industry,
			"industry_analysis": plan.IndustryAnalysis,
			"search_patterns":   plan.SearchPatterns,
			"keywords":          plan.Keywords,
		},
	})
}

// ── 详情视图 ─────────────────────────────────────────────────────────────

// trackView 单轨(曝光/口碑)任务状态摘要。
type trackView struct {
	TaskID   int64  `json:"task_id"`
	Status   string `json:"status"`
	Progress uint8  `json:"progress"`
	Answered int    `json:"answered"`
	Total    int    `json:"total"`
	Missing  bool   `json:"missing,omitempty"` // 任务被删
}

// kwItemView 曝光轨「一个搜索词在一个平台」的执行明细(回答全文+截图+提及)。
type kwItemView struct {
	QueryID    int64  `json:"query_id"`
	Platform   string `json:"platform"`
	Status     string `json:"status"`
	Mentioned  bool   `json:"mentioned"`
	Response   string `json:"response_text,omitempty"`
	Screenshot string `json:"screenshot_file,omitempty"`
	ShareURL   string `json:"share_url,omitempty"`
	Error      string `json:"error,omitempty"`
}

// keywordView 曝光轨一个搜索词的跨平台对照。
type keywordView struct {
	Keyword   string       `json:"keyword"`
	Mentioned bool         `json:"mentioned"`
	Items     []kwItemView `json:"items"`
}

// probeItemView 口碑轨「一道探针在一个平台」的执行明细(负面标记+回答全文+截图)。
type probeItemView struct {
	QueryID    int64    `json:"query_id"`
	Platform   string   `json:"platform"`
	Status     string   `json:"status"`
	Strong     []string `json:"strong,omitempty"`
	Mild       []string `json:"mild,omitempty"`
	Response   string   `json:"response_text,omitempty"`
	Screenshot string   `json:"screenshot_file,omitempty"`
	ShareURL   string   `json:"share_url,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// probeView 口碑轨一道探针的跨平台对照。
type probeView struct {
	Question string          `json:"question"`
	Items    []probeItemView `json:"items"`
}

func isTerminalStatus(s string) bool {
	return s == "done" || s == "failed" || s == "cancelled"
}

func screenshotBase(p string) string {
	if strings.TrimSpace(p) == "" {
		return ""
	}
	return filepath.Base(p)
}

// checkupView 把体检记录 + 两轨任务态 + 负面定级 + 综合报告汇总成发起方视图。
// autoGen=true 时(详情被查看)顺带触发缺失报告的后台生成。
func (h *GeoCheckupHandler) checkupView(c *gin.Context, rec *geocheckup.Record, autoGen bool) gin.H {
	out := gin.H{"checkup": rec}

	// ── 口碑轨(历史 TaskID,兼容旧版单轨记录) ──
	repDetail, err := h.Metric.GetTaskDetail(c.Request.Context(), rec.TaskTenantID(), rec.TaskID)
	repMissing := err != nil || repDetail == nil || repDetail.Task == nil

	// ── 曝光轨(0172;旧记录 VisibilityTaskID=0 无此轨) ──
	var visDetail *metric.TaskDetail
	visMissing := false
	if rec.VisibilityTaskID > 0 {
		visDetail, err = h.Metric.GetTaskDetail(c.Request.Context(), rec.TaskTenantID(), rec.VisibilityTaskID)
		visMissing = err != nil || visDetail == nil || visDetail.Task == nil
	}

	if repMissing && (rec.VisibilityTaskID <= 0 || visMissing) {
		out["task_missing"] = true // 任务全被删:记录仍在,前端提示重新发起
		return out
	}

	// 两轨状态摘要 + 合成总状态/进度。
	tracks := map[string]*trackView{}
	if !repMissing {
		tracks["reputation"] = buildTrackView(rec.TaskID, repDetail)
	} else {
		tracks["reputation"] = &trackView{TaskID: rec.TaskID, Missing: true, Status: "missing"}
	}
	if rec.VisibilityTaskID > 0 {
		if !visMissing {
			tracks["visibility"] = buildTrackView(rec.VisibilityTaskID, visDetail)
		} else {
			tracks["visibility"] = &trackView{TaskID: rec.VisibilityTaskID, Missing: true, Status: "missing"}
		}
	}
	out["reputation"] = tracks["reputation"]
	if v, okv := tracks["visibility"]; okv {
		out["visibility"] = v
	}
	combined, progress := combineTracks(tracks)
	out["status"] = combined // 保持旧字段语义:前端据此判终态
	out["progress"] = progress

	if !repMissing {
		out["platforms"] = repDetail.Task.Platforms
		out["created_at"] = repDetail.Task.CreatedAt
	} else if visDetail != nil && visDetail.Task != nil {
		out["platforms"] = visDetail.Task.Platforms
		out["created_at"] = visDetail.Task.CreatedAt
	}

	// 出题快照(行业分析/搜索意图维度)。
	var patterns []string
	if strings.TrimSpace(rec.SearchPatterns) != "" {
		_ = json.Unmarshal([]byte(rec.SearchPatterns), &patterns)
	}
	out["plan"] = gin.H{
		"keyword_count":     rec.KeywordCount,
		"industry_analysis": rec.IndustryAnalysis,
		"search_patterns":   patterns,
	}

	// ── 口碑轨:确定性负面扫描(宁可误报请人工复核,不漏报) ──
	answered := 0
	var hits []geocheckup.NegHit
	if !repMissing {
		qText := map[int64]string{}
		for _, q := range repDetail.Questions {
			qText[q.ID] = q.Question
		}
		hits = make([]geocheckup.NegHit, 0, len(repDetail.Queries))
		for _, qr := range repDetail.Queries {
			if strings.TrimSpace(qr.ResponseText) == "" {
				continue
			}
			answered++
			strong, mild := geocheckup.ScanAnswer(qr.ResponseText)
			hits = append(hits, geocheckup.NegHit{
				QueryID:  qr.ID,
				Platform: qr.PlatformCode,
				Question: qText[qr.QuestionID],
				Strong:   strong,
				Mild:     mild,
				Excerpt:  geocheckup.Excerpt(qr.ResponseText, 160),
				ShareURL: qr.ShareURL,
			})
		}
		out["probes"] = buildProbeViews(repDetail)
	}
	level := geocheckup.GradeLevel(hits)
	meta := geocheckup.LevelMeta[level]
	out["answered"] = answered
	out["hits"] = hits
	out["neg_level"] = level
	out["neg_level_label"] = meta.Label
	out["advice"] = meta.Advice

	// ── 曝光轨:逐词跨平台对照(回答全文+截图+提及) ──
	if visDetail != nil && visDetail.Task != nil {
		out["keywords"] = buildKeywordViews(rec.BrandName, visDetail)
	}

	// ── 综合报告(LLM) ──
	out["report_status"] = rec.ReportStatus
	out["report_error"] = rec.ReportError
	if strings.TrimSpace(rec.ReportJSON) != "" {
		var rep geocheckup.Report
		if err := json.Unmarshal([]byte(rec.ReportJSON), &rep); err == nil {
			out["report"] = &rep
		}
	}
	// 详情被查看时顺带触发缺失报告的后台生成(仅新版双轨记录;DB 抢锁防并发)。
	if autoGen && h.shouldAutoGenerate(rec, tracks) {
		h.spawnReportGeneration(rec.ID, rec.AgentTenantID, false)
		if rec.ReportStatus == "" {
			out["report_status"] = "generating"
		}
	}
	return out
}

func buildTrackView(taskID int64, d *metric.TaskDetail) *trackView {
	tv := &trackView{TaskID: taskID, Status: d.Task.Status, Progress: d.Task.Progress, Total: len(d.Queries)}
	for _, q := range d.Queries {
		if strings.TrimSpace(q.ResponseText) != "" {
			tv.Answered++
		}
	}
	return tv
}

// combineTracks 合成总状态:任一轨活跃 → running;全终态且至少一轨 done → done;
// 否则(全终态全非 done / 全 missing)→ failed。进度=存在轨的均值。
func combineTracks(tracks map[string]*trackView) (string, int) {
	anyActive := false
	anyDone := false
	sum, n := 0, 0
	for _, t := range tracks {
		if t == nil {
			continue
		}
		if t.Missing {
			continue
		}
		n++
		sum += int(t.Progress)
		if !isTerminalStatus(t.Status) {
			anyActive = true
		} else if t.Status == "done" {
			anyDone = true
		}
	}
	progress := 0
	if n > 0 {
		progress = sum / n
	}
	switch {
	case anyActive:
		return "running", progress
	case anyDone:
		return "done", 100
	default:
		return "failed", progress
	}
}

// buildKeywordViews 曝光轨 questions×queries → 逐词跨平台对照视图。
// 提及判定双保险:metric prober 的 MentionedBrand(关键词匹配) OR 体检自己的品牌针匹配
// (brandNeedles 含去后缀/去括号简称,补 prober 词形不匹配的漏)。
func buildKeywordViews(brand string, d *metric.TaskDetail) []keywordView {
	byQuestion := map[int64][]kwItemView{}
	for _, qr := range d.Queries {
		item := kwItemView{
			QueryID:    qr.ID,
			Platform:   qr.PlatformCode,
			Status:     qr.Status,
			Mentioned:  qr.MentionedBrand == 1 || geocheckup.BrandMentioned(qr.ResponseText, brand),
			Response:   qr.ResponseText,
			Screenshot: screenshotBase(qr.ScreenshotPath),
			ShareURL:   qr.ShareURL,
			Error:      qr.Error,
		}
		byQuestion[qr.QuestionID] = append(byQuestion[qr.QuestionID], item)
	}
	out := make([]keywordView, 0, len(d.Questions))
	for _, q := range d.Questions {
		kv := keywordView{Keyword: q.Question, Items: byQuestion[q.ID]}
		for _, it := range kv.Items {
			if it.Mentioned {
				kv.Mentioned = true
				break
			}
		}
		out = append(out, kv)
	}
	return out
}

// buildProbeViews 口碑轨 questions×queries → 逐探针跨平台对照视图(带负面标记+全文)。
func buildProbeViews(d *metric.TaskDetail) []probeView {
	byQuestion := map[int64][]probeItemView{}
	for _, qr := range d.Queries {
		strong, mild := geocheckup.ScanAnswer(qr.ResponseText)
		byQuestion[qr.QuestionID] = append(byQuestion[qr.QuestionID], probeItemView{
			QueryID:    qr.ID,
			Platform:   qr.PlatformCode,
			Status:     qr.Status,
			Strong:     strong,
			Mild:       mild,
			Response:   qr.ResponseText,
			Screenshot: screenshotBase(qr.ScreenshotPath),
			ShareURL:   qr.ShareURL,
			Error:      qr.Error,
		})
	}
	out := make([]probeView, 0, len(d.Questions))
	for _, q := range d.Questions {
		out = append(out, probeView{Question: q.Question, Items: byQuestion[q.ID]})
	}
	return out
}

// ── 综合报告生成(后台) ────────────────────────────────────────────────────

// shouldAutoGenerate 详情查看时是否要自动触发报告生成:仅新版双轨记录、两轨全终态、
// 至少一轨 done、且从未生成过(''/僵死 generating 由 TryMarkGenerating 判定)。
// failed 不自动重试(避免 LLM 故障期每次轮询都烧一次),由前端「重新生成」手动触发。
func (h *GeoCheckupHandler) shouldAutoGenerate(rec *geocheckup.Record, tracks map[string]*trackView) bool {
	if rec.VisibilityTaskID <= 0 || h.LLM == nil {
		return false
	}
	if rec.ReportStatus == "done" || rec.ReportStatus == "failed" {
		return false
	}
	anyDone := false
	for _, t := range tracks {
		if t == nil || t.Missing {
			continue
		}
		if !isTerminalStatus(t.Status) {
			return false
		}
		if t.Status == "done" && t.Answered > 0 {
			anyDone = true
		}
	}
	return anyDone
}

// spawnReportGeneration 后台生成综合报告。DB 条件 UPDATE 抢锁(TryMarkGenerating),
// 抢不到=已有生成在跑,直接返回;goroutine 内 recover 兜底落 failed。
func (h *GeoCheckupHandler) spawnReportGeneration(recID, operatorTenantID int64, force bool) {
	got, err := h.Checkups.TryMarkGenerating(recID, force)
	if err != nil || !got {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				_ = h.Checkups.FailReport(recID, fmt.Sprintf("internal panic: %v", r))
				if h.Log != nil {
					h.Log.Error("geocheckup: 报告生成 panic", zap.Int64("checkup_id", recID), zap.Any("panic", r))
				}
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if err := h.generateReport(ctx, recID, operatorTenantID); err != nil {
			_ = h.Checkups.FailReport(recID, err.Error())
			if h.Log != nil {
				h.Log.Warn("geocheckup: 报告生成失败", zap.Int64("checkup_id", recID), zap.Error(err))
			}
		}
	}()
}

// generateReport 取两轨全部回答 → 算确定性关键数字 → LLM 综合分析 → 落库。
func (h *GeoCheckupHandler) generateReport(ctx context.Context, recID, operatorTenantID int64) error {
	rec, err := h.Checkups.Get(operatorTenantID, recID)
	if err != nil || rec == nil {
		return fmt.Errorf("读取体检记录失败: %v", err)
	}
	in, err := h.collectReportInput(ctx, rec)
	if err != nil {
		return err
	}
	rep, err := geocheckup.BuildReport(ctx, h.LLM, rec.AgentTenantID, *in)
	if err != nil {
		return err
	}
	buf, err := json.Marshal(rep)
	if err != nil {
		return fmt.Errorf("序列化报告失败: %w", err)
	}
	if err := h.Checkups.SaveReport(recID, string(buf)); err != nil {
		return fmt.Errorf("保存报告失败: %w", err)
	}
	return nil
}

// collectReportInput 汇集报告生成输入:两轨回答 + 确定性 KeyNumbers + 定级。
func (h *GeoCheckupHandler) collectReportInput(ctx context.Context, rec *geocheckup.Record) (*geocheckup.BuildReportInput, error) {
	in := &geocheckup.BuildReportInput{Brand: rec.BrandName, Industry: rec.Industry}
	platformSet := map[string]struct{}{}

	// 曝光轨
	if rec.VisibilityTaskID > 0 {
		d, err := h.Metric.GetTaskDetail(ctx, rec.TaskTenantID(), rec.VisibilityTaskID)
		if err == nil && d != nil && d.Task != nil {
			qText := map[int64]string{}
			for _, q := range d.Questions {
				qText[q.ID] = q.Question
			}
			in.Numbers.Keywords = len(d.Questions)
			for _, qr := range d.Queries {
				if strings.TrimSpace(qr.ResponseText) == "" {
					continue
				}
				mentioned := qr.MentionedBrand == 1 || geocheckup.BrandMentioned(qr.ResponseText, rec.BrandName)
				in.Vis = append(in.Vis, geocheckup.VisAnswer{
					Platform:  qr.PlatformCode,
					Keyword:   qText[qr.QuestionID],
					Response:  qr.ResponseText,
					Mentioned: mentioned,
				})
				platformSet[qr.PlatformCode] = struct{}{}
				in.Numbers.VisAnswered++
				if mentioned {
					in.Numbers.VisMentioned++
				}
			}
		}
	}

	// 口碑轨
	var hits []geocheckup.NegHit
	{
		d, err := h.Metric.GetTaskDetail(ctx, rec.TaskTenantID(), rec.TaskID)
		if err == nil && d != nil && d.Task != nil {
			qText := map[int64]string{}
			for _, q := range d.Questions {
				qText[q.ID] = q.Question
			}
			for _, qr := range d.Queries {
				if strings.TrimSpace(qr.ResponseText) == "" {
					continue
				}
				strong, mild := geocheckup.ScanAnswer(qr.ResponseText)
				hits = append(hits, geocheckup.NegHit{Strong: strong, Mild: mild})
				in.Rep = append(in.Rep, geocheckup.RepAnswer{
					Platform: qr.PlatformCode,
					Question: qText[qr.QuestionID],
					Response: qr.ResponseText,
					Strong:   strong,
					Mild:     mild,
				})
				platformSet[qr.PlatformCode] = struct{}{}
				in.Numbers.RepAnswered++
				if len(strong) > 0 {
					in.Numbers.NegStrongCount++
				} else if len(mild) > 0 {
					in.Numbers.NegMildCount++
				}
			}
		}
	}

	if len(in.Vis) == 0 && len(in.Rep) == 0 {
		return nil, fmt.Errorf("两轨均无有效回答,无法生成报告")
	}
	in.Numbers.Platforms = len(platformSet)
	if in.Numbers.VisAnswered > 0 {
		in.Numbers.MentionRate = float64(in.Numbers.VisMentioned) / float64(in.Numbers.VisAnswered)
	}
	in.NegLevel = geocheckup.GradeLevel(hits)
	return in, nil
}

// regenerateFor 手动重新生成综合报告(done/failed 均可强制重跑;进行中的体检拒绝)。
func (h *GeoCheckupHandler) regenerateFor(c *gin.Context, agentMode bool) {
	operator, ok := h.resolveOperator(c, agentMode)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	rec, err := h.Checkups.Get(operator, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if rec == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "体检记录不存在"})
		return
	}
	if rec.VisibilityTaskID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "旧版单轨体检记录不支持综合报告,请重新发起一次体检"})
		return
	}
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "LLM 服务未装配"})
		return
	}
	// 两轨须全部终态(仍在跑时不许抢跑,避免拿半截数据出报告)。
	for _, taskID := range []int64{rec.VisibilityTaskID, rec.TaskID} {
		if t, terr := h.Metric.GetTaskLite(c.Request.Context(), rec.TaskTenantID(), taskID); terr == nil && t != nil {
			if !isTerminalStatus(t.Status) {
				c.JSON(http.StatusBadRequest, gin.H{"error": "体检还在进行中,请等两轨任务跑完后再生成报告"})
				return
			}
		}
	}
	h.spawnReportGeneration(rec.ID, rec.AgentTenantID, true)
	c.JSON(http.StatusOK, gin.H{"ok": true, "report_status": "generating"})
}

// AgentRegenerateReport POST /api/v1/agent/geo-checkup/:id/report/regenerate
func (h *GeoCheckupHandler) AgentRegenerateReport(c *gin.Context) { h.regenerateFor(c, true) }

// AdminRegenerateReport POST /api/v1/admin/geo-checkup/:id/report/regenerate
func (h *GeoCheckupHandler) AdminRegenerateReport(c *gin.Context) { h.regenerateFor(c, false) }

// AgentRun POST /api/v1/agent/geo-checkup
func (h *GeoCheckupHandler) AgentRun(c *gin.Context) { h.runFor(c, true) }

// AdminRun POST /api/v1/admin/geo-checkup(节点代理/中心超管)
func (h *GeoCheckupHandler) AdminRun(c *gin.Context) { h.runFor(c, false) }

// getFor 双入口共用:单条记录 + 两轨明细 + 定级 + 综合报告(带发起方越权护栏)。
func (h *GeoCheckupHandler) getFor(c *gin.Context, agentMode bool) {
	operator, ok := h.resolveOperator(c, agentMode)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	rec, err := h.Checkups.Get(operator, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if rec == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "体检记录不存在"})
		return
	}
	c.JSON(http.StatusOK, h.checkupView(c, rec, true))
}

// AgentGet GET /api/v1/agent/geo-checkup/:id
func (h *GeoCheckupHandler) AgentGet(c *gin.Context) { h.getFor(c, true) }

// AdminGet GET /api/v1/admin/geo-checkup/:id
func (h *GeoCheckupHandler) AdminGet(c *gin.Context) { h.getFor(c, false) }

// listFor 双入口共用:发起方的体检记录列表(仅记录级摘要,不逐条扫描,避免列表页放大查询)。
func (h *GeoCheckupHandler) listFor(c *gin.Context, agentMode bool) {
	operator, ok := h.resolveOperator(c, agentMode)
	if !ok {
		return
	}
	rows, err := h.Checkups.List(operator, 50)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	items := make([]gin.H, 0, len(rows))
	for i := range rows {
		item := gin.H{"checkup": rows[i]}
		tracks := map[string]*trackView{}
		if t, terr := h.Metric.GetTaskLite(c.Request.Context(), rows[i].TaskTenantID(), rows[i].TaskID); terr == nil && t != nil {
			tracks["reputation"] = &trackView{TaskID: t.ID, Status: t.Status, Progress: t.Progress}
			item["overall_score"] = t.OverallScore
		} else {
			tracks["reputation"] = &trackView{TaskID: rows[i].TaskID, Missing: true, Status: "missing"}
		}
		if rows[i].VisibilityTaskID > 0 {
			if t, terr := h.Metric.GetTaskLite(c.Request.Context(), rows[i].TaskTenantID(), rows[i].VisibilityTaskID); terr == nil && t != nil {
				tracks["visibility"] = &trackView{TaskID: t.ID, Status: t.Status, Progress: t.Progress}
			} else {
				tracks["visibility"] = &trackView{TaskID: rows[i].VisibilityTaskID, Missing: true, Status: "missing"}
			}
		}
		combined, progress := combineTracks(tracks)
		repMissing := tracks["reputation"].Missing
		visTrack, hasVis := tracks["visibility"]
		if repMissing && (!hasVis || visTrack.Missing) {
			item["task_missing"] = true
		} else {
			item["status"] = combined
			item["progress"] = progress
		}
		// 综合报告摘要:列表行直接给综合分+定级,免点进详情。
		if strings.TrimSpace(rows[i].ReportJSON) != "" {
			var rep geocheckup.Report
			if err := json.Unmarshal([]byte(rows[i].ReportJSON), &rep); err == nil {
				item["report_score"] = rep.OverallScore
				item["neg_level"] = rep.NegLevel
				item["neg_level_label"] = rep.NegLevelLabel
			}
		}
		items = append(items, item)
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// AgentList GET /api/v1/agent/geo-checkup
func (h *GeoCheckupHandler) AgentList(c *gin.Context) { h.listFor(c, true) }

// AdminList GET /api/v1/admin/geo-checkup
func (h *GeoCheckupHandler) AdminList(c *gin.Context) { h.listFor(c, false) }

// ── 体检专属 PDF 导出 ─────────────────────────────────────────────────────

// pdfBranding 解析 PDF 出品方品牌(白标),口径同 MetricHandler.pdfBranding:
// 归属代理 → 只认代理品牌;直属 → 平台品牌;都没配 → 中性词,绝不泄露平台真名。
func (h *GeoCheckupHandler) pdfBranding(tenantID int64) (siteName, logoURL, contactInfo string) {
	siteName = metric.NeutralPublisher
	belongsToAgent := false
	if h.Branding != nil {
		r, agent, err := h.Branding.ResolvePublisher(tenantID)
		if err != nil {
			return metric.NeutralPublisher, "", ""
		}
		belongsToAgent = agent
		if r != nil {
			if r.BrandName != "" {
				siteName = r.BrandName
			}
			logoURL = r.LogoURL
		}
	}
	if !belongsToAgent && h.Settings != nil {
		if v := strings.TrimSpace(h.Settings.String(systemsettings.CatGeneral, systemsettings.KeySiteName)); v != "" {
			siteName = v
		}
		logoURL = strings.TrimSpace(h.Settings.String(systemsettings.CatGeneral, systemsettings.KeySiteLogoURL))
		contactInfo = strings.TrimSpace(h.Settings.String(systemsettings.CatGeneral, systemsettings.KeyContactInfo))
	}
	return siteName, logoURL, contactInfo
}

// PDF 附录截图嵌入护栏:单图超过 3MB 跳过(chromium 渲染慢/PDF 爆体积),总数上限 40。
const (
	pdfShotMaxBytes = 3 * 1024 * 1024
	pdfShotMaxCount = 40
)

// loadShotDataURI 读任务截图转 data URI;超限/读失败返回空串(附录降级为纯文本)。
func (h *GeoCheckupHandler) loadShotDataURI(ctx context.Context, tenantID, taskID int64, file string, budget *int) string {
	if file == "" || *budget <= 0 {
		return ""
	}
	abs, err := h.Metric.ScreenshotPath(ctx, tenantID, taskID, file)
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(abs)
	if err != nil || len(data) == 0 || len(data) > pdfShotMaxBytes {
		return ""
	}
	*budget--
	mime := "image/png"
	if strings.HasSuffix(strings.ToLower(file), ".jpg") || strings.HasSuffix(strings.ToLower(file), ".jpeg") {
		mime = "image/jpeg"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// exportPDFFor 双入口共用:体检专属 PDF(封面/执行摘要/两轨明细/附录截图,对齐 sale 版报告结构)。
func (h *GeoCheckupHandler) exportPDFFor(c *gin.Context, agentMode bool) {
	cl := middleware.MustClaims(c)
	operator, ok := h.resolveOperator(c, agentMode)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	rec, err := h.Checkups.Get(operator, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if rec == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "体检记录不存在"})
		return
	}
	// 导出限流:与单任务报告共用 "task" 桶(同租户 60s 内最多 3 次)。
	if info, lerr := h.Metric.CheckExportLimit(c.Request.Context(), operator, "task"); lerr != nil {
		if info != nil {
			c.Header("Retry-After", strconv.Itoa(info.RetryAfterSec))
		}
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "导出过于频繁,请稍后再试"})
		return
	}

	view := h.checkupView(c, rec, false)
	// 白标归属:agent 端按代理组织解析;admin 端 claims TenantID 恒 0 → 平台品牌(内部工作台=平台出品)。
	siteName, logoURL, contact := h.pdfBranding(cl.TenantID)

	data := h.buildPDFData(c.Request.Context(), rec, view, siteName, logoURL, contact)
	html, err := geocheckup.RenderPDFHTML(data)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "渲染报告失败:" + err.Error()})
		return
	}
	pdf, err := h.Metric.RenderPDFFromHTML(c.Request.Context(), html, siteName)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "生成 PDF 失败:" + err.Error()})
		return
	}
	c.Header("Content-Disposition", `attachment; filename="geo-checkup-report.pdf"`)
	c.Data(http.StatusOK, "application/pdf", pdf)
}

// buildPDFData 把详情视图翻译成 PDF 模板数据(读截图转 dataURI,总量限额)。
func (h *GeoCheckupHandler) buildPDFData(ctx context.Context, rec *geocheckup.Record, view gin.H, siteName, logoURL, contact string) *geocheckup.PDFData {
	data := &geocheckup.PDFData{
		SiteName:    siteName,
		LogoDataURI: h.Metric.ResolveLogoDataURI(logoURL),
		Contact:     contact,
		GeneratedAt: time.Now().Format("2006-01-02 15:04"),
		Brand:       rec.BrandName,
		Industry:    rec.Industry,
	}
	if plan, ok := view["plan"].(gin.H); ok {
		data.IndustryAnalysis, _ = plan["industry_analysis"].(string)
		if ps, ok2 := plan["search_patterns"].([]string); ok2 {
			data.SearchPatterns = ps
		}
	}
	if rep, ok := view["report"].(*geocheckup.Report); ok {
		data.Report = rep
	}
	if lv, ok := view["neg_level"].(string); ok {
		data.NegLevel = lv
		meta := geocheckup.LevelMeta[lv]
		data.NegLabel = meta.Label
		data.NegAdvice = meta.Advice
	}
	budget := pdfShotMaxCount
	if kws, ok := view["keywords"].([]keywordView); ok {
		for _, kw := range kws {
			pk := geocheckup.PDFKeyword{Keyword: kw.Keyword, Mentioned: kw.Mentioned}
			for _, it := range kw.Items {
				pk.Items = append(pk.Items, geocheckup.PDFAnswerItem{
					Platform:    it.Platform,
					Status:      it.Status,
					Mentioned:   it.Mentioned,
					Response:    it.Response,
					ShotDataURI: template.URL(h.loadShotDataURI(ctx, rec.TaskTenantID(), rec.VisibilityTaskID, it.Screenshot, &budget)),
				})
			}
			data.Keywords = append(data.Keywords, pk)
		}
	}
	if pbs, ok := view["probes"].([]probeView); ok {
		for _, pb := range pbs {
			pp := geocheckup.PDFProbe{Question: pb.Question}
			for _, it := range pb.Items {
				pp.Items = append(pp.Items, geocheckup.PDFAnswerItem{
					Platform:    it.Platform,
					Status:      it.Status,
					Strong:      it.Strong,
					Mild:        it.Mild,
					Response:    it.Response,
					ShotDataURI: template.URL(h.loadShotDataURI(ctx, rec.TaskTenantID(), rec.TaskID, it.Screenshot, &budget)),
				})
			}
			data.Probes = append(data.Probes, pp)
		}
	}
	return data
}

// AgentExportPDF GET /api/v1/agent/geo-checkup/:id/export-pdf
func (h *GeoCheckupHandler) AgentExportPDF(c *gin.Context) { h.exportPDFFor(c, true) }

// AdminExportPDF GET /api/v1/admin/geo-checkup/:id/export-pdf
func (h *GeoCheckupHandler) AdminExportPDF(c *gin.Context) { h.exportPDFFor(c, false) }

// AgentMetricOpsGate agent 端 metric-ops(自有 AI 账号管理/登录/导 PDF)子组的能力位门禁:
// 与体检发起同口径 —— 未获 geo_checkup_enabled 授权的代理连账号管理也不放行。
func (h *GeoCheckupHandler) AgentMetricOpsGate() gin.HandlerFunc {
	return func(c *gin.Context) {
		cl := middleware.MustClaims(c)
		ag, err := h.Tenants.Get(cl.TenantID)
		if err != nil || ag == nil || ag.OrgType != "agent" || ag.GeoCheckupEnabled != 1 {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "GEO 体检报告功能未对本代理开通,请联系平台开通",
				"code":  "geo_checkup_disabled",
			})
			return
		}
		c.Next()
	}
}

// AdminOperatorClaims admin 端 metric-ops 子组的租户改写中间件:
// super_admin 的 claims.TenantID 恒 0,而复用的 metric handler 全部按 cl.TenantID 归属数据;
// 这里把 claims 克隆一份、TenantID 替换成内部售前工作台组织 id 后重新放入 ctx,
// 使同一批 handler 天然作用在运营方自己的账号池/任务上。只作用于本子组,审计/外层中间件
// 看到的仍是原始 claims。
func (h *GeoCheckupHandler) AdminOperatorClaims() gin.HandlerFunc {
	return func(c *gin.Context) {
		cl := middleware.MustClaims(c)
		if jwt.Role(cl.Role) != jwt.RoleSuperAdmin {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "仅超级管理员可操作"})
			return
		}
		opID, err := h.Tenants.EnsureOperatorOrg()
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "初始化售前体检工作台失败:" + err.Error()})
			return
		}
		clone := *cl
		clone.TenantID = opID
		c.Set(middleware.ContextKeyClaims, &clone)
		c.Next()
	}
}
