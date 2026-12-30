// media.go 图库 handlers:上传 / 注册外链 / 列表 / 删除。
//
// 业务名为"图库",仅允许图片素材;非图片在 handler 层被拒。
//
// 上传走 multipart/form-data,写到 storage/uploads/<tenant>/<yyyymm>/<random>.<ext>。
// 外链 URL 注册:直接落库不下载,但会按扩展名 + 可选 MIME 校验为图片。
// AI 生图已下沉到 imagejob 域,由 ImageJobHandler 负责。
package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/embedding"
	"github.com/yuanxujie/geo-system/internal/domain/imagecategory"
	"github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/media"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// MediaHandler 持有依赖。UploadsDir 由 app 注入,绝对路径。
type MediaHandler struct {
	Svc        *media.Service
	Categories *imagecategory.Service // 图库分类:上传/转移时校验目标分类归属
	UploadsDir string                 // 绝对路径,服务启动期确保存在
	PublicBase string                 // 对外暴露 URL 前缀(如 /uploads)
	LLM        *llm.Service           // 多模态图片标注(可空:未注入则标注接口返回 503)
	SiteBase   string                 // 站点对外 URL;把图片相对 URL 绝对化后交多模态模型读取
	Pricing    *pricing.Service       // 图片标注计费(按 image_annotate 独立动作扣算力);可空=不计费
	Tenants    *tenant.Service        // 读「上传后自动标注」开关 image_auto_annotate;可空=不自动标注
	Embedding  *embedding.Service     // 标注后算语义向量入库(R8 智能选图);可空=只做关键词匹配
}

