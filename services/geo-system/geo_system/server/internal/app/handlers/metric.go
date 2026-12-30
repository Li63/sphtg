// handlers/metric.go portal + admin 测效果 HTTP 入口。
//
// 入口归属:
//
//	/api/v1/portal/metric/*       企业端(任务 CRUD、扫码登录、看板数据)
//	/api/v1/admin/metric/rules/*  超管端(平台规则维护)
//	/api/v1/admin/metric/*        超管端(调度配置、全局状态)
//
// 不在 handler 写业务逻辑,只做参数解析 + 调 service + 返回 JSON。
package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/branding"
	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/metric/template"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// viewerWSUpgrader gin → gorilla websocket 升级器。
//
// CheckOrigin 放行同源——portal-web 在生产是同域(经反代),开发模式 vite dev server
// 在 5174 端口跨域到 server 8080,middleware.CORS 已经放行了我们的 origin。
// 严格匹配 origin 反而会让多环境联调出问题,内层鉴权(JWT cookie/Bearer)已经够强。
var viewerWSUpgrader = websocket.Upgrader{
	ReadBufferSize:  4 * 1024,
	WriteBufferSize: 64 * 1024, // jpeg 帧 80-200KB,缓冲 64K 平摊一次写多个 chunk
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// parsePositiveID 解析 path 的整数 id,失败/<=0 直接回 400 并返回 false。
//
// 防止"/tasks/:id"被传 "abc"/"-1"/"0" 后误进 service 删除其它数据或暴露越权。
// 返回 false 表示"已写过响应,handler 直接 return"。
func parsePositiveID(c *gin.Context, name string) (int64, bool) {
	raw := c.Param(name)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "路径参数 " + name + " 非法"})
		return 0, false
	}
	return id, true
}

// MetricHandler portal 端入口。
type MetricHandler struct {
	Svc       *metric.Service
	Probers   *prober.Factory
	Templates *template.Service
	// Settings 用来读 site_logo_url / site_name / contact_info,注入 PDF 页眉/页脚。
	Settings *systemsettings.Service
	// Branding 套牌:报告出品方品牌按租户归属的代理覆盖平台默认(P5)。
	Branding *branding.Service
	// 浏览器引擎路由(纯新增):engine=python 时 ViewerWS 反代到 geo-pybrowser viewer。
	// 均为 nil 时恒走 go(行为不变)。
	PyResolver *browserengine.Resolver
	PySup      *pybrowser.Supervisor
	// DebugBundleRoot 失败现场调试包的 storage 根(= cfg.Storage.Root);调试包落
	// <root>/metric_debug/<taskID>/<queryID>-debug.zip。空串=功能关闭(不下发可下载位、下载端点拒)。
	DebugBundleRoot string
}

// AdminQueueBlockers exposes only account/proxy/query IDs and queue counts to
// super administrators. The route is registered under admin metric-ops only.
func (h *MetricHandler) AdminQueueBlockers(c *gin.Context) {
	if h.Svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "监测服务不可用"})
		return
	}
	rows, err := h.Svc.ProxyCapacityBlockers(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取监测队列"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"blockers": rows})
}

func writePlatformAccountManaged(c *gin.Context, err error) bool {
	if !errors.Is(err, metric.ErrPlatformAccountManaged) {
		return false
	}
	c.JSON(http.StatusForbidden, gin.H{
		"code":  "platform_account_managed",
		"error": "AI 测评账号由平台统一维护，企业端不可修改",
	})
	return true
}

