// tenant.go 持有 super_admin 端的组织 CRUD handlers,以及企业认证审核。
package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/branding"
	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
)

type TenantHandler struct {
	Svc      *tenant.Service
	ProxySvc *proxy.Service // 可 nil:Delete/SetStatus 时如果非 nil 会顺带释放该企业占用的代理 IP
	Log      *zap.Logger    // 可 nil:释放代理失败时记 warn,不影响主流程
	Pricing  *pricing.Service
	Wallet   *wallet.Service
	Credit   *credit.Service
	// Branding 可 nil:构造看板分享链接时解析归属代理的白标域名(白标优先)。
	Branding *branding.Service
	// SiteBaseURL 平台对外 base URL(cfg.Site.URL),构造看板公开分享链接的默认 host。
	SiteBaseURL string
	// NodeAgentID 可 nil:仅 node 模式注入,返回本节点所属代理 id。
	// 节点上新建企业据此把 parent_agent_id 锚到该代理(否则被当超管直客,加价档/分账皆错)。
	NodeAgentID func() int64
	// Fab 「看板真假参半」授权门禁:GetDashboard 回传 fabrication_allowed;node 模式设 ratio>0 未授权则拒。
	Fab DashboardFabGate
	// Metric 可 nil:GetDashboardTransparency 用它算「真假对照」后台透明视图(诉求2)。
	Metric *metric.Service
	// NodeMode 编译期固化的独立节点形态。节点 admin 的"超管"实为节点代理本人,
	// 部分超管特权(如为客户开自媒体)须受中心逐代理能力位约束,据此分流。
	NodeMode bool
	// NodeSelfmediaAllowed 仅 node 模式注入:中心是否授权本节点代理「自媒体发文」能力
	// (selfmedia_agent_enabled,经 fed.Account 周期下发缓存;连不上中心 fail-closed false)。
	NodeSelfmediaAllowed func() bool
	// NodeCustomSiteAllowed 仅 node 模式注入:中心是否授权本节点代理「自定义站点」能力(迁移0169,同上口径)。
	NodeCustomSiteAllowed func() bool
	// RechargeGate 可空:代理/节点级「名下客户自助充值入口」总闸(同 payment.SetRechargeGate 注入的同一闭包)。
	// PortalSelf 据此把下发给门户的 recharge_enabled 算成「有效值」(企业自身开关 ∧ 总闸),
	// 使门户充值入口显示与后端下单门禁一致;返回 false=该客户当前不可自助充值。
	RechargeGate func(tenantID int64) bool
	// CreditExchangeGate 可空:代理/节点级「名下客户余额兑换算力入口」总闸(同 credit/pricing.SetExchangeGate 注入的同一闭包,迁移0151)。
	// PortalSelf 据此把下发给门户的 credit_exchange_enabled 算成「有效值」(企业自身开关 ∧ 总闸),
	// 使门户整块兑换 UI 的显隐与后端兑换门禁一致;返回 false=该客户当前不可自助兑换。
	CreditExchangeGate func(tenantID int64) bool
}

// selfmediaToggleAllowed 当前管理端能否为企业开/关「自媒体发文」:
// 中心=真超管恒可;节点=代理本人,须中心授权能力位(未注入/未授权一律否,fail-closed)。
func (h *TenantHandler) selfmediaToggleAllowed() bool {
	if !h.NodeMode {
		return true
	}
	return h.NodeSelfmediaAllowed != nil && h.NodeSelfmediaAllowed()
}

// customSiteToggleAllowed 当前管理端能否为企业开/关「自定义站点」(迁移0169,口径同上)。
func (h *TenantHandler) customSiteToggleAllowed() bool {
	if !h.NodeMode {
		return true
	}
	return h.NodeCustomSiteAllowed != nil && h.NodeCustomSiteAllowed()
}

