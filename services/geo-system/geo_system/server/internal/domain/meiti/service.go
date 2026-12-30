// service.go 媒体广场业务编排:
//
//   - 创建投放(挂 pending 待超管审核,不直接调上游)
//   - 超管审核通过 → 真正发稿到上游(receive)→ 写回上游订单号
//   - 超管审核拒绝 → record 标 rejected + 退款
//   - 状态同步(getOrderStatus)/ 退稿(applyRefund)/ 改稿(getOrderRewrite)
//   - 入站回调入口在 notify.go
package meiti

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

// CertGuard 企业认证守卫:返回非 nil 表示该企业认证未通过,禁止对外投放+扣费。
// 由 app 注入 tenant.Service.EnsureCertVerified;meiti 不直接依赖 tenant 包,避免循环引用。
type CertGuard func(tenantID int64) error

// Service 媒体广场域服务。
type Service struct {
	db            *gorm.DB
	creds         *CredentialsService
	repo          *ResourceRepository
	sync          *SyncService
	articleSvc    *article.Service
	content       ArticleContentProvider
	pricingSvc    *pricing.Service
	log           *zap.Logger
	central       CentralMediaProxy // 非 nil(独立节点)时:资源/下单/状态代理到中心,加价仍本地
	certGuard     CertGuard         // 可空;非空时 Place 入口强制企业认证已通过(覆盖后台自动任务等非 HTTP 旁路)
	wechat        WechatNotifier    // 微信公众号推送钩子(媒体广场订单终态);app.go 注入;nil=不推送
	callbackRelay callbackRelay     // 共享媒体账号回调同步转发；按平台配置启停

	// 后台对账 loop 的生命周期句柄(Start 时惰性初始化,Shutdown 取消)。
	rootCtx context.Context
	cancel  context.CancelFunc
}

// WechatNotifier 媒体广场订单状态变化(已发布/已退稿)的微信公众号推送钩子。由 app.go 注入 wechatmp.Service;nil=不推送。
type WechatNotifier interface {
	NotifyMediaSquareStatus(ctx context.Context, tenantID int64, title, platform, statusText, listPath string)
}

// SetWechatNotifier 注入微信公众号推送钩子(媒体广场订单终态推送运营关注者)。
func (s *Service) SetWechatNotifier(n WechatNotifier) { s.wechat = n }

// ArticleContentProvider 由上层注入:把文章渲染成"可被上游媒体抓取的正文 HTML + 来源预览 URL"。
//
// 正文里的图片必须已下载到本站公网可达地址(否则媒体编辑看不到配图)。
type ArticleContentProvider interface {
	RenderForOrder(tenantID, articleID int64) (contentHTML, sourceURL string, err error)
	// RenderBodyReadonly 只读渲染将外发的正文片段(供超管审核预览),绝不写回存储/不下载图片/不落盘。
	RenderBodyReadonly(articleID int64) (title, contentHTML string, wordCount int, err error)
}

// PreviewArticleForReview 渲染某稿件「将要外发的正文」供审核预览(只读,无副作用)。
// 跨租户:仅供 super_admin 审核路由调用。
func (s *Service) PreviewArticleForReview(articleID int64) (title, contentHTML string, wordCount int, err error) {
	if s.content == nil {
		return "", "", 0, errors.New("article preview unavailable")
	}
	return s.content.RenderBodyReadonly(articleID)
}

// NewService 构造。所有依赖必填(pricingSvc 可为 nil)。
func NewService(
	db *gorm.DB,
	creds *CredentialsService,
	repo *ResourceRepository,
	sync *SyncService,
	articleSvc *article.Service,
	content ArticleContentProvider,
	pricingSvc *pricing.Service,
	log *zap.Logger,
) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{
		db:            db,
		creds:         creds,
		repo:          repo,
		sync:          sync,
		articleSvc:    articleSvc,
		content:       content,
		pricingSvc:    pricingSvc,
		log:           log,
		callbackRelay: newHTTPCallbackRelay(log),
	}
}

// Repo / Credentials 暴露给 handler(只读)。
func (s *Service) Repo() *ResourceRepository        { return s.repo }
func (s *Service) Credentials() *CredentialsService { return s.creds }

// SetCertGuard 注入企业认证守卫(app 接 tenant.Service.EnsureCertVerified)。
func (s *Service) SetCertGuard(g CertGuard) { s.certGuard = g }

// clientFromCreds 用最新凭证构造 client。
func (s *Service) clientFromCreds() (*Client, error) {
	return s.clientForProvider(0)
}

func (s *Service) clientForProvider(providerID int64) (*Client, error) {
	row, err := s.creds.GetByID(providerID)
	if err != nil {
		return nil, err
	}
	return s.creds.client(row)
}

func (s *Service) orderStatusForProvider(ctx context.Context, providerID int64, modelID int, orderID int64, externalOrderID string) (*OrderStatusResult, error) {
	if s.central != nil {
		return s.central.GetOrderStatus(ctx, providerID, modelID, orderID, externalOrderID)
	}
	cli, err := s.clientForProvider(providerID)
	if err != nil {
		return nil, err
	}
	return cli.GetOrderStatusWithExternal(ctx, modelID, orderID, externalOrderID)
}

// Providers 返回平台脱敏列表；节点模式从中心实时读取。
func (s *Service) Providers(ctx context.Context, enabledOnly bool) ([]PublicView, error) {
	if s.central != nil {
		rows, err := s.central.ListProviders(ctx)
		if err != nil {
			return nil, err
		}
		if !enabledOnly {
			return rows, nil
		}
		out := make([]PublicView, 0, len(rows))
		for _, p := range rows {
			if p.Enabled {
				out = append(out, p)
			}
		}
		return out, nil
	}
	return s.creds.Views(enabledOnly)
}

func (s *Service) resolveProvider(ctx context.Context, providerID int64, requireEnabled bool) (*PublicView, error) {
	rows, err := s.Providers(ctx, false)
	if err != nil {
		return nil, err
	}
	if providerID <= 0 && len(rows) > 0 {
		providerID = rows[0].ID
		for i := 1; i < len(rows); i++ {
			if rows[i].ID < providerID {
				providerID = rows[i].ID
			}
		}
	}
	for i := range rows {
		if rows[i].ID == providerID {
			if requireEnabled && !rows[i].Enabled {
				return nil, errors.New("所选平台已停用,请刷新后重新选择")
			}
			return &rows[i], nil
		}
	}
	return nil, errors.New("媒体平台不存在")
}

func (s *Service) ResolveProvider(ctx context.Context, providerID int64, requireEnabled bool) (*PublicView, error) {
	return s.resolveProvider(ctx, providerID, requireEnabled)
}

// providerMatchesOrderSnapshot 校验回调路径平台与订单快照一致。
// 迁移前旧订单没有 provider_id 时只允许稳定默认平台，不能把“缺失”解释为任意平台。
func (s *Service) providerMatchesOrderSnapshot(ctx context.Context, providerID, snapshotProviderID int64) (bool, error) {
	if providerID <= 0 {
		return true, nil
	}
	if snapshotProviderID > 0 {
		return providerID == snapshotProviderID, nil
	}
	defaultProvider, err := s.resolveProvider(ctx, 0, false)
	if err != nil {
		return false, err
	}
	return providerID == defaultProvider.ID, nil
}

// DebugUpstreamPage 给超管调试:直接调一次上游 syncResource 分页接口,透传原始响应。
func (s *Service) DebugUpstreamPage(ctx context.Context, modelID, page, limit int) (map[string]any, error) {
	return s.DebugUpstreamPageFor(ctx, 0, modelID, page, limit)
}

