// wallet.go 企业端钱包 handler:余额 / 算力值概览、流水、购买算力值。
package handlers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
)

// WalletHandler 余额 + 算力值。
type WalletHandler struct {
	Wallet  *wallet.Service
	Credit  *credit.Service
	Pricing *pricing.Service // node 形态买算力走预扣池再平衡 saga(中心权威比例);可 nil(中心形态)
	// Tenants 可 nil:仅中心代理端流水路由注入,Transactions 据此为代理流水解析「目标企业」
	// (给谁充值/赚谁的差价);企业端(portal)流水不注入、不解析。
	Tenants *tenant.Service
}

// Summary GET /api/v1/portal/wallet
// 返回余额(分)+ 算力值余量 + 当前固定兑换率(分/算力值)。
func (h *WalletHandler) Summary(c *gin.Context) {
	cl := middleware.MustClaims(c)
	bal, err := h.Wallet.Get(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	cr, err := h.Credit.Get(cl.TenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"balance_cents":    bal,
		"credits":          cr,
		"credits_per_yuan": h.Credit.CreditsPerYuan(),
	})
}

// AgentFinanceSummary GET /api/v1/agent/wallet/agent-summary — 代理「C端累计充值 + 我的累计分成收益」醒目汇总(R4)。
// 仅中心代理端路由注入(Wallet/Pricing 非空);cl.TenantID = 代理本身。节点代理走 NodeFedHandler.WalletAgentSummary 经 fed 透传同口径数据。
//   - customer_recharge_cents 该代理名下所有 C端企业累计「充值」额(biz_type='recharge'),不含代理代充/兑换/调账
//   - earnings_cents          该代理累计分成收益(revenue_shares.agent_profit_cents 求和,已含退款冲销可为负)
func (h *WalletHandler) AgentFinanceSummary(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var customerRecharge, earnings int64
	if h.Wallet != nil {
		v, err := h.Wallet.CustomerRechargeByAgent(cl.TenantID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		customerRecharge = v
	}
	if h.Pricing != nil {
		m, err := h.Pricing.EarningsByAgents([]int64{cl.TenantID})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		earnings = m[cl.TenantID]
	}
	c.JSON(http.StatusOK, gin.H{
		"customer_recharge_cents": customerRecharge,
		"earnings_cents":          earnings,
	})
}

// Transactions GET /api/v1/portal/wallet/transactions?kind=balance|credit
func (h *WalletHandler) Transactions(c *gin.Context) {
	cl := middleware.MustClaims(c)
	page := atoiDefault(c.Query("page"), 1)
	pageSize := atoiDefault(c.Query("page_size"), 20)
	if c.Query("kind") == "credit" {
		rows, total, err := h.Credit.List(cl.TenantID, page, pageSize)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		enrichCreditTxnTargets(rows, h.Tenants, h.Pricing) // 代理端注入 Tenants 才生效;portal 为 no-op
		c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
		return
	}
	rows, total, err := h.Wallet.List(cl.TenantID, page, pageSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	enrichWalletTxnTargets(rows, h.Tenants, h.Pricing)
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// BuyCredits POST /api/v1/portal/wallet/buy-credits
// body 二选一:{amount_cents:int}(按余额金额兑换,前端主用)或 {credits:int}(按算力值数量,兼容旧端/节点)。
// 用余额按当前兑换比例购买算力值。余额不足返回 200 + code=insufficient_balance,便于前端引导充值。
func (h *WalletHandler) BuyCredits(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		AmountCents int64  `json:"amount_cents"`
		Credits     int64  `json:"credits"`
		IdemKey     string `json:"idem_key"` // node 形态兑换幂等键(前端每次兑换意图生成一次,跨重试/双击复用)
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// node 形态:余额兑算力走预扣池再平衡 saga —— 兑换率严格用中心权威值(代理不可改),且同步把 pool_cents
	// 折成 pool_credits,维持「池==Σ客户本地」不变式(不像本地 credit.BuyCredits 只动客户两本账造成串池);
	// 持久三态记录 + 幂等键使丢响应/双击/崩溃重试不重复兑换、不漂移。
	if h.Pricing != nil && h.Pricing.IsNodeMode() {
		spend := req.AmountCents
		if spend <= 0 && req.Credits > 0 {
			spend = h.Credit.CreditsToCents(req.Credits) // 按数量买:折算所需余额(节点比例已同步中心)
		}
		if spend <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请填写兑换金额(amount_cents)或算力值数量(credits)"})
			return
		}
		if req.IdemKey == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "缺少幂等键,请刷新页面后重试"})
			return
		}
		creditsAfter, balanceAfter, added, err := h.Pricing.BuyCreditsNode(cl.TenantID, spend, cl.UserID, req.IdemKey)
		if err != nil {
			if errors.Is(err, wallet.ErrInsufficientBalance) {
				c.JSON(http.StatusOK, gin.H{"code": "insufficient_balance", "error": "余额不足,请先充值"})
				return
			}
			if errors.Is(err, credit.ErrExchangeDisabled) {
				c.JSON(http.StatusForbidden, gin.H{"code": "exchange_disabled", "error": "您的余额兑换算力已被关闭,请联系您的代理或平台"})
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"credits": creditsAfter, "balance_cents": balanceAfter, "added": added})
		return
	}

	var creditsAfter, balanceAfter, added int64
	var err error
	switch {
	case req.AmountCents > 0:
		creditsAfter, balanceAfter, added, err = h.Credit.BuyCreditsBySpend(cl.TenantID, req.AmountCents, cl.UserID)
	case req.Credits > 0:
		creditsAfter, balanceAfter, err = h.Credit.BuyCredits(cl.TenantID, req.Credits, cl.UserID)
		added = req.Credits
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "请填写兑换金额(amount_cents)或算力值数量(credits)"})
		return
	}
	if err != nil {
		if errors.Is(err, wallet.ErrInsufficientBalance) {
			c.JSON(http.StatusOK, gin.H{"code": "insufficient_balance", "error": "余额不足,请先充值"})
			return
		}
		if errors.Is(err, credit.ErrInvalidAmount) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "兑换金额过小,不足以兑换 1 算力值"})
			return
		}
		if errors.Is(err, credit.ErrBuyDisabledOnNode) {
			// 节点形态禁本地自助兑换(防绕过代理预扣池):给前端明确 code 以隐藏入口/引导联系代理充值。
			c.JSON(http.StatusForbidden, gin.H{"code": "buy_disabled_on_node", "error": "请联系您的服务商为账户充值算力,暂不支持余额自助兑换"})
			return
		}
		if errors.Is(err, credit.ErrExchangeDisabled) {
			c.JSON(http.StatusForbidden, gin.H{"code": "exchange_disabled", "error": "您的余额兑换算力已被关闭,请联系您的代理或平台"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"credits": creditsAfter, "balance_cents": balanceAfter, "added": added})
}