// releaseProxyOnLifecycleChange 在企业被删除/暂停时同步释放代理绑定。
// 仅在 ProxySvc 非 nil 时生效;失败只 warn,不阻塞 handler 主流程。
func (h *TenantHandler) releaseProxyOnLifecycleChange(tenantID int64, reason string) {
	if h.ProxySvc == nil || tenantID <= 0 {
		return
	}
	n, err := h.ProxySvc.ReleaseTenantAssignments(tenantID)
	if err != nil {
		if h.Log != nil {
			h.Log.Warn("release tenant proxy assignments failed",
				zap.Int64("tenant_id", tenantID),
				zap.String("reason", reason),
				zap.Error(err))
		}
		return
	}
	if n > 0 && h.Log != nil {
		h.Log.Info("released tenant proxy assignments",
			zap.Int64("tenant_id", tenantID),
			zap.String("reason", reason),
			zap.Int64("count", n))
	}
}

// List GET /api/v1/admin/orgs。
func (h *TenantHandler) List(c *gin.Context) {
	// 企业管理仅列企业组织;代理(org_type='agent')有专属的 ListAgents 接口,
	// 不应混进企业列表。默认按 enterprise 过滤,允许显式传 org_type 覆盖。
	orgType := c.Query("org_type")
	if orgType == "" {
		orgType = "enterprise"
	}
	opts := tenant.ListOpts{
		OrgType:  orgType,
		Keyword:  c.Query("keyword"),
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 20),
	}
	if s := c.Query("status"); s != "" {
		v, err := strconv.Atoi(s)
		if err == nil {
			v8 := int8(v)
			opts.Status = &v8
		}
	}
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 补"所属代理"显示名:归属某代理(parent_agent_id>0)的企业,列表里要能看出归属;
	// 直属超管(parent_agent_id=0)保持空。批量解析,避免逐行 N+1。
	ids := make([]int64, 0, len(rows))
	for i := range rows {
		if rows[i].ParentAgentID > 0 {
			ids = append(ids, rows[i].ID)
		}
	}
	if len(ids) > 0 {
		if owners, err := h.Svc.AgentOwnersByTenants(ids); err == nil {
			for i := range rows {
				if o, ok := owners[rows[i].ID]; ok {
					rows[i].AgentName = o.AgentName
				}
			}
		} else if h.Log != nil {
			h.Log.Warn("list orgs: resolve agent owners failed (continuing)", zap.Error(err))
		}
	}
	enrichOrgWalletInfo(rows, h.Wallet) // R4:逐行填余额 + 最近自助充值(超管/节点企业列表)
	// selfmedia_allowed / custom_site_allowed:当前管理端能否操作对应开关(中心恒 true;节点看中心授权能力位),
	// 前端据此显隐企业设置抽屉里的开关(后端 SetSelfmedia / SetCustomSite 另有独立 403 兜底)。
	c.JSON(http.StatusOK, gin.H{
		"items": rows, "total": total, "page": opts.Page, "page_size": opts.PageSize,
		"selfmedia_allowed":   h.selfmediaToggleAllowed(),
		"custom_site_allowed": h.customSiteToggleAllowed(),
	})
}

// applyWelcomeGift 给新建企业发迎新礼,按部署形态选来源(best-effort:任何失败不阻断建号)。
// 供超管建企业(TenantHandler.Create)与自助注册(SignupHandler.Signup)共用,口径统一:
//   - 节点模式(该节点代理):代理开启「新客自费赠送」→ 从代理中心预扣池扣给客户(复用 NodeGrantToCustomer);
//     未开启 → 不发(节点【绝不】本地铸平台免费币——那会凭空增发、不被预扣池背书、客户也花不动);
//     读设置失败 → 不发 + warn(同样不本地铸币)。
//   - 中心模式:平台全局免费赠送(GrantSignupGift,平台出钱)。
//
// 注:中心代理(agent-web)自费赠送是从代理自己 credit 直扣,逻辑在 agent.go CreateCustomer,不走此助手。
// 结果写入 org 的非持久字段 SignupGiftGranted/SignupGiftWarning,供建号响应回显。
func applyWelcomeGift(org *tenant.Organization, operatorID int64, cr *credit.Service, pr *pricing.Service, nodeAgentID func() int64, log *zap.Logger) {
	onNode := nodeAgentID != nil && nodeAgentID() > 0 && pr != nil && pr.IsNodeMode()
	if onNode {
		enabled, giftCredits, err := pr.NodeSignupGiftSetting()
		if err != nil {
			if log != nil {
				log.Warn("welcome gift: 节点读自费赠送设置失败,跳过(不本地铸平台币)",
					zap.Int64("tenant_id", org.ID), zap.Error(err))
			}
			return
		}
		if !enabled || giftCredits <= 0 {
			return // 节点代理未开自费赠送:不发(节点无平台免费币)
		}
		idem := fmt.Sprintf("signup_gift:%d", org.ID)
		if e := pr.NodeGrantToCustomer(org.ID, 0, giftCredits, operatorID, idem); e != nil {
			org.SignupGiftWarning = "新客赠送未生效:代理算力不足或赠送失败,请在「代理钱包」充值后核对"
			if log != nil {
				log.Warn("welcome gift: 节点自费赠送失败", zap.Int64("tenant_id", org.ID), zap.Error(e))
			}
			return
		}
		org.SignupGiftGranted = giftCredits
		return
	}
	if cr != nil {
		if granted, err := cr.GrantSignupGift(org.ID, operatorID); err != nil {
			if log != nil {
				log.Warn("welcome gift: 平台赠送失败", zap.Int64("tenant_id", org.ID), zap.Error(err))
			}
		} else {
			org.SignupGiftGranted = granted
		}
	}
}

