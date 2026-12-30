// image_job.go AI 生图任务 handler。
//
// 路由:
//
//	POST   /api/v1/portal/gallery/ai-image-jobs        提交任务,立即返回 job
//	GET    /api/v1/portal/gallery/ai-image-jobs/:id    查询任务状态
//	POST   /api/v1/portal/gallery/ai-image-jobs/:id/cancel 取消任务
//	GET    /api/v1/portal/gallery/ai-image-jobs        列表,支持 scene/related_id/status filter
//
// 前端轮询契约:每 2-3s GET 一次详情,直到 status in (succeeded,failed,cancelled)。
// 离开页面再回来时,GET 列表 + scene + related_id + status=running,Limit=1 拿回挂着的任务继续轮询。
package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/imagejob"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// ImageJobHandler 持有生图任务域服务。
type ImageJobHandler struct {
	Svc *imagejob.Service
	// Tenants 供「AI 生图」企业开关(image_gen_enabled,迁移 0152)门禁;nil 时不拦(测试场景)。
	Tenants *tenant.Service
}

// imageGenEnabled 该企业是否开通「AI 生图」;Tenants 未装配或读库失败按放行处理(best-effort,
// 与其它开关门禁同口径:门禁失效不应放大为整条链路不可用)。
func (h *ImageJobHandler) imageGenEnabled(tenantID int64) bool {
	if h.Tenants == nil {
		return true
	}
	o, err := h.Tenants.Get(tenantID)
	if err != nil || o == nil {
		return true
	}
	return o.ImageGenEnabled == 1
}

