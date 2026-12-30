// mediasquare.go 媒体广场(对接外部媒体采购供应商)portal + admin HTTP handlers。
//
// "媒体广场"是对外展示名;内部 platform_code = meiti。
// 任何返回给前端的字符串都不应暴露上游供应商品牌。
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/imagejob"
	"github.com/yuanxujie/geo-system/internal/domain/meiti"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// MediaSquareHandler 持有领域服务。
//
// SiteURL 是公网可达站点根(=cfg.Site.URL),用于回显各事件回调 URL 给超管,
// 让对方运营把它们配置到供应商后台。
type MediaSquareHandler struct {
	Svc      *meiti.Service
	SiteURL  string
	Articles *article.Service  // 列表附文章标题,可为 nil
	Tenants  *tenant.Service   // 读企业「文章发布审核」开关决定投放是否免审;可为 nil(降级=需审核)
	ImageJob *imagejob.Service // 投放前「配图就绪」硬门禁(R13);可 nil
}

// orderItem = publish.Record + 文章标题。
type orderItem struct {
	publish.Record
	ArticleTitle string `json:"article_title"`
}

// shouldRedactPortalFinance 返回当前 portal 会话是否属于只读企业成员。
// org_user 可以查看媒体发布结果，但费用属于企业财务信息，必须在服务端投影层删除，
// 不能依赖前端隐藏列。
func shouldRedactPortalFinance(c *gin.Context) bool {
	return middleware.MustClaims(c).Role == string(jwt.RoleOrgUser)
}

// redactMediaOrderPrices 从 publish_records.extra 中删除客户成交价。
// 使用 map 而不是 meiti.OrderExtra 重编码，避免未来新增字段时被投影意外丢弃。
// 非法 extra 采用 fail-closed：返回空对象，绝不把可能含价格的原始内容透出。
func redactMediaOrderPrices(rows []publish.Record) []publish.Record {
	out := append([]publish.Record(nil), rows...)
	for i := range out {
		if len(out[i].Extra) == 0 {
			continue
		}
		var extra map[string]any
		if err := json.Unmarshal(out[i].Extra, &extra); err != nil {
			out[i].Extra = json.RawMessage(`{}`)
			continue
		}
		delete(extra, "price")
		raw, err := json.Marshal(extra)
		if err != nil {
			out[i].Extra = json.RawMessage(`{}`)
			continue
		}
		out[i].Extra = raw
	}
	return out
}

// withProviderNames 为迁移前的历史订单补齐平台快照，仅用于接口返回，不改写订单历史数据。
// 停用平台也必须参与解析，否则停用后的历史订单会丢失平台名称。
func (h *MediaSquareHandler) withProviderNames(ctx context.Context, rows []publish.Record) []publish.Record {
	if h.Svc == nil || len(rows) == 0 {
		return rows
	}
	providers, err := h.Svc.Providers(ctx, false)
	if err != nil {
		return rows
	}
	return hydrateProviderNames(rows, providers)
}

func hydrateProviderNames(rows []publish.Record, providers []meiti.PublicView) []publish.Record {
	if len(rows) == 0 || len(providers) == 0 {
		return rows
	}
	names := make(map[int64]string, len(providers))
	defaultProviderID := providers[0].ID
	for _, provider := range providers {
		names[provider.ID] = provider.Name
		if provider.ID < defaultProviderID {
			defaultProviderID = provider.ID
		}
	}

	out := append([]publish.Record(nil), rows...)
	for i := range out {
		var extra meiti.OrderExtra
		if len(out[i].Extra) == 0 || json.Unmarshal(out[i].Extra, &extra) != nil {
			continue
		}
		changed := false
		if extra.ProviderID <= 0 {
			extra.ProviderID = defaultProviderID
			changed = true
		}
		if strings.TrimSpace(extra.ProviderName) == "" && strings.TrimSpace(names[extra.ProviderID]) != "" {
			extra.ProviderName = names[extra.ProviderID]
			changed = true
		}
		if !changed {
			continue
		}
		if raw, err := json.Marshal(extra); err == nil {
			out[i].Extra = raw
		}
	}
	return out
}

func (h *MediaSquareHandler) attachTitles(tenantID int64, rows []publish.Record) []orderItem {
	out := make([]orderItem, 0, len(rows))
	var titles map[int64]string
	if h.Articles != nil && len(rows) > 0 && tenantID > 0 {
		ids := make([]int64, 0, len(rows))
		seen := make(map[int64]bool, len(rows))
		for _, r := range rows {
			if r.ArticleID > 0 && !seen[r.ArticleID] {
				seen[r.ArticleID] = true
				ids = append(ids, r.ArticleID)
			}
		}
		titles, _ = h.Articles.TitlesByIDs(tenantID, ids)
	}
	for _, r := range rows {
		out = append(out, orderItem{Record: r, ArticleTitle: titles[r.ArticleID]})
	}
	return out
}

// ─── 回调 URL 回显 ───────────────────────────────────────

// 各回调路径:必须与 app.go 公开路由严格一致。
const notifyBasePath = "/api/v1/public/media-square/notify"

// notifyEndpoints 拼出供供应商后台填写的全部事件回调 URL(只读展示 + 复制)。
func (h *MediaSquareHandler) notifyEndpoints(providerID int64) map[string]string {
	if h.SiteURL == "" {
		return map[string]string{}
	}
	base := strings.TrimRight(h.SiteURL, "/") + notifyBasePath
	if providerID > 0 {
		base = fmt.Sprintf("%s/api/v1/public/media-square/providers/%d/notify", strings.TrimRight(h.SiteURL, "/"), providerID)
	}
	return map[string]string{
		"event":          base + "/event",
		"order":          base + "/order",          // 快易播 3.0 统一订单回调
		"resource":       base + "/resource",       // 资源批量变更
		"order_progress": base + "/order-progress", // 稿件安排进度
		"receipt":        base + "/receipt",        // 稿件回执
		"refund":         base + "/refund",         // 退单终审
		"rewrite":        base + "/rewrite",        // 改稿留言
		"rewrite_result": base + "/rewrite-result", // 改稿结果
	}
}