// Create POST /api/v1/admin/orgs。
//
// 这是「企业管理」专属的建企业端点,强制 org_type=enterprise / parent_agent_id=0:
// 建代理必须走 /api/v1/admin/agents(AgentAdminHandler.CreateAgent,会配套 agent_admin
// 账号与差价),不允许经此端点用请求体里的 org_type/parent_agent_id 造出代理或挂靠组织。
func (h *TenantHandler) Create(c *gin.Context) {
	var o tenant.Organization
	if err := c.ShouldBindJSON(&o); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.normalizeCreatedOrganization(&o)
	if err := h.Svc.Create(&o); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 新企业迎新礼:节点=代理自费(预扣池 saga,未开则不发);中心=平台赠送。统一口径见 applyWelcomeGift。
	applyWelcomeGift(&o, middleware.MustClaims(c).UserID, h.Credit, h.Pricing, h.NodeAgentID, h.Log)
	c.JSON(http.StatusOK, o)
}

func (h *TenantHandler) normalizeCreatedOrganization(o *tenant.Organization) {
	if o == nil {
		return
	}
	o.OrgType = "enterprise"
	o.ParentAgentID = 0
	// 认证状态收口:新建企业一律 unverified,只能走认证审核(SubmitCertification→ReviewCertification)
	// 升级。否则请求体携带 {"cert_status":"verified"} 即可造出绕过审核的企业(节点运营者尤甚)。
	o.CertStatus = "unverified"
	// 独立节点不存在中心公共账号池。即使旧客户端或恶意请求体带入
	// metric_account_source=platform，也必须在入库前强制回 tenant。
	if h.NodeMode {
		o.MetricAccountSource = tenant.MetricAccountSourceTenant
	}
	// 节点模式:企业归属本节点所属代理(从中心 license 学得);否则会被当超管直客,加价/分账错。
	if h.NodeAgentID != nil {
		if aid := h.NodeAgentID(); aid > 0 {
			o.ParentAgentID = aid
		}
	}
}

// Get GET /api/v1/admin/orgs/:id。
func (h *TenantHandler) Get(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	o, err := h.Svc.Get(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, o)
}

