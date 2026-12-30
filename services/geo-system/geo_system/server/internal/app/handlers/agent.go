// agent.go 代理体系 handler:
//   - AgentHandler      代理端:管理自己名下的企业客户(建/查/审)
//   - AgentAdminHandler 超管端:创建/列出代理
package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/branding"
	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/user"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// orgWithAdminReq 创建"组织 + 管理员账号"的统一入参(代理建客户 / 超管建代理共用)。
// AdminPassword 可留空:留空时系统自动生成强随机初始密码,在创建响应的 generated_password 回显一次。
type orgWithAdminReq struct {
	Name          string `json:"name" binding:"required"`
	DisplayName   string `json:"display_name"`
	AdminEmail    string `json:"admin_email" binding:"required,email"`
	AdminPassword string `json:"admin_password" binding:"omitempty,min=6"`
}

// genPasswordIfBlank 决定实际使用的密码:入参非空原样返回;留空则生成 14 位强随机密码,
// 第二返回值为生成的明文(供创建响应回显一次),入参非空时为空串。
func genPasswordIfBlank(raw string) (use string, generated string, err error) {
	if raw = strings.TrimSpace(raw); raw != "" {
		return raw, "", nil
	}
	g, err := crypto.GenPassword(14)
	if err != nil {
		return "", "", err
	}
	return g, g, nil
}

type orgWithAdminInput struct {
	Name          string
	DisplayName   string
	OrgType       string
	ParentAgentID int64
	AdminEmail    string
	AdminPassword string
	AdminRole     jwt.Role
}

// createOrgWithAdmin 建组织 + 其管理员账号。建用户失败则回滚删除组织,避免孤儿组织。
func createOrgWithAdmin(tenants *tenant.Service, users *user.Service, in orgWithAdminInput) (*tenant.Organization, error) {
	org := &tenant.Organization{
		Name:          strings.TrimSpace(in.Name),
		DisplayName:   strings.TrimSpace(in.DisplayName),
		OrgType:       in.OrgType,
		ParentAgentID: in.ParentAgentID,
	}
	if org.DisplayName == "" {
		org.DisplayName = org.Name
	}
	pw, generated, err := genPasswordIfBlank(in.AdminPassword)
	if err != nil {
		return nil, err
	}
	if err := tenants.Create(org); err != nil {
		return nil, err
	}
	email := strings.TrimSpace(strings.ToLower(in.AdminEmail))
	if _, err := users.Create(user.CreateInput{
		TenantID:    org.ID,
		Username:    email,
		Email:       email,
		Password:    pw,
		Role:        in.AdminRole,
		DisplayName: org.DisplayName + " 管理员",
	}); err != nil {
		_ = tenants.Delete(org.ID) // 回滚组织
		return nil, err
	}
	org.GeneratedPassword = generated // 仅自动生成时非空,响应回显一次
	return org, nil
}

func parseID(s string) int64 {
	v, _ := strconv.ParseInt(s, 10, 64)
	return v
}

// ── 代理端 ────────────────────────────────────────────────────────────────

type AgentHandler struct {
	PromptCenter bool
	Tenants      *tenant.Service
	Users        *user.Service
	Wallet       *wallet.Service
	Credit       *credit.Service
	Pricing      *pricing.Service
	Knowledge    *knowledge.Service // 可空:为旗下企业重建知识库向量;nil 时该端点返回未配置
	// Branding 可 nil:构造看板分享链接时解析本代理的白标域名(白标优先)。
	Branding *branding.Service
	// SiteBaseURL 平台对外 base URL(cfg.Site.URL),构造看板公开分享链接的默认 host。
	SiteBaseURL string
	// Fab 「看板真假参半」授权门禁:本代理未获中心授权时,其客户看板只能纯真(设 ratio>0 拒、前端隐藏滑块)。
	Fab DashboardFabGate
	// Metric 可 nil:GetCustomerDashboardTransparency 用它算「真假对照」后台透明视图(诉求2)。
	Metric *metric.Service
}