// pdfBranding 解析 PDF 报告需要的品牌信息(出品方名/logo/联系方式),严格按归属套牌。
//
// 与 dashboard_share.resolvePublisherBrand 同源同口径:
//   - 归属某代理 → 只认代理品牌;代理未配 → 中性词,绝不回落平台真名/平台联系方式(白标命门)。
//   - 超管直客 → 平台 systemsettings 品牌 + 联系方式;未配 → 中性词。
func (h *MetricHandler) pdfBranding(tenantID int64) (siteName, logoURL, contactInfo string) {
	siteName = metric.NeutralPublisher

	belongsToAgent := false
	if h.Branding != nil {
		r, agent, err := h.Branding.ResolvePublisher(tenantID)
		if err != nil {
			// DB 故障无法判断归属:安全起见用中性词、不带任何平台信息,绝不冒险泄露平台真名/联系方式。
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
	// 仅直属客户回落平台品牌与平台联系方式;代理客户不展示平台联系方式,避免泄露。
	if !belongsToAgent && h.Settings != nil {
		if v := strings.TrimSpace(h.Settings.String(systemsettings.CatGeneral, systemsettings.KeySiteName)); v != "" {
			siteName = v
		}
		logoURL = strings.TrimSpace(h.Settings.String(systemsettings.CatGeneral, systemsettings.KeySiteLogoURL))
		contactInfo = strings.TrimSpace(h.Settings.String(systemsettings.CatGeneral, systemsettings.KeyContactInfo))
	}
	return
}

// PublisherBranding GET /api/v1/portal/metric/publisher-branding
//
// 返回当前企业「报告出品方品牌」(品牌名 + logo),供屏幕上的测评任务报告 / 效果看板报告头部展示,
// 与 PDF 导出、公开分享报告同源同口径(均走 pdfBranding → branding.ResolvePublisher):
//   - 归属某代理 → 用代理品牌(代理未配 → 中性词,绝不回落平台真名,白标命门);
//   - 超管直客 → 用平台 systemsettings 品牌;
//   - DB 故障 → 中性词。
//
// 只回品牌名 + logo:屏幕报告头部不展示联系方式(联系方式只用于 PDF 页脚,且对代理客户隔离)。
func (h *MetricHandler) PublisherBranding(c *gin.Context) {
	cl := middleware.MustClaims(c)
	siteName, logoURL, _ := h.pdfBranding(cl.TenantID)
	c.JSON(http.StatusOK, gin.H{
		"brand_name": siteName,
		"logo_url":   logoURL,
	})
}

// KeywordPoolSize GET /api/v1/portal/metric/keyword-pool-size?group_ids=1,2,3
//
// 选好关键词矩阵后,返回这些矩阵笛卡尔展开 + 去重后的【词池大小】(涉及多少词;诉求 5)。
// group_ids 空 = 本企业全部矩阵。capped=true 表示词池超上限被截断,前端可提示"≥N"。
func (h *MetricHandler) KeywordPoolSize(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if h.Svc == nil {
		c.JSON(http.StatusOK, gin.H{"total": 0, "capped": false})
		return
	}
	var ids []int64
	for _, p := range strings.Split(c.Query("group_ids"), ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if id, err := strconv.ParseInt(p, 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	total, capped, err := h.Svc.ExpandedWordPool(cl.TenantID, ids)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "计算词数失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"total": total, "capped": capped})
}

// ── 平台列表(供 portal 选平台) ──────────────────────────────────────

// ListPlatforms GET /api/v1/portal/metric/platforms
//
// 返回所有启用平台 + 该 tenant 的绑定/健康状态。
// 前端用 bound+health 决定 checkbox 是否 disabled,用 bindable_reason 做 tooltip,
// 避免用户勾了没登录的平台导致任务跑挂。
func (h *MetricHandler) ListPlatforms(c *gin.Context) {
	items := []prober.PlatformInfo{}
	var err error
	if h.Probers != nil {
		items, err = h.Probers.ListPlatforms(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}
	channel, reason := metric.ExecutionChannelOnline, ""
	if h.Svc != nil {
		cl := middleware.MustClaims(c)
		if cl.TenantID > 0 {
			channel, reason, err = h.Svc.ExecutionChannelForTenant(cl.TenantID)
			if err != nil {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": "测评执行通道暂不可用"})
				return
			}
			for i := range items {
				items[i].Bound, items[i].Health, items[i].BindableReason, items[i].AccountID =
					h.Svc.PlatformAvailability(cl.TenantID, items[i].Code)
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "execution_channel": channel, "desktop_only_reason": reason})
}

// AddAccountByCookie POST /api/v1/portal/metric/accounts/by-cookie
//
// 「粘贴 Cookie 文本」新增 AI 测评账号(交互式登录之外的第二种添加方式);永远新建一行,
// 同平台可反复添加多个账号。刷新已有账号登录态走"重新登录"(login-sessions 带 account_id)。
func (h *MetricHandler) AddAccountByCookie(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		PlatformCode string `json:"platform_code"`
		CookieText   string `json:"cookie_text"`
		AccountName  string `json:"account_name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求体解析失败: " + err.Error()})
		return
	}
	id, err := h.Svc.AddAccountByCookie(c.Request.Context(), cl.TenantID, cl.UserID,
		req.PlatformCode, req.CookieText, req.AccountName)
	if err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "account_id": id})
}

// ── 任务 CRUD ──────────────────────────────────────────────────────

// CreateTaskReq 创建任务请求体。
//
// 与前端"提取意图"页面表单一一对应。brand_aliases 是用户填的英文名/缩写/产品名,
// 后端在 GenerateQuestions 中跟 brand_name 一起作为"禁止出现集合"。
type CreateTaskReq struct {
	Name               string            `json:"name"`
	BrandName          string            `json:"brand_name"`
	BrandAliases       []string          `json:"brand_aliases"`
	ProductDescription string            `json:"product_description"`
	BrandDescription   string            `json:"brand_description"`
	Region             string            `json:"region"`
	SourceURL          string            `json:"source_url"`
	ConversionGoalID   int64             `json:"conversion_goal_id"`
	ExtraParams        map[string]string `json:"extra_params"`
	Platforms          []string          `json:"platforms"`
	QuestionCount      int               `json:"question_count"`
	KnowledgeBaseIDs   []int64           `json:"knowledge_base_ids"`
	// 选词配置(0074):候选关键词矩阵(空=全选)+ 策略(all/random)+ 随机N。文章标题"有就自动",无需开关。
	KeywordGroupIDs  []int64 `json:"keyword_group_ids"`
	KeywordStrategy  string  `json:"keyword_strategy"`
	KeywordPickCount int     `json:"keyword_pick_count"`
	// 出题模式(0106):ai=LLM 改写拓词成提问(默认);direct=拓词原文直接当提问(跳过 LLM)。
	QuestionMode string `json:"question_mode"`
	// 测评类型(0113 双轨):unbranded=可见度(问题禁品牌名,默认)/branded=口碑品牌词(问题须含品牌名)。
	EvalKind string `json:"eval_kind"`
	// Debug=true 时,Ask worker 在五个关键节点写中间快照到 metric_task_query_snapshots,
	// 任务详情页能看到完整时间线。普通客户不开,排查问题时勾选。
	Debug bool `json:"debug"`
}

// CreateTask POST /api/v1/portal/metric/tasks
func (h *MetricHandler) CreateTask(c *gin.Context) {
	var req CreateTaskReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求体解析失败: " + err.Error()})
		return
	}
	cl := middleware.MustClaims(c)
	t, err := h.Svc.CreateTask(c.Request.Context(), metric.CreateTaskInput{
		TenantID:           cl.TenantID,
		UserID:             cl.UserID,
		Name:               req.Name,
		BrandName:          req.BrandName,
		BrandAliases:       req.BrandAliases,
		ProductDescription: req.ProductDescription,
		BrandDescription:   req.BrandDescription,
		Region:             req.Region,
		SourceURL:          req.SourceURL,
		ConversionGoalID:   req.ConversionGoalID,
		ExtraParams:        req.ExtraParams,
		Platforms:          req.Platforms,
		QuestionCount:      req.QuestionCount,
		KnowledgeBaseIDs:   req.KnowledgeBaseIDs,
		KeywordGroupIDs:    req.KeywordGroupIDs,
		KeywordStrategy:    req.KeywordStrategy,
		KeywordPickCount:   req.KeywordPickCount,
		QuestionMode:       req.QuestionMode,
		EvalKind:           req.EvalKind,
		Debug:              req.Debug,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, t)
}

// UpdateTask PUT /api/v1/portal/metric/tasks/:id
//
// 仅允许修改【编辑中(pending)】任务的配置。前端"返回修改资料 → 重新提取意图"走这里
// 复用同一个 pending 任务,避免每次新建任务堆积草稿。
func (h *MetricHandler) UpdateTask(c *gin.Context) {
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req CreateTaskReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求体解析失败: " + err.Error()})
		return
	}
	cl := middleware.MustClaims(c)
	t, err := h.Svc.UpdateTask(c.Request.Context(), cl.TenantID, id, metric.CreateTaskInput{
		TenantID:           cl.TenantID,
		UserID:             cl.UserID,
		Name:               req.Name,
		BrandName:          req.BrandName,
		BrandAliases:       req.BrandAliases,
		ProductDescription: req.ProductDescription,
		BrandDescription:   req.BrandDescription,
		Region:             req.Region,
		SourceURL:          req.SourceURL,
		ConversionGoalID:   req.ConversionGoalID,
		ExtraParams:        req.ExtraParams,
		Platforms:          req.Platforms,
		QuestionCount:      req.QuestionCount,
		KnowledgeBaseIDs:   req.KnowledgeBaseIDs,
		KeywordGroupIDs:    req.KeywordGroupIDs,
		KeywordStrategy:    req.KeywordStrategy,
		KeywordPickCount:   req.KeywordPickCount,
		QuestionMode:       req.QuestionMode,
		EvalKind:           req.EvalKind,
		Debug:              req.Debug,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, t)
}

// ListQuerySnapshots GET /api/v1/portal/metric/tasks/:id/queries/:queryID/snapshots
//
// 任务详情页 debug 时间线用。普通任务返回空数组,debug 任务返回五个节点的中间快照。
func (h *MetricHandler) ListQuerySnapshots(c *gin.Context) {
	cl := middleware.MustClaims(c)
	taskID, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	queryID, ok := parsePositiveID(c, "queryID")
	if !ok {
		return
	}
	items, err := h.Svc.ListQuerySnapshots(c.Request.Context(), cl.TenantID, taskID, queryID)
	if err != nil {
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "询问记录不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// GetQueryInsight GET /api/v1/portal/metric/tasks/:id/queries/:queryID/insight
//
// 返回单 query 的 per-query LLM 分析结果(品牌情感/竞品/维度命中/内容缺口等)。
// 不存在 → 404,前端按"分析中"或"未启用"占位渲染。
func (h *MetricHandler) GetQueryInsight(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if _, ok := parsePositiveID(c, "id"); !ok {
		return
	}
	queryID, ok := parsePositiveID(c, "queryID")
	if !ok {
		return
	}
	ins, err := h.Svc.GetQueryInsight(c.Request.Context(), cl.TenantID, queryID)
	if err != nil {
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "insight 不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, ins)
}

// RebuildQueryInsight POST /api/v1/portal/metric/tasks/:id/queries/:queryID/insight/rebuild
//
// 手动重跑某 query 的 LLM 分析,覆盖旧记录。返回更新后的 insight。
// 内部跑 ~1-2s LLM,前端应有 loading。
func (h *MetricHandler) RebuildQueryInsight(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if _, ok := parsePositiveID(c, "id"); !ok {
		return
	}
	queryID, ok := parsePositiveID(c, "queryID")
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	ins, err := h.Svc.RebuildQueryInsight(ctx, cl.TenantID, queryID)
	if err != nil {
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "query 不存在或无权访问"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, ins)
}

// AIPrefillReq AI 一键自动生成草稿请求体。
type AIPrefillReq struct {
	Hint string `json:"hint"` // 可选,如"杭州 国学培训"
}

// DashboardSummary GET /api/v1/portal/metric/dashboard/summary
//
// 一次返回看板所需所有聚合数据:KPI + 平台曝光柱 + 情感 + 月度趋势。
func (h *MetricHandler) DashboardSummary(c *gin.Context) {
	cl := middleware.MustClaims(c)
	sum, err := h.Svc.GetDashboardSummary(c.Request.Context(), cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, sum)
}

// PlatformTrend GET /api/v1/portal/metric/dashboard/platform-trend?metric=&bucket=
//
// 看板"AI 平台效果趋势"卡片专用:按 (platform_code, time_bucket) 二维聚合 metric_queries,
// 返回多平台折线图所需数据。和 DashboardSummary 分开是因为前端切指标/粒度时只需要重拉
// 这一个块,不必把 KPI/情感/平台柱一并刷新。
//
// query 参数:
//   - metric: exposure_rate(默认) | brand_hits | total_queries | positive_ratio
//   - bucket: month(默认) | week | day
//
// 非白名单值直接落到默认值,避免 service 层再重复一次校验。
func (h *MetricHandler) PlatformTrend(c *gin.Context) {
	cl := middleware.MustClaims(c)

	metricKey := c.Query("metric")
	switch metricKey {
	case "exposure_rate", "brand_hits", "total_queries", "positive_ratio":
	default:
		metricKey = "exposure_rate"
	}
	bucket := c.Query("bucket")
	switch bucket {
	case "week", "day":
	default:
		bucket = "month"
	}

	trend, err := h.Svc.GetPlatformTrend(c.Request.Context(), cl.TenantID, metricKey, bucket)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, trend)
}

// SearchReport GET /api/v1/portal/metric/dashboard/search-report
func (h *MetricHandler) SearchReport(c *gin.Context) {
	cl := middleware.MustClaims(c)
	page, _ := strconv.Atoi(c.Query("page"))
	pageSize, _ := strconv.Atoi(c.Query("page_size"))
	var taskID int64
	if raw := strings.TrimSpace(c.Query("task_id")); raw != "" {
		var err error
		taskID, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || taskID <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "task_id 必须为正整数"})
			return
		}
	}
	var mentioned *bool
	if raw := c.Query("mentioned"); raw != "" {
		switch raw {
		case "1", "true":
			v := true
			mentioned = &v
		case "0", "false":
			v := false
			mentioned = &v
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "mentioned 仅支持 0/1"})
			return
		}
	}
	out, err := h.Svc.GetSearchReport(c.Request.Context(), metric.SearchReportOpts{
		TenantID: cl.TenantID, TaskID: taskID, Page: page, PageSize: pageSize,
		PlatformCode: c.Query("platform_code"), Keyword: c.Query("keyword"),
		Mentioned: mentioned, ResultMode: c.Query("result_mode"),
	})
	if err != nil {
		if searchReportErrorStatus(err) == http.StatusNotFound {
			c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, out)
}

func searchReportErrorStatus(err error) int {
	if errors.Is(err, metric.ErrNotFound) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

// SearchReportVoucher GET /api/v1/portal/metric/dashboard/search-report/:id/voucher
func (h *MetricHandler) SearchReportVoucher(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	out, err := h.Svc.GetSearchReportVoucher(c.Request.Context(), cl.TenantID, id)
	if err != nil {
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "凭证不存在或不可查看"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "凭证加载失败"})
		return
	}
	c.JSON(http.StatusOK, out)
}

// GuidedSnapshot GET /api/v1/portal/metric/guided-snapshots/:id
// 只返回第二轮公开投影；首轮回答、固定引导词与内部错误属于服务端审计数据。
func (h *MetricHandler) GuidedSnapshot(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	out, err := h.Svc.GetGuidedSnapshotView(c.Request.Context(), cl.TenantID, id)
	if err != nil {
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "快照不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, out)
}

// AIPrefill POST /api/v1/portal/metric/ai-prefill
//
// 用 keyword_groups + knowledge + tenant 信息一键生成"提取意图"草稿,
// 前端把返回字段 fill 到表单,用户审视确认后再创建任务。
func (h *MetricHandler) AIPrefill(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req AIPrefillReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	draft, err := h.Svc.AIPrefillTaskDraft(c.Request.Context(), cl.TenantID, req.Hint)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, draft)
}

// ListTasks GET /api/v1/portal/metric/tasks?status=&kw=&page=&size=
func (h *MetricHandler) ListTasks(c *gin.Context) {
	cl := middleware.MustClaims(c)
	page, _ := strconv.Atoi(c.Query("page"))
	size, _ := strconv.Atoi(c.Query("size"))
	rows, total, err := h.Svc.ListTasks(c.Request.Context(), metric.ListTaskOpts{
		TenantID: cl.TenantID,
		Status:   c.Query("status"),
		Keyword:  c.Query("kw"),
		Archived: c.Query("archived") == "true" || c.Query("archived") == "1",
		Page:     page,
		PageSize: size,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// GetTask GET /api/v1/portal/metric/tasks/:id
func (h *MetricHandler) GetTask(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	getDetail := h.Svc.GetTaskDetail
	if jwt.Role(cl.Role) == jwt.RoleOrgAdmin {
		getDetail = h.Svc.GetTaskDetailWithAccountNames
	}
	detail, err := getDetail(c.Request.Context(), cl.TenantID, id)
	if err != nil {
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// A hard-deleted historical account cannot be classified by owner anymore.
	// Member responses must not expose its raw account/proxy IDs merely because
	// the scoped identity lookup no longer finds a platform-managed row.
	if jwt.Role(cl.Role) != jwt.RoleOrgAdmin {
		for _, q := range detail.Queries {
			if q != nil {
				q.AccountID = 0
				q.ProxyID = 0
			}
		}
	}
	// 失败现场调试包可下载位:仅超管代入时计算(普通租户永远拿不到 true → 前端无按钮)。
	// 一次列目录得到有包的 queryID 集合,避免逐条 stat。内部路径绝不下发,前端只拿布尔位。
	if h.canDownloadDebug(c) {
		if avail := h.availableDebugBundles(id); len(avail) > 0 {
			for _, q := range detail.Queries {
				if q == nil || !avail[q.ID] {
					continue
				}
				allowed, allowErr := h.Svc.CanExposeQueryDebugBundle(c.Request.Context(), cl.TenantID, id, q.ID)
				if allowErr == nil && allowed {
					q.DebugBundleAvailable = true
				}
			}
		}
	}
	c.JSON(http.StatusOK, detail)
}

// DeleteTask DELETE /api/v1/portal/metric/tasks/:id
func (h *MetricHandler) DeleteTask(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Svc.DeleteTask(c.Request.Context(), cl.TenantID, id); err != nil {
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在"})
			return
		}
		if errors.Is(err, metric.ErrTaskDeleteConflict) {
			c.JSON(http.StatusConflict, gin.H{"error": "只有尚未运行且没有执行记录的任务可以删除；已运行任务请归档"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type ArchiveTaskReq struct {
	Archived *bool `json:"archived"`
}

// ArchiveTask PATCH /api/v1/portal/metric/tasks/:id/archive
func (h *MetricHandler) ArchiveTask(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req ArchiveTaskReq
	if err := c.ShouldBindJSON(&req); err != nil || req.Archived == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "archived 必填"})
		return
	}
	if err := h.Svc.SetTaskArchived(c.Request.Context(), cl.TenantID, id, *req.Archived); err != nil {
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "archived": *req.Archived})
}

// GenerateQuestions POST /api/v1/portal/metric/tasks/:id/generate-questions
func (h *MetricHandler) GenerateQuestions(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	qs, err := h.Svc.GenerateQuestions(c.Request.Context(), cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": qs})
}

// UpdateQuestionsReq 编辑提问词整批替换。
type UpdateQuestionsReq struct {
	Questions []*metric.Question `json:"questions"`
}

// UpdateQuestions PUT /api/v1/portal/metric/tasks/:id/questions
func (h *MetricHandler) UpdateQuestions(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req UpdateQuestionsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.UpdateQuestions(c.Request.Context(), cl.TenantID, id, req.Questions); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// StartTask POST /api/v1/portal/metric/tasks/:id/start
func (h *MetricHandler) StartTask(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Svc.StartTask(c.Request.Context(), cl.TenantID, id); err != nil {
		if errors.Is(err, pricing.ErrInsufficientCredits) || errors.Is(err, pricing.ErrCreditPreflight) {
			writeCreditPreflightError(c, err)
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 扫码登录 ────────────────────────────────────────────────────────

// CreateLoginSessionReq Debug=true 时,worker 会推送实时截图 + URL + rule 命中情况,
// 客户在 modal 的 debug 抽屉里看到当前 chromium 真实画面。默认 false。
type CreateLoginSessionReq struct {
	PlatformCode string `json:"platform_code"`
	Debug        bool   `json:"debug"`
	// AccountID>0 = 重新登录:登录成功后只刷新该账号的登录态(归属/平台一致性由 service 校验);
	// 0/缺省 = 新增:新建一个该平台账号(同平台可登录多个账号供测评随机选号/失败换号)。
	AccountID int64 `json:"account_id"`
}

// CreateLoginSession POST /api/v1/portal/metric/login-sessions
func (h *MetricHandler) CreateLoginSession(c *gin.Context) {
	var req CreateLoginSessionReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if strings.TrimSpace(req.PlatformCode) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "platform_code 必填"})
		return
	}
	cl := middleware.MustClaims(c)
	sess, err := h.Svc.CreateLoginSession(c.Request.Context(), cl.TenantID, cl.UserID, jwt.Role(cl.Role) == jwt.RoleOrgAdmin, req.PlatformCode, req.Debug, req.AccountID)
	if err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		if errors.Is(err, metric.ErrProxyUnavailable) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": "proxy_unavailable", "error": err.Error()})
			return
		}
		if errors.Is(err, metric.ErrManualSessionConflict) || errors.Is(err, metric.ErrAccountManualBrowsing) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, sess)
}

// ConfirmLoginSession POST /api/v1/portal/metric/login-sessions/:id/confirm
//
// 客户在 debug modal 看到 chromium 已经登录上但系统自动判定失败时,点"我已登录"
// 按钮调这个 API,worker 下一轮 1s tick 检查到 manual_confirm=1 就立刻 collectCookies
// 直接 success。撒谎的代价是后续 query 因 cookies 不全而失败,正常报错路径。
func (h *MetricHandler) ConfirmLoginSession(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Svc.ManualConfirmLoginSession(c.Request.Context(), cl.TenantID, cl.UserID, id); err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// NotifyCaptchaSolved POST /api/v1/portal/metric/login-sessions/:id/captcha-solved
//
// 客户在 captcha_pending 阶段点"我已通过验证"按钮调用。
// 跟 ConfirmLoginSession 平行:那个作用在 Phase 1(扫码),这个作用在 Phase 3(人机验证)。
// service.NotifyCaptchaSolved 内部校验 phase==captcha_pending,非该阶段返 400。
func (h *MetricHandler) NotifyCaptchaSolved(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Svc.NotifyCaptchaSolved(c.Request.Context(), cl.TenantID, cl.UserID, id); err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ViewerWS GET /api/v1/portal/metric/login-sessions/:id/viewer
//
// WebSocket 升级,把 chromium page 通过 CDP screencast 桥到前端。
//
// 鉴权链(全部在 upgrade 前完成,不通则不 upgrade):
//  1. middleware.Auth 已经在 portalG 链上解出 JWT(cookie 或 Bearer),
//     MustClaims 拿到 tenantID
//  2. 查 session 存在 + tenant_id 匹配
//  3. session.phase ∈ {interactive_login, probing, captcha_pending}
//     (去二维码后 page 从登录一开始就暴露,viewer 全程可连;finalizing/终态无可操作 page)
//  4. service.GetSessionPage 拿 *rod.Page;拿不到说明 page 还没就绪或 worker 已退出 → 409
//
// 通过后 upgrade 到 ws,RunViewer 阻塞直到任一方向断开。
// page close 由 worker 在退出时做,handler 不负责生命周期。
func (h *MetricHandler) ViewerWS(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	sess, err := h.Svc.GetLoginSession(c.Request.Context(), cl.TenantID, cl.UserID, id)
	if err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	switch sess.Phase {
	case metric.LoginPhaseInteractiveLogin, metric.LoginPhaseProbing, metric.LoginPhaseCaptchaPending:
		// 这些阶段 worker 已把 chromium page 注册进 sessionPages,允许 viewer 连接操控
	default:
		// finalizing(收尾)/会话已终态:没有可供操作的 page
		c.JSON(http.StatusBadRequest, gin.H{"error": "当前会话不在可操作阶段"})
		return
	}
	viewerCtx, releaseViewer, attached := h.Svc.AcquireSessionViewer(id)
	if !attached {
		c.JSON(http.StatusConflict, gin.H{"error": "登录会话正在关闭,请稍候"})
		return
	}
	defer releaseViewer()

	// 优先复用 Go worker 已注册的 page。配置/健康状态热切换时,可能出现创建登录会话时
	// 已回落 Go,而 viewer 入口随后又判断 Python 可用;此时 Go page 才是真实登录页。
	page := h.Svc.GetSessionPage(id)

	// engine=python:登录 page 在 geo-pybrowser,反代其内部 viewer WS(就绪判定由 Python 持有)。
	// 仅当 Go path 没有已注册 page 时走 Python 分支。
	if page == nil && h.PyResolver != nil && h.PySup != nil &&
		h.PyResolver.UsePython(browserengine.ActionMetric, sess.TenantID, sess.PlatformCode) {
		py, ready, derr := DialViewer(h.PySup, strconv.FormatInt(id, 10))
		if derr != nil || !ready {
			// page 准备中 / Python 瞬时不可达:回 409,前端静默重连(与 go 路径 409 一致)。
			c.JSON(http.StatusConflict, gin.H{"error": "登录页准备中,请稍候"})
			return
		}
		conn, uerr := viewerWSUpgrader.Upgrade(c.Writer, c.Request, nil)
		if uerr != nil {
			_ = py.Close()
			return
		}
		defer conn.Close()
		_ = ProxyViewer(viewerCtx, conn, py, false, h.Svc.Logger())
		return
	}

	if page == nil {
		// page 不在 map:① 交互式登录刚创建、worker 还没把登录页打开(毫秒~数秒级),
		// 前端会自动重连;② worker 已进收尾/退出。前端据轮询到的 phase 自行决定后续。
		c.JSON(http.StatusConflict, gin.H{"error": "登录页准备中,请稍候"})
		return
	}

	conn, err := viewerWSUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		// Upgrade 失败时 gorilla 已经写了 4xx response,不要再 c.JSON
		return
	}
	defer conn.Close()

	// Viewer 绑定登录 worker 的生命周期；取消、超时或收尾会主动结束画面和输入转发。
	_, _ = prober.RunViewer(viewerCtx, page, conn, prober.ViewerOpts{}, h.Svc.Logger())
}

// ── 已登录 AI 账号手动打开平台 ────────────────────────────────────────

func (h *MetricHandler) CreateManualBrowserSession(c *gin.Context) {
	h.createManualBrowserSession(c, false)
}

// CreateOperatorPriorityBrowserSession is only registered on the admin route.
// A portal caller cannot opt into concurrent manual browsing via request data.
func (h *MetricHandler) CreateOperatorPriorityBrowserSession(c *gin.Context) {
	h.createManualBrowserSession(c, true)
}

func (h *MetricHandler) createManualBrowserSession(c *gin.Context, operatorPriority bool) {
	cl := middleware.MustClaims(c)
	accountID, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var sess *metric.LoginSession
	var err error
	if operatorPriority {
		sess, err = h.Svc.CreateOperatorPriorityBrowserSession(c.Request.Context(), cl.TenantID, cl.UserID, accountID)
	} else {
		sess, err = h.Svc.CreateManualBrowserSession(c.Request.Context(), cl.TenantID, cl.UserID, accountID)
	}
	if err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		switch {
		case errors.Is(err, metric.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "账号不存在"})
		case errors.Is(err, metric.ErrManualSessionConflict), errors.Is(err, metric.ErrAccountManualBrowsing):
			body := gin.H{"code": "account_session_active", "error": "该账号已有远程窗口正在使用"}
			if active := h.Svc.ActiveManualBrowserSession(c.Request.Context(), cl.TenantID, accountID); active != nil {
				body["phase"] = active.Phase
				body["expires_at"] = active.ExpiresAt
			}
			c.JSON(http.StatusConflict, body)
		case errors.Is(err, metric.ErrAccountHasActiveTask):
			c.JSON(http.StatusConflict, gin.H{"code": "account_task_active", "error": "该账号有执行中或待核对的测评询问，请稍后再打开平台"})
		case errors.Is(err, metric.ErrAccountCredentialChanged):
			c.JSON(http.StatusConflict, gin.H{"code": "account_credentials_changed", "error": "账号登录态刚更新，请重新打开平台"})
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		}
		return
	}
	c.JSON(http.StatusOK, sess)
}

func (h *MetricHandler) GetManualBrowserSession(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	sess, err := h.Svc.GetManualBrowserSession(c.Request.Context(), cl.TenantID, cl.UserID, id)
	if err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, sess)
}

func (h *MetricHandler) SaveManualBrowserSession(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	sess, err := h.Svc.SaveManualBrowserSession(c.Request.Context(), cl.TenantID, cl.UserID, id)
	if err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		switch {
		case errors.Is(err, metric.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在或已结束"})
		case errors.Is(err, metric.ErrManualSessionBusy),
			errors.Is(err, metric.ErrManualSessionExpiring),
			errors.Is(err, metric.ErrManualBrowserNotReady):
			c.JSON(http.StatusConflict, gin.H{"code": "session_transition_in_progress", "error": err.Error()})
		case errors.Is(err, metric.ErrManualCredentialReject):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return
	}
	c.JSON(http.StatusOK, sess)
}

func (h *MetricHandler) CloseManualBrowserSession(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Svc.CloseManualBrowserSession(c.Request.Context(), cl.TenantID, cl.UserID, id); err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		switch {
		case errors.Is(err, metric.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
		case errors.Is(err, metric.ErrManualSessionBusy):
			c.JSON(http.StatusConflict, gin.H{"code": "session_transition_in_progress", "error": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ManualBrowserViewerWS 只连接本进程中该 tenant 手动会话的真实账号页面。
func (h *MetricHandler) ManualBrowserViewerWS(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	sess, err := h.Svc.GetManualBrowserSession(c.Request.Context(), cl.TenantID, cl.UserID, id)
	if err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
		return
	}
	if sess.Status != metric.LoginStatusWaiting || sess.Phase != metric.LoginPhaseManualBrowse {
		c.JSON(http.StatusBadRequest, gin.H{"error": "当前会话不在可操作阶段"})
		return
	}
	page := h.Svc.GetSessionPage(id)
	if page == nil {
		c.JSON(http.StatusConflict, gin.H{"error": "平台页面准备中,请稍候"})
		return
	}
	viewerCtx, releaseViewer, attached := h.Svc.AcquireSessionViewer(id)
	if !attached {
		c.JSON(http.StatusConflict, gin.H{"error": "平台窗口正在关闭,请稍候"})
		return
	}
	defer releaseViewer()
	conn, err := viewerWSUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = prober.RunViewer(viewerCtx, page, conn, prober.ViewerOpts{}, h.Svc.Logger())
}

// Screenshot GET /api/v1/portal/metric/tasks/:id/screenshots/:filename
//
// 权限:Service.ScreenshotPath 内部按 tenantID + taskID 双重校验;
// filename 拒绝包含 / \ .. 等路径分隔符,防 traversal 跳出 shotRoot。
func (h *MetricHandler) Screenshot(c *gin.Context) {
	cl := middleware.MustClaims(c)
	taskID, err := strconv.ParseInt(strings.TrimPrefix(c.Param("id"), "task-"), 10, 64)
	if err != nil || taskID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "路径参数 id 非法"})
		return
	}
	filename := strings.TrimSpace(c.Param("filename"))
	if filename == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "filename 必填"})
		return
	}
	abs, err := h.Svc.ScreenshotPath(c.Request.Context(), cl.TenantID, taskID, filename)
	if err != nil || abs == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "截图不存在或无权访问"})
		return
	}
	// 缓存 1h:截图一旦生成不会变,前端拿到 URL 后可大胆缓存
	c.Header("Cache-Control", "private, max-age=3600")
	c.File(abs)
}

// CancelLoginSession DELETE /api/v1/portal/metric/login-sessions/:id
//
// 前端关闭扫码 modal 时调用,标 cancelled 状态 + 后台 worker 立即退出,
// 释放 chromium 资源,不再继续等扫码。
func (h *MetricHandler) CancelLoginSession(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Svc.CancelLoginSession(c.Request.Context(), cl.TenantID, cl.UserID, id); err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// MyProxy GET /api/v1/portal/metric/my-proxy
//
// 返回当前 tenant 被分配的代理 IP 展示信息(脱敏:IP/地区/健康度,不含 user/pass)。
// 前端在扫码 modal 和创建任务页用,让企业用户看到"系统给我分配的出口 IP"。
// 没绑/无可用代理 → 返回 {"proxy": null},前端展示"暂未分配代理"。
func (h *MetricHandler) MyProxy(c *gin.Context) {
	cl := middleware.MustClaims(c)
	pr, routeMode := h.Svc.MyProxyRoute(cl.TenantID)
	c.JSON(http.StatusOK, gin.H{"proxy": pr, "route_mode": routeMode})
}

// CheckAccountHealth POST /api/v1/portal/metric/accounts/:id/check
//
// 主动跑一次指标平台账号的保活检测,刷新 status / last_check_at / last_check_note。
// 仿 platform-accounts/:id/check 的 publish 域版本,内部走 RuleProber.CheckHealth
// (按 rule.health_check DSL 探测 success/expired/banned)。
//
// 内部会启 chromium + 加载 cookies + 跑 ~30s,前端调用方应有 loading 状态。
func (h *MetricHandler) CheckAccountHealth(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	report, err := h.Svc.CheckHealth(ctx, cl.TenantID, id)
	if err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		if errors.Is(err, metric.ErrAccountManualBrowsing) || errors.Is(err, metric.ErrAccountBusy) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, report)
}

// ListAccounts GET /api/v1/portal/metric/accounts
//
// 列出企业的 AI 测评账号(仿自媒体账号管理)。同表的自媒体账号已被测评平台码过滤排除。
// 顺带返回平台 code→name,供前端表格展示平台显示名。
func (h *MetricHandler) ListAccounts(c *gin.Context) {
	cl := middleware.MustClaims(c)
	accountSource, sourceErr := h.Svc.MetricAccountSource(cl.TenantID)
	if sourceErr != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "读取 AI 测评账号来源失败"})
		return
	}
	managedByPlatform := accountSource == tenant.MetricAccountSourcePlatform
	rows, err := h.Svc.ListAccounts(c.Request.Context(), cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.AttachLatestAccountProbes(c.Request.Context(), rows); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取账号询问巡检结果失败"})
		return
	}
	platforms := map[string]string{}
	platformAvailability := map[string]gin.H{}
	if h.Probers != nil {
		if items, perr := h.Probers.ListPlatforms(c.Request.Context()); perr == nil {
			for _, p := range items {
				platforms[p.Code] = p.Name
				bound, health, reason, accountID := h.Svc.PlatformAvailability(cl.TenantID, p.Code)
				platformAvailability[p.Code] = gin.H{
					"bound": bound, "health": health, "reason": reason, "account_id": accountID,
				}
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"items": rows, "platforms": platforms,
		"account_source": accountSource, "managed_by_platform": managedByPlatform,
		"platform_availability": platformAvailability,
		// Temporary compatibility aliases for independently shipped portal builds.
		"source": accountSource, "managed": managedByPlatform, "availability": platformAvailability,
	})
}

// DeleteAccount DELETE /api/v1/portal/metric/accounts/:id
func (h *MetricHandler) DeleteAccount(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Svc.DeleteAccount(c.Request.Context(), cl.TenantID, id); err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		if errors.Is(err, metric.ErrAccountManualBrowsing) || errors.Is(err, metric.ErrAccountBusy) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetAccountName PUT /api/v1/portal/metric/accounts/:id/name  body:{account_name}
func (h *MetricHandler) SetAccountName(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req struct {
		AccountName string `json:"account_name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if strings.TrimSpace(req.AccountName) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "账号名不能为空"})
		return
	}
	if err := h.Svc.RenameAccount(c.Request.Context(), cl.TenantID, id, req.AccountName); err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "account_name": strings.TrimSpace(req.AccountName)})
}

// GetLoginSession GET /api/v1/portal/metric/login-sessions/:id
func (h *MetricHandler) GetLoginSession(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	sess, err := h.Svc.GetLoginSession(c.Request.Context(), cl.TenantID, cl.UserID, id)
	if err != nil {
		if writePlatformAccountManaged(c, err) {
			return
		}
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在或已过期"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, sess)
}

// ── 时间趋势 ────────────────────────────────────────────────────────

// ── 自动评测任务模板 ────────────────────────────────────────────────

// TemplateSaveReq 保存模板请求。
type TemplateSaveReq struct {
	Name               string            `json:"name"`
	Description        string            `json:"description"`
	BrandName          string            `json:"brand_name"`
	BrandAliases       []string          `json:"brand_aliases"`
	ProductDescription string            `json:"product_description"`
	BrandDescription   string            `json:"brand_description"`
	Region             string            `json:"region"`
	SourceURL          string            `json:"source_url"`
	ConversionGoalID   int64             `json:"conversion_goal_id"`
	ExtraParams        map[string]string `json:"extra_params"`
	Platforms          []string          `json:"platforms"`
	QuestionCount      int               `json:"question_count"`
	KnowledgeBaseIDs   []int64           `json:"knowledge_base_ids"`
	// 选词配置(0074):候选关键词矩阵(空=全选)+ 策略(all/random/rotate)+ N。文章标题"有就自动",无需开关。
	KeywordGroupIDs  []int64 `json:"keyword_group_ids"`
	KeywordStrategy  string  `json:"keyword_strategy"`
	KeywordPickCount int     `json:"keyword_pick_count"`
	// 出题模式(0106):ai(默认)/direct(直接用拓词当提问)。
	QuestionMode string `json:"question_mode"`
	// 测评类型(0113):unbranded(可见度,默认)/branded(口碑品牌词)。
	EvalKind     string `json:"eval_kind"`
	ScheduleCron string `json:"schedule_cron"`
}

// PortalListTemplates GET /api/v1/portal/metric/automation-templates
// (向后兼容旧的"列表"语义,但实际只有 0 或 1 条)
func (h *MetricHandler) PortalListTemplates(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Templates.PortalList(c.Request.Context(), cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// PortalMyAutomation GET /api/v1/portal/metric/my-automation
//
// 当前 tenant 的自动评测配置:有则返回单条,没有返回 {config: null}。
// portal "我的自动评测"页面打开时调用,根据返回决定是"新建"还是"编辑"。
func (h *MetricHandler) PortalMyAutomation(c *gin.Context) {
	cl := middleware.MustClaims(c)
	t, err := h.Templates.MyConfig(c.Request.Context(), cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"config": t})
}

// PortalSaveTemplate POST /api/v1/portal/metric/my-automation
//
// 自动评测每个 tenant 唯一一条,Service.Save 内部按 tenant_id upsert,
// 不读路径 :id —— 当前路由无该参数,强行解析只会得到"路径参数 id 非法"。
func (h *MetricHandler) PortalSaveTemplate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req TemplateSaveReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	t, err := h.Templates.Save(c.Request.Context(), template.SaveInput{
		TenantID:           cl.TenantID,
		UserID:             cl.UserID,
		Name:               req.Name,
		Description:        req.Description,
		BrandName:          req.BrandName,
		BrandAliases:       req.BrandAliases,
		ProductDescription: req.ProductDescription,
		BrandDescription:   req.BrandDescription,
		Region:             req.Region,
		SourceURL:          req.SourceURL,
		ConversionGoalID:   req.ConversionGoalID,
		ExtraParams:        req.ExtraParams,
		Platforms:          req.Platforms,
		QuestionCount:      req.QuestionCount,
		KnowledgeBaseIDs:   req.KnowledgeBaseIDs,
		KeywordGroupIDs:    req.KeywordGroupIDs,
		KeywordStrategy:    req.KeywordStrategy,
		KeywordPickCount:   req.KeywordPickCount,
		QuestionMode:       req.QuestionMode,
		EvalKind:           req.EvalKind,
		ScheduleCron:       req.ScheduleCron,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, t)
}

// PortalSetTemplateEnabled PATCH /:id/enabled
func (h *MetricHandler) PortalSetTemplateEnabled(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Templates.SetEnabled(c.Request.Context(), cl.TenantID, id, body.Enabled); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PortalDeleteTemplate DELETE /:id
func (h *MetricHandler) PortalDeleteTemplate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Templates.Delete(c.Request.Context(), cl.TenantID, id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Trend GET /api/v1/portal/metric/trend?signature=xxx&limit=20
func (h *MetricHandler) Trend(c *gin.Context) {
	cl := middleware.MustClaims(c)
	sig := strings.TrimSpace(c.Query("signature"))
	if sig == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "signature 必填"})
		return
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	points, err := h.Svc.Trend(c.Request.Context(), cl.TenantID, sig, limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": points})
}

// ── 报告 PDF 导出 ─────────────────────────────────────────────────

// ExportTaskPDF GET /api/v1/portal/metric/tasks/:id/export-pdf
//
// 把任务详情渲染为 PDF(chromium 后端渲染),包含 logo + 版权 + 报告全部章节。
// 频率限制:单租户 60s 内最多 3 次,触发返 429 + retry_after。
// 任务未完成(report==nil)返 404。
func (h *MetricHandler) ExportTaskPDF(c *gin.Context) {
	cl := middleware.MustClaims(c)
	taskID, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	// 限流先行 — 验证 + 计数都比生成 PDF 便宜
	if info, err := h.Svc.CheckExportLimit(c.Request.Context(), cl.TenantID, "task"); err != nil {
		c.Header("Retry-After", strconv.Itoa(info.RetryAfterSec))
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error":       "导出过于频繁,请稍后再试",
			"retry_after": info.RetryAfterSec,
		})
		return
	}
	siteName, logoURL, contactInfo := h.pdfBranding(cl.TenantID)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()
	pdf, err := h.Svc.ExportTaskPDF(ctx, metric.ExportTaskPDFInput{
		TenantID:    cl.TenantID,
		TaskID:      taskID,
		SiteName:    siteName,
		LogoURL:     logoURL,
		ContactInfo: contactInfo,
	})
	if err != nil {
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在或尚未完成报告"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "生成报告失败:" + err.Error()})
		return
	}
	c.Header("Content-Type", "application/pdf")
	c.Header("Content-Disposition", "attachment; filename=metric-report.pdf")
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "application/pdf", pdf)
}

// ExportDashboardAIReportReq 看板 AI 总报告入参。
type ExportDashboardAIReportReq struct {
	Scope string   `json:"scope"` // recent / all
	Focus []string `json:"focus"` // exposure / sentiment / platform / trend
	Note  string   `json:"note"`
}

// ExportDashboardAIReport POST /api/v1/portal/metric/dashboard/ai-report
//
// 基于看板聚合数据,先调 LLM 生成中文 markdown,再渲染为 PDF 下载。
// 频率限制更严:60s 内 1 次 + 1h 内 5 次,避免被刷烧 LLM token。
func (h *MetricHandler) ExportDashboardAIReport(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req ExportDashboardAIReportReq
	// 允许空 body
	if c.Request.ContentLength > 0 {
		_ = c.ShouldBindJSON(&req)
	}
	// 两级限流:1/min + 5/h,任一命中即拒
	for _, scope := range []string{"dashboard_minute", "dashboard_hour"} {
		if info, err := h.Svc.CheckExportLimit(c.Request.Context(), cl.TenantID, scope); err != nil {
			c.Header("Retry-After", strconv.Itoa(info.RetryAfterSec))
			c.JSON(http.StatusTooManyRequests, gin.H{
				"error":       "生成报告过于频繁,请稍后再试",
				"retry_after": info.RetryAfterSec,
				"scope":       info.Scope,
			})
			return
		}
	}
	siteName, logoURL, contactInfo := h.pdfBranding(cl.TenantID)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 115*time.Second)
	defer cancel()
	pdf, err := h.Svc.ExportDashboardPDF(ctx, metric.ExportDashboardPDFInput{
		TenantID:    cl.TenantID,
		Scope:       strings.TrimSpace(req.Scope),
		Focus:       req.Focus,
		UserNote:    strings.TrimSpace(req.Note),
		SiteName:    siteName,
		LogoURL:     logoURL,
		ContactInfo: contactInfo,
	})
	if err != nil {
		if errors.Is(err, metric.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "暂无可分析的任务数据,请先完成至少一次测效果任务"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "生成报告失败:" + err.Error()})
		return
	}
	c.Header("Content-Type", "application/pdf")
	c.Header("Content-Disposition", "attachment; filename=dashboard-report.pdf")
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "application/pdf", pdf)
}