// Update PUT /api/v1/admin/orgs/:id。
func (h *TenantHandler) Update(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var o tenant.Organization
	if err := c.ShouldBindJSON(&o); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	o.ID = id
	if err := h.Svc.Update(&o); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetStatus PATCH /api/v1/admin/orgs/:id/status。
func (h *TenantHandler) SetStatus(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Status int8 `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SetStatus(id, req.Status); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 暂停企业时主动释放其占用的代理 IP,避免长期挂在停用企业上。
	// 重新启用时按需 metric/Assign 流程会自动重新分配,无需在这里复活。
	if req.Status == 0 {
		h.releaseProxyOnLifecycleChange(id, "tenant_suspended")
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// requireEnterprise 解析 :id 并确认其为存在的 enterprise 组织;非企业(如代理)/不存在时
// 写 404 并返回 false。与 AgentAdminHandler.requireAgent 对称——企业专属的开关/服务期/认证
// 等操作必须先过此守卫,防止把只对企业有意义的动作施加到代理组织上。
//
// 注意:仅"企业专属功能"端点需要它;org 通用生命周期(详情/改名/启停/删除/钱包)由企业与
// 代理两端共用(代理管理页也调 /admin/orgs/:id),那些端点不挂此守卫。
func (h *TenantHandler) requireEnterprise(c *gin.Context) (*tenant.Organization, bool) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	o, err := h.Svc.Get(id)
	if err != nil || o == nil || o.OrgType != "enterprise" {
		c.JSON(http.StatusNotFound, gin.H{"error": "企业不存在"})
		return nil, false
	}
	return o, true
}

// SetStorefront PATCH /api/v1/admin/orgs/:id/storefront — 切换企业「立门面」功能开关。
//
// body: {"enabled": 0 | 1}
func (h *TenantHandler) SetStorefront(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Enabled != 0 && req.Enabled != 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Svc.SetStorefrontEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetMetric PATCH /api/v1/admin/orgs/:id/metric — 切换企业「AI 测评」开关。
//
// body: {"enabled": 0 | 1}
func (h *TenantHandler) SetMetric(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Enabled != 0 && req.Enabled != 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Svc.SetMetricEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetMetricAccountSource PATCH /api/v1/admin/orgs/:id/metric-account-source。
//
// body: {"source":"tenant"|"platform"}
// 路由只在中心形态注册；独立节点不持有中心公共账号池，不能切换到 platform。
func (h *TenantHandler) SetMetricAccountSource(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Source string `json:"source"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if _, err := tenant.NormalizeMetricAccountSource(req.Source); err != nil || strings.TrimSpace(req.Source) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "source must be tenant or platform"})
		return
	}
	if err := h.Svc.SetMetricAccountSource(o.ID, req.Source); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "企业不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "metric_account_source": strings.ToLower(strings.TrimSpace(req.Source))})
}

// SetImageGen PATCH /api/v1/admin/orgs/:id/image-gen — 切换企业「AI 生图」开关(默认关闭,迁移 0152)。
//
// body: {"enabled": 0 | 1}
func (h *TenantHandler) SetImageGen(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Enabled != 0 && req.Enabled != 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Svc.SetImageGenEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetLLMProvider PATCH /api/v1/admin/orgs/:id/llm-model — 超管为企业设置选用的 LLM 模型。
//
// body: {"provider_id": <id>};0=平台默认(按优先级自动)。不在此强校验 provider 合法性:
// 运行期所选模型被删/禁用会自动回落平台默认池(安全网),UI 只提供有效模型供选。
func (h *TenantHandler) SetLLMProvider(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		ProviderID int64 `json:"provider_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.ProviderID < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "provider_id 非法"})
		return
	}
	if err := h.Svc.SetLLMProvider(o.ID, req.ProviderID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "provider_id": req.ProviderID})
}

// SetSelfmedia PATCH /api/v1/admin/orgs/:id/selfmedia — 切换企业「自媒体发文」开关(超管对直属客户)。
//
// body: {"enabled": 0 | 1}
func (h *TenantHandler) SetSelfmedia(c *gin.Context) {
	// 节点形态:这里的"超管"就是节点代理本人,必须持有中心授予的「自媒体发文」能力位
	// (与中心代理端 SetCustomerSelfmedia 同语义双门禁),否则节点代理可绕过中心授权为客户开通。
	if !h.selfmediaToggleAllowed() {
		c.JSON(http.StatusForbidden, gin.H{"error": "贵代理未开通自媒体发文能力,请联系平台开通"})
		return
	}
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Svc.SetSelfmediaEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCustomSite PATCH /api/v1/admin/orgs/:id/custom-site — 切换企业「自定义站点」开关(超管对直属客户)。
//
// body: {"enabled": 0 | 1, "limit": 可选,站点数上限(>=0,0=不限;不传不改)}
func (h *TenantHandler) SetCustomSite(c *gin.Context) {
	// 节点形态:这里的"超管"就是节点代理本人,必须持有中心授予的「自定义站点」能力位
	// (与中心代理端 SetCustomerCustomSite 同语义双门禁),否则节点代理可绕过中心授权为客户开通。
	if !h.customSiteToggleAllowed() {
		c.JSON(http.StatusForbidden, gin.H{"error": "贵代理未开通自定义站点能力,请联系平台开通"})
		return
	}
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
		Limit   *int `json:"limit"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Svc.SetCustomSiteEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 顺手可调站点数上限(默认 10,上线可调;0=不限)。
	if req.Limit != nil {
		if *req.Limit < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "limit 不能为负"})
			return
		}
		if err := h.Svc.SetCustomSiteLimit(o.ID, *req.Limit); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *TenantHandler) writeFixedRouteError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, proxy.ErrAgentPoolDisabled), errors.Is(err, proxy.ErrAgentPoolEmpty):
		c.JSON(http.StatusForbidden, gin.H{"code": "online_publish_disabled", "error": err.Error()})
	case errors.Is(err, proxy.ErrProxyUnavailable):
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"code": "proxy_unavailable", "error": proxy.ErrProxyUnavailable.Error(),
		})
	case errors.Is(err, proxy.ErrProxyNotEligible):
		c.JSON(http.StatusConflict, gin.H{
			"code": "proxy_not_eligible", "error": err.Error(),
		})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
	}
}