// ListCustomers GET /api/v1/agent/customers 列出本代理名下企业客户。
// 支持 keyword / status(1=启用 0=停用) 筛选,与超管企业管理列表一致。
func (h *AgentHandler) ListCustomers(c *gin.Context) {
	cl := middleware.MustClaims(c)
	parent := cl.TenantID
	opts := tenant.ListOpts{
		OrgType:       "enterprise",
		ParentAgentID: &parent,
		Keyword:       c.Query("keyword"),
		Page:          atoiDefault(c.Query("page"), 1),
		PageSize:      atoiDefault(c.Query("page_size"), 20),
	}
	if s := c.Query("status"); s != "" {
		if v, err := strconv.Atoi(s); err == nil {
			v8 := int8(v)
			opts.Status = &v8
		}
	}
	rows, total, err := h.Tenants.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	enrichOrgWalletInfo(rows, h.Wallet) // R4:逐行填余额 + 最近自助充值
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// CreateCustomer POST /api/v1/agent/customers 新建企业客户(强制归属本代理)。
func (h *AgentHandler) CreateCustomer(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req orgWithAdminReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	org, err := createOrgWithAdmin(h.Tenants, h.Users, orgWithAdminInput{
		Name: req.Name, DisplayName: req.DisplayName,
		OrgType: "enterprise", ParentAgentID: cl.TenantID,
		AdminEmail: req.AdminEmail, AdminPassword: req.AdminPassword,
		AdminRole: jwt.RoleOrgAdmin,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 新企业迎新礼:代理「新客自费赠送」与平台全局赠送相互独立、二选一(代理自治,平台不补贴已自费的代理)——
	//   代理开启(enabled=1 且金额>0)→ 由【代理算力池】出这笔给客户,平台 5000 对该客户【不再发】;
	//   代理未开启                 → 平台全局免费赠送照发(平台出钱、不扣代理),与改造前一致。
	// 均 best-effort,赠送失败不阻断建客户。
	if h.Credit != nil {
		ag, gerr := h.Tenants.Get(cl.TenantID)
		switch {
		case gerr != nil || ag == nil:
			// 读不到代理配置:不擅自用平台兜底(可能是已开自费的代理,误兜底=平台替代理买单),跳过赠送+提示,客户照常创建。
			org.SignupGiftWarning = "新客赠送未处理:读取代理配置失败,请稍后在「新客赠送设置」核对或手动充值"
		case ag.AgentSignupGiftEnabled == 1 && ag.AgentSignupGiftCredits > 0:
			// 代理已自治:算力不足/失败时也不回退平台赠送(平台不为"已开自费赠送"的代理客户兜底),仅提示,客户照常创建。
			granted, e := h.Credit.GrantSignupGiftFromAgent(cl.TenantID, org.ID, ag.AgentSignupGiftCredits, cl.UserID)
			if e != nil {
				org.SignupGiftWarning = "新客赠送未生效:代理算力值不足或赠送失败,请充值后在「新客赠送设置」核对"
			} else {
				org.SignupGiftGranted = granted
			}
		default:
			granted, _ := h.Credit.GrantSignupGift(org.ID, cl.UserID)
			org.SignupGiftGranted = granted
		}
	}
	c.JSON(http.StatusOK, org)
}

// GetSignupGiftSetting GET /api/v1/agent/settings/signup-gift  读本代理「新客自费赠送」设置。
// 一并回:平台默认赠送量(关闭时回落值,供前端展示参考)、代理当前算力余量(判断是否够送)、金额上界。
func (h *AgentHandler) GetSignupGiftSetting(c *gin.Context) {
	cl := middleware.MustClaims(c)
	ag, err := h.Tenants.Get(cl.TenantID)
	if err != nil || ag == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取代理信息"})
		return
	}
	var agentCredits int64
	var platformDefault int64
	if h.Credit != nil {
		agentCredits, _ = h.Credit.Get(cl.TenantID)
		platformDefault = h.Credit.NewOrgGiftCredits()
	}
	c.JSON(http.StatusOK, gin.H{
		"enabled":          ag.AgentSignupGiftEnabled,
		"credits":          ag.AgentSignupGiftCredits,
		"platform_default": platformDefault, // 关闭时回落的平台免费赠送量
		"agent_credits":    agentCredits,    // 代理当前算力余量
		"max_credits":      tenant.MaxAgentSignupGiftCredits,
	})
}

// SaveSignupGiftSetting PUT /api/v1/agent/settings/signup-gift  body {enabled:0|1, credits:int}
// 代理自助开/关「新客自费赠送」并设金额(从代理算力扣)。强制作用于本代理自身(cl.TenantID),不接受任意 id,防越权。
// 这是「每建一个客户就从代理共享算力池自动扣」的常驻资金策略,治理属性同团队管理,故【仅 agent_admin 可写】;
// 只读(GetSignupGiftSetting)对 agent_user 仍开放。
func (h *AgentHandler) SaveSignupGiftSetting(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleAgentAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅代理管理员可修改新客赠送设置"})
		return
	}
	var req struct {
		Enabled int8  `json:"enabled"`
		Credits int64 `json:"credits"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Tenants.SetAgentSignupGift(cl.TenantID, req.Enabled, req.Credits); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// GetCustomerRechargeSetting GET /api/v1/agent/settings/customer-recharge
// 读本代理「名下客户自助充值入口」总闸(enabled:1=名下客户均可自助充值 0=统一关闭只能代理手动充值)。
func (h *AgentHandler) GetCustomerRechargeSetting(c *gin.Context) {
	cl := middleware.MustClaims(c)
	ag, err := h.Tenants.Get(cl.TenantID)
	if err != nil || ag == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取代理信息"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"enabled": ag.AgentRechargeEnabled})
}

// SaveCustomerRechargeSetting PUT /api/v1/agent/settings/customer-recharge  body {enabled:0|1}
// 代理统一开/关名下【全部】客户的自助充值入口。强制作用于本代理自身(cl.TenantID),不接受任意 id,防越权。
// 治理属性同新客赠送(影响名下所有客户的资金路径),故【仅 agent_admin 可写】;只读对 agent_user 仍开放。
func (h *AgentHandler) SaveCustomerRechargeSetting(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleAgentAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅代理管理员可修改名下客户充值入口"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Tenants.SetAgentRechargeEnabled(cl.TenantID, req.Enabled); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// GetCustomerCreditExchangeSetting GET /api/v1/agent/settings/customer-credit-exchange
// 读本代理「名下客户余额兑换算力入口」总闸(enabled:1=名下客户均可自助兑换 0=统一关闭隐藏门户兑换UI)。
func (h *AgentHandler) GetCustomerCreditExchangeSetting(c *gin.Context) {
	cl := middleware.MustClaims(c)
	ag, err := h.Tenants.Get(cl.TenantID)
	if err != nil || ag == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取代理信息"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"enabled": ag.AgentCreditExchangeEnabled})
}

// SaveCustomerCreditExchangeSetting PUT /api/v1/agent/settings/customer-credit-exchange  body {enabled:0|1}
// 代理统一开/关名下【全部】客户的余额兑换算力入口。强制作用于本代理自身(cl.TenantID),不接受任意 id,防越权。
// 治理属性同充值总闸(影响名下所有客户的资金路径),故【仅 agent_admin 可写】;只读对 agent_user 仍开放。
func (h *AgentHandler) SaveCustomerCreditExchangeSetting(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleAgentAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅代理管理员可修改名下客户兑换入口"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Tenants.SetAgentCreditExchangeEnabled(cl.TenantID, req.Enabled); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// GetCustomerAcademySetting GET /api/v1/agent/settings/customer-academy
// 读本代理「名下客户运营学堂显隐」总闸(enabled:1=显示,仍须已配置公众号 0=统一隐藏;迁移0153)。
func (h *AgentHandler) GetCustomerAcademySetting(c *gin.Context) {
	cl := middleware.MustClaims(c)
	ag, err := h.Tenants.Get(cl.TenantID)
	if err != nil || ag == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取代理信息"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"enabled": ag.AgentAcademyEnabled})
}

// SaveCustomerAcademySetting PUT /api/v1/agent/settings/customer-academy  body {enabled:0|1}
// 代理统一开/关名下【全部】客户门户的「运营学堂」显示。强制作用于本代理自身(cl.TenantID),防越权。
// 与充值/兑换总闸同口径:【仅 agent_admin 可写】;只读对 agent_user 仍开放。
// 注意:关闭只隐藏企业门户显示层(菜单/页面/学堂接口 403),不影响已绑定关注者的微信业务推送。
func (h *AgentHandler) SaveCustomerAcademySetting(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleAgentAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅代理管理员可修改名下客户运营学堂显隐"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Tenants.SetAgentAcademyEnabled(cl.TenantID, req.Enabled); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *AgentHandler) GetPlatformPromptsSetting(c *gin.Context) {
	if !h.PromptCenter {
		c.JSON(http.StatusOK, gin.H{"enabled": 1, "available": false})
		return
	}
	cl := middleware.MustClaims(c)
	ag, err := h.Tenants.Get(cl.TenantID)
	if err != nil || ag == nil || ag.OrgType != "agent" {
		c.JSON(http.StatusNotFound, gin.H{"error": "代理不存在"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"enabled": ag.AgentPlatformPromptsEnabled})
}

func (h *AgentHandler) SavePlatformPromptsSetting(c *gin.Context) {
	if !h.PromptCenter {
		c.JSON(http.StatusNotFound, gin.H{"error": "not available on node"})
		return
	}
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleAgentAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅代理管理员可修改平台提示词开关"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Tenants.SetAgentPlatformPromptsEnabled(cl.TenantID, req.Enabled); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// GetCustomer GET /api/v1/agent/customers/:id 仅限本代理名下。
func (h *AgentHandler) GetCustomer(c *gin.Context) {
	cl := middleware.MustClaims(c)
	o, err := h.Tenants.Get(parseID(c.Param("id")))
	if err != nil || o.OrgType != "enterprise" || o.ParentAgentID != cl.TenantID {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	c.JSON(http.StatusOK, o)
}

// ReviewCustomerCert POST /api/v1/agent/customers/:id/cert/review 审核本代理名下客户的企业认证。
func (h *AgentHandler) ReviewCustomerCert(c *gin.Context) {
	cl := middleware.MustClaims(c)
	o, err := h.Tenants.Get(parseID(c.Param("id")))
	if err != nil || o.OrgType != "enterprise" || o.ParentAgentID != cl.TenantID {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Tenants.ReviewCertification(o.ID, cl.UserID, req.Decision, req.Note); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// customerOwnedBy 取本代理名下客户;非本代理名下(或不存在)返回 false。
// 代理端所有"改客户开关"的接口都先过这一步,防止越权操作他人客户。
func (h *AgentHandler) customerOwnedBy(c *gin.Context) (*tenant.Organization, bool) {
	cl := middleware.MustClaims(c)
	o, err := h.Tenants.Get(parseID(c.Param("id")))
	// o == nil 守卫与 requireEnterprise/requireAgent 对齐(防御纵深):即便日后 Get 改成
	// "未找到返回 (nil,nil)" 也不会在此 panic。越权/不存在一律 false → 上层 404。
	if err != nil || o == nil || o.OrgType != "enterprise" || o.ParentAgentID != cl.TenantID {
		return nil, false
	}
	return o, true
}

// SetCustomerStorefront PATCH /api/v1/agent/customers/:id/storefront — 代理切客户「AI 官网」开关。
// body: {"enabled": 0 | 1}
func (h *AgentHandler) SetCustomerStorefront(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Tenants.SetStorefrontEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCustomerMetric PATCH /api/v1/agent/customers/:id/metric — 代理切客户「AI 测评」开关。
// body: {"enabled": 0 | 1}
func (h *AgentHandler) SetCustomerMetric(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Tenants.SetMetricEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCustomerImageGen PATCH /api/v1/agent/customers/:id/image-gen — 代理切客户「AI 生图」开关(默认关闭,迁移 0152)。
// body: {"enabled": 0 | 1}。归属由 customerOwnedBy 强制(parent_agent_id == 调用代理)。
func (h *AgentHandler) SetCustomerImageGen(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Tenants.SetImageGenEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCustomerRecharge PATCH /api/v1/agent/customers/:id/recharge — 代理切客户「充值下单」开关(R5)。
// body: {"enabled": 0 | 1}。归属由 customerOwnedBy 强制(parent_agent_id == 调用代理)。
func (h *AgentHandler) SetCustomerRecharge(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Tenants.SetRechargeEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "enabled": req.Enabled})
}

// SetCustomerCreditExchange PATCH /api/v1/agent/customers/:id/credit-exchange — 代理切客户「余额兑换算力」开关(R5)。
// body: {"enabled": 0 | 1}。归属由 customerOwnedBy 强制。
func (h *AgentHandler) SetCustomerCreditExchange(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Tenants.SetCreditExchangeEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "enabled": req.Enabled})
}

// SetCustomerLLMProvider PATCH /api/v1/agent/customers/:id/llm-model — 代理为旗下客户设置选用的 LLM 模型。
// body: {"provider_id": <id>};0=平台默认。仅该客户归属本代理(customerOwnedBy)才放行。
func (h *AgentHandler) SetCustomerLLMProvider(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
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
	if err := h.Tenants.SetLLMProvider(o.ID, req.ProviderID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "provider_id": req.ProviderID})
}

// SetCustomerSelfmedia PATCH /api/v1/agent/customers/:id/selfmedia — 代理切客户「自媒体发文」开关。
// body: {"enabled": 0 | 1}。
//
// 双门禁:① 该客户必须归属本代理(customerOwnedBy);② 本代理必须已被超管授予「自媒体发文」能力
// (selfmedia_agent_enabled=1),否则 403 —— 与代理端前端隐藏入口呼应,后端独立兜底。
func (h *AgentHandler) SetCustomerSelfmedia(c *gin.Context) {
	cl := middleware.MustClaims(c)
	ag, err := h.Tenants.Get(cl.TenantID)
	if err != nil || ag == nil || ag.SelfmediaAgentEnabled != 1 {
		c.JSON(http.StatusForbidden, gin.H{"error": "贵代理未开通自媒体发文能力"})
		return
	}
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Tenants.SetSelfmediaEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCustomerCustomSite PATCH /api/v1/agent/customers/:id/custom-site — 代理切客户「自定义站点」开关。
// body: {"enabled": 0 | 1}。双门禁同 SetCustomerSelfmedia:①客户归属本代理;②本代理已被超管授予能力位。
func (h *AgentHandler) SetCustomerCustomSite(c *gin.Context) {
	cl := middleware.MustClaims(c)
	ag, err := h.Tenants.Get(cl.TenantID)
	if err != nil || ag == nil || ag.CustomSiteAgentEnabled != 1 {
		c.JSON(http.StatusForbidden, gin.H{"error": "贵代理未开通自定义站点能力"})
		return
	}
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Tenants.SetCustomSiteEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCustomerDashboard PATCH /api/v1/agent/customers/:id/dashboard — 代理切客户「AI 数据看板」开关。
// body: {"enabled": 0 | 1}。归属由 customerOwnedBy 强制(parent_agent_id == 调用代理)。
// 开启时确保生成分享 token,回传 share_url 供代理复制分享。
func (h *AgentHandler) SetCustomerDashboard(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Tenants.SetDashboardEnabled(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	shareURL := ""
	if req.Enabled == 1 {
		token, err := h.Tenants.EnsureDashboardToken(o.ID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		shareURL = buildDashboardShareURL(h.SiteBaseURL, h.Branding, o, token)
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "enabled": req.Enabled, "share_url": shareURL})
}

// GetCustomerDashboard GET /api/v1/agent/customers/:id/dashboard — 取客户看板开关/比例/分享链接。
func (h *AgentHandler) GetCustomerDashboard(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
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
		"fabrication_allowed": h.Fab.Allowed(o), // 本代理未获授权→前端隐藏真假参半滑块,只展示纯真看板与分享链接
	})
}

// GetCustomerDashboardTransparency GET /api/v1/agent/customers/:id/dashboard-transparency
//
// 「AI 数据看板·真假参半」后台透明视图(诉求2,仅代理运营可见,不对外):按当前生效 ratio
// 算出逐指标 真实值 vs 展示值 + 各面板真假归类。归属由 customerOwnedBy 强制。
func (h *AgentHandler) GetCustomerDashboardTransparency(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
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

// SetCustomerDashboardRatio PATCH /api/v1/agent/customers/:id/dashboard-ratio — 代理设客户看板真假百分比。
// body: {"ratio": 0..100}。归属由 customerOwnedBy 强制。
func (h *AgentHandler) SetCustomerDashboardRatio(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Ratio int8 `json:"ratio"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Ratio < 0 || req.Ratio > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ratio must be between 0 and 100"})
		return
	}
	// 真假参半须经中心授权:本代理未获授权时禁止设 >0(只能纯真)。装配时门禁亦会兜底,这里给即时反馈。
	if req.Ratio > 0 && !h.Fab.Allowed(o) {
		c.JSON(http.StatusForbidden, gin.H{"error": "「真假参半」功能未对您开放,请联系平台开通(当前仅可纯真实面板)"})
		return
	}
	if err := h.Tenants.SetDashboardFakeRatio(o.ID, req.Ratio); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCustomerArticleReview PATCH /api/v1/agent/customers/:id/article-review — 代理切客户「文章发布审核」开关。
// body: {"required": 0 | 1}
func (h *AgentHandler) SetCustomerArticleReview(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Required int8 `json:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Required != 0 && req.Required != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "required must be 0 or 1"})
		return
	}
	if err := h.Tenants.SetArticleReviewRequired(o.ID, req.Required); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCustomerAutomationReview PATCH /api/v1/agent/customers/:id/automation-review — 代理切客户「自动任务审核」开关。
// body: {"required": 0 | 1}
func (h *AgentHandler) SetCustomerAutomationReview(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Required int8 `json:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Required != 0 && req.Required != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "required must be 0 or 1"})
		return
	}
	if err := h.Tenants.SetAutomationReviewRequired(o.ID, req.Required); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// CustomerWallet GET /api/v1/agent/customers/:id/wallet  查看本代理名下客户的余额/算力值。
