// pricing.go 差价配置 + 分账/提现 handler。
//   - PricingAdminHandler 超管:配 cost/agent/direct 算力值档 + 媒体 agent/direct 差价规则 + 看分账 + 审提现
//   - PricingAgentHandler 代理:配自己客户的算力值档 + 媒体差价规则 + 看收益 + 申请提现
package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
)

// ── 超管 ────────────────────────────────────────────────────────────────────

type PricingAdminHandler struct {
	Svc *pricing.Service
}

func (h *PricingAdminHandler) ListCredit(c *gin.Context) {
	rows, err := h.Svc.ListCreditPricing(0)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// SaveCredit PUT /admin/pricing/credit  {action, level(cost|agent|direct), amount}
func (h *PricingAdminHandler) SaveCredit(c *gin.Context) {
	var req struct {
		Action string `json:"action"`
		Level  string `json:"level"`
		Amount int64  `json:"amount"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Level != pricing.LevelCost && req.Level != pricing.LevelAgent && req.Level != pricing.LevelDirect {
		c.JSON(http.StatusBadRequest, gin.H{"error": "level 仅支持 cost/agent/direct"})
		return
	}
	if err := h.Svc.SaveCreditPricing(req.Action, req.Level, 0, req.Amount); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *PricingAdminHandler) ListRules(c *gin.Context) {
	rows, err := h.Svc.ListRules(pricing.ScopePlatform, 0)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// SaveRule PUT /admin/pricing/rules  {target(agent|direct), tiers:[...]}
func (h *PricingAdminHandler) SaveRule(c *gin.Context) {
	var req struct {
		Target string         `json:"target"`
		Tiers  []pricing.Tier `json:"tiers"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Target != pricing.LevelAgent && req.Target != pricing.LevelDirect {
		c.JSON(http.StatusBadRequest, gin.H{"error": "target 仅支持 agent/direct"})
		return
	}
	if err := h.Svc.SaveRule(pricing.ScopePlatform, 0, req.Target, req.Tiers); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *PricingAdminHandler) ListRevenue(c *gin.Context) {
	rows, total, err := h.Svc.ListRevenue(0, atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

func (h *PricingAdminHandler) ListWithdrawals(c *gin.Context) {
	rows, total, err := h.Svc.ListWithdrawals(0, atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// ReviewWithdrawal POST /admin/withdrawals/:id/review  {approve, note}
func (h *PricingAdminHandler) ReviewWithdrawal(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Approve bool   `json:"approve"`
		Note    string `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.ReviewWithdrawal(parseID(c.Param("id")), cl.UserID, req.Approve, req.Note); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 代理 ────────────────────────────────────────────────────────────────────

type PricingAgentHandler struct {
	Svc *pricing.Service
}

// ListCredit GET /agent/pricing/credit 返回代理对其客户的算力值档(scope=自己)+ 进货档(agent,只读参考)。
func (h *PricingAgentHandler) ListCredit(c *gin.Context) {
	cl := middleware.MustClaims(c)
	own, err := h.Svc.ListCreditPricing(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	base, _ := h.Svc.ListCreditPricing(0) // 超管设的 cost/agent/direct,代理看 agent 档作为进货成本参考
	c.JSON(http.StatusOK, gin.H{"items": own, "base": base})
}

// SaveCredit PUT /agent/pricing/credit  {action, amount} —— 强制 level=agent_customer,scope=自己
func (h *PricingAgentHandler) SaveCredit(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Action string `json:"action"`
		Amount int64  `json:"amount"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SaveCreditPricing(req.Action, pricing.LevelAgentCustomer, cl.TenantID, req.Amount); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *PricingAgentHandler) ListRules(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, err := h.Svc.ListRules(pricing.ScopeAgent, cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// SaveRule PUT /agent/pricing/rules  {tiers:[...]} —— 强制 scope=agent/自己,target=agent_customer
func (h *PricingAgentHandler) SaveRule(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		Tiers []pricing.Tier `json:"tiers"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SaveRule(pricing.ScopeAgent, cl.TenantID, pricing.LevelAgentCustomer, req.Tiers); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *PricingAgentHandler) ListRevenue(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, total, err := h.Svc.ListRevenue(cl.TenantID, atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// Earnings GET /agent/earnings  返回代理可提现收益(差价分账,非钱包总额)。
func (h *PricingAgentHandler) Earnings(c *gin.Context) {
	cl := middleware.MustClaims(c)
	avail, err := h.Svc.AvailableEarnings(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"available_cents": avail})
}

func (h *PricingAgentHandler) ListWithdrawals(c *gin.Context) {
	cl := middleware.MustClaims(c)
	rows, total, err := h.Svc.ListWithdrawals(cl.TenantID, atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), 20))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// RequestWithdrawal POST /agent/withdrawals  {amount_cents}
func (h *PricingAgentHandler) RequestWithdrawal(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		AmountCents int64 `json:"amount_cents"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	w, err := h.Svc.RequestWithdrawal(cl.TenantID, req.AmountCents, cl.UserID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, w)
}