func (s *Service) DebugUpstreamPageFor(ctx context.Context, providerID int64, modelID, page, limit int) (map[string]any, error) {
	if !IsSupportedModel(modelID) {
		return nil, fmt.Errorf("不支持的媒体类型: %d", modelID)
	}
	if page <= 0 {
		page = 1
	}
	if limit <= 0 || limit > 1000 {
		limit = syncLimit
	}
	cli, err := s.clientForProvider(providerID)
	if err != nil {
		return nil, err
	}
	if cli.isChaojimeijieV2() {
		var data map[string]any
		if err := cli.chaoResourcePage(ctx, modelID, page, min(limit, chaoPageSize), &data); err != nil {
			return nil, err
		}
		return map[string]any{"code": 200, "data": data}, nil
	}
	if cli.isKuaiyiboV2() {
		resp, err := cli.kuaiyiboRequest(ctx, "GET", "/api/media/list", url.Values{
			"page": {fmt.Sprintf("%d", page)},
		})
		if err != nil {
			return nil, err
		}
		var data any
		_ = json.Unmarshal(resp.Data, &data)
		return map[string]any{
			"success":    resp.Success,
			"status":     resp.Status,
			"pagination": resp.Pagination,
			"data":       data,
		}, nil
	}
	resp, err := cli.post(ctx, pathSyncResource, map[string]string{
		"model_id": fmt.Sprintf("%d", modelID),
		"limit":    fmt.Sprintf("%d", limit),
		"page":     fmt.Sprintf("%d", page),
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{"errorCode": resp.ErrorCode, "message": resp.Message}
	var data any
	if err := json.Unmarshal(resp.Data, &data); err == nil {
		out["data"] = data
	} else {
		out["data_raw"] = string(resp.Data)
	}
	return out, nil
}

// WalletBalance 余额查询(超管端展示)。
func (s *Service) WalletBalance(ctx context.Context) (*WalletBalanceResult, error) {
	return s.WalletBalanceFor(ctx, 0)
}

func (s *Service) WalletBalanceFor(ctx context.Context, providerID int64) (*WalletBalanceResult, error) {
	cli, err := s.clientForProvider(providerID)
	if err != nil {
		return nil, err
	}
	return cli.WalletBalance(ctx)
}

// ─── 同步转发 ─────────────────────────────────────────────

func (s *Service) SyncProgress(providerID int64) *SyncProgress {
	return s.sync.GetProgress(providerID)
}

// excludeKeywords 读当前配置的同步排除关键词;读失败/未配置时返回 nil(不阻断同步)。
func (s *Service) excludeKeywords(providerID int64) []string {
	kw, err := s.creds.ExcludeKeywordsFor(providerID)
	if err != nil {
		s.log.Warn("media-square: read exclude keywords failed (sync without keyword filter)", zap.Error(err))
		return nil
	}
	return kw
}

// SyncAllSystem 超管/cron 触发的全量同步,不限频。企业端手动同步已下线,仅此入口 + 夜间 cron。
func (s *Service) SyncAllSystem(ctx context.Context, modelID int) (int, error) {
	p, err := s.resolveProvider(ctx, 0, false)
	if err != nil {
		return 0, err
	}
	return s.SyncAllProvider(ctx, p.ID, modelID)
}

func (s *Service) SyncAllProvider(ctx context.Context, providerID int64, modelID int) (int, error) {
	return s.syncProvider(ctx, providerID, modelID, TriggerAuto)
}

// SyncManualProvider 超管手动同步单个平台，进度与审计标记为 manual。
func (s *Service) SyncManualProvider(ctx context.Context, providerID int64, modelID int) (int, error) {
	return s.syncProvider(ctx, providerID, modelID, TriggerManual)
}

func (s *Service) syncProvider(ctx context.Context, providerID int64, modelID int, trigger string) (int, error) {
	requireEnabled := trigger == TriggerAuto
	if _, err := s.resolveProvider(ctx, providerID, requireEnabled); err != nil {
		return 0, err
	}
	cli, err := s.clientForProvider(providerID)
	if err != nil {
		return 0, err
	}
	return s.sync.SyncAll(ctx, cli, providerID, trigger, modelID, s.excludeKeywords(providerID))
}

// SyncAllEnabled 供夜间任务顺序同步所有启用平台；单个平台失败不阻断其它平台。
func (s *Service) SyncAllEnabled(ctx context.Context, modelID int) error {
	rows, err := s.Providers(ctx, true)
	if err != nil {
		return err
	}
	var errs []string
	for _, p := range rows {
		if _, err := s.SyncAllProvider(ctx, p.ID, modelID); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", p.Name, err))
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// PriceMatrix 计算某底价对应的「不同角色价」(成本 / 直客 / 代理进货,均为分),供超管资源价目表展示。
// pricingSvc 为 nil 时三档都回退为底价。
func (s *Service) PriceMatrix(baseCents int64) pricing.MediaPriceMatrix {
	if s.pricingSvc == nil {
		return pricing.MediaPriceMatrix{CostCents: baseCents, DirectCents: baseCents, AgentWholesaleCents: baseCents}
	}
	return s.pricingSvc.MediaPriceMatrix(baseCents)
}

// ResolveCustomerPriceCents 解析某租户实际应付的媒体价(分)——与下单 Place 时一致(含直客/代理客户差价),
// 供企业端资源列表展示"该客户该付的价"而非平台底价。pricingSvc 为 nil 时回退底价。
func (s *Service) ResolveCustomerPriceCents(tenantID, baseCents int64) int64 {
	if s.pricingSvc == nil {
		return baseCents
	}
	return s.pricingSvc.ResolveMediaPrice(tenantID, baseCents).GrossCents
}

// AgentMediaPrice 中心代理视角:返回该代理对某资源底价的「进货价(成本)/ 客户价」两档。pricingSvc 为 nil 时都回退底价。
func (s *Service) AgentMediaPrice(agentID, baseCents int64) (wholesaleCents, customerCents int64) {
	if s.pricingSvc == nil {
		return baseCents, baseCents
	}
	return s.pricingSvc.AgentMediaPriceView(agentID, baseCents)
}

// NodeMediaCustomerCents 节点模式:在「中心下发的进货价」上叠加本节点对客户的加价,得到客户价。pricingSvc 为 nil 时回退进货价。
func (s *Service) NodeMediaCustomerCents(wholesaleCents int64) int64 {
	if s.pricingSvc == nil {
		return wholesaleCents
	}
	return s.pricingSvc.NodeMediaCustomerCents(wholesaleCents)
}

// ─── 下单 ─────────────────────────────────────────────────

// PlaceOrderInput 企业发起一次媒体广场投放。
type PlaceOrderInput struct {
	TenantID    int64
	ArticleID   int64
	ProviderID  int64
	ModelID     int
	ResourceIDs []int64
	UserID      int64
	Remark      string
	Owner       string
	PriceType   int // 微信/微博 选哪一档价
	// 类型专属补充字段(按文章自适配后仍需用户补充的少量信息)。
	Keyword         string // 友链:关键词;百科:词条名
	NewsLinks       string // 百科:新闻媒体链接(;分隔,≥2 条)
	BusinessLicense string // 百科:营业执照图 URL
	CompanyLogo     string // 百科:企业 LOGO URL
	BaikeSiteURL    string // 百科:官网链接
	WxOriginalURL   string // 微信:原文链接
	WxCover         string // 微信:封面图 URL
	AutoApprove     bool   // 自动任务模板已审核,豁免逐条审核
}

// PlaceOrderResult 单次提交返回。
type PlaceOrderResult struct {
	Created []publish.Record `json:"created"`
	Skipped []SkippedItem    `json:"skipped"`
}

// SkippedItem 标记本次提交中失败的单条。
type SkippedItem struct {
	ResourceID int64  `json:"resource_id"`
	ArticleID  int64  `json:"article_id,omitempty"` // 多文章批量分发时标明是哪篇文章被跳过(单篇分发为 0/省略)
	Reason     string `json:"reason"`
}

// Place 创建若干"待审"订单。
func (s *Service) Place(ctx context.Context, in PlaceOrderInput) (*PlaceOrderResult, error) {
	if in.TenantID <= 0 || in.ArticleID <= 0 || in.UserID <= 0 {
		return nil, errors.New("tenant_id / article_id / user_id required")
	}
	if !IsSupportedModel(in.ModelID) {
		return nil, fmt.Errorf("不支持的媒体类型: %d", in.ModelID)
	}
	if len(in.ResourceIDs) == 0 {
		return nil, errors.New("至少选择一个媒体")
	}
	if err := validateModelInput(in); err != nil {
		return nil, err
	}
	provider, err := s.resolveProvider(ctx, in.ProviderID, true)
	if err != nil {
		return nil, err
	}
	in.ProviderID = provider.ID
	if provider.Protocol == ProtocolChaojimeijieV2 && in.ModelID == ModelQA {
		return nil, errors.New("该平台不支持问答投放")
	}
	// 认证守卫(服务层不变量):对外投放+扣费的唯一入口,挡住任何未认证企业 —— 不止 HTTP 路由,
	// 也覆盖后台自动任务(scheduler→automationexec→Place)等不经 CertVerifiedGate 的旁路。
	if s.certGuard != nil {
		if err := s.certGuard(in.TenantID); err != nil {
			return nil, err
		}
	}
	art, err := s.articleSvc.Get(in.TenantID, in.ArticleID)
	if err != nil {
		return nil, fmt.Errorf("文章获取失败: %w", err)
	}
	if art.Status != article.StatusApproved && art.Status != article.StatusPublished {
		return nil, fmt.Errorf("文章状态 %q 不可投放,需要已审核通过", art.Status)
	}

	resources, err := s.ResourcesMany(ctx, in.ProviderID, in.ModelID, in.ResourceIDs)
	if err != nil {
		return nil, err
	}
	resourceByID := make(map[int64]Resource, len(resources))
	for _, r := range resources {
		resourceByID[r.ResourceID] = r
	}

	result := &PlaceOrderResult{}
	for _, rid := range in.ResourceIDs {
		r, ok := resourceByID[rid]
		if !ok {
			result.Skipped = append(result.Skipped, SkippedItem{ResourceID: rid, Reason: "资源不存在或已下架,请刷新资源列表"})
			continue
		}
		// 资源行还在但状态非"正常"(上游在列表里显式标暂停/删除):同样拒单。
		// 列表页默认只展示 status=1,但下单入参是资源 id,若客户端缓存了旧列表仍可能带进来;
		// GetMany 不过滤状态,这里是唯一的状态闸门(中心/节点共用此路径)。
		if r.Status != 1 {
			result.Skipped = append(result.Skipped, SkippedItem{ResourceID: rid, Reason: "资源已暂停或下架,请刷新资源列表"})
			continue
		}
		// 幂等闸门:同一 (租户,文章,资源) 已有活跃(非失败)媒体广场订单时,跳过本次下单+扣费。
		// 媒体广场按次计费,Place 有三个独立调用方(手动下单 / 批量自动投放 / 自动任务模板),且手动入口
		// 无前端幂等令牌——没有这道闸门,手动双击/客户端重试/跨路径对同一文章同一媒体重复 Place 会重复
		// 建单+重复扣费+重复发稿。失败订单不挡(允许失败后重投),与自媒体「(租户,文章,账号)硬幂等」对齐口径。
		// 查询出错保守跳过,避免故障下重复建单双扣。
		if dup, derr := s.hasActiveResourceOrder(in.TenantID, in.ArticleID, in.ProviderID, r.ModelID, r.ResourceID); derr != nil {
			result.Skipped = append(result.Skipped, SkippedItem{ResourceID: rid, Reason: "重复下单检查失败,请稍后重试"})
			continue
		} else if dup {
			result.Skipped = append(result.Skipped, SkippedItem{ResourceID: rid, Reason: "该文章已投放到此媒体(有进行中/已发布的订单),未重复下单扣费"})
			continue
		}
		base := chooseUnitPrice(r, in.ModelID, in.PriceType)
		if base <= 0 {
			base = r.Price
		}
		baseCents := int64(base*100 + 0.5)
		payCents := baseCents
		if s.pricingSvc != nil {
			payCents = s.pricingSvc.ResolveMediaPrice(in.TenantID, baseCents).GrossCents
		}
		// 发布前置闸门:对比「本次客户应付价」与「客户当前余额」,余额不足直接跳过、根本不建单。
		// 这是「发布前就判断能不能发」的显式判断点,从源头消除节点「先建单后扣费」遗留可审批孤儿单;
		// 中心/节点统一适用。真正的并发资金安全仍由扣费时的原子 DeductTx 兜底,二者互补不冲突。
		if s.pricingSvc != nil {
			if e := s.pricingSvc.EnsureMediaBalance(in.TenantID, baseCents); e != nil {
				reason := e.Error()
				if errors.Is(e, pricing.ErrInsufficientBalance) {
					reason = "余额不足,请先充值"
				}
				result.Skipped = append(result.Skipped, SkippedItem{ResourceID: rid, Reason: reason})
				continue
			}
		}
		extra := OrderExtra{
			ProviderID:      in.ProviderID,
			ProviderName:    provider.Name,
			ModelID:         in.ModelID,
			ResourceID:      r.ResourceID,
			ResourceName:    r.Name,
			Price:           float64(payCents) / 100,
			PriceType:       in.PriceType,
			Owner:           in.Owner,
			Remark:          in.Remark,
			Keyword:         in.Keyword,
			NewsLinks:       in.NewsLinks,
			BusinessLicense: in.BusinessLicense,
			CompanyLogo:     in.CompanyLogo,
			BaikeSiteURL:    in.BaikeSiteURL,
			WxOriginalURL:   in.WxOriginalURL,
			WxCover:         in.WxCover,
			RewriteStatus:   "none",
		}
		extraJSON, _ := json.Marshal(extra)
		rec := &publish.Record{
			TenantID:     in.TenantID,
			ArticleID:    in.ArticleID,
			PlatformCode: PlatformCode,
			AccountID:    0,
			Mode:         publish.ModeManual,
			Status:       publish.StatusPending,
			ReviewStatus: publish.ReviewPending,
			Extra:        extraJSON,
			CreatedBy:    in.UserID,
		}
		if in.AutoApprove {
			rec.Mode = publish.ModeAuto
			rec.ReviewStatus = publish.ReviewAutoApproved
			rec.Status = publish.StatusRunning
			now := time.Now()
			rec.ReviewedAt = &now
		}
		// 建单 + 扣费(central 同事务;node 先建记录再事务外扣费)。
		// 活跃槽唯一键(迁移0179)在此兜住并发下单 TOCTOU:hasActiveResourceOrder 的
		// 「先查」通过后、INSERT 前若别处已建同槽单,唯一键拒绝 → 归去重跳过,不双建不双扣。
		if s.pricingSvc != nil && s.pricingSvc.IsNodeMode() {
			if e := s.db.Create(rec).Error; e != nil {
				reason := e.Error()
				if strings.Contains(reason, "Duplicate entry") {
					reason = "该资源已有此文章的进行中/成功投放(并发去重)"
				}
				result.Skipped = append(result.Skipped, SkippedItem{ResourceID: rid, Reason: reason})
				continue
			}
			if _, e := s.pricingSvc.ChargeMediaPublishNode(in.TenantID, in.ProviderID, in.ModelID, r.ResourceID, baseCents, "media_order", rec.ID); e != nil {
				// 扣费失败:节点「先建单后扣费」是非事务两步,rec 已落库。除标失败外,必须把 review_status
				// 一并打成终态(ReviewRejected),让它移出「待审」队列 —— 与中心分支「同事务回滚不留可投放行」
				// 对齐。否则残留 {Status=Failed, ReviewStatus=ReviewPending} 会出现在代理/超管待审队列,被审核
				// 通过后绕过扣费直接对外投放(零余额免费发稿漏洞)。RefundByRef 在 markExternalFailed 内对
				// 从未成功扣费的 ref 本就是 no-op(saga② 失败已先冲销本地扣费,净额归零)。
				s.markExternalFailed(rec, "charge_failed", e)
				if uerr := s.db.Model(&publish.Record{}).Where("id = ?", rec.ID).
					Update("review_status", publish.ReviewRejected).Error; uerr != nil {
					s.log.Warn("media-square: 节点扣费失败订单移出待审队列失败(仍可能被误审,需关注)",
						zap.Int64("record_id", rec.ID), zap.Error(uerr))
				}
				reason := e.Error()
				if errors.Is(e, pricing.ErrInsufficientBalance) {
					reason = "余额不足,请先充值"
				}
				result.Skipped = append(result.Skipped, SkippedItem{ResourceID: rid, Reason: reason})
				continue
			}
		} else if cerr := s.db.Transaction(func(tx *gorm.DB) error {
			if e := tx.Create(rec).Error; e != nil {
				return e
			}
			if s.pricingSvc != nil {
				if _, e := s.pricingSvc.ChargeMediaPublishTx(tx, in.TenantID, baseCents, "media_order", rec.ID, in.UserID); e != nil {
					return e
				}
			}
			return nil
		}); cerr != nil {
			reason := cerr.Error()
			if errors.Is(cerr, pricing.ErrInsufficientBalance) {
				reason = "余额不足,请先充值"
			}
			if strings.Contains(reason, "Duplicate entry") {
				reason = "该资源已有此文章的进行中/成功投放(并发去重)" // 唯一键拒绝,事务整体回滚未扣费
			}
			result.Skipped = append(result.Skipped, SkippedItem{ResourceID: rid, Reason: reason})
			continue
		}
		if in.AutoApprove {
			if err := s.dispatchExternal(ctx, rec, art, &extra); err != nil {
				s.log.Warn("auto-approved order dispatch failed",
					zap.Int64("record_id", rec.ID), zap.Int64("resource_id", rid), zap.Error(err))
			}
		}
		result.Created = append(result.Created, *rec)
	}
	return result, nil
}

// hasActiveResourceOrder 该 (租户,文章,平台,媒体类型,资源) 是否已有活跃(非 failed)的媒体广场订单。
// resource_id 存于 extra JSON(无独立列),用 JSON_EXTRACT 比对;失败订单不算(允许失败后重投)。
// 与 ListOrders 里 JSON_EXTRACT(extra,'$.model_id') 等查询同口径。
func (s *Service) hasActiveResourceOrder(tenantID, articleID, providerID int64, modelID int, resourceID int64) (bool, error) {
	var n int64
	err := s.db.Model(&publish.Record{}).
		Where("tenant_id = ? AND article_id = ? AND platform_code = ? AND status <> ? AND JSON_EXTRACT(extra, '$.provider_id') = ? AND JSON_EXTRACT(extra, '$.model_id') = ? AND JSON_EXTRACT(extra, '$.resource_id') = ?",
			tenantID, articleID, PlatformCode, publish.StatusFailed, providerID, modelID, resourceID).
		Count(&n).Error
	return n > 0, err
}

// validateModelInput 校验类型专属必填项。
func validateModelInput(in PlaceOrderInput) error {
	switch in.ModelID {
	case ModelFriendLink:
		if strings.TrimSpace(in.Keyword) == "" {
			return errors.New("友链投放需要填写关键词")
		}
	case ModelBaike:
		if strings.TrimSpace(in.Keyword) == "" {
			return errors.New("百科投放需要填写词条名")
		}
		// 上游硬性要求:百科新闻媒体链接至少 2 条,以英文/中文分号分隔。
		if countLinks(in.NewsLinks) < 2 {
			return errors.New("百科投放需要至少提供 2 条新闻媒体链接(以英文分号 ; 分隔)")
		}
	}
	return nil
}

// countLinks 统计以分号(英文/中文)分隔后的非空链接条数。
func countLinks(s string) int {
	n := 0
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == '；' }) {
		if strings.TrimSpace(part) != "" {
			n++
		}
	}
	return n
}

func upstreamOrderID(extra *OrderExtra) string {
	if extra == nil {
		return ""
	}
	if strings.TrimSpace(extra.ResourceOrderID) != "" {
		return extra.ResourceOrderID
	}
	return extra.ResourceOrderNum
}

// dispatchExternal 调上游 receive 发稿,把结果写回 record。
func (s *Service) dispatchExternal(ctx context.Context, rec *publish.Record, art *article.Article, extra *OrderExtra) error {
	if extra.ModelID == 0 || extra.ResourceID == 0 {
		return errors.New("订单 extra 数据缺失,无法发稿")
	}
	contentHTML, sourceURL, err := s.content.RenderForOrder(rec.TenantID, art.ID)
	if err != nil || strings.TrimSpace(contentHTML) == "" {
		s.markExternalFailed(rec, "render_content", fmt.Errorf("生成稿件内容失败: %v", err))
		return fmt.Errorf("生成稿件内容失败: %v", err)
	}
	contentLower := strings.ToLower(contentHTML)
	bodySource := "content"
	if strings.TrimSpace(art.ContentMD) != "" {
		bodySource = "content_md"
	}
	s.log.Info("media-square outbound article rendered",
		zap.Int64("record_id", rec.ID),
		zap.Int64("article_id", art.ID),
		zap.String("body_source", bodySource),
		zap.Int("table_count", strings.Count(contentLower, "<table")),
		zap.Bool("has_table", strings.Contains(contentLower, "<table")))
	prop := buildProp(extra, art, contentHTML, sourceURL)
	recv := ReceiveInput{
		ProviderID:      extra.ProviderID,
		ModelID:         extra.ModelID,
		ResourceID:      extra.ResourceID,
		CustomerOrderID: rec.ID,
		ContentURL:      sourceURL,
		Owner:           extra.Owner,
		Remark:          extra.Remark,
		PriceType:       extra.PriceType,
		Prop:            prop,
	}
	var res *ReceiveResult
	if s.central != nil {
		// 节点:经中心用中心凭据/账户履约(中心按 license 对 customer_order_id 做命名空间)。
		res, err = s.central.Receive(ctx, recv)
	} else {
		var cli *Client
		cli, err = s.clientForProvider(extra.ProviderID)
		if err != nil {
			s.markExternalFailed(rec, "credentials", err)
			return err
		}
		res, err = cli.Receive(ctx, recv)
	}
	if err != nil {
		if isDefiniteRejection(err) {
			// 上游【明确业务拒单】(errorCode 非空):确定未受理,退款冲销。
			s.markExternalFailed(rec, "external_rejected", err)
			return err
		}
		// 传输级错误 / HTTP 5xx / 响应解析失败:上游【可能已受理并发布】,绝不立即退款,否则"先投后退"=
		// 投放成功却净零扣费(平台白发)。落「已发送待核对」中间态(保留扣费),由 SyncStaleOrders 用
		// customer_order_id=rec.ID 调 getOrderStatus 复核后定夺:确认已发布则保扣、确认未受理(走退稿)才退。
		s.markExternalUncertain(rec, err)
		return err
	}
	extra.ResourceOrderID = res.ResourceOrderID
	extra.ResourceOrderNum = res.ResourceOrderNum
	extra.ExternalStatus = ExtPending
	extraJSON, _ := json.Marshal(extra)
	updates := map[string]any{
		"status":     publish.StatusRunning,
		"extra":      extraJSON,
		"updated_at": time.Now(),
	}
	tx := s.db.Model(&publish.Record{}).
		Where("id = ? AND status NOT IN (?, ?)", rec.ID, publish.StatusSuccess, publish.StatusFailed).
		Updates(updates)
	if tx.Error != nil {
		return tx.Error
	}
	if tx.RowsAffected == 0 {
		// 竞态兜底：若终态回调先于下单响应落库，绝不把已发布/已退稿覆盖回 running/ExtPending，
		// 仅保留库中最新终态并把缺失的外部订单号补回 extra（若尚未写入）。
		var latest publish.Record
		if err := s.db.First(&latest, rec.ID).Error; err == nil {
			*rec = latest
		}
		return nil
	}
	rec.Status = publish.StatusRunning
	rec.Extra = extraJSON
	return nil
}

// buildProp 根据文章 + 媒体类型自适配出 receive 的 prop 字段。
func buildProp(extra *OrderExtra, art *article.Article, contentHTML, sourceURL string) map[string]string {
	prop := map[string]string{
		"leixing":   "1",
		"miaoshu":   extra.Remark,
		"tuiguang":  "",
		"xuanchuan": "",
		"laiyuan":   "",
	}
	// 标题:友链=关键词,百科=词条名,品牌宝=营销宝,其它=文章标题。
	switch extra.ModelID {
	case ModelFriendLink, ModelBaike:
		prop["biaoti"] = extra.Keyword
	case ModelBrand:
		prop["biaoti"] = "营销宝"
	default:
		prop["biaoti"] = art.Title
	}
	// 正文:品牌宝可空;其它发文章正文。
	if extra.ModelID == ModelBrand {
		prop["neirong"] = ""
	} else {
		prop["neirong"] = contentHTML
	}
	// 类型专属。
	switch extra.ModelID {
	case ModelBaike:
		prop["laiyuan"] = extra.BaikeSiteURL
		prop["xinwenlianjie"] = extra.NewsLinks
		prop["yingyezhizhao"] = extra.BusinessLicense
		prop["qiyelogo"] = extra.CompanyLogo
	case ModelWeixin:
		prop["yuanwenlianjie"] = extra.WxOriginalURL
		cover := extra.WxCover
		if cover == "" {
			cover = art.CoverURL
		}
		prop["fengmian"] = cover
		// 微信也可带来源链接(转载链接),用预览页兜底。
		if extra.WxOriginalURL == "" {
			prop["laiyuan"] = sourceURL
		}
	}
	return prop
}

// markExternalFailed 把 record 标 failed + 退款冲销。
func (s *Service) markExternalFailed(rec *publish.Record, code string, err error) {
	msg := truncate(err.Error(), 500)
	updates := map[string]any{
		"status":        publish.StatusFailed,
		"error_code":    code,
		"error_message": msg,
		"updated_at":    time.Now(),
	}
	tx := s.db.Model(&publish.Record{}).
		Where("id = ? AND status NOT IN (?, ?)", rec.ID, publish.StatusSuccess, publish.StatusFailed).
		Updates(updates)
	if tx.Error != nil {
		s.log.Warn("media-square: persist external-failed status failed",
			zap.Int64("record_id", rec.ID), zap.Error(tx.Error))
		return
	}
	if tx.RowsAffected == 0 {
		var latest publish.Record
		if err := s.db.First(&latest, rec.ID).Error; err == nil {
			*rec = latest
		}
		return
	}
	rec.Status = publish.StatusFailed
	rec.ErrorCode = code
	rec.ErrorMessage = msg
	if s.pricingSvc != nil {
		// 退款失败不再静默丢弃:pricing 侧已把失败落 outbox 重试(本地/中心两账本都兜),
		// 这里记 Error 留痕即可 —— 订单已是终态,reconciler 不会再扫它,日志是唯一现场线索。
		if rerr := s.pricingSvc.RefundByRef("media_order", rec.ID); rerr != nil {
			s.log.Error("media-square: refund after external failure errored (outbox retrying)",
				zap.Int64("record_id", rec.ID), zap.Error(rerr))
		}
	}
}

// isDefiniteRejection 仅当上游【明确业务拒单】(errorCode 非空的 *APIError)时为真——这类错误确定未受理,
// 可安全立即退款。传输级错误(http.Do 失败,非 *APIError)、HTTP 5xx(*APIError 但 Code 为空)、响应解析失败
// 均属"不确定(可能已受理)",返回 false → 走 markExternalUncertain 保扣待对账,杜绝先投后退误退款。
func isDefiniteRejection(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return strings.TrimSpace(apiErr.Code) != ""
	}
	return false
}

// markExternalUncertain 把"外投响应不确定(可能已受理)"的订单落入【待核对中间态】:保留扣费、绝不退款,
// status=Running + ExternalStatus=ExtPending(非终态、>=1000,会被 SyncStaleOrders 纳入 getOrderStatus 复核),
// 并清 LastSyncedAt 促其尽快复核。与 markExternalFailed 的关键区别:不调用 RefundByRef(防先投后退白退)。
func (s *Service) markExternalUncertain(rec *publish.Record, err error) {
	var extra OrderExtra
	if len(rec.Extra) > 0 {
		_ = json.Unmarshal(rec.Extra, &extra)
	}
	extra.ExternalStatus = ExtPending
	extra.ReconcileNote = "外投响应不确定(可能已受理),待对账复核: " + truncate(err.Error(), 200)
	extra.LastSyncedAt = ""
	extraJSON, _ := json.Marshal(extra)
	updates := map[string]any{
		"status":     publish.StatusRunning,
		"extra":      extraJSON,
		"updated_at": time.Now(),
	}
	tx := s.db.Model(&publish.Record{}).
		Where("id = ? AND status NOT IN (?, ?)", rec.ID, publish.StatusSuccess, publish.StatusFailed).
		Updates(updates)
	if tx.Error != nil {
		s.log.Warn("media-square: persist external-uncertain status failed",
			zap.Int64("record_id", rec.ID), zap.Error(tx.Error))
		return
	}
	if tx.RowsAffected == 0 {
		var latest publish.Record
		if err := s.db.First(&latest, rec.ID).Error; err == nil {
			*rec = latest
		}
		return
	}
	rec.Status = publish.StatusRunning
	rec.Extra = extraJSON
	s.log.Warn("media-square: 外投响应不确定,保留扣费待对账(防先投后退误退款)",
		zap.Int64("record_id", rec.ID), zap.Error(err))
}

// ─── 列表与状态同步 ─────────────────────────────────────────

// ListOrdersOpts 通用查询参数。
type ListOrdersOpts struct {
	TenantID       int64
	ProviderID     int64
	AgentTenantID  int64 // >0 时只列该代理名下企业(parent_agent_id=agent)的订单,用于代理审核/超管代审
	DirectOnly     bool  // true 时只列超管直属客户(parent_agent_id=0)的订单
	ArticleID      int64
	ModelID        int
	Status         string
	ReviewStatus   string
	ExternalStatus int    // 0 不过滤;否则按 extra.external_status 过滤
	Keyword        string // 企业名称模糊搜(name/display_name LIKE),仅超管审核用
	Page           int
	PageSize       int
}

// ErrInvalidPublishedOrderSelection 表示导出选择为空,或至少一条记录不存在、越权、非媒体广场、非已发布。
// 对外统一返回模糊错误,避免通过导出接口探测其它租户记录。
var ErrInvalidPublishedOrderSelection = errors.New("所选记录包含无效或非已发布的媒体订单")

// ListOrders 通用查询(portal/admin 共用;admin 传 TenantID=0 看全部)。
func (s *Service) ListOrders(opts ListOrdersOpts) ([]publish.Record, int64, error) {
	q := s.db.Model(&publish.Record{}).Where("platform_code = ?", PlatformCode)
	if opts.TenantID > 0 {
		q = q.Where("tenant_id = ?", opts.TenantID)
	}
	if opts.ProviderID > 0 {
		q = q.Where("JSON_EXTRACT(extra, '$.provider_id') = ?", opts.ProviderID)
	}
	if opts.AgentTenantID > 0 {
		sub := s.db.Table("organizations").Select("id").
			Where("parent_agent_id = ? AND org_type = ? AND deleted_at IS NULL", opts.AgentTenantID, "enterprise")
		q = q.Where("tenant_id IN (?)", sub)
	} else if opts.DirectOnly {
		sub := s.db.Table("organizations").Select("id").
			Where("parent_agent_id = 0 AND org_type = ? AND deleted_at IS NULL", "enterprise")
		q = q.Where("tenant_id IN (?)", sub)
	}
	if opts.ArticleID > 0 {
		q = q.Where("article_id = ?", opts.ArticleID)
	}
	if opts.Status != "" {
		q = q.Where("status = ?", opts.Status)
	}
	if opts.ReviewStatus != "" {
		q = q.Where("review_status = ?", opts.ReviewStatus)
	}
	if opts.ModelID > 0 {
		q = q.Where("JSON_EXTRACT(extra, '$.model_id') = ?", opts.ModelID)
	}
	if opts.ExternalStatus > 0 {
		q = q.Where("JSON_EXTRACT(extra, '$.external_status') = ?", opts.ExternalStatus)
	}
	if kw := strings.TrimSpace(opts.Keyword); kw != "" {
		like := "%" + kw + "%"
		sub := s.db.Table("organizations").Select("id").
			Where("(name LIKE ? OR display_name LIKE ?) AND deleted_at IS NULL", like, like)
		q = q.Where("tenant_id IN (?)", sub)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 || opts.PageSize > 200 {
		opts.PageSize = 20
	}
	var rows []publish.Record
	err := q.Order("id DESC").Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}

// PublishedOrdersByIDs 严格读取企业勾选的已发布媒体订单,供 Excel 导出。
// 所有 ID 必须同时满足租户、媒体广场、本地成功、上游已发布;否则整批拒绝,不静默漏导。
func (s *Service) PublishedOrdersByIDs(tenantID int64, ids []int64) ([]publish.Record, error) {
	for _, id := range ids {
		if id <= 0 {
			return nil, ErrInvalidPublishedOrderSelection
		}
	}
	unique := uniquePositiveIDs(ids)
	if tenantID <= 0 || len(unique) == 0 {
		return nil, ErrInvalidPublishedOrderSelection
	}
	var rows []publish.Record
	err := s.db.Where(
		"tenant_id = ? AND platform_code = ? AND status = ? AND id IN ? AND JSON_EXTRACT(extra, '$.external_status') = ?",
		tenantID, PlatformCode, publish.StatusSuccess, unique, ExtPublished,
	).Order("published_at DESC, id DESC").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	if len(rows) != len(unique) {
		return nil, ErrInvalidPublishedOrderSelection
	}
	return rows, nil
}

func uniquePositiveIDs(ids []int64) []int64 {
	out := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// ListOrdersByArticles 取若干文章的全部媒体广场投放订单(强租户隔离,不分页)。
// 供批量自动发布明细一次性聚合每篇文章投到哪些媒体;article_ids 为空返回空。
func (s *Service) ListOrdersByArticles(tenantID int64, articleIDs []int64) ([]publish.Record, error) {
	if tenantID <= 0 || len(articleIDs) == 0 {
		return nil, nil
	}
	var rows []publish.Record
	err := s.db.Where("platform_code = ? AND tenant_id = ? AND article_id IN ?", PlatformCode, tenantID, articleIDs).
		Order("id DESC").Find(&rows).Error
	return rows, err
}

// SyncStaleOrders 对一批 record 做批量懒同步:逐条 getOrderStatus 写回。
//
// 凭证缺失静默跳过;单条失败仅 log;受 ctx 超时整体保护。
func (s *Service) SyncStaleOrders(ctx context.Context, records []publish.Record, skipFresh time.Duration) {
	if len(records) == 0 {
		return
	}
	now := time.Now()
	for i := range records {
		select {
		case <-ctx.Done():
			return
		default:
		}
		rec := records[i]
		var extra OrderExtra
		if len(rec.Extra) > 0 {
			_ = json.Unmarshal(rec.Extra, &extra)
		}
		// 遗留(旧供应商)订单:无 model_id,或携带旧编码(<1000)的 external_status,
		// 从源头跳过,绝不打上游(不依赖 GetOrderStatus 入参校验兜底)。
		if extra.ModelID == 0 || (extra.ExternalStatus != 0 && extra.ExternalStatus < 1000) {
			continue
		}
		if extra.ResourceOrderID == "" && extra.ResourceOrderNum == "" && extra.ExternalStatus == 0 {
			continue // 还没发到上游
		}
		if extra.ExternalStatus != 0 && isExternalTerminal(extra.ExternalStatus) {
			continue
		}
		if skipFresh > 0 && extra.LastSyncedAt != "" {
			if t, perr := time.Parse(time.RFC3339, extra.LastSyncedAt); perr == nil && now.Sub(t) < skipFresh {
				continue
			}
		}
		st, qerr := s.orderStatusForProvider(ctx, extra.ProviderID, extra.ModelID, rec.ID, upstreamOrderID(&extra))
		if qerr != nil {
			s.log.Debug("media-square: lazy sync status failed",
				zap.Int64("record_id", rec.ID), zap.Error(qerr))
			continue
		}
		if perr := s.applyExternalStatus(rec.ID, st); perr != nil {
			s.log.Debug("media-square: apply status failed",
				zap.Int64("record_id", rec.ID), zap.Error(perr))
			continue
		}
		var fresh publish.Record
		if rerr := s.db.First(&fresh, rec.ID).Error; rerr == nil {
			records[i] = fresh
		}
	}
}

// 后台对账参数。
const (
	// reconcileInterval 后台对账周期。媒体广场订单的状态主通道是上游回调(notify.go),本 loop 是
	// 「回调丢失/外投响应不确定/扣费后崩溃孤儿单」的最终兜底,低频即可。
	reconcileInterval = 10 * time.Minute
	// reconcileFirstDelay 启动后首次对账延迟(让进程先就绪)。
	reconcileFirstDelay = 2 * time.Minute
	// reconcileStaleAfter 只对账 updated_at 早于此时长的订单:给正常的 dispatchExternal/回调流程留足时间,
	// 绝不打扰刚下单还在外发途中的订单(避免把「在途」误当「孤儿」去打上游)。
	reconcileStaleAfter = 15 * time.Minute
	// reconcileBatchSize 单轮最多对账多少条,防一次性打爆上游。
	reconcileBatchSize = 100
)

// Start 启动媒体广场后台对账 loop(消费"不确定/孤儿/在途未终态"订单,主动 getOrderStatus 收敛)。
// 中心与节点都启用(节点经 central 代理查状态);凭证缺失时单轮内部静默跳过。
func (s *Service) Start() {
	if s.cancel != nil {
		return // 已启动
	}
	s.rootCtx, s.cancel = context.WithCancel(context.Background())
	go s.reconcileLoop()
	s.log.Info("media-square reconcile loop started")
}

// Shutdown 取消后台对账 loop(随 app 关停)。
func (s *Service) Shutdown() {
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *Service) reconcileLoop() {
	t := time.NewTimer(reconcileFirstDelay)
	defer t.Stop()
	for {
		select {
		case <-s.rootCtx.Done():
			return
		case <-t.C:
			s.safeReconcileTick()
			t.Reset(reconcileInterval)
		}
	}
}

// safeReconcileTick 单轮对账的 panic 隔离:常驻 loop 不经过 HTTP Recovery 中间件,
// 任一订单处理 panic 会掀翻整个多租户进程。按 tick recover,坏单据只毁当轮,下轮照常。
func (s *Service) safeReconcileTick() {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("media-square reconcile tick panicked (recovered)", zap.Any("panic", r))
		}
	}()
	s.ReconcileStaleOrders(s.rootCtx)
	s.sweepUnpublishedSuccess()
}

// sweepUnpublishedSuccess 修媒体广场死角(对齐 selfmedia.sweepUnpublishedSuccess):applyExternalStatus 把订单
// 翻 success/ExtPublished 后调 MarkPublished 因瞬时 DB 故障失败(仅 Warn 不阻断),而 ReconcileStaleOrders 只捞
// status=running 且对已终态直接跳过 → 文章已发(订单 success)却 article.status 恒停在 approved、徽标显「未发布」
// 且无自愈。随对账同周期低频跑,单轮限量;MarkPublished 自带 WHERE status=approved 幂等,重跑安全。
func (s *Service) sweepUnpublishedSuccess() {
	if s.articleSvc == nil {
		return
	}
	type row struct {
		TenantID  int64
		ArticleID int64
	}
	var rows []row
	if err := s.db.Table("publish_records").
		Joins("JOIN articles ON articles.id = publish_records.article_id AND articles.deleted_at IS NULL").
		Where("publish_records.platform_code = ? AND publish_records.status = ? AND articles.status = ?",
			PlatformCode, publish.StatusSuccess, article.StatusApproved).
		Distinct("publish_records.tenant_id", "publish_records.article_id").
		Limit(100).
		Scan(&rows).Error; err != nil {
		s.log.Warn("media-square sweepUnpublishedSuccess 查询失败", zap.Error(err))
		return
	}
	for _, r := range rows {
		if err := s.articleSvc.MarkPublished(r.TenantID, r.ArticleID); err != nil {
			s.log.Warn("media-square sweepUnpublishedSuccess 补翻文章状态失败",
				zap.Int64("article", r.ArticleID), zap.Error(err))
		}
	}
	if len(rows) > 0 {
		s.log.Info("media-square 补翻「已成功发布但徽标未发布」的文章", zap.Int("count", len(rows)))
	}
}

// ReconcileStaleOrders 后台对账:扫一批「本地非终态(status=running)且 updated_at 已过期」的媒体广场订单,
// 逐条以 customer_order_id=rec.ID 调上游 getOrderStatus 收敛。覆盖三类长期卡单:
//   - 「外投响应不确定」(markExternalUncertain 落 ExtPending,保扣待对账)——确认已发布则保扣、确认退稿则退款;
//   - 「扣费后发稿前进程崩溃」的孤儿单(ExternalStatus=0、无上游单号)——上游确已受理则回写恢复;
//   - 上游回调丢失、停在 ExtPending/ExtArranged/退单申请/改稿中等在途态的订单。
//
// 之所以独立于 SyncStaleOrders(后者被门户列表懒触发、且对 ExternalStatus==0 的订单直接跳过以免打扰在途):
// 本 loop 用 reconcileStaleAfter 的时间闸门确保只碰「早该有结果却没有」的订单,故可安全地把 ExternalStatus==0
// 的孤儿单也纳入复核。getOrderStatus 用 rec.ID 查,不依赖上游单号,孤儿单也能查。查不到/出错的单本轮跳过,
// 下轮再试(上游确实从未受理的孤儿单需要一次人工/上游探针确认退款,留作残留项)。
func (s *Service) ReconcileStaleOrders(ctx context.Context) {
	cutoff := time.Now().Add(-reconcileStaleAfter)
	var recs []publish.Record
	if err := s.db.
		Where("platform_code = ? AND status = ? AND updated_at < ?", PlatformCode, publish.StatusRunning, cutoff).
		Order("updated_at ASC").Limit(reconcileBatchSize).Find(&recs).Error; err != nil {
		s.log.Warn("media-square reconcile: query stale orders failed", zap.Error(err))
		return
	}
	if len(recs) == 0 {
		return
	}
	reconciled := 0
	for i := range recs {
		select {
		case <-ctx.Done():
			return
		default:
		}
		rec := recs[i]
		var extra OrderExtra
		if len(rec.Extra) > 0 {
			_ = json.Unmarshal(rec.Extra, &extra)
		}
		// 遗留(旧供应商)订单:无 model_id 或携带旧编码(<1000)的 external_status,绝不打上游。
		if extra.ModelID == 0 || (extra.ExternalStatus != 0 && extra.ExternalStatus < 1000) {
			continue
		}
		if isExternalTerminal(extra.ExternalStatus) {
			continue // 已终态,无需对账
		}
		st, qerr := s.orderStatusForProvider(ctx, extra.ProviderID, extra.ModelID, rec.ID, upstreamOrderID(&extra))
		if qerr != nil {
			s.log.Debug("media-square reconcile: query status failed",
				zap.Int64("record_id", rec.ID), zap.Error(qerr))
			continue
		}
		if perr := s.applyExternalStatus(rec.ID, st); perr != nil {
			s.log.Debug("media-square reconcile: apply status failed",
				zap.Int64("record_id", rec.ID), zap.Error(perr))
			continue
		}
		reconciled++
	}
	if reconciled > 0 {
		s.log.Info("media-square reconcile: synced stale orders",
			zap.Int("candidates", len(recs)), zap.Int("reconciled", reconciled))
	}
}

// RefreshOrder 单条主动同步(详情抽屉"刷新"按钮)。
func (s *Service) RefreshOrder(ctx context.Context, tenantID, recordID int64, requireTenant bool) (*publish.Record, error) {
	rec, extra, err := s.loadRecordForAction(tenantID, recordID, requireTenant, false)
	if err != nil {
		return nil, err
	}
	if extra.ResourceOrderID == "" && extra.ResourceOrderNum == "" && extra.ExternalStatus == 0 {
		return rec, nil // 尚未发到上游
	}
	st, err := s.orderStatusForProvider(ctx, extra.ProviderID, extra.ModelID, rec.ID, upstreamOrderID(extra))
	if err != nil {
		return nil, err
	}
	if perr := s.applyExternalStatus(rec.ID, st); perr != nil {
		return nil, perr
	}
	var fresh publish.Record
	if err := s.db.First(&fresh, recordID).Error; err != nil {
		return nil, err
	}
	return &fresh, nil
}

// applyExternalStatus 把 getOrderStatus 结果写回本地 publish_records。
//
// 回执处理【按记录行锁串行化】:对账循环与手动刷新可能同时拉到同一单的两份回执
// (甚至一"已发布"一"已退稿"),旧实现读-判-写不加锁,两边基于同一份旧 extra 各写各的,
// 单调守卫/守恒守卫形同虚设,可交错出「已发布但钱被退」。现在守卫与写回在锁内逐个生效,
// 终态间的真实迁移(先发后退)仍按到达顺序放行。副作用(翻文章状态/退款/推送)在提交后执行。
func (s *Service) applyExternalStatus(recordID int64, st *OrderStatusResult) error {
	return s.applyExternalStatusForProvider(0, recordID, st)
}

func (s *Service) applyExternalStatusForProvider(providerID, recordID int64, st *OrderStatusResult) error {
	if st == nil {
		return errors.New("空状态")
	}
	var rec publish.Record
	skipEffects := false
	txErr := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND platform_code = ?", recordID, PlatformCode).First(&rec).Error; err != nil {
			return err
		}
		var extra OrderExtra
		if len(rec.Extra) > 0 {
			_ = json.Unmarshal(rec.Extra, &extra)
		}
		matches, err := s.providerMatchesOrderSnapshot(context.Background(), providerID, extra.ProviderID)
		if err != nil {
			return err
		}
		if !matches {
			return errors.New("回调平台与订单平台不匹配")
		}
		// 终态单调守卫(防回调乱序/重放把已终态订单回退):上游回调天然无序且会重试。本单已是终态
		// (已发布/已退稿)而本次回执却是【非终态】(待安排/已安排/退单申请/改稿中)时,必是迟到/重复的旧回调,
		// 绝不能把它回退成 pending/running(否则徽标与计费倒挂,且被重新拉进对账复核循环空转)。只放行
		// 终态↔终态的真实迁移(先发后退/先退后发,下方 RefundByRef 幂等 + F1 published_after_refund 守卫兜底)。
		if extra.ExternalStatus != 0 && isExternalTerminal(extra.ExternalStatus) && !isExternalTerminal(st.Status) {
			s.log.Warn("media-square: 忽略迟到/乱序回调——已终态订单收到非终态回执,不回退状态",
				zap.Int64("record_id", rec.ID), zap.Int("local", extra.ExternalStatus), zap.Int("incoming", st.Status))
			skipEffects = true
			return nil
		}
		extra.ExternalStatus = st.Status
		// 已发布:detail=回链(前端以 <a href> 渲染,做协议白名单防伪协议注入);已退稿:detail=退稿原因(纯文本)。
		switch st.Status {
		case ExtPublished:
			if u := safeExternalURL(st.Detail); u != "" {
				extra.PublishedURL = u
			}
		case ExtRejected:
			if st.Detail != "" {
				extra.RejectReason = st.Detail
			}
		}
		extra.LastSyncedAt = time.Now().UTC().Format(time.RFC3339)

		// 守恒守卫(F1):上游回执"已发布",但本单已被退款(净扣费<=0,典型为退稿后迟到回执 / 历史先投后退误退)→
		// 绝不静默翻成 Success(否则投放对外生效却净零扣费=平台白发)。保留回链留痕 + 打 published_after_refund 标 +
		// 告警,维持当前(已退款)状态交人工对账补扣;不擅自自动补扣(0余额客户会扣不动,且属计费策略需人工确认)。
		if st.Status == ExtPublished && s.pricingSvc != nil {
			if active, herr := s.pricingSvc.HasActiveCharge("media_order", rec.ID); herr == nil && !active {
				extraJSON, _ := json.Marshal(extra)
				updates := map[string]any{
					"extra":         extraJSON,
					"error_code":    "published_after_refund",
					"error_message": "已退款订单收到上游'已发布'回执,需人工对账补扣后再计为成功",
					"updated_at":    time.Now(),
				}
				if extra.PublishedURL != "" {
					updates["published_url"] = extra.PublishedURL
				}
				if err := tx.Model(&publish.Record{}).Where("id = ?", rec.ID).Updates(updates).Error; err != nil {
					return err
				}
				s.log.Warn("media-square: 已退款订单上游回执已发布,需人工对账补扣(未翻成功)",
					zap.Int64("record_id", rec.ID))
				skipEffects = true
				return nil
			}
		}

		extraJSON, _ := json.Marshal(extra)

		updates := map[string]any{"extra": extraJSON, "updated_at": time.Now()}
		if local := mapExternalStatus(st.Status); local != "" {
			updates["status"] = local
		}
		if extra.PublishedURL != "" {
			updates["published_url"] = extra.PublishedURL
		}
		if st.Status == ExtPublished {
			now := time.Now()
			updates["published_at"] = &now
		}
		return tx.Model(&publish.Record{}).Where("id = ?", rec.ID).Updates(updates).Error
	})
	if txErr != nil {
		return txErr
	}
	if skipEffects {
		return nil
	}
	// 投放成功(上游已发布)→ 把文章翻 published(approved→published,幂等)。
	// 退款守卫分支(published_after_refund)已在上方提前 return,到不了这里,不会误标;
	// st.Status==ExtPublished 闸门确保 pending/arranged/rejected 等中间态不触发。
	// 失败仅告警不阻断回执处理(投放确已对外生效;文章状态滞后由 sweepUnpublishedSuccess 低频补翻兜底——ReconcileStaleOrders 只捞 status=running 且跳过已终态、覆盖不到「订单已 success 但 MarkPublished 失败」这一死角)。
	if st.Status == ExtPublished {
		if merr := s.articleSvc.MarkPublished(rec.TenantID, rec.ArticleID); merr != nil {
			s.log.Warn("media-square: 投放成功但文章状态翻 published 失败",
				zap.Int64("record_id", rec.ID), zap.Int64("article_id", rec.ArticleID), zap.Error(merr))
		}
	}
	// 已退稿 → 退款冲销(幂等;失败已由 pricing 落 outbox 重试,这里留痕)。
	if s.pricingSvc != nil && st.Status == ExtRejected {
		if rerr := s.pricingSvc.RefundByRef("media_order", rec.ID); rerr != nil {
			s.log.Error("media-square: 退稿退款失败(outbox 将重试)",
				zap.Int64("record_id", rec.ID), zap.Error(rerr))
		}
	}
	// 退稿后若该文章已无任何成功发布记录(媒体广场/自媒体),把文章 published→approved 收敛,
	// 避免「本条已失败退款、文章徽标却长期停留已发布」。仍有任一成功记录(别处仍发布生效)则不动,防误伤。
	if st.Status == ExtRejected {
		s.revertArticleIfNoSuccess(rec.TenantID, rec.ArticleID)
	}
	// 媒体广场订单进入终态(已发布/已退稿)→ 微信推送绑定关注者。best-effort 异步,不阻断回执处理。
	if s.wechat != nil && isExternalTerminal(st.Status) {
		statusText := "已发布"
		if st.Status == ExtRejected {
			statusText = "已退稿"
		}
		tid, aid := rec.TenantID, rec.ArticleID
		go func() {
			defer func() {
				if r := recover(); r != nil {
					s.log.Error("media-square status notify panic recovered", zap.Any("panic", r))
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			title := ""
			if art, e := s.articleSvc.Get(tid, aid); e == nil && art != nil {
				title = art.Title
			}
			s.wechat.NotifyMediaSquareStatus(ctx, tid, title, "媒体广场", statusText, "/articles")
		}()
	}
	return nil
}

// revertArticleIfNoSuccess 若该文章已无任何 status=success 的发布记录(跨媒体广场+自媒体所有 platform_code),
// 把文章 published→approved 收敛(幂等);仍有成功记录则不动,杜绝多资源/多通道下误回退别处真实发布的文章。
// 查询失败保守不回退(宁可徽标短暂滞后也绝不误改文章状态)。
func (s *Service) revertArticleIfNoSuccess(tenantID, articleID int64) {
	if s.articleSvc == nil {
		return
	}
	var n int64
	if err := s.db.Model(&publish.Record{}).
		Where("tenant_id = ? AND article_id = ? AND status = ?", tenantID, articleID, publish.StatusSuccess).
		Count(&n).Error; err != nil {
		return
	}
	if n > 0 {
		return
	}
	if err := s.articleSvc.RevertPublished(tenantID, articleID); err != nil {
		s.log.Warn("media-square: 退稿后收敛文章状态(published→approved)失败",
			zap.Int64("article_id", articleID), zap.Error(err))
	}
}

// mapExternalStatus 把上游状态码映射到本地 publish_records.status。
func mapExternalStatus(code int) string {
	switch code {
	case ExtPending:
		return publish.StatusPending
	case ExtArranged, ExtRefunding, ExtRewriting:
		return publish.StatusRunning
	case ExtPublished:
		return publish.StatusSuccess
	case ExtRejected:
		return publish.StatusFailed
	}
	return ""
}

// isExternalTerminal 终态:已发布 / 已退稿。
func isExternalTerminal(code int) bool {
	return code == ExtPublished || code == ExtRejected
}

// chooseUnitPrice 按媒体类型 + 价格类型选用底价(成本价)。
func chooseUnitPrice(r Resource, modelID, priceType int) float64 {
	switch modelID {
	case ModelWeixin:
		if priceType == PriceTypeSecond {
			return r.Price2
		}
		return r.Price
	case ModelWeibo:
		switch priceType {
		case PriceTypeTask:
			return r.Price3
		case PriceTypeSecond:
			return r.Price2
		}
		return r.Price
	}
	return r.Price
}

// OrderTenantID 取订单所属企业 tenant_id(供代理审核归属校验:再判 parent_agent_id==代理)。
func (s *Service) OrderTenantID(recordID int64) (int64, error) {
	var rec publish.Record
	if err := s.db.Select("tenant_id").
		Where("id = ? AND platform_code = ?", recordID, PlatformCode).First(&rec).Error; err != nil {
		return 0, err
	}
	return rec.TenantID, nil
}

// CountPendingByAgent 本代理名下企业的待审投放订单数(待办/通知用)。
func (s *Service) CountPendingByAgent(agentTenantID int64) (int64, error) {
	if agentTenantID <= 0 {
		return 0, nil
	}
	sub := s.db.Table("organizations").Select("id").
		Where("parent_agent_id = ? AND org_type = ?", agentTenantID, "enterprise")
	var n int64
	err := s.db.Model(&publish.Record{}).
		Where("platform_code = ? AND review_status = ? AND tenant_id IN (?)", PlatformCode, publish.ReviewPending, sub).
		Count(&n).Error
	return n, err
}

// ─── 审核 ─────────────────────────────────────────────────

// ApproveOrder 超管审核通过 → 真正发稿。
func (s *Service) ApproveOrder(ctx context.Context, reviewerID, recordID int64, note string) (*publish.Record, error) {
	if reviewerID <= 0 || recordID <= 0 {
		return nil, errors.New("reviewer_id / record_id required")
	}
	var rec publish.Record
	if err := s.db.Where("id = ? AND platform_code = ?", recordID, PlatformCode).First(&rec).Error; err != nil {
		return nil, err
	}
	if rec.ReviewStatus != publish.ReviewPending {
		return nil, fmt.Errorf("订单当前审核状态 %q,不可重复操作", rec.ReviewStatus)
	}
	// 纵深防御:已是失败终态(典型为节点「先建单后扣费」扣费失败遗留)的订单绝不可审核投放 ——
	// 审批链路 dispatchExternal 不含任何扣费,放行即「零扣费免费发稿」。挡在 ReviewStatus 门禁之外,
	// 兜住任何未来再次产生 {Status=Failed, ReviewStatus=Pending} 残骸的代码路径。
	if rec.Status == publish.StatusFailed {
		return nil, fmt.Errorf("订单已是失败终态(%s),不可审核投放;如需重试请让客户充值后在媒体广场重新发起", rec.ErrorCode)
	}
	// 纵深防御(零扣费免费发稿兜底):审批链路的 dispatchExternal 不含任何扣费,只有 Place 建单时扣费。
	// 节点「先建单后扣费」两步非事务,若进程在 Create 提交后、本地扣费事务提交前崩溃,会残留
	// {Status=Pending, ReviewStatus=Pending} 且【从未扣费】的孤儿单——它绕过上面的 Status=Failed 守卫,
	// 审核通过即免费对外发稿。故发稿前强校验本单确有未被退款冲销的有效扣费(HasActiveCharge),无则拒审。
	// 查询出错保守拒审(宁可挡住一次正常审核也绝不放行可能未扣费的发稿)。
	if s.pricingSvc != nil {
		active, herr := s.pricingSvc.HasActiveCharge("media_order", rec.ID)
		if herr != nil {
			return nil, fmt.Errorf("扣费状态校验失败,请稍后重试: %w", herr)
		}
		if !active {
			return nil, errors.New("订单未检测到有效扣费记录(可能为扣费中断遗留),不可审核投放;请让客户在媒体广场重新发起下单")
		}
	}
	var extra OrderExtra
	if len(rec.Extra) > 0 {
		_ = json.Unmarshal(rec.Extra, &extra)
	}
	if extra.ModelID == 0 || extra.ResourceID == 0 {
		return nil, errors.New("订单 extra 数据缺失,无法发稿")
	}
	art, err := s.articleSvc.Get(rec.TenantID, rec.ArticleID)
	if err != nil {
		return nil, fmt.Errorf("文章获取失败: %w", err)
	}
	now := time.Now()
	// 用数据库 CAS(WHERE review_status=ReviewPending)抢占审批权,取代「内存判 pending + 后写」的
	// TOCTOU:并发/重复点「通过」(代理双击、批量+单条并发、超管与代理同时审)时,只有一个请求能把
	// review_status 从 Pending 翻成 Approved 并继续 dispatchExternal;其余 RowsAffected==0 直接短路,
	// 避免同一稿件被 central.Receive 投放两次而扣费只在 Place 发生过一次(投两次只扣一次=少扣费)。
	res := s.db.Model(&publish.Record{}).Where("id = ? AND review_status = ?", rec.ID, publish.ReviewPending).Updates(map[string]any{
		"review_status": publish.ReviewApproved,
		"review_note":   note,
		"reviewed_by":   reviewerID,
		"reviewed_at":   now,
		"updated_at":    now,
	})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, errors.New("订单已被处理(可能已被其他审核人通过/拒绝),请刷新后确认")
	}
	rec.ReviewStatus = publish.ReviewApproved
	rec.ReviewNote = note
	if err := s.dispatchExternal(ctx, &rec, art, &extra); err != nil {
		return &rec, fmt.Errorf("发稿失败: %w", err)
	}
	if err := s.db.First(&rec, rec.ID).Error; err != nil {
		return nil, err
	}
	return &rec, nil
}

