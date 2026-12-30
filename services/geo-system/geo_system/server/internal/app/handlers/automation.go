// automation.go 自动任务模板 handlers(portal + admin)。
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/automation"
	"github.com/yuanxujie/geo-system/internal/domain/automationexec"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// SchedulerReloader 让 handler 在审核通过/启停后主动通知 scheduler 重新读表,
// 不直接 import scheduler 包,避免循环依赖。
type SchedulerReloader interface {
	Reload() error
}

type AutomationHandler struct {
	Selfmedia *selfmedia.Service
	Svc       *automation.Service
	Scheduler SchedulerReloader
	Tenants   *tenant.Service // 超管审核列表附「归属代理」,可空(空则不附)
	// Exec 手动触发(PortalTrigger)用的执行器;可空(空则手动触发返回 503)。
	Exec *automationexec.Service
	// Log 手动触发的后台 goroutine 记日志用;可空(NewNop 兜底)。
	Log *zap.Logger
}

// requireOrgAdmin 自动任务写操作(创建/编辑/启停/删除/手动触发)只允许企业管理员:
// 这是长期扣费 + 自动对外发布的入口,org_user 只读(列表/详情/产物)。
// 返回 false 时已写出 403,调用方直接 return。
func requireOrgAdmin(c *gin.Context) bool {
	cl := middleware.MustClaims(c)
	if cl.Role != string(jwt.RoleOrgAdmin) {
		c.JSON(http.StatusForbidden, gin.H{
			"error": "仅企业管理员可执行此操作",
			"code":  "org_admin_required",
		})
		return false
	}
	return true
}

func (h *AutomationHandler) notifyScheduler() {
	if h.Scheduler != nil {
		_ = h.Scheduler.Reload()
	}
}

// templateView 对外输出投影:嵌入 Template 并用 json:"-" 屏蔽 provider_id/model_snapshot,
// 既满足"不泄露模型/provider"约束,又自动透传其余全部字段(避免漏字段导致前端回存清零)。
// 注:仅用于 portal 对外响应;AdminList(超管审核)仍直接输出完整 Template。
type templateView struct {
	automation.Template
	ProviderID    int64  `json:"-"`
	ModelSnapshot string `json:"-"`
	// 以下字段覆盖嵌入模型的同名发布配置。只读成员只查看任务事实与运行结果，
	// 不接收媒体筛选、其他成员的自媒体账号 ID 或站点发布目标。
	TargetPlatforms   json.RawMessage `json:"target_platforms,omitempty"`
	PlatformStrategy  *string         `json:"platform_strategy,omitempty"`
	TargetAccountIDs  json.RawMessage `json:"target_account_ids,omitempty"`
	PublishMode       *string         `json:"publish_mode,omitempty"`
	MediaSquare       json.RawMessage `json:"media_square,omitempty"`
	Selfmedia         json.RawMessage `json:"selfmedia,omitempty"`
	CustomSites       json.RawMessage `json:"custom_sites,omitempty"`
	MediaRotateCursor *int            `json:"media_rotate_cursor,omitempty"`
}

// int8PtrDefault 解析「默认开启」的 0/1 开关:nil(未传)→ def;否则归一为 0/1(任意非零视作 1)。
// 给时间标签 / 二次优化这类默认开的开关用,区分老前端缺字段(回落默认开)与显式关闭(传 0)。
func int8PtrDefault(p *int8, def int8) int8 {
	if p == nil {
		return def
	}
	if *p != 0 {
		return 1
	}
	return 0
}

func toTemplateView(t automation.Template, includePublishConfig bool) templateView {
	v := templateView{Template: t}
	if includePublishConfig {
		v.TargetPlatforms = t.TargetPlatforms
		v.PlatformStrategy = &t.PlatformStrategy
		v.TargetAccountIDs = t.TargetAccountIDs
		v.PublishMode = &t.PublishMode
		v.MediaSquare = t.MediaSquare
		v.Selfmedia = t.Selfmedia
		v.CustomSites = t.CustomSites
		v.MediaRotateCursor = &t.MediaRotateCursor
	}
	return v
}

