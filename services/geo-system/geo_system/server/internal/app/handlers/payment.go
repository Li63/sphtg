// payment.go 支付相关 handler:超管通道配置 + 企业充值 + 公开回调。
package handlers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/payment"
)

// ── 超管:支付通道配置 + 订单总览 ──────────────────────────────────────────

type PaymentAdminHandler struct {
	Svc *payment.Service
}

// ListChannels GET /api/v1/admin/payment/channels
func (h *PaymentAdminHandler) ListChannels(c *gin.Context) {
	rows, err := h.Svc.ListChannels()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// SaveChannel PUT /api/v1/admin/payment/channels/:code
// body: {display_name, enabled, config?}。config 省略/为空对象时只改开关与显示名,不动密钥。
func (h *PaymentAdminHandler) SaveChannel(c *gin.Context) {
	code := c.Param("code")
	var req struct {
		DisplayName string            `json:"display_name"`
		Enabled     bool              `json:"enabled"`
		Config      map[string]string `json:"config"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 空 map 视为"不改密钥"(与 nil 同义),避免把已配置密钥清空。
	if len(req.Config) == 0 {
		req.Config = nil
	}
	if err := h.Svc.SaveChannel(code, req.DisplayName, req.Enabled, req.Config); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ListOrders GET /api/v1/admin/payment/orders  (全租户充值订单)
func (h *PaymentAdminHandler) ListOrders(c *gin.Context) {
	page := atoiDefault(c.Query("page"), 1)
	pageSize := atoiDefault(c.Query("page_size"), 20)
	rows, total, err := h.Svc.ListOrders(0, page, pageSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// ListMethods GET /api/v1/admin/payment/methods  支付方式→通道 路由(含未配置项)。
func (h *PaymentAdminHandler) ListMethods(c *gin.Context) {
	rows, err := h.Svc.ListMethodRoutes()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// SaveMethod PUT /api/v1/admin/payment/methods/:method  body: {enabled, channel}
// 指定某支付方式走哪个通道、是否启用。
func (h *PaymentAdminHandler) SaveMethod(c *gin.Context) {
	method := c.Param("method")
	var req struct {
		Enabled bool   `json:"enabled"`
		Channel string `json:"channel"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SaveMethodRoute(method, req.Enabled, req.Channel); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 企业:发起充值 + 查单 ──────────────────────────────────────────────────

type PaymentHandler struct {
	Svc *payment.Service
}

// Recharge POST /api/v1/portal/wallet/recharge  body: {amount_cents, method}
// method = wechat/alipay/unionpay,由后台路由决定实际走哪个通道。
func (h *PaymentHandler) Recharge(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		AmountCents int64  `json:"amount_cents"`
		Method      string `json:"method"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.AmountCents <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "amount_cents 必须为正"})
		return
	}
	order, err := h.Svc.CreateRecharge(cl.TenantID, cl.UserID, req.AmountCents, req.Method, c.ClientIP())
	if err != nil {
		if errors.Is(err, payment.ErrRechargeDisabled) {
			// 「充值下单」开关关闭:给前端明确 code 以禁用入口/提示联系代理或平台。
			c.JSON(http.StatusForbidden, gin.H{"code": "recharge_disabled", "error": "您的账户充值已被关闭,请联系您的代理或平台开通"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"order_no":     order.OrderNo,
		"pay_url":      order.PayURL,
		"form_html":    order.FormHTML,
		"amount_cents": order.AmountCents,
		"method":       order.Method,
		"channel":      order.Channel,
		"expire_at":    order.ExpireAt,
	})
}

// Methods GET /api/v1/portal/wallet/payment-methods  可用支付方式(已启用且其通道已配好)。
func (h *PaymentHandler) Methods(c *gin.Context) {
	rows, err := h.Svc.ListEnabledMethods()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// OrderStatus GET /api/v1/portal/wallet/recharge-orders/:orderNo  前端轮询支付结果(只读 DB 状态,
// 由回调驱动翻转;主动查单兜底走 SyncOrder,不在高频轮询里打第三方查单接口)。
func (h *PaymentHandler) OrderStatus(c *gin.Context) {
	cl := middleware.MustClaims(c)
	order, err := h.Svc.GetOrder(cl.TenantID, c.Param("orderNo"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "订单不存在"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"order_no":     order.OrderNo,
		"status":       order.Status,
		"amount_cents": order.AmountCents,
		"paid_at":      order.PaidAt,
		"expire_at":    order.ExpireAt,
	})
}

// SyncOrder POST /api/v1/portal/wallet/recharge-orders/:orderNo/sync
// 「我已完成支付」主动查单兜底:回调可能丢失,由用户/前端触发立即向通道查真实状态,成功即入账。
// 比高频轮询多打第三方查单接口,故仅用户显式点击触发(低频),与轮询(读 DB)分工。
func (h *PaymentHandler) SyncOrder(c *gin.Context) {
	cl := middleware.MustClaims(c)
	order, err := h.Svc.SyncOrder(cl.TenantID, c.Param("orderNo"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "订单不存在"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"order_no":     order.OrderNo,
		"status":       order.Status,
		"amount_cents": order.AmountCents,
		"paid_at":      order.PaidAt,
		"expire_at":    order.ExpireAt,
	})
}

// ListOrders GET /api/v1/portal/wallet/recharge-orders  本企业充值订单。
func (h *PaymentHandler) ListOrders(c *gin.Context) {
	cl := middleware.MustClaims(c)
	page := atoiDefault(c.Query("page"), 1)
	pageSize := atoiDefault(c.Query("page_size"), 20)
	rows, total, err := h.Svc.ListOrders(cl.TenantID, page, pageSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// ── 公开:第三方异步回调 ──────────────────────────────────────────────────

type PaymentNotifyHandler struct {
	Svc *payment.Service
	Log *zap.Logger
}

// Notify POST|GET /api/v1/public/payment/notify/:channel
// 由各通道在 VerifyNotify 内完成验签;成功回通道约定的应答体,失败回非 200 触发第三方重推。
func (h *PaymentNotifyHandler) Notify(c *gin.Context) {
	channel := c.Param("channel")
	ack, err := h.Svc.HandleNotify(channel, c.Request)
	if err != nil {
		if h.Log != nil {
			h.Log.Warn("payment notify failed", zap.String("channel", channel), zap.Error(err))
		}
		c.String(http.StatusInternalServerError, "fail")
		return
	}
	if ack == "" {
		ack = "success"
	}
	c.String(http.StatusOK, ack)
}