// Annotate POST /api/v1/portal/gallery/:id/annotate — 用多模态模型自动标注一张图片
// (看图 → 描述 + 标签;可重复触发=重新标注)。需平台配置了多模态模型(api_providers.multimodal=1)。
// 标注成功按「图片标注(image_annotate 独立动作)」计费;失败不计费。
func (h *MediaHandler) Annotate(c *gin.Context) {
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "多模态标注未就绪"})
		return
	}
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	it, err := h.Svc.Get(cl.TenantID, id)
	if err != nil || it == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "图片不存在"})
		return
	}
	desc, tags, err := h.annotateAndBill(c.Request.Context(), cl.TenantID, cl.UserID, it)
	if err != nil {
		if errors.Is(err, pricing.ErrInsufficientCredits) || errors.Is(err, pricing.ErrCreditPreflight) {
			writeCreditPreflightError(c, err)
			return
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": "标注失败:" + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"description": desc, "tags": tags})
}

// annotateAndBill 标注一张图片并计费(成功才扣算力,失败不计费)。供手动标注与上传后自动标注共用。
//
// 计费命门:① 预检算力不足直接拒绝(不调多模态)② 标注失败不扣费 ③ 成功后按 image_annotate 独立动作扣费,
// refType=image_annotate + media id 幂等 —— 同一张图重复标注不重复扣费(重标注免费)。
func (h *MediaHandler) annotateAndBill(ctx context.Context, tenantID, userID int64, it *media.Item) (string, []string, error) {
	if h.LLM == nil {
		return "", nil, errors.New("多模态标注未就绪")
	}
	// 首次标注才计费;已标注(done)的重标注免费。
	firstTime := it.AnnotationStatus != media.AnnotationDone
	if firstTime {
		// 预检算力(估算;真正"谁有权计费"由下方原子认领决定)。
		if h.Pricing != nil {
			if err := h.Pricing.EnsureCreditEnough(tenantID, pricing.ActionImageAnnotate, 1); err != nil {
				return "", nil, err
			}
		}
		// 原子认领首次标注+计费权(根治并发双扣):抢不到=他人正在标注/已标注,直接返回,不重复标注、不重复扣费。
		claimed, cerr := h.Svc.ClaimForFirstAnnotation(tenantID, it.ID)
		if cerr != nil {
			return "", nil, cerr
		}
		if !claimed {
			return "", nil, nil // 并发去重:已被其它路径认领
		}
	} else {
		// 用户主动重标注(已 done):置 pending,免费。
		_ = h.Svc.SetAnnotationStatus(tenantID, it.ID, media.AnnotationPending)
	}
	desc, tags, err := h.LLM.AnnotateImage(ctx, tenantID, h.absoluteURL(it.URL), "")
	if err != nil {
		_ = h.Svc.SetAnnotationStatus(tenantID, it.ID, media.AnnotationFailed)
		return "", nil, err // 失败不计费
	}
	if err := h.Svc.UpdateAnnotation(tenantID, it.ID, desc, tags); err != nil {
		return "", nil, err
	}
	// 仅「抢到首次标注权」才计费;扣费失败不再静默(便于运维感知罕见的预检后余额骤降导致的平台损耗)。
	if firstTime && h.Pricing != nil {
		if _, err := h.Pricing.ChargeCreditConsume(tenantID, pricing.ActionImageAnnotate, pricing.ActionImageAnnotate, it.ID, userID); err != nil {
			if errors.Is(err, pricing.ErrInsufficientCredits) {
				return "", nil, h.Pricing.CreditShortfallAfterCharge(tenantID, pricing.ActionImageAnnotate, 1)
			}
			log.Printf("[media] image annotate billing failed (free annotation): tenant=%d media=%d err=%v", tenantID, it.ID, err)
		}
	}
	// R8 智能选图:标注成功后顺手算语义向量入库(失败不影响标注;embedding 本地几乎免费、不单独计费)。
	h.computeImageEmbedding(ctx, tenantID, it.ID, desc, tags)
	return desc, tags, nil
}

// computeImageEmbedding 把标注的 description+tags 算成语义向量存 media_item_embeddings(R8)。
// best-effort:无 embedding 服务/无可用源/算向量失败一律静默跳过,选图回落关键词匹配。
func (h *MediaHandler) computeImageEmbedding(ctx context.Context, tenantID, mediaID int64, desc string, tags []string) {
	if h.Embedding == nil {
		return
	}
	text := strings.TrimSpace(desc + " " + strings.Join(tags, " "))
	if text == "" {
		return
	}
	sig := h.Embedding.Signature(tenantID)
	if sig == "" {
		return // 无 embedding 源 → 跳过向量(选图回落关键词)
	}
	vecs, err := h.Embedding.Embed(ctx, tenantID, []string{text})
	if err != nil || len(vecs) == 0 || len(vecs[0]) == 0 {
		return
	}
	_ = h.Svc.SetEmbedding(tenantID, mediaID, vecs[0], sig)
}

// RebuildEmbeddings POST /api/v1/portal/gallery/rebuild-embeddings  body {category_id?: number}
//
// 「重建图库智能选图向量」批处理(可指定某分类,不传=全部分类):
//   - 未标注图片 → 多模态标注(按 image_annotate 独立动作【计费】)+ 算向量;
//   - 已标注图片 → 仅用现有标注重算向量(免费;补齐 R8 之前未建向量的存量图 / 换 embedding 源后刷新)。
//
// 计费命门:仅对【未标注、需要新标注】的图片计费(每张 1 次 image_annotate 动作),与逐张标注同口径;
// 已标注图重建向量不二次收费。提交前按"需标注张数"预检算力,不足直接拒绝、不开工。
func (h *MediaHandler) RebuildEmbeddings(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if h.Embedding == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "智能选图(向量)服务未就绪"})
		return
	}
	if h.LLM == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "多模态标注未就绪,无法为未标注图片建向量"})
		return
	}
	var req struct {
		CategoryID *int64 `json:"category_id"` // nil=全部分类;否则仅该分类(含 0=默认分类)
	}
	if c.Request.ContentLength > 0 {
		_ = c.ShouldBindJSON(&req)
	}
	items, err := h.Svc.ListByCategoryForRebuild(cl.TenantID, req.CategoryID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if len(items) == 0 {
		c.JSON(http.StatusOK, gin.H{"started": false, "total": 0, "to_annotate": 0, "message": "该范围内没有图片"})
		return
	}
	// 统计需新标注(=会计费)的张数。
	toAnnotate := 0
	for i := range items {
		if items[i].AnnotationStatus != media.AnnotationDone {
			toAnnotate++
		}
	}
	// 计费预检:按需标注张数(每张 1 次 image_annotate 动作)。已标注图仅重建向量,免费,不计入。
	estCredits := int64(0)
	if toAnnotate > 0 && h.Pricing != nil {
		if writeCreditPreflightError(c, h.Pricing.EnsureCreditEnough(cl.TenantID, pricing.ActionImageAnnotate, int64(toAnnotate))) {
			return
		}
		estCredits = h.Pricing.ResolveCreditConsume(cl.TenantID, pricing.ActionImageAnnotate).GrossCredits * int64(toAnnotate)
	}
	go h.runRebuild(cl.TenantID, cl.UserID, items)
	c.JSON(http.StatusOK, gin.H{
		"started":     true,
		"total":       len(items),
		"to_annotate": toAnnotate,              // 需新标注(会计费)的张数
		"to_embed":    len(items) - toAnnotate, // 已标注、仅免费重建向量的张数
		"est_credits": estCredits,
	})
}