func toTemplateViews(rows []automation.Template, includePublishConfig bool) []templateView {
	out := make([]templateView, len(rows))
	for i, r := range rows {
		out[i] = toTemplateView(r, includePublishConfig)
	}
	return out
}

// ── portal ─────────────────────────────────────────────────────────────────

// List GET /api/v1/portal/automation-templates
func (h *AutomationHandler) PortalList(c *gin.Context) {
	cl := middleware.MustClaims(c)
	page := atoiDefault(c.Query("page"), 1)
	pageSize := atoiDefault(c.Query("page_size"), 30)
	rows, total, err := h.Svc.List(cl.TenantID, page, pageSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"items": toTemplateViews(rows, cl.Role != string(jwt.RoleOrgUser)),
		"total": total,
	})
}

// Save POST/PUT /api/v1/portal/automation-templates
func (h *AutomationHandler) PortalSave(c *gin.Context) {
	if !requireOrgAdmin(c) {
		return
	}
	cl := middleware.MustClaims(c)
	var req struct {
		ID          int64  `json:"id"`
		Name        string `json:"name" binding:"required"`
		Description string `json:"description"`
		// 关键词矩阵:单 ID(老前端兼容)+ 多选数组 + 挑选策略。
		// 修复:此前 DTO 只绑 keyword_group_id,前端提交的 keyword_group_ids/keyword_group_strategy
		// 被 Gin 静默丢弃 → 多选矩阵存成单元素、策略永远回落 random,编辑已有模板还会破坏性覆盖。
		KeywordGroupID       int64           `json:"keyword_group_id"`
		KeywordGroupIDs      json.RawMessage `json:"keyword_group_ids"`
		KeywordGroupStrategy string          `json:"keyword_group_strategy"`
		KeywordTargetIDs     json.RawMessage `json:"keyword_target_ids"`
		PromptTemplateIDs    json.RawMessage `json:"prompt_template_ids"`
		PromptStrategy       string          `json:"prompt_strategy"`
		ConversionGoalIDs    json.RawMessage `json:"conversion_goal_ids"`
		ProviderID           int64           `json:"provider_id"`
		ModelSnapshot        string          `json:"model_snapshot"`
		TargetPlatforms      json.RawMessage `json:"target_platforms"`
		PlatformStrategy     string          `json:"platform_strategy"`
		TargetAccountIDs     json.RawMessage `json:"target_account_ids"`
		PublishMode          string          `json:"publish_mode"`
		ScheduleCron         string          `json:"schedule_cron"`
		// AutoCover 0/1。前端通过复选框传 boolean,这里宽松接受 0/1 形式。
		AutoCover int8 `json:"auto_cover"`
		// AutoInlineImages 0/1。0=关闭,1=开启"文章正文自动插图"。
		AutoInlineImages int8 `json:"auto_inline_images"`
		// 配图来源(封面 / 正文插图各自独立):'ai'=AI 生图 / 'gallery'=图库分类随机选(迁移 0114/0124)。
		// 修复:此前 PortalSave 漏收这四个字段,导致 ImageSourcePicker 的选择保存时被丢弃、回落空串(等价 ai)。
		CoverImageSource        string `json:"cover_image_source"`
		CoverGalleryCategoryID  int64  `json:"cover_gallery_category_id"`
		InlineImageSource       string `json:"inline_image_source"`
		InlineGalleryCategoryID int64  `json:"inline_gallery_category_id"`
		// 与单篇/批量生成对齐的生成选项(自动任务定时跑,持久化在模板上):
		//   KnowledgeItemIDs   手动选择的知识库 item id(空=自动检索全部)
		//   IncludeContactInfo 是否带联系方式(0=不带,抑制泄露;1=带)
		//   GenerateSummary    是否 AI 生成摘要(0=不生成,默认;1=生成)
		//   WordCountRange     生成字数范围(空=系统默认 1500-2000)
		KnowledgeItemIDs   json.RawMessage `json:"knowledge_item_ids"`
		IncludeContactInfo int8            `json:"include_contact_info"`
		GenerateSummary    int8            `json:"generate_summary"`
		WordCountRange     string          `json:"word_count_range"`
		// SensitiveTemplateIDs 所选「敏感话术模板」id 数组(迁移0156);空=不启用。执行期现解析现展开词表。
		SensitiveTemplateIDs json.RawMessage `json:"sensitive_template_ids"`
		// AnalyzeTargetCustomer 0/1:生成前对所选矩阵的面向客户做二次分析。
		AnalyzeTargetCustomer int8 `json:"analyze_target_customer"`
		// 标题处理三开关(与单篇/批量同口径)。时间标签 / 二次优化默认【开】,故用指针区分「未传」与「显式 0」:
		// 老前端 / 缺省(nil)→ 回落默认开,避免被 int8 零值悄悄关掉;品牌词默认关,沿用 int8 即可。
		TitleAddTimeLabel *int8 `json:"title_add_time_label"`
		TitleOptimize     *int8 `json:"title_optimize"`
		// IncludeBrandInTitle 0/1:标题是否带企业品牌词(默认 0 不带;迁移 0121)。
		IncludeBrandInTitle int8 `json:"include_brand_in_title"`
		// MediaSquare 媒体广场渠道配置;空表示不启用。
		MediaSquare json.RawMessage `json:"media_square"`
		// Selfmedia 自媒体通道配置 {enabled, account_ids[]};空表示不启用。
		Selfmedia json.RawMessage `json:"selfmedia"`
		// CustomSites 自定义站点通道配置 {enabled, site_ids[]};空表示不启用(迁移0169)。
		CustomSites json.RawMessage `json:"custom_sites"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if len(req.Selfmedia) > 0 {
		var config selfmedia.ChannelConfig
		if err := json.Unmarshal(req.Selfmedia, &config); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "自媒体配置无效"})
			return
		}
		if config.Enabled && !allowSelfmediaChannel(c, h.Selfmedia, cl.TenantID, config.ExecutionChannel) {
			return
		}
	}
	// 企业级「AI 生图」开关(默认关闭):关闭时模板配图来源里的 'ai' 落库前降级 'gallery'。
	// 只改显式 'ai',不动空串/'gallery'(空串沿用列默认,避免改变老客户端语义);
	// automationexec 执行期另有同口径兜底,覆盖开关后来才关闭的存量模板。
	coerceImageSourcesForTenant(h.Tenants, cl.TenantID, &req.CoverImageSource, &req.InlineImageSource)
	// 时间标签 / 二次优化默认开:未传(nil)回落 1,显式传 0 才关。
	t := &automation.Template{
		ID:                      req.ID,
		TenantID:                cl.TenantID,
		Name:                    req.Name,
		Description:             req.Description,
		KeywordGroupID:          req.KeywordGroupID,
		KeywordGroupIDs:         req.KeywordGroupIDs,
		KeywordGroupStrategy:    req.KeywordGroupStrategy,
		KeywordTargetIDs:        req.KeywordTargetIDs,
		PromptTemplateIDs:       req.PromptTemplateIDs,
		PromptStrategy:          req.PromptStrategy,
		ConversionGoalIDs:       req.ConversionGoalIDs,
		ProviderID:              req.ProviderID,
		ModelSnapshot:           req.ModelSnapshot,
		TargetPlatforms:         req.TargetPlatforms,
		PlatformStrategy:        req.PlatformStrategy,
		TargetAccountIDs:        req.TargetAccountIDs,
		PublishMode:             req.PublishMode,
		ScheduleCron:            req.ScheduleCron,
		AutoCover:               req.AutoCover,
		AutoInlineImages:        req.AutoInlineImages,
		CoverImageSource:        req.CoverImageSource,
		CoverGalleryCategoryID:  req.CoverGalleryCategoryID,
		InlineImageSource:       req.InlineImageSource,
		InlineGalleryCategoryID: req.InlineGalleryCategoryID,
		KnowledgeItemIDs:        req.KnowledgeItemIDs,
		IncludeContactInfo:      req.IncludeContactInfo,
		GenerateSummary:         req.GenerateSummary,
		WordCountRange:          req.WordCountRange,
		SensitiveTemplateIDs:    req.SensitiveTemplateIDs,
		AnalyzeTargetCustomer:   req.AnalyzeTargetCustomer,
		TitleAddTimeLabel:       int8PtrDefault(req.TitleAddTimeLabel, 1),
		TitleOptimize:           int8PtrDefault(req.TitleOptimize, 1),
		IncludeBrandInTitle:     req.IncludeBrandInTitle,
		MediaSquare:             req.MediaSquare,
		Selfmedia:               req.Selfmedia,
		CustomSites:             req.CustomSites,
		CreatedBy:               cl.UserID,
	}
	if err := h.Svc.Save(t); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.notifyScheduler() // 重置为 pending,scheduler 应取消该模板
	c.JSON(http.StatusOK, toTemplateView(*t, true))
}

// PortalArtifacts GET /api/v1/portal/automation-templates/:id/artifacts
// 模板产物反查:每次执行产出 1 篇文章,倒序文章列表即执行历史,让用户能确认任务真的跑过。
func (h *AutomationHandler) PortalArtifacts(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	// 先确认模板存在且属于本租户:不存在返回 404,而非用空列表冒充「没运行过」。
	if _, err := h.Svc.Get(cl.TenantID, id); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "模板不存在"})
		return
	}
	page := atoiDefault(c.Query("page"), 1)
	pageSize := atoiDefault(c.Query("page_size"), 20)
	rows, total, err := h.Svc.Artifacts(cl.TenantID, id, page, pageSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// PortalRuns GET /api/v1/portal/automation-templates/:id/runs
// 运行历史:成功/失败/阶段/错误信息逐次可见 —— 根治「失败几十次门户仍显示未运行」。
func (h *AutomationHandler) PortalRuns(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if _, err := h.Svc.Get(cl.TenantID, id); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "模板不存在"})
		return
	}
	page := atoiDefault(c.Query("page"), 1)
	pageSize := atoiDefault(c.Query("page_size"), 20)
	rows, total, err := h.Svc.ListRuns(cl.TenantID, id, page, pageSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// PortalTrigger POST /api/v1/portal/automation-templates/:id/run
// 手动触发一次执行:补上「仅手动(空 cron)」模板此前根本无法运行的缺口;有 cron 的模板也可手动补跑。
//
// 与 cron 走同一条 Claim → Run 链路:计划槽用「manual:分钟桶」,同一分钟内重复点击/双击幂等让路
// (返回 409),不会双计费。执行在后台 goroutine 异步进行,立即返回 run_id 供前端轮询运行历史。
func (h *AutomationHandler) PortalTrigger(c *gin.Context) {
	if !requireOrgAdmin(c) {
		return
	}
	cl := middleware.MustClaims(c)
	if h.Exec == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "执行器未就绪"})
		return
	}
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	t, err := h.Svc.Get(cl.TenantID, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "模板不存在"})
		return
	}
	if t.ReviewStatus != automation.ReviewApproved {
		c.JSON(http.StatusBadRequest, gin.H{"error": "仅审核通过的模板可手动执行"})
		return
	}
	// 手动触发不要求 enabled:enabled 只控制 cron 调度;「仅手动」模板(空 cron)本就无需启用。
	run, err := h.Svc.ClaimRun(t, automation.TriggerManual, manualRunSlot())
	if err != nil {
		if errors.Is(err, automation.ErrRunSlotTaken) {
			c.JSON(http.StatusConflict, gin.H{"error": "该模板本分钟已有手动执行在进行,请稍候查看运行历史", "code": "run_in_progress"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	h.launchManualRun(t, run)
	c.JSON(http.StatusOK, gin.H{"ok": true, "run_id": run.ID})
}

func manualRunSlot() string {
	return "manual:" + time.Now().Format("200601021504")
}

func (h *AutomationHandler) launchManualRun(t *automation.Template, run *automation.Run) {
	log := h.Log
	if log == nil {
		log = zap.NewNop()
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Error("automation manual run panicked (recovered)", zap.Any("panic", r))
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), automationexec.GenBudget(t.WordCountRange))
		defer cancel()
		if _, rerr := h.Exec.Run(ctx, t, run); rerr != nil {
			log.Warn("automation manual run failed",
				zap.Int64("template_id", t.ID), zap.Int64("run_id", run.ID), zap.Error(rerr))
		}
	}()
}

const maxAutomationBulkIDs = 100

func normalizeBulkIDs(raw []int64) ([]int64, error) {
	ids := dedupPositiveIDs(raw)
	if len(ids) == 0 || len(ids) > maxAutomationBulkIDs {
		return nil, fmt.Errorf("请选择 1 至 %d 个模板", maxAutomationBulkIDs)
	}
	return ids, nil
}

func (h *AutomationHandler) PortalBulkTrigger(c *gin.Context) {
	if !requireOrgAdmin(c) {
		return
	}
	var req struct {
		IDs []int64 `json:"ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids 必须为非空整数数组"})
		return
	}
	ids, err := normalizeBulkIDs(req.IDs)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if h.Exec == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "执行器未就绪"})
		return
	}
	cl := middleware.MustClaims(c)
	slot := manualRunSlot()
	runIDs := make([]int64, 0, len(ids))
	skipped := []automation.BulkSkipItem{}
	for _, id := range ids {
		template, err := h.Svc.Get(cl.TenantID, id)
		var reason string
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			reason = "模板不存在"
		case err != nil:
			reason = err.Error()
		case template.ReviewStatus != automation.ReviewApproved:
			reason = "仅审核通过的模板可手动执行"
		default:
			run, err := h.Svc.ClaimRun(template, automation.TriggerManual, slot)
			if err == nil {
				runIDs = append(runIDs, run.ID)
				h.launchManualRun(template, run)
				continue
			}
			if errors.Is(err, automation.ErrRunSlotTaken) {
				reason = "该模板本分钟已有手动执行在进行"
			} else {
				reason = err.Error()
			}
		}
		skipped = append(skipped, automation.BulkSkipItem{ID: id, Reason: reason})
	}
	c.JSON(http.StatusOK, gin.H{
		"ok": true, "triggered": len(runIDs), "skipped": len(skipped),
		"run_ids": runIDs, "skipped_items": skipped,
	})
}