type credentialsView struct {
	*meiti.PublicView
	NotifyEndpoints map[string]string `json:"notify_endpoints"`
}

func (h *MediaSquareHandler) wrapCredentialsView(v *meiti.PublicView) credentialsView {
	return credentialsView{PublicView: v, NotifyEndpoints: h.notifyEndpoints(v.ID)}
}

// PortalListProviders 返回企业可选的已启用平台，不下发凭证和接口地址。
func (h *MediaSquareHandler) PortalListProviders(c *gin.Context) {
	rows, err := h.Svc.Providers(c.Request.Context(), c.Query("include_disabled") != "1")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, p := range rows {
		items = append(items, gin.H{
			"id": p.ID, "name": p.Name, "logo_url": p.LogoURL, "enabled": p.Enabled,
			"sort_order": p.SortOrder, "supports_refund": p.SupportsRefund,
		})
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// AdminListProviders 返回全部平台的脱敏配置与各自回调地址。
func (h *MediaSquareHandler) AdminListProviders(c *gin.Context) {
	rows, err := h.Svc.Credentials().Views(false)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	items := make([]credentialsView, 0, len(rows))
	for i := range rows {
		items = append(items, h.wrapCredentialsView(&rows[i]))
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// ─── 资源列表(portal + admin 通用) ──────────────────────

// ListResources GET /api/v1/portal/media-square/resources
func (h *MediaSquareHandler) ListResources(c *gin.Context) {
	cl := middleware.MustClaims(c)
	providerID := int64ParamQ(c, "provider_id")
	if providerID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "provider_id 必填"})
		return
	}
	provider, err := h.Svc.ResolveProvider(c.Request.Context(), providerID, true)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "provider_disabled"})
		return
	}
	opts := meiti.ListOpts{
		ProviderID: provider.ID,
		ModelID:    atoiDefault(c.Query("model_id"), 0),
		Keyword:    c.Query("keyword"),
		Area:       c.Query("area"),
		Category:   c.Query("category"),
		Platform:   c.Query("platform"),
		Industry:   c.Query("industry"),
		AIInclude:  c.Query("ai_include"),
		SortBy:     c.Query("sort"),
		Page:       atoiDefault(c.Query("page"), 1),
		PageSize:   atoiDefault(c.Query("page_size"), 20),
	}
	if v := c.Query("price_min"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			opts.PriceMin = f
		}
	}
	if v := c.Query("price_max"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			opts.PriceMax = f
		}
	}
	// 仅放行本期支持类型(网络媒体/自媒体/问答):指定了非支持 model_id 直接返回空;未指定时收敛到
	// 支持类型,避免企业端越过 tab 看到已排除类型的存量残留(与 admin AdminListResources 一致)。
	if opts.ModelID != 0 && !meiti.IsSupportedModel(opts.ModelID) {
		c.JSON(http.StatusOK, gin.H{"items": []any{}, "total": 0})
		return
	}
	if opts.ModelID == 0 {
		opts.ModelIn = meiti.SupportedModels
	}
	rows, total, err := h.Svc.ResourcesList(c.Request.Context(), opts) // node 实时拉中心底价
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 把 price 解析为"该企业实际应付价"(与下单 Place 一致,含直客/代理客户差价),
	// 而非平台底价——否则企业看到底价、下单却按差价扣费,价目对不上。
	// 同时剥离上游原始 JSON(raw):前端不消费它,字段命名属上游内部协议细节,白标约束下不外泄。
	for i := range rows {
		baseCents := int64(rows[i].Price*100 + 0.5)
		rows[i].Price = float64(h.Svc.ResolveCustomerPriceCents(cl.TenantID, baseCents)) / 100
		rows[i].Raw = nil
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// GetResource GET /api/v1/portal/media-square/resources/:id
func (h *MediaSquareHandler) GetResource(c *gin.Context) {
	providerID := int64ParamQ(c, "provider_id")
	if providerID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "provider_id 必填"})
		return
	}
	provider, perr := h.Svc.ResolveProvider(c.Request.Context(), providerID, true)
	if perr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": perr.Error(), "code": "provider_disabled"})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	row, err := h.Svc.ResourceGet(c.Request.Context(), provider.ID, id) // node 实时拉中心
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if row.ProviderID != provider.ID {
		c.JSON(http.StatusNotFound, gin.H{"error": "资源不属于所选平台"})
		return
	}
	row.Raw = nil // 不下发上游原始 JSON(白标约束;raw 仅留给 admin 调试端点)
	c.JSON(http.StatusOK, row)
}

// ResourceFacets GET /api/v1/portal/media-square/facets?model_id=1
//
// 返回某媒体类型下 area/category/platform/industry 的去重可选值,供前端动态生成筛选下拉。
func (h *MediaSquareHandler) ResourceFacets(c *gin.Context) {
	h.resourceFacets(c, true, true)
}

// AdminResourceFacets 允许超管查看停用平台的已同步资源筛选项。
func (h *MediaSquareHandler) AdminResourceFacets(c *gin.Context) {
	h.resourceFacets(c, false, false)
}

func (h *MediaSquareHandler) resourceFacets(c *gin.Context, requireEnabled, providerRequired bool) {
	providerID := int64ParamQ(c, "provider_id")
	if providerRequired && providerID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "provider_id 必填"})
		return
	}
	provider, err := h.Svc.ResolveProvider(c.Request.Context(), providerID, requireEnabled)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "provider_disabled"})
		return
	}
	modelID := atoiDefault(c.Query("model_id"), 0)
	if !meiti.IsSupportedModel(modelID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid model_id"})
		return
	}
	out := gin.H{}
	for _, col := range []string{"area", "category", "platform", "industry"} {
		vals, err := h.Svc.FacetValues(c.Request.Context(), provider.ID, modelID, col) // node 实时拉中心
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		out[col] = vals
	}
	c.JSON(http.StatusOK, out)
}