// rebuildSem 给「批量重建向量」用的独立并发槽(与上传自动标注的 autoAnnotateSem 隔离):
// 一次几百张的大重建不会占满共享槽、把交互式上传的自动标注饿在队尾。
var rebuildSem = make(chan struct{}, 2)

// runRebuild 后台批量重建向量:未标注→标注(计费)+建向量;已标注→仅重建向量(免费)。
func (h *MediaHandler) runRebuild(tenantID, userID int64, items []media.Item) {
	var wg sync.WaitGroup
	for i := range items {
		it := items[i]
		rebuildSem <- struct{}{} // 取重建专用并发槽(满则排队),为整批限速且不饿死上传自动标注
		wg.Add(1)
		go func(it media.Item) {
			defer wg.Done()
			defer func() { <-rebuildSem }()
			defer recoverGoroutine("rebuild") // 一张坏图 panic 不得掀掉整个进程
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			if it.AnnotationStatus != media.AnnotationDone {
				// 未标注:标注(首次计费)+ annotateAndBill 内部已顺带算向量。
				_, _, _ = h.annotateAndBill(ctx, tenantID, userID, &it)
				return
			}
			// 已标注:仅用现有 description+tags 重算向量(免费)。
			var tags []string
			if len(it.Tags) > 0 {
				_ = json.Unmarshal(it.Tags, &tags)
			}
			h.computeImageEmbedding(ctx, tenantID, it.ID, it.Description, tags)
		}(it)
	}
	wg.Wait()
}

// autoAnnotateSem 限制「上传后自动标注」的全局并发:批量多选上传 N 张图不会瞬起 N 个并发多模态调用
// (冲爆第三方接口/堆叠成本)。超出的 goroutine 排队等槽(goroutine 本身轻量),逐批放行。
var autoAnnotateSem = make(chan struct{}, 4)

// maybeAutoAnnotate 上传成功后,若企业开了「上传后自动标注」且平台配了多模态模型,后台异步标注并计费。
// 异步:不阻塞上传响应;失败只落 annotation_status=failed,不影响图片本身。
func (h *MediaHandler) maybeAutoAnnotate(tenantID, userID int64, it *media.Item) {
	if h.LLM == nil || h.Tenants == nil || it == nil {
		return
	}
	o, err := h.Tenants.Get(tenantID)
	if err != nil || o == nil || o.ImageAutoAnnotate != 1 {
		return // 未开自动标注
	}
	item := *it // 复制,避免异步引用请求期对象
	go func() {
		autoAnnotateSem <- struct{}{} // 取并发槽(满则排队);限制全局并发多模态调用数
		defer func() { <-autoAnnotateSem }()
		defer recoverGoroutine("auto-annotate") // panic 不得掀掉整个进程
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_, _, _ = h.annotateAndBill(ctx, tenantID, userID, &item) // 自动标注:失败已落 status,静默
	}()
}

// recoverGoroutine 兜住后台 goroutine 的 panic(与 mediasquare 同款),避免一张坏图/异常返回掀掉整个进程。
func recoverGoroutine(where string) {
	if r := recover(); r != nil {
		log.Printf("[media] %s goroutine panic recovered: %v", where, r)
	}
}

// SetAutoAnnotate PUT /api/v1/portal/gallery/auto-annotate — 企业自助开关「上传后自动标注」。
// body: {"enabled": 0 | 1}。
func (h *MediaHandler) SetAutoAnnotate(c *gin.Context) {
	if h.Tenants == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "服务未就绪"})
		return
	}
	cl := middleware.MustClaims(c)
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Tenants.SetImageAutoAnnotate(cl.TenantID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "enabled": req.Enabled})
}