// ============================================================================
// admin 端:平台规则维护 + 调度配置
// ============================================================================

// MetricAdminHandler admin 端入口。
type MetricAdminHandler struct {
	Rules     *rule.Service
	Templates *template.Service
	Tenants   *tenant.Service // 可空:非空时审核列表附带「归属代理」便于超管代审识别归属
}

// AdminListAutomationTemplates GET /admin/metric/automation-templates?review=pending&owner=direct
func (h *MetricAdminHandler) AdminListAutomationTemplates(c *gin.Context) {
	scope := parseOwnerScope(c)
	rows, err := h.Templates.AdminList(c.Request.Context(), c.Query("review"), scope.AgentTenantID, scope.DirectOnly)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "owners": h.templateOwners(rows)})
}

// templateOwners 解析这批测评模板各自企业的「归属代理」,map[企业tenantID]AgentOwner。
func (h *MetricAdminHandler) templateOwners(rows []*template.Template) map[int64]tenant.AgentOwner {
	if h.Tenants == nil || len(rows) == 0 {
		return map[int64]tenant.AgentOwner{}
	}
	ids := make([]int64, 0, len(rows))
	seen := map[int64]bool{}
	for _, r := range rows {
		if r != nil && r.TenantID > 0 && !seen[r.TenantID] {
			seen[r.TenantID] = true
			ids = append(ids, r.TenantID)
		}
	}
	owners, _ := h.Tenants.AgentOwnersByTenants(ids)
	return owners
}