func (h *AgentHandler) CustomerWallet(c *gin.Context) {
	cl := middleware.MustClaims(c)
	o, err := h.Tenants.Get(parseID(c.Param("id")))
	if err != nil || o.OrgType != "enterprise" || o.ParentAgentID != cl.TenantID {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	bal, _ := h.Wallet.Get(o.ID)
	cr, _ := h.Credit.Get(o.ID)
	c.JSON(http.StatusOK, gin.H{"balance_cents": bal, "credits": cr})
}

// TopupCustomer POST /api/v1/agent/customers/:id/topup  body: {balance_cents, credits}
// 代理从自己中心钱包划转余额/算力值给旗下客户(单一资金池,扣代理加客户)。
func (h *AgentHandler) TopupCustomer(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	cl := middleware.MustClaims(c)
	customerID := o.ID
	var req struct {
		BalanceCents int64 `json:"balance_cents"`
		Credits      int64 `json:"credits"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Pricing.AgentGrantToCustomer(cl.TenantID, customerID, req.BalanceCents, req.Credits, cl.UserID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	bal, _ := h.Wallet.Get(customerID)
	cr, _ := h.Credit.Get(customerID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "balance_cents": bal, "credits": cr})
}

// UpdateCustomer PUT /api/v1/agent/customers/:id — 代理编辑本名下企业资料。
// 仅放开资料字段(显示名/行业/简介/联系方式);认证状态、服务期、归属等不可由代理改。
// tenant.Update 是固定列更新,这里在已 owned 的 o 上改字段后整体回传,避免 cert_status/logo_url 被清空。
func (h *AgentHandler) UpdateCustomer(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		DisplayName  string `json:"display_name"`
		Industry     string `json:"industry"`
		Description  string `json:"description"`
		ContactEmail string `json:"contact_email"`
		ContactPhone string `json:"contact_phone"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	o.DisplayName = strings.TrimSpace(req.DisplayName)
	if o.DisplayName == "" {
		o.DisplayName = o.Name
	}
	o.Industry = strings.TrimSpace(req.Industry)
	o.Description = strings.TrimSpace(req.Description)
	o.ContactEmail = strings.TrimSpace(req.ContactEmail)
	o.ContactPhone = strings.TrimSpace(req.ContactPhone)
	if err := h.Tenants.Update(o); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, o)
}

// SetCustomerStatus PATCH /api/v1/agent/customers/:id/status — 代理启停本名下企业。body {enabled:0|1}
func (h *AgentHandler) SetCustomerStatus(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Tenants.SetStatus(o.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ExtendCustomer POST /api/v1/agent/customers/:id/extend — 代理调整旗下企业服务期。
//
// body: {"amount": 3, "unit": "month", "plan": "pro", "expires_at": "2026-12-31"}
//   - expires_at 非空  直接设为该「绝对到期日」(日期选择器,最便利),优先级最高,忽略 amount
//   - amount           可正可负(正=续期/负=缩短),配合 unit(day/month/quarter/year)
//   - plan             可选,留空保持原值
//
// 代理不可把客户设为"永久"(永久是超管特权,绕过到期门禁),故此端点不接受 permanent;
// expires_at 走 SetExpiresAt(传入非 nil 绝对日期,绝不会写成 NULL/永久),安全。
func (h *AgentHandler) ExtendCustomer(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Amount    int     `json:"amount"`
		Unit      string  `json:"unit"`
		Plan      string  `json:"plan"`
		ExpiresAt *string `json:"expires_at"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.ExpiresAt != nil && strings.TrimSpace(*req.ExpiresAt) != "" {
		exp, perr := parseExpiresAt(*req.ExpiresAt)
		if perr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": perr.Error()})
			return
		}
		if err := h.Tenants.SetExpiresAt(o.ID, exp, req.Plan); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	} else {
		if req.Amount == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请填写调整数量(负数表示缩短服务期)"})
			return
		}
		if err := h.Tenants.Extend(o.ID, req.Amount, req.Unit, req.Plan); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	org, _ := h.Tenants.Get(o.ID)
	c.JSON(http.StatusOK, org)
}

// ── 代理:管理本名下企业的登录账号(子账号) ───────────────────────────────────
// 用户视角的"企业"与"企业账号"是两件事:企业=organizations 行,账号=该租户下的 users。
// 代理既能管企业资料/开关,也能管它的登录账号(重置密码、加子账号、启停)。

// findOrgAdmin 取该企业租户下可重置的账号:优先 org_admin,回落 org_user。
func (h *AgentHandler) findOrgAdmin(tid int64) (*user.User, error) {
	for _, role := range []string{string(jwt.RoleOrgAdmin), string(jwt.RoleOrgUser)} {
		rows, _, err := h.Users.List(user.ListOpts{TenantID: &tid, Role: role, Page: 1, PageSize: 1})
		if err == nil && len(rows) > 0 {
			u := rows[0]
			return &u, nil
		}
	}
	return nil, errors.New("该企业下没有可重置的账号")
}

// ResetCustomerAdminPassword POST /api/v1/agent/customers/:id/reset-password
// 重置该企业管理员(org_admin,回落 org_user)登录密码。body {password}
func (h *AgentHandler) ResetCustomerAdminPassword(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Password string `json:"password" binding:"required,min=6"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	u, err := h.findOrgAdmin(o.ID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if err := h.Users.SetPassword(u.ID, req.Password); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "email": u.Email})
}

// ListCustomerUsers GET /api/v1/agent/customers/:id/users — 列出该企业的登录账号。
func (h *AgentHandler) ListCustomerUsers(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	tid := o.ID
	rows, total, err := h.Users.List(user.ListOpts{
		TenantID: &tid,
		Keyword:  c.Query("keyword"),
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 20),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// CreateCustomerUser POST /api/v1/agent/customers/:id/users — 为该企业新增账号。
// body {email, password, role(org_admin|org_user), display_name};role 非法则回落 org_user。
func (h *AgentHandler) CreateCustomerUser(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	var req struct {
		Email       string `json:"email" binding:"required,email"`
		Password    string `json:"password" binding:"omitempty,min=6"`
		Role        string `json:"role"`
		DisplayName string `json:"display_name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	role := jwt.Role(strings.TrimSpace(req.Role))
	if role != jwt.RoleOrgAdmin && role != jwt.RoleOrgUser {
		role = jwt.RoleOrgUser
	}
	pw, generated, err := genPasswordIfBlank(req.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	email := strings.TrimSpace(strings.ToLower(req.Email))
	u, err := h.Users.Create(user.CreateInput{
		TenantID:    o.ID,
		Username:    email,
		Email:       email,
		Password:    pw,
		Role:        role,
		DisplayName: strings.TrimSpace(req.DisplayName),
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	u.GeneratedPassword = generated
	c.JSON(http.StatusOK, u)
}

// customerUserOwned 取本代理名下企业的某个账号;不属于该企业或越权返回 false。
func (h *AgentHandler) customerUserOwned(c *gin.Context) (*user.User, bool) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		return nil, false
	}
	u, err := h.Users.Get(parseID(c.Param("uid")))
	if err != nil || u.TenantID != o.ID {
		return nil, false
	}
	return u, true
}

// ResetCustomerUserPassword POST /api/v1/agent/customers/:id/users/:uid/reset-password  body {password}
func (h *AgentHandler) ResetCustomerUserPassword(c *gin.Context) {
	u, ok := h.customerUserOwned(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "账号不存在"})
		return
	}
	var req struct {
		Password string `json:"password" binding:"required,min=6"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Users.SetPassword(u.ID, req.Password); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCustomerUserStatus PATCH /api/v1/agent/customers/:id/users/:uid/status  body {enabled:0|1}
func (h *AgentHandler) SetCustomerUserStatus(c *gin.Context) {
	u, ok := h.customerUserOwned(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "账号不存在"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Users.SetStatus(u.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCustomerUserRole PATCH /api/v1/agent/customers/:id/users/:uid/role  body {role: org_admin|org_user}
// 代理调整本名下企业某账号的角色。只允许在「企业管理员/企业成员」之间切换——
// 防提权护栏:即便请求体传 agent_*/super_admin 也一律拒绝,避免代理把企业子账号提成代理/超管。
func (h *AgentHandler) SetCustomerUserRole(c *gin.Context) {
	u, ok := h.customerUserOwned(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "账号不存在"})
		return
	}
	var req struct {
		Role string `json:"role"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	role := jwt.Role(strings.TrimSpace(req.Role))
	if role != jwt.RoleOrgAdmin && role != jwt.RoleOrgUser {
		c.JSON(http.StatusBadRequest, gin.H{"error": "角色仅可为企业管理员或企业成员"})
		return
	}
	if err := h.Users.SetRole(u.ID, role); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 代理团队:管理代理自己租户下的登录账号(agent_admin/agent_user) ─────────────
// 与"企业子账号"不同:这是代理自己的团队成员,tenant_id=代理自己。仅 agent_admin 可管理。

// requireAgentAdmin 仅代理管理员可管理团队;agent_user 调用返回 403。
func requireAgentAdmin(c *gin.Context) bool {
	if jwt.Role(middleware.MustClaims(c).Role) != jwt.RoleAgentAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅代理管理员可管理团队成员"})
		return false
	}
	return true
}

// ListTeam GET /api/v1/agent/team — 列出本代理租户下的登录账号。
func (h *AgentHandler) ListTeam(c *gin.Context) {
	cl := middleware.MustClaims(c)
	tid := cl.TenantID
	rows, total, err := h.Users.List(user.ListOpts{
		TenantID: &tid,
		Keyword:  c.Query("keyword"),
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 20),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// CreateTeamMember POST /api/v1/agent/team — 新增团队成员(role 锁 agent_admin/agent_user,默认 agent_user)。
func (h *AgentHandler) CreateTeamMember(c *gin.Context) {
	if !requireAgentAdmin(c) {
		return
	}
	cl := middleware.MustClaims(c)
	var req struct {
		Email       string `json:"email" binding:"required,email"`
		Password    string `json:"password" binding:"omitempty,min=6"`
		Role        string `json:"role"`
		DisplayName string `json:"display_name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	role := jwt.Role(strings.TrimSpace(req.Role))
	if role != jwt.RoleAgentAdmin && role != jwt.RoleAgentUser {
		role = jwt.RoleAgentUser
	}
	pw, generated, err := genPasswordIfBlank(req.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	email := strings.TrimSpace(strings.ToLower(req.Email))
	u, err := h.Users.Create(user.CreateInput{
		TenantID:    cl.TenantID,
		Username:    email,
		Email:       email,
		Password:    pw,
		Role:        role,
		DisplayName: strings.TrimSpace(req.DisplayName),
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	u.GeneratedPassword = generated
	c.JSON(http.StatusOK, u)
}

// teamMemberOwned 取本代理租户下的某账号;不属于本租户(越权)返回 false。
func (h *AgentHandler) teamMemberOwned(c *gin.Context) (*user.User, bool) {
	cl := middleware.MustClaims(c)
	u, err := h.Users.Get(parseID(c.Param("uid")))
	if err != nil || u.TenantID != cl.TenantID {
		return nil, false
	}
	return u, true
}

// ResetTeamPassword POST /api/v1/agent/team/:uid/reset-password  body {password}
func (h *AgentHandler) ResetTeamPassword(c *gin.Context) {
	if !requireAgentAdmin(c) {
		return
	}
	u, ok := h.teamMemberOwned(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "成员不存在"})
		return
	}
	var req struct {
		Password string `json:"password" binding:"required,min=6"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Users.SetPassword(u.ID, req.Password); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetTeamStatus PATCH /api/v1/agent/team/:uid/status  body {enabled:0|1}
// 禁止停用自己,避免把自己锁在门外。
func (h *AgentHandler) SetTeamStatus(c *gin.Context) {
	if !requireAgentAdmin(c) {
		return
	}
	cl := middleware.MustClaims(c)
	u, ok := h.teamMemberOwned(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "成员不存在"})
		return
	}
	if u.ID == cl.UserID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不能停用自己"})
		return
	}
	var req struct {
		Enabled int8 `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Enabled != 0 && req.Enabled != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled must be 0 or 1"})
		return
	}
	if err := h.Users.SetStatus(u.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 代理:客户用量/消费统计(来源 revenue_shares) ─────────────────────────────

// parseDate 解析 yyyy-mm-dd(本地时区);空/非法返回 nil。
func parseDate(s string) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	t, err := time.ParseInLocation("2006-01-02", s, time.Local)
	if err != nil {
		return nil
	}
	return &t
}

// parseDateEnd 把 yyyy-mm-dd 解析为"次日 0 点"作为开区间上界(使该日含全天)。
func parseDateEnd(s string) *time.Time {
	t := parseDate(s)
	if t == nil {
		return nil
	}
	end := t.AddDate(0, 0, 1)
	return &end
}

// Usage GET /api/v1/agent/usage?from=&to= — 代理名下各客户用量/消费汇总(含客户名)。
func (h *AgentHandler) Usage(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Pricing.ConsumeByAgent(cl.TenantID, 0, parseDate(c.Query("from")), parseDateEnd(c.Query("to")))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.PayerTenantID)
	}
	names, _ := h.Tenants.NamesByIDs(ids)
	items := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		items = append(items, gin.H{
			"tenant_id": r.PayerTenantID, "name": names[r.PayerTenantID],
			"articles": r.Articles, "images": r.Images, "metrics": r.Metrics,
			"media_publishes":    r.MediaPublishes,
			"gross_cents":        r.GrossCents,
			"gross_credits":      r.GrossCredits,
			"agent_profit_cents": r.AgentProfitCents,
		})
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// CustomerUsageDetail GET /api/v1/agent/customers/:id/usage?from=&to= — 单客户用量/消费。
func (h *AgentHandler) CustomerUsageDetail(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	cl := middleware.MustClaims(c)
	rows, err := h.Pricing.ConsumeByAgent(cl.TenantID, o.ID, parseDate(c.Query("from")), parseDateEnd(c.Query("to")))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	u := pricing.CustomerUsage{PayerTenantID: o.ID}
	if len(rows) > 0 {
		u = rows[0]
	}
	c.JSON(http.StatusOK, u)
}

// ── 代理:为旗下企业重建知识库向量(运维) ─────────────────────────────────────
// 与超管 AdminRebuildVectors 同一 service 路径(StartRebuild/GetRebuildStatus),
// 区别仅在 tenant 由 customerOwnedBy 越权护栏限定为本代理名下企业,而非任意 ?tenant_id。

// RebuildCustomerKnowledge POST /api/v1/agent/customers/:id/knowledge/rebuild
// 对本代理名下企业触发异步「清空向量库 + 全量重新 embed」,立即返回 job snapshot;
// 前端轮询 status 取进度。已有 running 任务时返回 200 + 当前 job,便于接力。
func (h *AgentHandler) RebuildCustomerKnowledge(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	if h.Knowledge == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "知识库服务未配置"})
		return
	}
	job, err := h.Knowledge.StartRebuild(o.ID)
	if err != nil && !errors.Is(err, knowledge.ErrRebuildAlreadyRunning) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, job)
}

// CustomerKnowledgeRebuildStatus GET /api/v1/agent/customers/:id/knowledge/rebuild/status
// 取本代理名下企业最近一次重建任务状态;无任务时 {status:"idle"}。
func (h *AgentHandler) CustomerKnowledgeRebuildStatus(c *gin.Context) {
	o, ok := h.customerOwnedBy(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	if h.Knowledge == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "知识库服务未配置"})
		return
	}
	job := h.Knowledge.GetRebuildStatus(o.ID)
	if job == nil {
		c.JSON(http.StatusOK, gin.H{"status": "idle"})
		return
	}
	c.JSON(http.StatusOK, job)
}

// ── 超管端:代理管理 ──────────────────────────────────────────────────────

type AgentAdminHandler struct {
	ProxySvc *proxy.Service
	Tenants  *tenant.Service
	Users    *user.Service
	Wallet   *wallet.Service
	Credit   *credit.Service
	Pricing  *pricing.Service
	Log      *zap.Logger // 可空:列表批量查询失败时记 warn,便于排障
}

// requireAgent 解析 :id 并确认其为存在的 agent 组织;非法/不存在/非代理时写响应并返回 false。
// 防止把"代理专属"的加价/重置等操作误施加到企业客户或非法 id 上。
func (h *AgentAdminHandler) requireAgent(c *gin.Context) (*tenant.Organization, bool) {
	id := parseID(c.Param("id"))
	if id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的代理 id"})
		return nil, false
	}
	o, err := h.Tenants.Get(id)
	if err != nil || o == nil || o.OrgType != "agent" {
		c.JSON(http.StatusNotFound, gin.H{"error": "代理不存在"})
		return nil, false
	}
	return o, true
}

func (h *AgentAdminHandler) warnBatch(field string, err error) {
	if h.Log != nil {
		h.Log.Warn("ListAgents 批量取数失败(降级为 0)", zap.String("field", field), zap.Error(err))
	}
}

// agentListItem 列表行 DTO:仅暴露列表所需字段,避免内嵌 Organization 泄漏 cert_payload 等内部字段。
type agentListItem struct {
	ProxyPoolEnabled            int8       `json:"proxy_pool_enabled"`
	AssignedProxyCount          int64      `json:"assigned_proxy_count"`
	ID                          int64      `json:"id"`
	Name                        string     `json:"name"`
	DisplayName                 string     `json:"display_name"`
	OrgType                     string     `json:"org_type"`
	Status                      int8       `json:"status"`
	CertStatus                  string     `json:"cert_status"`
	ServiceExpiresAt            *time.Time `json:"service_expires_at"`
	CreatedAt                   time.Time  `json:"created_at"`
	BalanceCents                int64      `json:"balance_cents"`
	Credits                     int64      `json:"credits"`
	CustomerCount               int64      `json:"customer_count"`
	TotalEarningCents           int64      `json:"total_earning_cents"`
	NodeDeployEnabled           int8       `json:"node_deploy_enabled"`           // 1=已开放独立部署入口
	DashboardFabricationAllowed int8       `json:"dashboard_fabrication_allowed"` // 1=已授权该代理「看板真假参半」(否则只能纯真面板)
	SelfmediaAgentEnabled       int8       `json:"selfmedia_agent_enabled"`       // 1=已授权该代理「自媒体发文」(可为旗下客户开启)
	GeoCheckupEnabled           int8       `json:"geo_checkup_enabled"`           // 1=已授权该代理「GEO体检报告」(默认不开放,迁移0158)
	WechatMpAgentEnabled        int8       `json:"wechat_mp_agent_enabled"`       // 1=已授权该代理「商学院·公众号推送渠道」(默认不开放,存量已配置者回填开,迁移0161)
}

// ListAgents GET /api/v1/admin/agents 列出代理,并附带余额/算力/名下客户数/累计分账收益。
func (h *AgentAdminHandler) ListAgents(c *gin.Context) {
	rows, total, err := h.Tenants.List(tenant.ListOpts{
		OrgType:  "agent",
		Keyword:  c.Query("keyword"),
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 20),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	ids := make([]int64, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	// 批量取附加资产,避免逐行 N+1。任一失败不阻断列表(降级为 0),但记 warn 便于排障。
	balances, err := h.Wallet.BalancesByTenants(ids)
	if err != nil {
		h.warnBatch("balances", err)
	}
	credits, err := h.Credit.CreditsByTenants(ids)
	if err != nil {
		h.warnBatch("credits", err)
	}
	custCounts, err := h.Tenants.CustomerCountByAgents(ids)
	if err != nil {
		h.warnBatch("customer_count", err)
	}
	earnings, err := h.Pricing.EarningsByAgents(ids)
	if err != nil {
		h.warnBatch("earnings", err)
	}
	var proxyCounts map[int64]int64
	if h.ProxySvc != nil {
		proxyCounts, err = h.ProxySvc.AgentAssignedProxyCounts(ids)
		if err != nil {
			h.warnBatch("assigned_proxy_count", err)
		}
	}
	items := make([]agentListItem, len(rows))
	for i := range rows {
		o := rows[i]
		items[i] = agentListItem{
			ProxyPoolEnabled: o.ProxyPoolEnabled, AssignedProxyCount: proxyCounts[o.ID],
			ID: o.ID, Name: o.Name, DisplayName: o.DisplayName, OrgType: o.OrgType,
			Status: o.Status, CertStatus: o.CertStatus,
			ServiceExpiresAt: o.ServiceExpiresAt, CreatedAt: o.CreatedAt,
			BalanceCents:                balances[o.ID],
			Credits:                     credits[o.ID],
			CustomerCount:               custCounts[o.ID],
			TotalEarningCents:           earnings[o.ID],
			NodeDeployEnabled:           o.NodeDeployEnabled,
			DashboardFabricationAllowed: o.DashboardFabricationAllowed,
			SelfmediaAgentEnabled:       o.SelfmediaAgentEnabled,
			GeoCheckupEnabled:           o.GeoCheckupEnabled,
			WechatMpAgentEnabled:        o.WechatMpAgentEnabled,
		}
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
}

func (h *AgentAdminHandler) SetProxyPoolEnabled(c *gin.Context) {
	org, ok := h.requireAgent(c)
	if !ok {
		return
	}
	var req struct {
		Enabled *int8 `json:"enabled" binding:"required,oneof=0 1"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled 必须为 0 或 1"})
		return
	}
	if err := h.Tenants.SetProxyPoolEnabled(org.ID, *req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *AgentAdminHandler) ListAgentProxies(c *gin.Context) {
	org, ok := h.requireAgent(c)
	if !ok {
		return
	}
	if h.ProxySvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "代理服务不可用"})
		return
	}
	assigned, err := h.ProxySvc.ListAgentProxies(org.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	available, err := h.ProxySvc.ListAllProxiesForAssignment()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	ids := make([]int64, len(assigned))
	for index, row := range assigned {
		ids[index] = row.ID
	}
	c.JSON(http.StatusOK, gin.H{"proxy_pool_enabled": org.ProxyPoolEnabled, "assigned_proxy_ids": ids, "assigned_proxies": assigned, "available_proxies": available})
}

func (h *AgentAdminHandler) SetAgentProxies(c *gin.Context) {
	org, ok := h.requireAgent(c)
	if !ok {
		return
	}
	if h.ProxySvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "代理服务不可用"})
		return
	}
	var req struct {
		ProxyIDs []int64 `json:"proxy_ids" binding:"required,dive,gt=0"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "proxy_ids 必须为正整数数组"})
		return
	}
	if err := h.ProxySvc.SetAgentProxies(org.ID, req.ProxyIDs, middleware.MustClaims(c).UserID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ids := dedupPositiveIDs(req.ProxyIDs)
	counts, err := h.ProxySvc.AgentAssignedProxyCounts([]int64{org.ID})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "assigned_proxy_ids": ids, "assigned_proxy_count": counts[org.ID]})
}

// CreateAgent POST /api/v1/admin/agents 新建代理(org_type=agent + agent_admin 账号)。
// 创建成功后预置一套默认「代理对其客户」差价(最佳努力,失败不影响建号)。
func (h *AgentAdminHandler) CreateAgent(c *gin.Context) {
	var req orgWithAdminReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	org, err := createOrgWithAdmin(h.Tenants, h.Users, orgWithAdminInput{
		Name: req.Name, DisplayName: req.DisplayName,
		OrgType: "agent", ParentAgentID: 0,
		AdminEmail: req.AdminEmail, AdminPassword: req.AdminPassword,
		AdminRole: jwt.RoleAgentAdmin,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if h.Pricing != nil {
		_ = h.Pricing.SeedAgentDefaults(org.ID) // 最佳努力:预置默认差价
	}
	c.JSON(http.StatusOK, org)
}

// findAgentAdmin 取该代理租户下可用于重置密码的账号:优先 agent_admin,回落 agent_user。
func (h *AgentAdminHandler) findAgentAdmin(tid int64) (*user.User, error) {
	for _, role := range []string{string(jwt.RoleAgentAdmin), string(jwt.RoleAgentUser)} {
		rows, _, err := h.Users.List(user.ListOpts{TenantID: &tid, Role: role, Page: 1, PageSize: 1})
		if err == nil && len(rows) > 0 {
			u := rows[0]
			return &u, nil
		}
	}
	return nil, errors.New("该代理下没有可重置的账号")
}

// ResetAgentAdminPassword POST /api/v1/admin/agents/:id/reset-password  body: {password}
// 超管重置代理管理员登录密码(代理忘记密码时由超管代为重置)。
func (h *AgentAdminHandler) ResetAgentAdminPassword(c *gin.Context) {
	org, ok := h.requireAgent(c)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password" binding:"required,min=6"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	u, err := h.findAgentAdmin(org.ID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if err := h.Users.SetPassword(u.ID, req.Password); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "email": u.Email})
}

// GetAgentMarkup GET /api/v1/admin/agents/:id/markup  读取某代理的单独加价配置(含全局参考)。
func (h *AgentAdminHandler) GetAgentMarkup(c *gin.Context) {
	org, ok := h.requireAgent(c)
	if !ok {
		return
	}
	view, err := h.Pricing.AgentMarkup(org.ID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, view)
}

// SaveAgentMarkup PUT /api/v1/admin/agents/:id/markup
// body: {credit:[{action,amount}], media_tiers:[...]}
//   - credit[i].amount<=0 表示清除该动作的单独算力档(回落全局)
//   - media_tiers 为空表示清除单独媒体差价(回落全局)
func (h *AgentAdminHandler) SaveAgentMarkup(c *gin.Context) {
	org, ok := h.requireAgent(c)
	if !ok {
		return
	}
	id := org.ID
	var req struct {
		Credit []struct {
			Action string `json:"action"`
			Amount int64  `json:"amount"`
		} `json:"credit"`
		MediaTiers []pricing.Tier `json:"media_tiers"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	for _, cr := range req.Credit {
		if err := h.Pricing.SaveAgentCreditMarkup(id, cr.Action, cr.Amount); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	if err := h.Pricing.SaveAgentMediaMarkup(id, req.MediaTiers); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetNodeDeploy PATCH /api/v1/admin/agents/:id/node-deploy  body {enabled:0|1}
// 超管显式开/关某代理的「独立部署」入口(与签发 license 解耦;签发 license 也会自动开启)。
func (h *AgentAdminHandler) SetNodeDeploy(c *gin.Context) {
	org, ok := h.requireAgent(c)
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
	if err := h.Tenants.SetNodeDeployEnabled(org.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetSelfmediaAgent PATCH /api/v1/admin/agents/:id/selfmedia  body {enabled:0|1}
// 超管授权/收回某代理的「自媒体发文」能力。授权后该代理才能为旗下客户开启自媒体发文(代理端入口/接口才放行)。
func (h *AgentAdminHandler) SetSelfmediaAgent(c *gin.Context) {
	org, ok := h.requireAgent(c)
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
	if err := h.Tenants.SetSelfmediaAgentEnabled(org.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCustomSiteAgent PATCH /api/v1/admin/agents/:id/custom-site  body {enabled:0|1}
// 超管授权/收回某代理的「自定义站点」能力(迁移0169)。授权后该代理才能为旗下客户开启自定义站点发布。
func (h *AgentAdminHandler) SetCustomSiteAgent(c *gin.Context) {
	org, ok := h.requireAgent(c)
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
	if err := h.Tenants.SetCustomSiteAgentEnabled(org.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetGeoCheckup PATCH /api/v1/admin/agents/:id/geo-checkup  body {enabled:0|1}
// 超管授权/收回某代理的「GEO 体检报告」能力(默认不开放,迁移0158)。授权后代理端才显示入口并放行体检接口。
func (h *AgentAdminHandler) SetGeoCheckup(c *gin.Context) {
	org, ok := h.requireAgent(c)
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
	if err := h.Tenants.SetGeoCheckupEnabled(org.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetStationGroup 超管授予/收回某代理的「站群」能力(仅 org_type=agent,迁移0166)。
func (h *AgentAdminHandler) SetStationGroup(c *gin.Context) {
	org, ok := h.requireAgent(c)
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
	if err := h.Tenants.SetStationGroupAgentEnabled(org.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetWechatMpAgent PATCH /api/v1/admin/agents/:id/wechat-mp  body {enabled:0|1}
// 超管授权/收回某代理的「商学院·公众号推送渠道」能力(默认不开放,迁移0161;升级时已配置公众号的
// 存量代理自动回填开)。收回后表现同"未配置公众号":代理端隐藏配置标签且接口 403,名下客户的
// 运营学堂/扫码绑定/微信业务推送即时全停。
func (h *AgentAdminHandler) SetWechatMpAgent(c *gin.Context) {
	org, ok := h.requireAgent(c)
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
	if err := h.Tenants.SetWechatMpAgentEnabled(org.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetDashboardFabrication PATCH /api/v1/admin/agents/:id/dashboard-fabrication  body {enabled:0|1}
// 超管逐代理开/关「AI 数据看板·真假参半」授权。关(默认):该代理(含其 node 节点)只能出纯真看板;
// 开:该代理才能把客户看板的真假数据百分比调到 >0。看板「开通+分享」本身不受此开关影响。
func (h *AgentAdminHandler) SetDashboardFabrication(c *gin.Context) {
	org, ok := h.requireAgent(c)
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
	if err := h.Tenants.SetDashboardFabricationAllowed(org.ID, req.Enabled); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
