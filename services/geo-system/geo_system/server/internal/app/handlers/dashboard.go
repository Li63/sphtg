package handlers

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
)

// DashboardHandler 首页 KPI 概览。
//
// 直接走 DB COUNT,不走各 domain Service —— 这几个数字是首屏每次都要看到的,
// 多个 service 各自 list 取 total 会多发好几次查询,集中在这里更直接。
type DashboardHandler struct {
	DB *gorm.DB
}

// Summary GET /api/v1/portal/dashboard/summary
//
// 返回当前租户的 KPI:
//   - kb_chunks:已切片入库的 knowledge_chunks 数(向量库实际可被检索的条目)
//   - articles:articles 表里未软删的总数
//   - published:累计发布数 = publish_records.status='success' 的记录数
//     (同时包含"自有平台账号发布"与"媒体广场(meiti)成功发布",
//     与 KPI 卡 caption"累计发布"语义一致;一篇文章发到多个媒体计多次)
func (h *DashboardHandler) Summary(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if h.DB == nil {
		c.JSON(http.StatusOK, gin.H{"kb_chunks": 0, "articles": 0, "published": 0})
		return
	}
	var kbChunks, articles, published int64

	// 三个 count 用同一个 tenant 过滤;deleted_at IS NULL 由 GORM soft-delete 自动加
	if err := h.DB.Table("knowledge_chunks").
		Where("tenant_id = ?", cl.TenantID).
		Count(&kbChunks).Error; err != nil {
		// 表不存在时不算错,直接 0
		kbChunks = 0
	}
	if err := h.DB.Table("articles").
		Where("tenant_id = ? AND deleted_at IS NULL", cl.TenantID).
		Count(&articles).Error; err != nil {
		articles = 0
	}
	// 累计发布:publish_records 没有 soft-delete 字段(见 0001 schema),
	// 直接按 tenant + status=success 统计。meiti 走 mapExternalStatus
	// 映射到 success(外部 4/11/12),自然纳入计数。
	if err := h.DB.Table("publish_records").
		Where("tenant_id = ? AND status = ?", cl.TenantID, "success").
		Count(&published).Error; err != nil {
		published = 0
	}

	c.JSON(http.StatusOK, gin.H{
		"kb_chunks": kbChunks,
		"articles":  articles,
		"published": published,
	})
}