// SyncReq 同步触发参数(超管全量同步用;企业端手动同步已下线)。
type SyncReq struct {
	ModelID int `json:"model_id"` // 0=全部
}

// PlaceReq 创建投放请求。
//
// 文章维度支持两种写法,互相兼容:
//   - ArticleID  单篇(媒体广场/文章详情页的"分发到外部媒体"旧入口)
//   - ArticleIDs 多篇(媒体广场多选文章、文章列表"批量分发媒体")
//
// 至少给其一;ArticleIDs 非空时优先,否则回落到 [ArticleID]。M 篇 × N 媒体 = M×N 条投放。
type PlaceReq struct {
	ArticleID   int64   `json:"article_id"`
	ArticleIDs  []int64 `json:"article_ids"`
	ProviderID  int64   `json:"provider_id"`
	ModelID     int     `json:"model_id" binding:"required"`
	ResourceIDs []int64 `json:"resource_ids" binding:"required,min=1"`
	Remark      string  `json:"remark"`
	Owner       string  `json:"owner"`
	PriceType   int     `json:"price_type"`
	// 类型专属
	Keyword         string `json:"keyword"`
	NewsLinks       string `json:"news_links"`
	BusinessLicense string `json:"business_license"`
	CompanyLogo     string `json:"company_logo"`
	BaikeSiteURL    string `json:"baike_site_url"`
	WxOriginalURL   string `json:"wx_original_url"`
	WxCover         string `json:"wx_cover"`
}

// Place POST /api/v1/portal/media-square/orders — 创建若干"待审"订单。
func (h *MediaSquareHandler) Place(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req PlaceReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.ProviderID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "provider_id 必填"})
		return
	}
	// 文章维度归一化:优先 article_ids,回落 [article_id];去重(防前端重复传导致重复扣费)。
	articleIDs := make([]int64, 0, len(req.ArticleIDs)+1)
	seen := make(map[int64]bool)
	for _, id := range append(req.ArticleIDs, req.ArticleID) {
		if id > 0 && !seen[id] {
			seen[id] = true
			articleIDs = append(articleIDs, id)
		}
	}
	if len(articleIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请至少选择一篇文章"})
		return
	}
	// 资损护栏:批量分发是"M 篇 × N 媒体 = M×N 笔扣费",误选全部文章可能瞬间产生海量订单+扣费。
	// 在服务端硬性封顶(权威防线,不依赖前端),超限直接拒绝并提示分批,既挡误操作也挡绕过前端的调用。
	const maxArticlesPerBatch = 200
	const maxPlacementsPerBatch = 1000
	if len(articleIDs) > maxArticlesPerBatch {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("单次最多分发 %d 篇文章,请分批提交", maxArticlesPerBatch)})
		return
	}
	if total := len(articleIDs) * len(req.ResourceIDs); total > maxPlacementsPerBatch {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("本次将产生 %d 条投放,超过单次上限 %d 条,请减少文章或媒体数量后分批提交", total, maxPlacementsPerBatch)})
		return
	}

	autoApprove := false
	if h.Tenants != nil {
		if org, oerr := h.Tenants.Get(cl.TenantID); oerr == nil && org != nil && org.ArticleReviewRequired == 0 {
			autoApprove = true
		}
	}

	// 逐篇下单(Place 是"1 篇 × N 媒体"的原子操作)并聚合结果。
	// 单篇分发(老入口)保持原行为:文章级错误直接回 400,不吞成 skipped。
	// 多篇批量分发:某篇失败(状态不符/缺字段等)记为 skipped 并继续后续文章,不整批失败。
	agg := &meiti.PlaceOrderResult{Created: []publish.Record{}, Skipped: []meiti.SkippedItem{}}
	single := len(articleIDs) == 1
	for _, aid := range articleIDs {
		// 配图就绪硬门禁(R13):meiti.Place 本身全程零门禁(AutoApprove 会立刻发外部供应商),
		// 故在手动投放 handler 这里拦住「生图未完成就投放」。自动模板走 automationexec 不经此 handler、不受影响。
		// 查询出错按"不拦"放行。
		if h.ImageJob != nil {
			if ready, pending, ierr := h.ImageJob.ArticleImagesReady(c.Request.Context(), cl.TenantID, aid); ierr == nil && !ready {
				reason := fmt.Sprintf("文章配图正在生成中(还剩 %d 张),请等配图完成后再投放", pending)
				if single {
					c.JSON(http.StatusBadRequest, gin.H{"error": reason, "code": "images_not_ready"})
					return
				}
				agg.Skipped = append(agg.Skipped, meiti.SkippedItem{ArticleID: aid, Reason: reason})
				continue
			}
		}
		result, err := h.Svc.Place(c.Request.Context(), meiti.PlaceOrderInput{
			TenantID:        cl.TenantID,
			ArticleID:       aid,
			ProviderID:      req.ProviderID,
			UserID:          cl.UserID,
			ModelID:         req.ModelID,
			ResourceIDs:     req.ResourceIDs,
			Remark:          req.Remark,
			Owner:           req.Owner,
			PriceType:       req.PriceType,
			Keyword:         req.Keyword,
			NewsLinks:       req.NewsLinks,
			BusinessLicense: req.BusinessLicense,
			CompanyLogo:     req.CompanyLogo,
			BaikeSiteURL:    req.BaikeSiteURL,
			WxOriginalURL:   req.WxOriginalURL,
			WxCover:         req.WxCover,
			AutoApprove:     autoApprove,
		})
		if err != nil {
			if single {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			agg.Skipped = append(agg.Skipped, meiti.SkippedItem{ArticleID: aid, Reason: err.Error()})
			continue
		}
		// 给逐资源跳过项补上文章维度,前端可定位到具体哪篇哪媒体被跳过。
		for i := range result.Skipped {
			result.Skipped[i].ArticleID = aid
		}
		agg.Created = append(agg.Created, result.Created...)
		agg.Skipped = append(agg.Skipped, result.Skipped...)
	}
	c.JSON(http.StatusOK, agg)
}