// RejectOrder 超管审核拒绝 → record 标 rejected + 退款。
func (s *Service) RejectOrder(reviewerID, recordID int64, note string) (*publish.Record, error) {
	if reviewerID <= 0 || recordID <= 0 {
		return nil, errors.New("reviewer_id / record_id required")
	}
	if strings.TrimSpace(note) == "" {
		return nil, errors.New("拒绝理由必填")
	}
	var rec publish.Record
	if err := s.db.Where("id = ? AND platform_code = ?", recordID, PlatformCode).First(&rec).Error; err != nil {
		return nil, err
	}
	if rec.ReviewStatus != publish.ReviewPending {
		return nil, fmt.Errorf("订单当前审核状态 %q,不可重复操作", rec.ReviewStatus)
	}
	now := time.Now()
	updates := map[string]any{
		"status":        publish.StatusFailed,
		"review_status": publish.ReviewRejected,
		"review_note":   note,
		"reviewed_by":   reviewerID,
		"reviewed_at":   now,
		"error_code":    "rejected",
		"updated_at":    now,
	}
	// 与 ApproveOrder 对称的 CAS:用 WHERE review_status=ReviewPending 抢占,RowsAffected==0 说明已被并发的
	// 通过/拒绝处理。否则「超管与代理同时审、一通过一拒绝」会形成 TOCTOU:Approve 已 CAS 成功并 dispatch(已扣费、
	// 稿件已发),Reject 仍无条件覆盖成 Rejected 并 RefundByRef 退掉那笔真实扣费 = 投放生效却净零扣费(违反不变量A/B)。
	// RefundByRef 必须只在本事务确实抢到(把 Pending 翻成 Rejected)后才执行。
	res := s.db.Model(&publish.Record{}).Where("id = ? AND review_status = ?", rec.ID, publish.ReviewPending).Updates(updates)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, errors.New("订单已被处理(可能已被其他审核人通过/拒绝),请刷新后确认")
	}
	if s.pricingSvc != nil {
		_ = s.pricingSvc.RefundByRef("media_order", rec.ID)
	}
	if err := s.db.First(&rec, rec.ID).Error; err != nil {
		return nil, err
	}
	return &rec, nil
}