// GetProxyRoute GET /api/v1/admin/orgs/:id/proxy-route — 查询企业固定出口配置。
func (h *TenantHandler) GetProxyRoute(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	if h.ProxySvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "代理服务未初始化"})
		return
	}
	route, err := h.ProxySvc.GetFixedRoute(o.ID)
	if err != nil {
		h.writeFixedRouteError(c, err)
		return
	}
	c.JSON(http.StatusOK, route)
}

// PutProxyRoute PUT /api/v1/admin/orgs/:id/proxy-route — 自动或手动配置固定出口。
func (h *TenantHandler) PutProxyRoute(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Enabled  *bool  `json:"enabled"`
		ProxyID  *int64 `json:"proxy_id"`
		Reassign bool   `json:"reassign"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Enabled == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled is required"})
		return
	}
	if req.ProxyID != nil && *req.ProxyID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "proxy_id must be greater than 0"})
		return
	}
	if h.ProxySvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "代理服务未初始化"})
		return
	}
	proxyID := int64(0)
	if req.ProxyID != nil {
		proxyID = *req.ProxyID
	}
	route, err := h.ProxySvc.ConfigureFixedRoute(o.ID, *req.Enabled, proxyID, req.Reassign)
	if err != nil {
		h.writeFixedRouteError(c, err)
		return
	}
	c.JSON(http.StatusOK, route)
}

// SetProxyDedicated PATCH /api/v1/admin/orgs/:id/proxy-dedicated — 旧客户端兼容入口。
// 开启时立即完成固定出口分配；失败时开关不会被写成已开启。
func (h *TenantHandler) SetProxyDedicated(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Dedicated int8 `json:"dedicated"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Dedicated != 0 && req.Dedicated != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "dedicated must be 0 or 1"})
		return
	}
	if h.ProxySvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "代理服务未初始化"})
		return
	}
	route, err := h.ProxySvc.ConfigureFixedRoute(o.ID, req.Dedicated == 1, 0, false)
	if err != nil {
		h.writeFixedRouteError(c, err)
		return
	}
	c.JSON(http.StatusOK, route)
}

// SetDashboard PATCH /api/v1/admin/orgs/:id/dashboard — 切换企业「AI 数据看板」开关。
//
// body: {"enabled": 0 | 1}。开启时确保生成分享 token,并回传 share_url 供超管复制分享。
func (h *TenantHandler) SetDashboard(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Enabled != 0 && req.Enabled != 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Svc.SetDashboardEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	shareURL := ""
	if req.Enabled == 1 {
		token, err := h.Svc.EnsureDashboardToken(o.ID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		shareURL = buildDashboardShareURL(h.SiteBaseURL, h.Branding, o, token)
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "enabled": req.Enabled, "share_url": shareURL})
}