// PortalListOrders GET /api/v1/portal/media-square/orders
func (h *MediaSquareHandler) PortalListOrders(c *gin.Context) {
	cl := middleware.MustClaims(c)
	opts := meiti.ListOrdersOpts{
		TenantID:       cl.TenantID,
		ProviderID:     int64ParamQ(c, "provider_id"),
		ArticleID:      int64ParamQ(c, "article_id"),
		ModelID:        atoiDefault(c.Query("model_id"), 0),
		Status:         c.Query("status"),
		ReviewStatus:   c.Query("review_status"),
		ExternalStatus: atoiDefault(c.Query("external_status"), 0),
		Page:           atoiDefault(c.Query("page"), 1),
		PageSize:       atoiDefault(c.Query("page_size"), 20),
	}
	rows, total, err := h.Svc.ListOrders(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 只读成员的 GET 保持无副作用：仅所有者触发上游状态查询和本地回写，
	// 成员读取当前持久化快照。
	if !shouldRedactPortalFinance(c) {
		syncCtx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		h.Svc.SyncStaleOrders(syncCtx, rows, 30*time.Second)
	}
	rows = h.withProviderNames(c.Request.Context(), rows)
	if shouldRedactPortalFinance(c) {
		rows = redactMediaOrderPrices(rows)
	}
	c.JSON(http.StatusOK, gin.H{"items": h.attachTitles(cl.TenantID, rows), "total": total})
}

// PortalRefresh POST /api/v1/portal/media-square/orders/:id/refresh
func (h *MediaSquareHandler) PortalRefresh(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	rec, err := h.Svc.RefreshOrder(c.Request.Context(), cl.TenantID, id, true)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rows := h.withProviderNames(c.Request.Context(), []publish.Record{*rec})
	if len(rows) == 1 {
		if shouldRedactPortalFinance(c) {
			rows = redactMediaOrderPrices(rows)
		}
		c.JSON(http.StatusOK, rows[0])
		return
	}
	c.JSON(http.StatusOK, rec)
}

// reasonReq 接受 reason 字段。
type reasonReq struct {
	Reason string `json:"reason"`
}

// PortalRefund POST /api/v1/portal/media-square/orders/:id/refund — 退稿申请。
func (h *MediaSquareHandler) PortalRefund(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req reasonReq
	_ = c.ShouldBindJSON(&req)
	if err := h.Svc.RefundOrder(c.Request.Context(), cl.TenantID, id, req.Reason, true); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// rewriteReq 改稿留言/操作。
type rewriteReq struct {
	Message string `json:"message"`
	Type    int    `json:"type"` // 0=留言 1=同意 2=拒绝
}

// PortalRewrite POST /api/v1/portal/media-square/orders/:id/rewrite — 发起改稿留言/同意/拒绝。
func (h *MediaSquareHandler) PortalRewrite(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req rewriteReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SendRewrite(c.Request.Context(), cl.TenantID, id, req.Message, req.Type, true); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PortalRewriteList GET /api/v1/portal/media-square/orders/:id/rewrite — 改稿会话留言。
func (h *MediaSquareHandler) PortalRewriteList(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	msgs, err := h.Svc.ListRewrite(cl.TenantID, id, true)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": msgs})
}

// ─── admin ───────────────────────────────────────────────

// AdminListOrders GET /api/v1/admin/media-square/orders
func (h *MediaSquareHandler) AdminListOrders(c *gin.Context) {
	scope := parseOwnerScope(c)
	opts := meiti.ListOrdersOpts{
		TenantID:      int64ParamQ(c, "tenant_id"),
		ProviderID:    int64ParamQ(c, "provider_id"),
		AgentTenantID: scope.AgentTenantID,
		DirectOnly:    scope.DirectOnly,
		ArticleID:     int64ParamQ(c, "article_id"),
		ModelID:       atoiDefault(c.Query("model_id"), 0),
		Status:        c.Query("status"),
		ReviewStatus:  c.Query("review_status"),
		Keyword:       c.Query("keyword"), // 企业名称模糊搜(需求4 审核便利)
		Page:          atoiDefault(c.Query("page"), 1),
		PageSize:      atoiDefault(c.Query("page_size"), 20),
	}
	rows, total, err := h.Svc.ListOrders(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	rows = h.withProviderNames(c.Request.Context(), rows)
	c.JSON(http.StatusOK, gin.H{
		"items":        h.attachTitlesAdmin(rows), // 跨租户附标题(审核总列表横跨多企业)
		"total":        total,
		"owners":       h.agentOwners(rows),
		"tenant_names": h.tenantNames(rows), // 企业 id → 名称(需求4:列表/弹窗显示「名称(id)」)
	})
}

// tenantNames 批量解析这批订单各自企业的显示名(display_name→name),供审核页把「企业 ID」展示为「名称(id)」。
func (h *MediaSquareHandler) tenantNames(rows []publish.Record) map[int64]string {
	if h.Tenants == nil || len(rows) == 0 {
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
	names, _ := h.Tenants.NamesByIDs(ids)
	return names
}

// attachTitlesAdmin 跨租户给订单附文章标题(审核总列表横跨多企业,用 AdminTitlesByIDs 而非单租户口径)。
func (h *MediaSquareHandler) attachTitlesAdmin(rows []publish.Record) []orderItem {
	out := make([]orderItem, 0, len(rows))
	var titles map[int64]string
	if h.Articles != nil && len(rows) > 0 {
		ids := make([]int64, 0, len(rows))
		seen := make(map[int64]bool, len(rows))
		for _, r := range rows {
			if r.ArticleID > 0 && !seen[r.ArticleID] {
				seen[r.ArticleID] = true
				ids = append(ids, r.ArticleID)
			}
		}
		titles, _ = h.Articles.AdminTitlesByIDs(ids)
	}
	for _, r := range rows {
		out = append(out, orderItem{Record: r, ArticleTitle: titles[r.ArticleID]})
	}
	return out
}

// AdminPreviewArticle GET /api/v1/admin/media-square/articles/:id/preview
// 渲染某稿件「将要外发的正文」供审核员只读预览(标题 + 正文 HTML + 粗略字数)。无副作用(不写回/不下载图/不落盘)。
func (h *MediaSquareHandler) AdminPreviewArticle(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的文章 ID"})
		return
	}
	title, contentHTML, words, err := h.Svc.PreviewArticleForReview(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "文章不存在或渲染失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"article_id":   id,
		"title":        title,
		"content_html": contentHTML,
		"word_count":   words,
	})
}

// agentOwners 解析这批订单各自企业的「归属代理」,返回 map[企业tenantID]AgentOwner(供超管代审时识别归属)。
func (h *MediaSquareHandler) agentOwners(rows []publish.Record) map[int64]tenant.AgentOwner {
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

// adminResourceItem 资源 + 价目。中心超管走 Prices(成本/直客/代理进货 三档);
// 独立节点走 NodePrices(代理成本=中心下发的进货价 + 客户价),二者互斥(按 isNode 取一)。
type adminResourceItem struct {
	meiti.Resource
	Prices     *pricing.MediaPriceMatrix `json:"prices,omitempty"`
	NodePrices *nodeResourcePrice        `json:"node_prices,omitempty"`
}

// nodeResourcePrice 节点资源价目两档:代理成本价(=中心下发的进货价)+ 客户价(进货价 + 节点本地客户加价)。
type nodeResourcePrice struct {
	AgentCostCents int64 `json:"agent_cost_cents"`
	CustomerCents  int64 `json:"customer_cents"`
}

// AdminListResources GET /api/v1/admin/media-square/resources
//
// 超管查看本地已同步的资源列表 + 各角色价(成本/直客/代理进货)。
// 未指定 model_id 时仅列出本期支持类型(网络媒体/自媒体/问答),不展示已排除类型的历史残留。
func (h *MediaSquareHandler) AdminListResources(c *gin.Context) {
	provider, err := h.Svc.ResolveProvider(c.Request.Context(), int64ParamQ(c, "provider_id"), false)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	opts := meiti.ListOpts{
		ProviderID: provider.ID,
		ModelID:    atoiDefault(c.Query("model_id"), 0),
		Keyword:    c.Query("keyword"),
		Area:       c.Query("area"),
		Category:   c.Query("category"),
		Platform:   c.Query("platform"),
		Industry:   c.Query("industry"),
		AIInclude:  c.Query("ai_include"),
		SortBy:     c.Query("sort"),
		Status:     atoiDefault(c.Query("status"), 0),
		Page:       atoiDefault(c.Query("page"), 1),
		PageSize:   atoiDefault(c.Query("page_size"), 20),
	}
	if opts.ModelID == 0 {
		opts.ModelIn = meiti.SupportedModels
	}
	rows, total, err := h.Svc.ResourcesList(c.Request.Context(), opts) // node 实时拉中心(已是该代理进货价)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	isNode := h.Svc.IsNode()
	items := make([]adminResourceItem, 0, len(rows))
	for _, r := range rows {
		// 角色价以主成本价(price_assign)为底价测算;支持类型(网络媒体/自媒体/问答)无多档价。
		baseCents := int64(r.Price*100 + 0.5)
		r.Raw = nil // 不下发上游原始 JSON(白标约束)
		if isNode {
			// 节点:r.Price 已是中心下发的「该代理进货价」(NodeFedHandler.applyWholesale,已脱敏 base/加价拆分)。
			// 故只展示 代理成本价(=进货价)+ 客户价(进货价 + 节点本地客户加价);绝不套用平台三档矩阵
			// (那会在节点本地空规则下退化成三列≈进货价,既无意义又把平台口径误植到节点)。
			items = append(items, adminResourceItem{
				Resource:   r,
				NodePrices: &nodeResourcePrice{AgentCostCents: baseCents, CustomerCents: h.Svc.NodeMediaCustomerCents(baseCents)},
			})
			continue
		}
		// 中心超管:成本(底价)/直客/代理进货 三档。
		m := h.Svc.PriceMatrix(baseCents)
		items = append(items, adminResourceItem{Resource: r, Prices: &m})
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
}

// agentResourceItem 资源 + 代理维度价(进货价 / 客户价),用于中心代理端媒体价目表(不暴露平台底价/直客口径)。
type agentResourceItem struct {
	meiti.Resource
	AgentCostCents int64 `json:"agent_cost_cents"` // 代理进货价(成本)= 底价 + 平台对该代理加价
	CustomerCents  int64 `json:"customer_cents"`   // 代理对其客户的报价 = 进货价 + 代理对客户加价
}

// AgentListResources GET /api/v1/agent/media-square/resources
//
// 中心代理查看媒体资源 + 自己的「进货价 / 客户价」两档。绝不下发平台底价/直客价口径,也清空 Resource 内嵌的
// price 字段(那是平台底价,代理不可见)。筛选维度与 portal 一致(keyword/area/category/platform/industry/sort)。
func (h *MediaSquareHandler) AgentListResources(c *gin.Context) {
	cl := middleware.MustClaims(c)
	provider, err := h.Svc.ResolveProvider(c.Request.Context(), int64ParamQ(c, "provider_id"), true)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	opts := meiti.ListOpts{
		ProviderID: provider.ID,
		ModelID:    atoiDefault(c.Query("model_id"), 0),
		Keyword:    c.Query("keyword"),
		Area:       c.Query("area"),
		Category:   c.Query("category"),
		Platform:   c.Query("platform"),
		Industry:   c.Query("industry"),
		AIInclude:  c.Query("ai_include"),
		SortBy:     c.Query("sort"),
		Page:       atoiDefault(c.Query("page"), 1),
		PageSize:   atoiDefault(c.Query("page_size"), 20),
	}
	if opts.ModelID != 0 && !meiti.IsSupportedModel(opts.ModelID) {
		c.JSON(http.StatusOK, gin.H{"items": []any{}, "total": 0})
		return
	}
	if opts.ModelID == 0 {
		opts.ModelIn = meiti.SupportedModels
	}
	rows, total, err := h.Svc.ResourcesList(c.Request.Context(), opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	items := make([]agentResourceItem, 0, len(rows))
	for _, r := range rows {
		baseCents := int64(r.Price*100 + 0.5)
		wholesale, customer := h.Svc.AgentMediaPrice(cl.TenantID, baseCents)
		// 清空平台底价口径字段(price/price2/price3)与上游 JSON:代理只能看到自己的进货价/客户价。
		r.Raw = nil
		r.Price, r.Price2, r.Price3 = 0, 0, 0
		items = append(items, agentResourceItem{Resource: r, AgentCostCents: wholesale, CustomerCents: customer})
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
}

// AgentResourceFacets GET /api/v1/agent/media-square/facets?model_id=1 — 代理端筛选下拉(area/category/platform/industry 去重值)。
func (h *MediaSquareHandler) AgentResourceFacets(c *gin.Context) {
	h.resourceFacets(c, true, false) // 代理旧入口未带 provider_id 时兼容默认平台
}

// MediaSquareReviewReq 超管审核操作。
type MediaSquareReviewReq struct {
	Decision string `json:"decision" binding:"required"` // approved / rejected
	Note     string `json:"note"`
}

// AdminReview POST /api/v1/admin/media-square/orders/:id/review
func (h *MediaSquareHandler) AdminReview(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req MediaSquareReviewReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var (
		rec any
		err error
	)
	switch strings.ToLower(req.Decision) {
	case "approved":
		rec, err = h.Svc.ApproveOrder(c.Request.Context(), cl.UserID, id, req.Note)
	case "rejected":
		rec, err = h.Svc.RejectOrder(cl.UserID, id, req.Note)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "decision must be approved or rejected"})
		return
	}
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "record": rec})
		return
	}
	c.JSON(http.StatusOK, rec)
}

// AdminBatchReview POST /api/v1/admin/review/media-square/batch
//
// 媒体广场审核有真实副作用(approve→外部发稿、reject→退款),不能纯 SQL 批量,
// 这里逐条调用单条审核并汇总结果:成功计数 + 失败明细(某条失败不阻断其余)。
func (h *MediaSquareHandler) AdminBatchReview(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		IDs      []int64 `json:"ids" binding:"required"`
		Decision string  `json:"decision" binding:"required"`
		Note     string  `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	decision := strings.ToLower(req.Decision)
	if decision != "approved" && decision != "rejected" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "decision must be approved or rejected"})
		return
	}
	type failItem struct {
		ID    int64  `json:"id"`
		Error string `json:"error"`
	}
	succeeded := 0
	failed := make([]failItem, 0)
	for _, id := range req.IDs {
		var err error
		if decision == "approved" {
			_, err = h.Svc.ApproveOrder(c.Request.Context(), cl.UserID, id, req.Note)
		} else {
			_, err = h.Svc.RejectOrder(cl.UserID, id, req.Note)
		}
		if err != nil {
			failed = append(failed, failItem{ID: id, Error: err.Error()})
			continue
		}
		succeeded++
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "succeeded": succeeded, "failed": failed})
}

// AdminRewriteList GET /api/v1/admin/media-square/orders/:id/rewrite — 超管查看改稿会话。
func (h *MediaSquareHandler) AdminRewriteList(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	msgs, err := h.Svc.ListRewrite(0, id, false)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": msgs})
}

// AdminDebugUpstream GET /api/v1/admin/media-square/debug/upstream?model_id=1&page=1&limit=300
func (h *MediaSquareHandler) AdminDebugUpstream(c *gin.Context) {
	modelID := atoiDefault(c.Query("model_id"), meiti.ModelNews)
	page := atoiDefault(c.Query("page"), 1)
	limit := atoiDefault(c.Query("limit"), 300)
	out, err := h.Svc.DebugUpstreamPage(c.Request.Context(), modelID, page, limit)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, out)
}

// AdminDebugLocalResource GET /api/v1/admin/media-square/debug/resource/:id
func (h *MediaSquareHandler) AdminDebugLocalResource(c *gin.Context) {
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	row, err := h.Svc.Repo().Get(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, row)
}

// AdminWallet GET /api/v1/admin/media-square/wallet — 上游余额查询。
func (h *MediaSquareHandler) AdminWallet(c *gin.Context) {
	res, err := h.Svc.WalletBalance(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

// AdminSyncAll POST /api/v1/admin/media-square/sync — 系统级全量同步(不限频)。
func (h *MediaSquareHandler) AdminSyncAll(c *gin.Context) {
	var req SyncReq
	_ = c.ShouldBindJSON(&req)
	provider, err := h.Svc.ResolveProvider(c.Request.Context(), 0, false)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if p := h.Svc.SyncProgress(provider.ID); p != nil && !p.Finished {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "另一个全量同步任务正在进行中,请等当前任务完成后再试",
			"running": true,
		})
		return
	}
	modelID := req.ModelID
	go func() {
		defer func() { _ = recover() }()
		_, _ = h.Svc.SyncManualProvider(context.Background(), provider.ID, modelID)
	}()
	c.JSON(http.StatusAccepted, gin.H{"ok": true, "started": true})
}

// AdminSyncStatus GET /api/v1/admin/media-square/sync/status
func (h *MediaSquareHandler) AdminSyncStatus(c *gin.Context) {
	provider, err := h.Svc.ResolveProvider(c.Request.Context(), 0, false)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"progress": nil})
		return
	}
	c.JSON(http.StatusOK, gin.H{"progress": h.Svc.SyncProgress(provider.ID)})
}

// AdminGetCredentials GET /api/v1/admin/media-square/credentials
func (h *MediaSquareHandler) AdminGetCredentials(c *gin.Context) {
	v, err := h.Svc.Credentials().View()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	endpoints := h.notifyEndpoints(0)
	if v.ID > 0 && h.SiteURL != "" {
		endpoints["event"] = h.notifyEndpoints(v.ID)["event"]
	}
	c.JSON(http.StatusOK, credentialsView{PublicView: v, NotifyEndpoints: endpoints})
}

// AdminSaveCredentialsReq 保存凭证。
type AdminSaveCredentialsReq struct {
	Protocol             *string `json:"protocol"`
	AppSecret            string  `json:"app_secret"`
	Name                 string  `json:"name"`
	LogoURL              string  `json:"logo_url"`
	SortOrder            int     `json:"sort_order"`
	AppKey               string  `json:"app_key"`
	BaseURL              string  `json:"base_url"`
	CallbackRelayEnabled *bool   `json:"callback_relay_enabled"`
	CallbackRelayBaseURL *string `json:"callback_relay_base_url"`
	// ExcludeKeywords 同步排除关键词(英文逗号分隔);总是按提交值覆盖(允许清空)。
	ExcludeKeywords string `json:"exclude_keywords"`
}

func (req AdminSaveCredentialsReq) input() meiti.SaveInput {
	in := meiti.SaveInput{
		AppSecret:            req.AppSecret,
		Name:                 req.Name,
		LogoURL:              req.LogoURL,
		SortOrder:            req.SortOrder,
		AppKey:               req.AppKey,
		BaseURL:              req.BaseURL,
		ExcludeKeywords:      req.ExcludeKeywords,
		CallbackRelayEnabled: req.CallbackRelayEnabled,
		CallbackRelayBaseURL: req.CallbackRelayBaseURL,
	}
	if req.Protocol != nil {
		in.Protocol, in.ProtocolSet = *req.Protocol, true
	}
	return in
}

// AdminSaveCredentials PUT /api/v1/admin/media-square/credentials
func (h *MediaSquareHandler) AdminSaveCredentials(c *gin.Context) {
	var req AdminSaveCredentialsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.Credentials().Save(req.input()); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.AdminGetCredentials(c)
}

func providerIDParam(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("provider_id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid provider_id"})
		return 0, false
	}
	return id, true
}

func (h *MediaSquareHandler) AdminCreateProvider(c *gin.Context) {
	var req AdminSaveCredentialsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	row, err := h.Svc.Credentials().Create(req.input())
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.respondProvider(c, row.ID, http.StatusCreated)
}

func (h *MediaSquareHandler) respondProvider(c *gin.Context, id int64, status int) {
	view, err := h.Svc.Credentials().ViewByID(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取媒体平台失败"})
		return
	}
	c.JSON(status, h.wrapCredentialsView(view))
}

func (h *MediaSquareHandler) AdminUpdateProvider(c *gin.Context) {
	id, ok := providerIDParam(c)
	if !ok {
		return
	}
	var req AdminSaveCredentialsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.Credentials().Update(id, req.input()); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.respondProvider(c, id, http.StatusOK)
}

func (h *MediaSquareHandler) AdminToggleProvider(c *gin.Context) {
	id, ok := providerIDParam(c)
	if !ok {
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.Credentials().SetEnabled(id, req.Enabled); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.respondProvider(c, id, http.StatusOK)
}

func (h *MediaSquareHandler) AdminProviderWallet(c *gin.Context) {
	id, ok := providerIDParam(c)
	if !ok {
		return
	}
	v, err := h.Svc.WalletBalanceFor(c.Request.Context(), id)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, v)
}

func (h *MediaSquareHandler) AdminProviderSync(c *gin.Context) {
	id, ok := providerIDParam(c)
	if !ok {
		return
	}
	if _, err := h.Svc.ResolveProvider(c.Request.Context(), id, false); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var req SyncReq
	_ = c.ShouldBindJSON(&req)
	if p := h.Svc.SyncProgress(id); p != nil && !p.Finished {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该平台全量同步正在进行中", "running": true})
		return
	}
	go func() {
		defer func() { _ = recover() }()
		_, _ = h.Svc.SyncManualProvider(context.Background(), id, req.ModelID)
	}()
	c.JSON(http.StatusAccepted, gin.H{"ok": true, "started": true})
}

func (h *MediaSquareHandler) AdminProviderSyncStatus(c *gin.Context) {
	id, ok := providerIDParam(c)
	if !ok {
		return
	}
	if _, err := h.Svc.ResolveProvider(c.Request.Context(), id, false); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"progress": h.Svc.SyncProgress(id)})
}

// ─── 公开:事件回调 ─────────────────────────────────────

// notifyValues 从回调请求体取出 {response, sign, app_key},兼容三种提交编码:
//   - application/x-www-form-urlencoded
//   - multipart/form-data:供应商 PHP 用数组 CURLOPT_POSTFIELDS(等价 curl -F)即发此类型。
//     c.Request.ParseForm 只解析 urlencoded、不解析 multipart,会把三字段读成空 → app_key 不匹配 →
//     回调恒 processing failed(本次线上故障根因)。改用 gin 的 c.PostForm(内部按需 ParseMultipartForm)同时兼容两者。
//   - application/json:个别实现不按文档用 FORM,直接发 JSON 体。
func (h *MediaSquareHandler) notifyValues(c *gin.Context) (url.Values, error) {
	if strings.HasPrefix(c.ContentType(), "application/json") {
		var body struct {
			Response string `json:"response"`
			Sign     string `json:"sign"`
			AppKey   string `json:"app_key"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			return nil, err
		}
		return url.Values{"response": {body.Response}, "sign": {body.Sign}, "app_key": {body.AppKey}}, nil
	}
	return url.Values{
		"response": {c.PostForm("response")},
		"sign":     {c.PostForm("sign")},
		"app_key":  {c.PostForm("app_key")},
	}, nil
}