// HomeOverview GET /api/v1/portal/dashboard/home-overview
//
// 给企业首页工作台用,聚合多张表的核心 KPI + 最近 7 天趋势。
// 单接口聚合而不是前端拉一堆 list,首屏请求数从 6+ 降到 1,延迟稳定。
//
// 返回字段:
//   - kb_chunks / articles / published 与 Summary 一致(兼容老前端)
//   - knowledge_files:        本企业上传的知识库文件数
//   - automation_active:      已通过审核且启用的自动任务模板数
//   - automation_total:       全部自动任务模板数(含待审核)
//   - batch_running:          后台运行中的批量生成任务数
//   - metric_tasks:           测效果任务总数
//   - metric_tasks_done:      已完成测效果任务数
//   - overall_score:          所有已完成测效果任务按 question_count 加权的综合分
//     (0 表示无数据);权重选 question_count 是因为题量越大
//     分数越能代表"该任务对品牌曝光全景的反映程度"。
//   - articles_7d:            最近 7 天文章新增数(7 个数字,左老右新)
func (h *DashboardHandler) HomeOverview(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if h.DB == nil {
		c.JSON(http.StatusOK, gin.H{})
		return
	}
	var (
		kbChunks, articles, published     int64
		knowledgeFiles                    int64
		automationActive, automationTotal int64
		batchRunning                      int64
		metricTasks, metricTasksDone      int64
	)

	_ = h.DB.Table("knowledge_chunks").Where("tenant_id = ?", cl.TenantID).Count(&kbChunks).Error
	_ = h.DB.Table("articles").Where("tenant_id = ? AND deleted_at IS NULL", cl.TenantID).Count(&articles).Error
	_ = h.DB.Table("publish_records").Where("tenant_id = ? AND status = ?", cl.TenantID, "success").Count(&published).Error
	// 知识库源文件 = knowledge_items 表里的记录数(每条 item 对应一份文件 / 一次粘贴的文本)
	_ = h.DB.Table("knowledge_items").Where("tenant_id = ? AND deleted_at IS NULL", cl.TenantID).Count(&knowledgeFiles).Error

	_ = h.DB.Table("automation_templates").
		Where("tenant_id = ? AND deleted_at IS NULL", cl.TenantID).
		Count(&automationTotal).Error
	_ = h.DB.Table("automation_templates").
		Where("tenant_id = ? AND deleted_at IS NULL AND review_status = ? AND enabled = 1", cl.TenantID, "approved").
		Count(&automationActive).Error

	_ = h.DB.Table("batch_tasks").
		Where("tenant_id = ? AND status IN ?", cl.TenantID, []string{"pending", "running"}).
		Count(&batchRunning).Error

	_ = h.DB.Table("metric_tasks").
		Where("tenant_id = ? AND deleted_at IS NULL", cl.TenantID).
		Count(&metricTasks).Error
	_ = h.DB.Table("metric_tasks").
		Where("tenant_id = ? AND deleted_at IS NULL AND status = ?", cl.TenantID, "done").
		Count(&metricTasksDone).Error

	// 综合分:按 question_count 加权平均所有已完成任务的 overall_score。
	// 仅算 overall_score > 0 的任务,避免老 schema 默认 0 把均值拉低;
	// NULLIF 防 0 题数任务的极端 case 触发除零。
	type aggRow struct {
		WeightedScore float64 `gorm:"column:weighted_score"`
	}
	var agg aggRow
	_ = h.DB.Table("metric_tasks").
		Select("COALESCE(SUM(overall_score * question_count) / NULLIF(SUM(question_count), 0), 0) AS weighted_score").
		Where("tenant_id = ? AND status = ? AND deleted_at IS NULL AND overall_score > 0", cl.TenantID, "done").
		Scan(&agg).Error
	overallScore := int(agg.WeightedScore + 0.5) // 四舍五入到整数

	// 最近 7 天文章新增数:左老右新对齐到 server 本地时区的日期。
	//
	// 实现思路:
	//   - 拉本周区间内文章的 created_at(原始 UTC time.Time)
	//   - 在 Go 里 .In(local) 转到 server 本地时区再按 yyyy-MM-dd 分桶
	// 这样避开 MySQL DATE() 跨时区取错日的坑(例如 server 是 +08,DB 是 UTC,
	// 一篇 2026-05-25 23:00 +08 的文章在 MySQL 里是 2026-05-25 15:00 UTC,
	// 直接 DATE() 还是 2026-05-25;但 2026-05-26 02:00 +08 = 2026-05-25 18:00 UTC,
	// 直接 DATE() 就把它错算到前一天)。
	// 数据量评估:单租户 7 天内文章数极大概率 < 1k,一次性拉出来无压力。
	articles7d := make([]int64, 7)
	loc := time.Now().Location()
	now := time.Now().In(loc)
	weekStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).
		Add(-6 * 24 * time.Hour)
	type onlyCreated struct {
		CreatedAt time.Time `gorm:"column:created_at"`
	}
	var rows []onlyCreated
	_ = h.DB.Table("articles").
		Select("created_at").
		Where("tenant_id = ? AND deleted_at IS NULL AND created_at >= ?", cl.TenantID, weekStart).
		Scan(&rows).Error
	indexByDay := map[string]int{}
	for i := range 7 {
		day := weekStart.Add(time.Duration(i) * 24 * time.Hour).Format("2006-01-02")
		indexByDay[day] = i
	}
	for _, r := range rows {
		day := r.CreatedAt.In(loc).Format("2006-01-02")
		if idx, ok := indexByDay[day]; ok {
			articles7d[idx]++
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"kb_chunks":         kbChunks,
		"articles":          articles,
		"published":         published,
		"knowledge_files":   knowledgeFiles,
		"automation_active": automationActive,
		"automation_total":  automationTotal,
		"batch_running":     batchRunning,
		"metric_tasks":      metricTasks,
		"metric_tasks_done": metricTasksDone,
		"overall_score":     overallScore,
		"articles_7d":       articles7d,
	})
}