// GetDashboard GET /api/v1/admin/orgs/:id/dashboard — 取企业看板开关/比例/分享链接(超管查看用)。
func (h *TenantHandler) GetDashboard(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	shareURL := ""
	if o.DashboardEnabled == 1 && o.DashboardShareToken != "" {
		shareURL = buildDashboardShareURL(h.SiteBaseURL, h.Branding, o, o.DashboardShareToken)
	}
	c.JSON(http.StatusOK, gin.H{
		"enabled":             o.DashboardEnabled,
		"fake_ratio":          o.DashboardFakeRatio,
		"share_url":           shareURL,
		"fabrication_allowed": h.Fab.Allowed(o), // 前端据此显隐真假参半滑块(node 未授权/中心未授权代理→隐藏)
	})
}

// SetDashboardRatio PATCH /api/v1/admin/orgs/:id/dashboard-ratio — 设置企业「AI 数据看板」真假数据百分比。
//
// body: {"ratio": 0..100}  0=全真实,100=全亮眼虚构。
func (h *TenantHandler) SetDashboardRatio(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Ratio int8 `json:"ratio"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Ratio < 0 || req.Ratio > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ratio must be between 0 and 100"})
		return
	}
	// node 模式:本端口由节点运营者(代理)使用,真假参半须经中心授权,未授权设 >0 直接拒。
	// 中心模式:本端口由超管使用,不拦(超管可预置;装配时门禁仍按归属代理授权决定是否生效)。
	if h.Fab.NodeMode && req.Ratio > 0 && !h.Fab.Allowed(o) {
		c.JSON(http.StatusForbidden, gin.H{"error": "「真假参半」功能未对本节点开放,请联系平台开通(当前仅可纯真实面板)"})
		return
	}
	if err := h.Svc.SetDashboardFakeRatio(o.ID, req.Ratio); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// GetDashboardTransparency GET /api/v1/admin/orgs/:id/dashboard-transparency
//
// 「AI 数据看板·真假参半」后台透明视图(诉求2,**仅运营可见,不对外**):按当前生效 ratio
// 算出逐指标 真实值 vs 展示值 + 各面板真假归类,让超管一眼看清这次对外报告里哪些是真的、
// 哪些被美化/虚构。绝不把这些标注下发到公开报告。
func (h *TenantHandler) GetDashboardTransparency(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	if h.Metric == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "看板服务未就绪"})
		return
	}
	data, err := h.Metric.BuildDashboardTransparency(c.Request.Context(), o.ID, h.Fab.EffectiveRatio(o))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "透明视图生成失败"})
		return
	}
	c.JSON(http.StatusOK, data)
}

// SetArticleReview PATCH /api/v1/admin/orgs/:id/article-review — 切换企业「文章发布(媒体广场投放)审核」开关。
//
// body: {"required": 0 | 1}
func (h *TenantHandler) SetArticleReview(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Required int8 `json:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Required != 0 && req.Required != 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "required must be 0 or 1"})
		return
	}
	if err := h.Svc.SetArticleReviewRequired(o.ID, req.Required); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetAutomationReview PATCH /api/v1/admin/orgs/:id/automation-review — 切换企业「自动任务审核」开关。