// ─── 退稿 / 改稿 ─────────────────────────────────────────────

// RefundOrder 退稿申请(applyRefund)。
func (s *Service) RefundOrder(ctx context.Context, tenantID, recordID int64, reason string, requireTenant bool) error {
	if strings.TrimSpace(reason) == "" {
		return errors.New("退稿原因必填")
	}
	rec, extra, err := s.loadRecordForAction(tenantID, recordID, requireTenant, true)
	if err != nil {
		return err
	}
	if s.central != nil {
		return s.central.ApplyRefund(ctx, extra.ProviderID, extra.ModelID, rec.ID, reason) // 节点:经中心履约
	}
	cli, err := s.clientForProvider(extra.ProviderID)
	if err != nil {
		return err
	}
	return cli.ApplyRefund(ctx, extra.ModelID, rec.ID, reason)
}

// SendRewrite 企业发起/同意/拒绝改稿(getOrderRewrite + 落改稿留言)。
//
// rewriteType:0=发起改稿留言,1=同意,2=拒绝。
func (s *Service) SendRewrite(ctx context.Context, tenantID, recordID int64, message string, rewriteType int, requireTenant bool) error {
	rec, extra, err := s.loadRecordForAction(tenantID, recordID, requireTenant, true)
	if err != nil {
		return err
	}
	if rewriteType == 0 && strings.TrimSpace(message) == "" {
		return errors.New("改稿留言不能为空")
	}
	if s.central != nil {
		if err := s.central.Rewrite(ctx, extra.ProviderID, extra.ModelID, rec.ID, message, rewriteType); err != nil {
			return err
		}
	} else {
		cli, cerr := s.clientForProvider(extra.ProviderID)
		if cerr != nil {
			return cerr
		}
		if err := cli.Rewrite(ctx, extra.ModelID, rec.ID, message, rewriteType); err != nil {
			return err
		}
	}
	kind := RewriteKindMessage
	switch rewriteType {
	case 1:
		kind = RewriteKindAgree
	case 2:
		kind = RewriteKindReject
	}
	s.appendRewrite(rec.ID, rec.TenantID, RewriteOut, kind, message)
	// 更新线程状态。
	st := "requested"
	if rewriteType == 1 {
		st = "agreed"
	} else if rewriteType == 2 {
		st = "rejected"
	}
	s.updateRewriteStatus(rec.ID, st)
	return nil
}