// notifyWrap 通用回调包装:解析请求体 → 处理 → 始终返回 200(避免上游风暴重试)。
//
// 安全:回调是公开无鉴权端点,失败时对外只回固定文案,不回显内部错误细节
// (订单是否存在/凭证/验签/反序列化等),避免被用作探测 oracle。真实错误由领域层日志记录。
func (h *MediaSquareHandler) notifyWrap(c *gin.Context, fn func(context.Context, int64, url.Values) error) {
	// 回调体仅 response/sign/app_key 三个短字段,封顶 1MB:这是公开无鉴权端点,防超大 body
	// (multipart 会缓冲入内存)拖垮内存。超限后 PostForm/ShouldBindJSON 报错 → 统一回不透明文案。
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	vals, err := h.notifyValues(c)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"errorCode": "ERROR", "message": "processing failed"})
		return
	}
	providerID := int64(0)
	if raw := c.Param("provider_id"); raw != "" {
		providerID, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || providerID <= 0 {
			c.JSON(http.StatusOK, gin.H{"errorCode": "ERROR", "message": "processing failed"})
			return
		}
	} else {
		// 旧回调地址严格绑定排序最前的默认平台，不能作为其它平台的无范围入口。
		provider, perr := h.Svc.ResolveProvider(c.Request.Context(), 0, false)
		if perr != nil {
			c.JSON(http.StatusOK, gin.H{"errorCode": "ERROR", "message": "processing failed"})
			return
		}
		providerID = provider.ID
	}
	if err := fn(c.Request.Context(), providerID, vals); err != nil {
		c.JSON(http.StatusOK, gin.H{"errorCode": "ERROR", "message": "processing failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"errorCode": "", "message": "", "data": []any{}})
}

func (h *MediaSquareHandler) NotifyResource(c *gin.Context) {
	h.notifyWrap(c, h.Svc.NotifyResourceChange)
}
func (h *MediaSquareHandler) NotifyOrderProgress(c *gin.Context) {
	h.notifyWrap(c, h.Svc.NotifyOrderProgress)
}
func (h *MediaSquareHandler) NotifyReceipt(c *gin.Context) { h.notifyWrap(c, h.Svc.NotifyReceipt) }
func (h *MediaSquareHandler) NotifyRefund(c *gin.Context)  { h.notifyWrap(c, h.Svc.NotifyRefundFinal) }
func (h *MediaSquareHandler) NotifyRewrite(c *gin.Context) {
	h.notifyWrap(c, h.Svc.NotifyRewriteMessage)
}
func (h *MediaSquareHandler) NotifyRewriteResult(c *gin.Context) {
	h.notifyWrap(c, h.Svc.NotifyRewriteResult)
}

func decodeEventJSON(body io.Reader) (map[string]any, error) {
	decoder := json.NewDecoder(body)
	decoder.UseNumber()
	var params map[string]any
	if err := decoder.Decode(&params); err != nil || params == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("无效回调数据")
	}
	return params, nil
}

func eventParams(c *gin.Context) (map[string]any, error) {
	if c.ContentType() == "application/json" {
		return decodeEventJSON(c.Request.Body)
	}
	if c.ContentType() == "multipart/form-data" {
		if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
			return nil, err
		}
	} else if err := c.Request.ParseForm(); err != nil {
		return nil, err
	}
	params, payload := map[string]any{}, map[string]any{}
	for key, values := range c.Request.PostForm {
		if len(values) != 1 {
			return nil, errors.New("重复回调字段")
		}
		if strings.HasPrefix(key, "payload[") && strings.HasSuffix(key, "]") {
			payload[key[len("payload["):len(key)-1]] = values[0]
		} else {
			params[key] = values[0]
		}
	}
	if raw, ok := params["payload"].(string); ok {
		if len(payload) != 0 {
			return nil, errors.New("重复回调数据")
		}
		var err error
		payload, err = decodeEventJSON(strings.NewReader(raw))
		if err != nil {
			return nil, err
		}
	}
	params["payload"] = payload
	return params, nil
}

func (h *MediaSquareHandler) NotifyChaojimeijieEvent(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	id, err := strconv.ParseInt(c.Param("provider_id"), 10, 64)
	if err == nil && id > 0 {
		params, parseErr := eventParams(c)
		if parseErr == nil && h.Svc.NotifyChaojimeijieEvent(c.Request.Context(), id, params) == nil {
			c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok"})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"code": 400, "message": "processing failed"})
}

// NotifyKuaiyiboOrder 接收快易播 3.0 的明文 JSON 批量订单回调。
func (h *MediaSquareHandler) NotifyKuaiyiboOrder(c *gin.Context) {
	id, ok := providerIDParam(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var req struct {
		Data []meiti.KuaiyiboCallbackItem `json:"data"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid payload"})
		return
	}
	if err := h.Svc.NotifyKuaiyiboOrders(c.Request.Context(), id, req.Data); err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "processing failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// int64ParamQ 从 URL query 取 int64,失败返 0。
func int64ParamQ(c *gin.Context, key string) int64 {
	v := c.Query(key)
	if v == "" {
		return 0
	}
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}