// SetAnnotation PUT /api/v1/portal/gallery/:id/annotation — 人工保存/二次修改标注(描述 + 标签)。
func (h *MediaHandler) SetAnnotation(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Description string   `json:"description"`
		Tags        []string `json:"tags"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.UpdateAnnotation(cl.TenantID, id, req.Description, req.Tags); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 人工改写标注后同步重算语义向量(R8),保证智能选图用的是最新标注。
	h.computeImageEmbedding(c.Request.Context(), cl.TenantID, id, req.Description, req.Tags)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// absoluteURL 把图库图片 URL 绝对化(相对路径加 SiteBase),供多模态模型抓取。
func (h *MediaHandler) absoluteURL(u string) string {
	u = strings.TrimSpace(u)
	if u == "" || strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "data:") {
		return u
	}
	base := strings.TrimRight(strings.TrimSpace(h.SiteBase), "/")
	if base == "" {
		return u
	}
	if strings.HasPrefix(u, "/") {
		return base + u
	}
	return base + "/" + u
}

// List GET /api/v1/portal/gallery
//
// category_id 可选:缺省/空=不限分类;传具体值(含 0=默认分类)则只返回该分类。
func (h *MediaHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	opts := media.ListOpts{
		TenantID:   cl.TenantID,
		Kind:       media.KindImage, // 始终只返回图片
		Source:     c.Query("source"),
		Keyword:    c.Query("keyword"),
		CategoryID: parseOptionalCategoryID(c.Query("category_id")),
		Page:       atoiDefault(c.Query("page"), 1),
		PageSize:   atoiDefault(c.Query("page_size"), 24),
	}
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// parseOptionalCategoryID 把可选的 category_id 查询串解析成 *int64:
// 空串/非法 → nil(不限分类);"0" → 默认分类;正数 → 该分类。
func parseOptionalCategoryID(raw string) *int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		return nil
	}
	return &v
}

// derefCategoryID 把 *int64 解引用为 int64,nil → 0(默认分类)。
func derefCategoryID(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// validateCategory 校验目标分类属于该租户(0=默认分类恒合法)。Categories 未注入时跳过校验。
func (h *MediaHandler) validateCategory(tenantID, categoryID int64) error {
	if categoryID == 0 || h.Categories == nil {
		return nil
	}
	ok, err := h.Categories.Exists(tenantID, categoryID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("分类不存在")
	}
	return nil
}

// Upload POST /api/v1/portal/gallery/upload
// multipart/form-data:file=<...>, name=<可选>
func (h *MediaHandler) Upload(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if h.UploadsDir == "" {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "uploads dir not configured"})
		return
	}
	file, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择文件"})
		return
	}
	if file.Size > 20*1024*1024 {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "单张图片不能超过 20 MB"})
		return
	}

	// 图片校验:扩展名 + MIME 任一通过即可,但都不通过就拒绝
	ext := strings.ToLower(filepath.Ext(file.Filename))
	mime := file.Header.Get("Content-Type")
	if !media.IsImageExt(ext) && !media.IsImageMIME(mime) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "图库仅支持图片(jpg/png/gif/webp/svg 等)"})
		return
	}

	relPath, fullPath, err := h.allocStoragePath(cl.TenantID, file.Filename)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 先保存到临时路径,再走压缩管线写到最终路径。
	// 这样:1) 压缩失败可回退原文件 copy;2) 永远不会在 fullPath 留下半写半破的状态
	tmpPath := fullPath + ".upload-tmp"
	if err := c.SaveUploadedFile(file, tmpPath); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer os.Remove(tmpPath) // 不管成功失败,临时文件都清掉

	finalSize, _, compressErr := compressImage(tmpPath, fullPath, ext)
	if compressErr != nil {
		// 压缩失败兜底:直接 rename 原文件到目标路径,保证用户上传不丢
		if cpSize, cpErr := copyFile(tmpPath, fullPath); cpErr == nil {
			finalSize = cpSize
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "保存失败: " + cpErr.Error()})
			return
		}
	}

	name := c.PostForm("name")
	if name == "" {
		name = file.Filename
	}
	categoryID := derefCategoryID(parseOptionalCategoryID(c.PostForm("category_id")))
	if err := h.validateCategory(cl.TenantID, categoryID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	publicURL := strings.TrimRight(h.PublicBase, "/") + "/" + relPath

	item, err := h.Svc.Create(media.CreateInput{
		TenantID:   cl.TenantID,
		Kind:       media.KindImage,
		Name:       name,
		URL:        publicURL,
		MIME:       mime,
		SizeBytes:  uint64(finalSize), // 用压缩后的实际尺寸,而不是上传时的 file.Size
		Source:     media.SourceUpload,
		CategoryID: categoryID,
		CreatedBy:  cl.UserID,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.maybeAutoAnnotate(cl.TenantID, cl.UserID, item) // 上传后自动标注(企业开关控制,异步计费)
	c.JSON(http.StatusOK, item)
}

// RegisterURL POST /api/v1/portal/gallery/register-url
// 登记外链图片到图库(不下载)。
func (h *MediaHandler) RegisterURL(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Name       string `json:"name"`
		URL        string `json:"url" binding:"required,url"`
		CategoryID int64  `json:"category_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 通过 URL 扩展名做最低限度的图片校验
	if !looksLikeImageURL(req.URL) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "图库仅支持图片 URL(.jpg/.png/.webp 等)"})
		return
	}
	if err := h.validateCategory(cl.TenantID, req.CategoryID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Name == "" {
		req.Name = path.Base(req.URL)
	}
	item, err := h.Svc.Create(media.CreateInput{
		TenantID:   cl.TenantID,
		Kind:       media.KindImage,
		Name:       req.Name,
		URL:        req.URL,
		Source:     media.SourceImport,
		CategoryID: req.CategoryID,
		CreatedBy:  cl.UserID,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, item)
}

// MoveCategory POST /api/v1/portal/gallery/move-category
// 批量把若干图片移动到目标分类(category_id=0 即移回默认分类)。
func (h *MediaHandler) MoveCategory(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		IDs        []int64 `json:"ids" binding:"required"`
		CategoryID int64   `json:"category_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids required"})
		return
	}
	if err := h.validateCategory(cl.TenantID, req.CategoryID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	n, err := h.Svc.MoveToCategory(cl.TenantID, req.IDs, req.CategoryID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "moved": n})
}

// Rename PATCH /api/v1/portal/gallery/:id/name
func (h *MediaHandler) Rename(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Name string `json:"name" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.Rename(cl.TenantID, id, req.Name); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Delete DELETE /api/v1/portal/gallery/:id
func (h *MediaHandler) Delete(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.Svc.Delete(cl.TenantID, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// BulkDelete POST /api/v1/portal/gallery/bulk-delete
func (h *MediaHandler) BulkDelete(c *gin.Context) {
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

// AIGenerateImage 已在 0027 异步化中移除。
// 前端改走 ImageJobHandler.Submit / Get / List,逻辑收敛在 imagejob 域。

// allocStoragePath 在 storage/uploads/<tenant>/<yyyymm>/ 下生成唯一文件名。
// 返回 relPath(用于拼对外 URL) 和 fullPath(用于落盘)。
func (h *MediaHandler) allocStoragePath(tenantID int64, original string) (string, string, error) {
	now := time.Now()
	ymm := now.Format("200601")
	dir := filepath.Join(h.UploadsDir, strconv.FormatInt(tenantID, 10), ymm)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", fmt.Errorf("mkdir: %w", err)
	}
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("rand: %w", err)
	}
	ext := strings.ToLower(filepath.Ext(original))
	if !media.IsImageExt(ext) {
		ext = ".png"
	}
	fname := fmt.Sprintf("%s%s", hex.EncodeToString(buf), ext)
	rel := path.Join(strconv.FormatInt(tenantID, 10), ymm, fname)
	full := filepath.Join(dir, fname)
	return rel, full, nil
}

// looksLikeImageURL 通过 URL path 的扩展名判断是否图片。
func looksLikeImageURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return media.IsImageExt(strings.ToLower(filepath.Ext(u.Path)))
}

// truncate 按 rune(字符)截断,避免在多字节字符(如中文)中间切开导致出现不完整 UTF-8 字节序列。
// 不完整序列会被 MySQL utf8mb4 校验拒绝(Error 1366),也会破坏后续字符串处理。
func truncate(s string, n int) string {
	if n <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}