// AdminReviewAutomationTemplate POST /admin/metric/automation-templates/:id/review
type AdminReviewReq struct {
	Approved bool   `json:"approved"`
	Note     string `json:"note"`
}

func (h *MetricAdminHandler) AdminReviewAutomationTemplate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var req AdminReviewReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Templates.AdminReview(c.Request.Context(), id, cl.UserID, req.Approved, req.Note); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AdminBulkReviewAutomationTemplates POST /admin/review/metric-automation/batch
type AdminBulkReviewReq struct {
	IDs      []int64 `json:"ids" binding:"required"`
	Approved bool    `json:"approved"`
	Note     string  `json:"note"`
}

func (h *MetricAdminHandler) AdminBulkReviewAutomationTemplates(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req AdminBulkReviewReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	n, err := h.Templates.AdminBulkReview(c.Request.Context(), req.IDs, cl.UserID, req.Approved, req.Note)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "updated": n})
}

// AdminListRules GET /api/v1/admin/metric/rules
func (h *MetricAdminHandler) AdminListRules(c *gin.Context) {
	rows, err := h.Rules.List(c.Request.Context(), false, c.Query("kw"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// AdminGetRule GET /api/v1/admin/metric/rules/:id
func (h *MetricAdminHandler) AdminGetRule(c *gin.Context) {
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	r, err := h.Rules.Get(c.Request.Context(), id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, r)
}

// AdminSaveRule POST/PUT /api/v1/admin/metric/rules
func (h *MetricAdminHandler) AdminSaveRule(c *gin.Context) {
	var r rule.Rule
	if err := c.ShouldBindJSON(&r); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 路径 :id 优先于 body.id
	if idStr := c.Param("id"); idStr != "" {
		if id, err := strconv.ParseInt(idStr, 10, 64); err == nil {
			r.ID = id
		}
	}
	if err := h.Rules.Save(c.Request.Context(), &r); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, r)
}

// AdminSetRuleEnabled PATCH /api/v1/admin/metric/rules/:id/enabled
func (h *MetricAdminHandler) AdminSetRuleEnabled(c *gin.Context) {
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Rules.SetEnabled(c.Request.Context(), id, body.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AdminDiagnoseRules GET /api/v1/admin/metric/rules/diagnose
//
// 返回当前 metric_rules 表与代码内置规则的一致性诊断。
// 看 missing_builtins 字段就能直接知道"豆包/DeepSeek 在不在 DB 里"。
func (h *MetricAdminHandler) AdminDiagnoseRules(c *gin.Context) {
	info, err := h.Rules.Diagnose(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, info)
}

// AdminResetDefaults POST /api/v1/admin/metric/rules/reset-defaults
//
// 强制覆盖所有内置规则到 seed.go 的最新版本(无视用户改动)。
// 用于"启动期 seed 失败 / 用户误删 / selector 升级后回滚到官方默认"等场景。
func (h *MetricAdminHandler) AdminResetDefaults(c *gin.Context) {
	if err := h.Rules.ResetDefaults(c.Request.Context(), true); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AdminDeleteRule DELETE /api/v1/admin/metric/rules/:id
//
// 内置规则(is_system=1)允许删,但 UI 应当二次确认;handler 层不再拦,
// 让 admin 拥有"出错时硬重置"的能力。删除后服务端启动期 seed 会再写回来。
func (h *MetricAdminHandler) AdminDeleteRule(c *gin.Context) {
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	if err := h.Rules.Delete(c.Request.Context(), id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