// ListRewrite 改稿会话留言(企业/超管查看)。
func (s *Service) ListRewrite(tenantID, recordID int64, requireTenant bool) ([]RewriteMessage, error) {
	if _, _, err := s.loadRecordForAction(tenantID, recordID, requireTenant, false); err != nil {
		return nil, err
	}
	var msgs []RewriteMessage
	err := s.db.Where("record_id = ?", recordID).Order("id ASC").Find(&msgs).Error
	return msgs, err
}

// appendRewrite 落一条改稿留言。失败仅 log。
func (s *Service) appendRewrite(recordID, tenantID int64, direction, kind, content string) {
	if content == "" {
		content = " "
	}
	m := &RewriteMessage{
		RecordID:  recordID,
		TenantID:  tenantID,
		Direction: direction,
		Kind:      kind,
		Content:   content,
		CreatedAt: time.Now(),
	}
	if err := s.db.Create(m).Error; err != nil {
		s.log.Warn("media-square: append rewrite message failed",
			zap.Int64("record_id", recordID), zap.Error(err))
	}
}

// updateRewriteStatus 更新 extra.rewrite_status。
func (s *Service) updateRewriteStatus(recordID int64, status string) {
	var rec publish.Record
	if err := s.db.First(&rec, recordID).Error; err != nil {
		return
	}
	var extra OrderExtra
	if len(rec.Extra) > 0 {
		_ = json.Unmarshal(rec.Extra, &extra)
	}
	extra.RewriteStatus = status
	extraJSON, _ := json.Marshal(extra)
	_ = s.db.Model(&publish.Record{}).Where("id = ?", recordID).Update("extra", extraJSON).Error
}