// Submit POST /api/v1/portal/gallery/ai-image-jobs
//
// body:
//
//	prompt       必填,中文图片描述或文章标题
//	scene        可选,gallery(默认) / article_cover
//	related_id   article_cover 场景下传 article_id
//	keywords     仅 article_cover 用,数组
//	refs         可选,参考图 URL 数组(默认会自动注入企业 Logo)
//	size         可选,如 1024x1024 / 16:9
//	quality      可选,low/medium/high
//	auto_save    默认 true,完成后是否入图库
//
// 立即返回 job 详情,前端拿 id 自行轮询 GET /:id。
func (h *ImageJobHandler) Submit(c *gin.Context) {
	cl := middleware.MustClaims(c)
	// 企业级「AI 生图」开关(默认关闭):关闭时手动生图入口(图库/封面/插图)一律 403。
	// 前端按 image_gen_enabled 已隐藏入口,这里是直连 API 的兜底门禁。
	if !h.imageGenEnabled(cl.TenantID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "AI 生图功能未开通,请联系服务方开启", "code": "image_gen_disabled"})
		return
	}
	var req struct {
		Prompt    string   `json:"prompt"`
		Scene     string   `json:"scene"`
		RelatedID int64    `json:"related_id"`
		Keywords  []string `json:"keywords"`
		Refs      []string `json:"refs"`
		Size      string   `json:"size"`
		Quality   string   `json:"quality"`
		AutoSave  *bool    `json:"auto_save"`
		// SaveCategoryID gallery 场景生图入库时落到的图库分类(0=默认分类)。
		SaveCategoryID int64 `json:"save_category_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "prompt required"})
		return
	}
	scene := imagejob.Scene(strings.TrimSpace(req.Scene))
	if scene == "" {
		scene = imagejob.SceneGallery
	}
	if !scene.Valid() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid scene"})
		return
	}
	// article_inline 只能由 generation 内部触发(需要配合 InlineSeq 才有意义);
	// 这里直接拒绝外部提交,防止前端伪造 scene 刷生图额度。
	if scene == imagejob.SceneArticleInline {
		c.JSON(http.StatusBadRequest, gin.H{"error": "scene article_inline is internal only"})
		return
	}
	autoSave := true
	if req.AutoSave != nil {
		autoSave = *req.AutoSave
	}

	job, err := h.Svc.Submit(c.Request.Context(), imagejob.SubmitInput{
		TenantID:       cl.TenantID,
		UserID:         cl.UserID,
		Scene:          scene,
		RelatedID:      req.RelatedID,
		PromptRaw:      req.Prompt,
		Keywords:       req.Keywords,
		Refs:           req.Refs,
		Size:           req.Size,
		Quality:        req.Quality,
		AutoSave:       autoSave,
		SaveCategoryID: req.SaveCategoryID,
	})
	if err != nil {
		if errors.Is(err, pricing.ErrInsufficientCredits) || errors.Is(err, pricing.ErrCreditPreflight) {
			writeCreditPreflightError(c, err)
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, job)
}

// Get GET /api/v1/portal/gallery/ai-image-jobs/:id
func (h *ImageJobHandler) Get(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	job, err := h.Svc.Get(c.Request.Context(), cl.TenantID, id)
	if errors.Is(err, imagejob.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, job)
}

// Cancel POST /api/v1/portal/gallery/ai-image-jobs/:id/cancel
func (h *ImageJobHandler) Cancel(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	job, err := h.Svc.Cancel(c.Request.Context(), cl.TenantID, id)
	if errors.Is(err, imagejob.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, job)
}

// List GET /api/v1/portal/gallery/ai-image-jobs
//
// query:
//
//	scene        可选 filter
//	related_id   可选 filter(原地恢复时与 scene 搭配)
//	status       可选 filter(常用 status=running 取进行中)
//	page / page_size
func (h *ImageJobHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	page := atoiDefault(c.Query("page"), 1)
	pageSize := min(atoiDefault(c.Query("page_size"), 20), 100)
	relatedID, _ := strconv.ParseInt(c.Query("related_id"), 10, 64)
	rows, total, err := h.Svc.List(c.Request.Context(), imagejob.ListOpts{
		TenantID:  cl.TenantID,
		Scene:     strings.TrimSpace(c.Query("scene")),
		RelatedID: relatedID,
		Status:    strings.TrimSpace(c.Query("status")),
		Limit:     pageSize,
		Offset:    (page - 1) * pageSize,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// ArticleImageStatus GET /api/v1/portal/articles/image-status?ids=1,2,3
//
// 批量返回每篇文章的「配图」可见状态(R2 前端发布门禁 + 可见状态用):
//
//	{"statuses":{"<id>":{"ready":bool,"pending":int,"failed":int,"total":int,"state":"ready|generating|failed|none"}}}
//
//	state 语义:
//	  generating — pending>0,生成中,任何路径都不允许发布(硬门禁)
//	  failed     — pending==0 且 failed>0,正文成功、配图失败;可发布或补图
//	  ready      — pending==0、failed==0 且 total>0,全部就绪
//	  none       — total==0,本文无配图任务(无需门禁,可正常发布)
//	ready 字段=「无在生成任务」(pending==0),与旧前端兼容(旧前端只看 ready/pending)。
func (h *ImageJobHandler) ArticleImageStatus(c *gin.Context) {
	cl := middleware.MustClaims(c)
	ids := make([]int64, 0, 8)
	for _, s := range strings.Split(c.Query("ids"), ",") {
		if id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		c.JSON(http.StatusOK, gin.H{"statuses": gin.H{}})
		return
	}
	states, err := h.Svc.ArticleImageStatesBatch(c.Request.Context(), cl.TenantID, ids)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	statuses := make(map[string]gin.H, len(states))
	for id, st := range states {
		state := articleImageStateName(st)
		statuses[strconv.FormatInt(id, 10)] = gin.H{
			"ready":   st.Pending == 0,
			"pending": st.Pending,
			"failed":  st.Failed,
			"total":   st.Total,
			"state":   state,
		}
	}
	c.JSON(http.StatusOK, gin.H{"statuses": statuses})
}

func articleImageStateName(st imagejob.ArticleImageState) string {
	switch {
	case st.Pending > 0:
		return "generating"
	case st.Failed > 0:
		return "failed"
	case st.Total > 0:
		return "ready"
	default:
		return "none"
	}
}