func (h *AutomationHandler) PortalBulkSetEnabled(c *gin.Context) {
	if !requireOrgAdmin(c) {
		return
	}
	var req struct {
		IDs     []int64 `json:"ids" binding:"required"`
		Enabled *int8   `json:"enabled" binding:"required,oneof=0 1"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids 必须为非空整数数组，enabled 必须为 0 或 1"})
		return
	}
	ids, err := normalizeBulkIDs(req.IDs)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	cl := middleware.MustClaims(c)
	res, err := h.Svc.BulkSetEnabled(cl.TenantID, ids, *req.Enabled)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if res.Updated > 0 {
		h.notifyScheduler()
	}
	c.JSON(http.StatusOK, gin.H{
		"ok": true, "updated": res.Updated, "skipped": res.Skipped, "skipped_items": res.SkippedItems,
	})
}

// SetEnabled PATCH /api/v1/portal/automation-templates/:id/enabled
func (h *AutomationHandler) PortalSetEnabled(c *gin.Context) {
	if !requireOrgAdmin(c) {
		return
	}
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SetEnabled(cl.TenantID, id, req.Enabled); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.notifyScheduler()
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Delete DELETE /api/v1/portal/automation-templates/:id
func (h *AutomationHandler) PortalDelete(c *gin.Context) {
	if !requireOrgAdmin(c) {
		return
	}
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.notifyScheduler()
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PortalBulkDelete POST /api/v1/portal/automation-templates/bulk-delete
func (h *AutomationHandler) PortalBulkDelete(c *gin.Context) {
	if !requireOrgAdmin(c) {
		return
	}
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
	h.notifyScheduler()
	c.JSON(http.StatusOK, gin.H{"ok": true, "deleted": n})
}

// ── admin ──────────────────────────────────────────────────────────────────

// AdminList GET /api/v1/admin/automation-templates?review_status=pending
func (h *AutomationHandler) AdminList(c *gin.Context) {
	var tenantID int64
	if t := c.Query("tenant_id"); t != "" {
		if v, err := strconv.ParseInt(t, 10, 64); err == nil {
			tenantID = v
		}
	}
	page := atoiDefault(c.Query("page"), 1)
	pageSize := atoiDefault(c.Query("page_size"), 30)
	scope := parseOwnerScope(c)
	rows, total, err := h.Svc.AdminList(c.Query("review_status"), tenantID, scope.AgentTenantID, scope.DirectOnly, page, pageSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 脱敏:与代理端一致屏蔽 provider_id/model_snapshot,杜绝向超管/节点 admin 泄露 LLM provider/模型。
	// tenant_names:本批企业的展示名映射,供审核列表显示「企业名(ID)」。
	c.JSON(http.StatusOK, gin.H{
		"items":        toTemplateViews(rows, true),
		"total":        total,
		"owners":       h.agentOwners(rows),
		"tenant_names": tenantNamesForTemplates(h.Tenants, rows),
	})
}

// agentOwners 解析这批模板各自企业的「归属代理」,返回 map[企业tenantID]AgentOwner(供超管代审时识别归属)。
func (h *AutomationHandler) agentOwners(rows []automation.Template) map[int64]tenant.AgentOwner {
	if h.Tenants == nil || len(rows) == 0 {
		return map[int64]tenant.AgentOwner{}
	}
	ids := make([]int64, 0, len(rows))
	seen := make(map[int64]bool, len(rows))
	for _, r := range rows {
		if r.TenantID > 0 && !seen[r.TenantID] {
			seen[r.TenantID] = true
			ids = append(ids, r.TenantID)
		}
	}
	owners, _ := h.Tenants.AgentOwnersByTenants(ids)
	return owners
}

// tenantNamesForTemplates 批量解析这批模板各自企业的展示名(display_name 优先,空回退 name),
// 返回 map[企业tenantID]企业名,供审核列表显示「企业名」。Tenants 为空时返回空 map(前端回退企业ID)。
func tenantNamesForTemplates(ts *tenant.Service, rows []automation.Template) map[int64]string {
	if ts == nil || len(rows) == 0 {
		return map[int64]string{}
	}
	ids := make([]int64, 0, len(rows))
	seen := make(map[int64]bool, len(rows))
	for _, r := range rows {
		if r.TenantID > 0 && !seen[r.TenantID] {
			seen[r.TenantID] = true
			ids = append(ids, r.TenantID)
		}
	}
	names, _ := ts.NamesByIDs(ids)
	return names
}

// AdminReview POST /api/v1/admin/automation-templates/:id/review
func (h *AutomationHandler) AdminReview(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Decision string `json:"decision" binding:"required,oneof=approved rejected"`
		Note     string `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	cl := middleware.MustClaims(c)
	if err := h.Svc.Review(id, cl.UserID, req.Decision, req.Note); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.notifyScheduler() // 审核通过/驳回都让 scheduler 重新加载
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AdminBulkReview POST /api/v1/admin/review/automation/batch
// 批量审核:对 ids 里仍 pending 的模板统一 approved/rejected。
func (h *AutomationHandler) AdminBulkReview(c *gin.Context) {
	var req struct {
		IDs      []int64 `json:"ids" binding:"required"`
		Decision string  `json:"decision" binding:"required,oneof=approved rejected"`
		Note     string  `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	cl := middleware.MustClaims(c)
	n, err := h.Svc.BulkReview(req.IDs, cl.UserID, req.Decision, req.Note)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.notifyScheduler()
	c.JSON(http.StatusOK, gin.H{"ok": true, "updated": n})
}