//
// body: {"required": 0 | 1}
func (h *TenantHandler) SetAutomationReview(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Required int8 `json:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Required != 0 && req.Required != 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "required must be 0 or 1"})
		return
	}
	if err := h.Svc.SetAutomationReviewRequired(o.ID, req.Required); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetRecharge PATCH /api/v1/admin/orgs/:id/recharge — 切换企业「充值下单」开关(R5)。
// body: {"enabled": 0 | 1}
func (h *TenantHandler) SetRecharge(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Svc.SetRechargeEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "enabled": req.Enabled})
}

// SetCreditExchange PATCH /api/v1/admin/orgs/:id/credit-exchange — 切换企业「余额兑换算力」开关(R5)。
// body: {"enabled": 0 | 1}
func (h *TenantHandler) SetCreditExchange(c *gin.Context) {
	o, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Svc.SetCreditExchangeEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "enabled": req.Enabled})
}

// parseExpiresAt 解析前端日期选择器传来的「绝对到期日」:支持完整 RFC3339,或纯日期(YYYY-MM-DD,
// 视为当日 23:59:59 本地时间 = 服务到当天结束)。返回 *time.Time(供 SetExpiresAt)。
// 同包内 tenant.go / agent.go 复用。
func parseExpiresAt(s string) (*time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("到期日期为空")
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return &t, nil
	}
	// 纯日期固定按北京时间当日 23:59:59 解释(服务到该日结束);用 Asia/Shanghai 而非 time.Local,
	// 避免宿主/容器 TZ=UTC 时把到期点算晚 8 小时(本项目有 UTC 宿主漂移先例)。
	if t, err := time.ParseInLocation("2006-01-02", s, beijingLoc()); err == nil {
		eod := t.Add(24*time.Hour - time.Second)
		return &eod, nil
	}
	return nil, errors.New("到期日期格式不正确(需 YYYY-MM-DD 或 RFC3339)")
}

// beijingLoc 北京时区;容器无 tzdata 时回落固定 +08:00。
func beijingLoc() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}

// Extend POST /api/v1/admin/orgs/:id/extend — 调整服务期 / 设永久 / 设绝对到期日 + 可选改套餐。
//
// body: {"amount": 3, "unit": "month", "plan": "pro", "permanent": false, "expires_at": "2026-12-31"}
//   - expires_at 非空    直接设为该「绝对到期日」(日期选择器,最便利),优先级最高,忽略 amount/permanent
//   - permanent=true     设为永久(service_expires_at=NULL),忽略 amount/unit
//   - amount             可正可负(正=续期/负=缩短),配合 unit(day/month/quarter/year)
//   - plan               可选,留空保持原值
//
// 优先级:expires_at > permanent > amount+unit(三选一,前端按 radio 只填其中一种)。
func (h *TenantHandler) Extend(c *gin.Context) {
	org, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Amount    int     `json:"amount"`
		Unit      string  `json:"unit"`
		Plan      string  `json:"plan"`
		Permanent bool    `json:"permanent"`
		ExpiresAt *string `json:"expires_at"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	switch {
	case req.ExpiresAt != nil && strings.TrimSpace(*req.ExpiresAt) != "":
		exp, perr := parseExpiresAt(*req.ExpiresAt)
		if perr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": perr.Error()})
			return
		}
		if err := h.Svc.SetExpiresAt(org.ID, exp, req.Plan); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	case req.Permanent:
		if err := h.Svc.SetPermanent(org.ID, req.Plan); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	default:
		if req.Amount == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请填写调整数量(负数表示缩短服务期)"})
			return
		}
		if err := h.Svc.Extend(org.ID, req.Amount, req.Unit, req.Plan); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	o, _ := h.Svc.Get(org.ID)
	c.JSON(http.StatusOK, o)
}

// ReviewCert POST /api/v1/admin/orgs/:id/cert/review — 超管审核企业认证。
//
// body: {"decision":"approved|rejected", "note":"原因"}
func (h *TenantHandler) ReviewCert(c *gin.Context) {
	org, ok := h.requireEnterprise(c)
	if !ok {
		return
	}
	var req struct {
		Decision string `json:"decision" binding:"required,oneof=approved rejected"`
		Note     string `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	cl := middleware.MustClaims(c)
	if err := h.Svc.ReviewCertification(org.ID, cl.UserID, req.Decision, req.Note); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	o, _ := h.Svc.Get(org.ID)
	c.JSON(http.StatusOK, o)
}

// PortalSelf GET /api/v1/portal/org/me — 企业端获取本企业资料。
func (h *TenantHandler) PortalSelf(c *gin.Context) {
	cl := middleware.MustClaims(c)
	o, err := h.Svc.Get(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	// 下发「有效充值开关」:企业自身开关 ∧ 归属代理/节点级总闸。门户据此显示/禁用充值入口,
	// 与后端 payment.CreateRecharge 门禁一致(避免显示可充却下单被 403)。总闸仅收紧不放宽。
	if o.RechargeEnabled == 1 && h.RechargeGate != nil && !h.RechargeGate(o.ID) {
		o.RechargeEnabled = 0
	}
	// 同理下发「有效兑换开关」:企业自身 credit_exchange_enabled ∧ 归属代理/节点级兑换总闸(迁移0151),
	// 门户据此整块隐藏兑换 UI,与 credit.BuyCredits / pricing.BuyCreditsNode 兑换门禁一致。总闸仅收紧不放宽。
	if o.CreditExchangeEnabled == 1 && h.CreditExchangeGate != nil && !h.CreditExchangeGate(o.ID) {
		o.CreditExchangeEnabled = 0
	}
	c.JSON(http.StatusOK, o)
}

// PortalUpdate PUT /api/v1/portal/org/me — 企业管理员更新本企业资料(不含状态/服务期/认证)。
func (h *TenantHandler) PortalUpdate(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if cl.Role != "org_admin" {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅企业管理员可编辑企业资料"})
		return
	}
	var req struct {
		DisplayName  string `json:"display_name"`
		LogoURL      string `json:"logo_url"`
		Industry     string `json:"industry"`
		Description  string `json:"description"`
		ContactEmail string `json:"contact_email"`
		ContactPhone string `json:"contact_phone"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	o, err := h.Svc.Get(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	o.DisplayName = req.DisplayName
	o.LogoURL = req.LogoURL
	o.Industry = req.Industry
	o.Description = req.Description
	o.ContactEmail = req.ContactEmail
	o.ContactPhone = req.ContactPhone
	if err := h.Svc.Update(o); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PortalSubmitCert POST /api/v1/portal/org/me/cert — 企业管理员提交认证材料。
//
// body 任意 JSON,会写入 cert_payload。
func (h *TenantHandler) PortalSubmitCert(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if cl.Role != "org_admin" {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅企业管理员可提交认证"})
		return
	}
	raw, err := c.GetRawData()
	if err != nil || len(raw) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提交认证材料"})
		return
	}
	// 校验是合法 JSON
	if !json.Valid(raw) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "认证材料格式不正确"})
		return
	}
	if err := h.Svc.SubmitCertification(cl.TenantID, raw); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	o, _ := h.Svc.Get(cl.TenantID)
	c.JSON(http.StatusOK, o)
}