// AdminSummary GET /api/v1/admin/dashboard/summary
//
// 超管视角:跨租户聚合,不带 tenant 过滤。
//
// 返回字段:
//   - orgs:              企业数(organizations 未软删且 org_type=enterprise,不含代理)
//   - users:             企业用户数(role∈{org_admin,org_user};不含超管与代理团队)
//   - articles:          文章累计创作数(articles 未软删)
//   - publishes:         累计发布数 = publish_records.status='success'
//     含"自有平台账号发布"+ "媒体广场(meiti) 成功发布"
//   - metric_tasks:      测效果任务总数(metric_tasks 未软删)
//   - metric_tasks_done: 已完成测效果任务
//   - metric_queries:    累计询问执行次数(metric_queries 状态 done)
//   - brand_hits:        累计本品牌被命中次数(优先 insight.brand_mentioned,
//     无 insight 回退 metric_queries.mentioned_brand)
//   - exposure_rate:     brand_hits / metric_queries
//   - platforms_active:  正在被使用的 AI 平台数(distinct platform_code)
//
// 单独的失败 count 不算 error 返回总错 — 表不存在时该字段为 0,看板能局部显示。
func (h *DashboardHandler) AdminSummary(c *gin.Context) {
	if h.DB == nil {
		c.JSON(http.StatusOK, gin.H{})
		return
	}
	var (
		orgs, users, articles, publishes int64
		metricTasks, metricTasksDone     int64
		metricQueries, brandHits         int64
		platformsActive                  int64
	)

	// 企业数:organizations 表代理(org_type=agent)与企业(enterprise)共表,这里只统计企业,
	// 排除代理与软删;status=0(suspended) 仍算"存在的企业"。口径与 tenant.List / app.go node 上报一致。
	_ = h.DB.Table("organizations").Where("deleted_at IS NULL AND org_type = ?", "enterprise").Count(&orgs).Error
	// 用户数:只统计企业用户(org_admin/org_user),按 role 精确口径——既排除平台超管,
	// 也排除代理团队(agent_admin/agent_user,其 tenant_id>0 会被旧的 tenant_id>0 口径误计入)。
	_ = h.DB.Table("users").Where("deleted_at IS NULL AND role IN ?", []string{"org_admin", "org_user"}).Count(&users).Error
	_ = h.DB.Table("articles").Where("deleted_at IS NULL").Count(&articles).Error
	// 累计发布:publish_records 没有 deleted_at 字段,status=success 已经包含
	// 媒体广场 mapExternalStatus(4/11/12 → success)的成功投放。
	_ = h.DB.Table("publish_records").Where("status = ?", "success").Count(&publishes).Error

	_ = h.DB.Table("metric_tasks").Where("deleted_at IS NULL").Count(&metricTasks).Error
	_ = h.DB.Table("metric_tasks").Where("status = ? AND deleted_at IS NULL", "done").Count(&metricTasksDone).Error
	_ = h.DB.Table("metric_queries").Where("status = ?", "done").Count(&metricQueries).Error

	// 命中口径与 portal 看板一致:优先 insight.brand_mentioned,无则回退旧字段。
	// COALESCE 让"insight 还没跑出来的历史 query"仍按旧关键词匹配计入,不会突然 0。
	_ = h.DB.Table("metric_queries AS q").
		Joins("LEFT JOIN metric_query_insights AS i ON i.query_id = q.id").
		Where("q.status = ? AND COALESCE(i.brand_mentioned, q.mentioned_brand) = 1", "done").
		Count(&brandHits).Error

	// 实际在跑的 AI 平台数:metric_queries 至少有一条 done 的 platform 算激活
	_ = h.DB.Table("metric_queries").
		Where("status = ?", "done").
		Distinct("platform_code").
		Count(&platformsActive).Error

	exposureRate := 0.0
	if metricQueries > 0 {
		exposureRate = float64(brandHits) / float64(metricQueries)
	}

	c.JSON(http.StatusOK, gin.H{
		"orgs":              orgs,
		"users":             users,
		"articles":          articles,
		"publishes":         publishes,
		"metric_tasks":      metricTasks,
		"metric_tasks_done": metricTasksDone,
		"metric_queries":    metricQueries,
		"brand_hits":        brandHits,
		"exposure_rate":     exposureRate,
		"platforms_active":  platformsActive,
	})
}

// AdminPendingCounts GET /api/v1/admin/review/pending-counts
//
// 三类审核的待办数量,供侧栏菜单角标 / 仪表盘"待我审核"卡轮询。轻量只读 COUNT。
//   - automation:   automation_templates.review_status='pending'(未软删)
//   - media_square: publish_records.review_status='pending' 且 platform_code='meiti'
//   - metric:       metric_automation_templates.review_status='pending'(未软删)
//
// 单项 COUNT 失败按 0 计,不让整接口报错,角标能局部显示。
func (h *DashboardHandler) AdminPendingCounts(c *gin.Context) {
	if h.DB == nil {
		c.JSON(http.StatusOK, gin.H{})
		return
	}
	var automation, mediaSquare, metric int64
	_ = h.DB.Table("automation_templates").
		Where("review_status = ? AND deleted_at IS NULL", "pending").Count(&automation).Error
	_ = h.DB.Table("publish_records").
		Where("review_status = ? AND platform_code = ?", "pending", "meiti").Count(&mediaSquare).Error
	_ = h.DB.Table("metric_automation_templates").
		Where("review_status = ? AND deleted_at IS NULL", "pending").Count(&metric).Error
	c.JSON(http.StatusOK, gin.H{
		"automation":   automation,
		"media_square": mediaSquare,
		"metric":       metric,
		"total":        automation + mediaSquare + metric,
	})
}