// loadRecordForAction 通用读取 + 校验。
//
// requireTenant=true 校验归属(portal 防越权);requireDispatched=true 校验已发到上游。
func (s *Service) loadRecordForAction(tenantID, recordID int64, requireTenant, requireDispatched bool) (*publish.Record, *OrderExtra, error) {
	if recordID <= 0 {
		return nil, nil, errors.New("record_id required")
	}
	var rec publish.Record
	if err := s.db.Where("id = ? AND platform_code = ?", recordID, PlatformCode).First(&rec).Error; err != nil {
		return nil, nil, err
	}
	if requireTenant && rec.TenantID != tenantID {
		return nil, nil, errors.New("订单不属于当前企业")
	}
	var extra OrderExtra
	if len(rec.Extra) > 0 {
		_ = json.Unmarshal(rec.Extra, &extra)
	}
	if requireDispatched {
		if rec.ReviewStatus != publish.ReviewApproved && rec.ReviewStatus != publish.ReviewAutoApproved {
			return nil, nil, errors.New("订单尚未通过审核,无法操作")
		}
		if extra.ResourceOrderID == "" && extra.ResourceOrderNum == "" && extra.ExternalStatus == 0 {
			return nil, nil, errors.New("订单尚未生成上游订单号,请稍后重试")
		}
	}
	return &rec, &extra, nil
}