// Delete DELETE /api/v1/admin/orgs/:id。
//
// 删除企业客户时,把客户尚存的「代理注资」余额/算力返还归属代理(parent_agent_id):中心模式整笔事务原子
// (返还失败则不删);节点模式经 fed 回中心预扣池退回代理(saga + 启动对账)。删代理 / 超管直客只软删不返还。
// 软删 RowsAffected==1 作幂等闸门,重复 DELETE 不重复返还。详见 pricing.ReclaimAndDeleteTenant。
// 注:此处不可下沉到 tenant.Service.Delete —— 后者还被「建号失败回滚」(agent.go createOrgWithAdmin)复用,绝不能退款。
func (h *TenantHandler) Delete(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	operatorID := middleware.MustClaims(c).UserID
	var err error
	if h.Pricing != nil {
		err = h.Pricing.ReclaimAndDeleteTenant(id, operatorID)
	} else {
		err = h.Svc.Delete(id) // Pricing 未注入(异常部署):回落裸软删,保证删除仍可用(不返还)
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 删除后释放代理绑定:即便 scheduler 的 30 分钟 sweep 兜底,这里主动释放可避免
	// 删除瞬间到下一次 sweep 期间被错误地复用绑定 IP。
	h.releaseProxyOnLifecycleChange(id, "tenant_deleted")
	if h.ProxySvc != nil {
		if err := h.ProxySvc.ReleaseAgentProxies(id); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "组织已删除，代理 IP 分配清理失败"})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// WalletInfo GET /api/v1/admin/orgs/:id/wallet  超管查看某租户余额/算力值。
func (h *TenantHandler) WalletInfo(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	bal, _ := h.Wallet.Get(id)
	cr, _ := h.Credit.Get(id)
	c.JSON(http.StatusOK, gin.H{"balance_cents": bal, "credits": cr})
}

// AdjustWallet POST /api/v1/admin/orgs/:id/wallet/adjust  body: {balance_cents, credits, memo}
// 超管手工调账:正数=增,负数=减(减时不足则失败)。
func (h *TenantHandler) AdjustWallet(c *gin.Context) {
	cl := middleware.MustClaims(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		BalanceCents int64  `json:"balance_cents"`
		Credits      int64  `json:"credits"`
		Memo         string `json:"memo"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Pricing.AdminAdjust(id, req.BalanceCents, req.Credits, cl.UserID, req.Memo); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	bal, _ := h.Wallet.Get(id)
	cr, _ := h.Credit.Get(id)
	c.JSON(http.StatusOK, gin.H{"ok": true, "balance_cents": bal, "credits": cr})
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}
