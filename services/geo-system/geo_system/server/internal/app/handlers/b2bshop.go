package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/b2bshop"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
)

type B2BShopHandler struct{ Svc *b2bshop.Service }

func B2BShopGate(visible func(int64) bool) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if visible == nil || !visible(middleware.MustClaims(ctx).TenantID) {
			ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": b2bshop.ErrDisabled.Error(), "code": "b2b_shop_disabled"})
			return
		}
		ctx.Next()
	}
}

func b2bResult(ctx *gin.Context, data any, err error) {
	if err == nil {
		ctx.JSON(http.StatusOK, data)
		return
	}
	status, message := http.StatusInternalServerError, "B2B 服务异常"
	switch {
	case errors.Is(err, b2bshop.ErrDisabled):
		status, message = http.StatusForbidden, err.Error()
	case errors.Is(err, b2bshop.ErrPrice), errors.Is(err, b2bshop.ErrInvalid), errors.Is(err, b2bshop.ErrCredentials), errors.Is(err, b2bshop.ErrMobile), errors.Is(err, b2bshop.ErrInactive):
		status, message = http.StatusBadRequest, err.Error()
	case errors.Is(err, b2bshop.ErrApproved), errors.Is(err, b2bshop.ErrActive), errors.Is(err, b2bshop.ErrDuplicate), errors.Is(err, b2bshop.ErrPending):
		status, message = http.StatusConflict, err.Error()
	case errors.Is(err, b2bshop.ErrRejected), errors.Is(err, b2bshop.ErrRemote):
		status, message = http.StatusBadGateway, err.Error()
	case errors.Is(err, wallet.ErrInsufficientBalance):
		status, message = http.StatusBadRequest, "企业钱包余额不足"
	default:
		if errors.Is(err, gorm.ErrRecordNotFound) {
			status, message = http.StatusNotFound, "记录不存在"
		}
	}
	ctx.JSON(status, gin.H{"error": message})
}

func b2bBind(ctx *gin.Context, input any) bool {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 24<<20)
	if ctx.ShouldBindJSON(input) != nil {
		b2bResult(ctx, nil, b2bshop.ErrInvalid)
		return false
	}
	return true
}

func b2bID(ctx *gin.Context, key string) int64 {
	id, err := strconv.ParseInt(ctx.Param(key), 10, 64)
	if err != nil || id <= 0 {
		b2bResult(ctx, nil, b2bshop.ErrInvalid)
		return 0
	}
	return id
}

func (handler *B2BShopHandler) Config(ctx *gin.Context) {
	if ctx.Request.Method == http.MethodPut {
		var input json.RawMessage
		if !b2bBind(ctx, &input) {
			return
		}
		if err := handler.Svc.SaveConfig(input); err != nil {
			b2bResult(ctx, nil, err)
			return
		}
	}
	config, err := handler.Svc.Config()
	b2bResult(ctx, config, err)
}

func (handler *B2BShopHandler) ChannelTest(ctx *gin.Context) {
	info, err := handler.Svc.Channel(ctx.Request.Context(), "channel", true)
	message := "连接成功"
	if err != nil {
		message = "连接失败：" + err.Error()
	}
	ctx.JSON(http.StatusOK, gin.H{"ok": err == nil, "message": message, "channel_info": info})
}

func (handler *B2BShopHandler) ChannelRecords(ctx *gin.Context) {
	kind := ctx.DefaultQuery("type", "channel")
	data, err := handler.Svc.Channel(ctx.Request.Context(), kind, false)
	b2bResult(ctx, gin.H{"type": kind, "data": data}, err)
}

func (handler *B2BShopHandler) ChargeItem(ctx *gin.Context) {
	var input struct {
		UID int64 `json:"uid"`
	}
	if !b2bBind(ctx, &input) {
		return
	}
	data, err := handler.Svc.ChargeItem(ctx.Request.Context(), input.UID)
	b2bResult(ctx, gin.H{"ok": err == nil, "data": data}, err)
}

func (handler *B2BShopHandler) Agents(ctx *gin.Context) {
	items, err := handler.Svc.Agents()
	b2bResult(ctx, gin.H{"items": items}, err)
}

func (handler *B2BShopHandler) UpdateAgent(ctx *gin.Context) {
	id := b2bID(ctx, "agentId")
	if id == 0 {
		return
	}
	var input json.RawMessage
	if !b2bBind(ctx, &input) {
		return
	}
	b2bResult(ctx, gin.H{"ok": true}, handler.Svc.SaveAgent(id, input, true))
}

func (handler *B2BShopHandler) AgentConfig(ctx *gin.Context) {
	id := middleware.MustClaims(ctx).TenantID
	if ctx.Request.Method == http.MethodPut {
		var input json.RawMessage
		if !b2bBind(ctx, &input) {
			return
		}
		if err := handler.Svc.SaveAgent(id, input, false); err != nil {
			b2bResult(ctx, nil, err)
			return
		}
	}
	config, err := handler.Svc.Agent(id)
	b2bResult(ctx, config, err)
}

func customerOrder(order b2bshop.Order) gin.H {
	return gin.H{"id": order.ID, "idem_key": order.IdemKey, "biz_type": order.BizType, "ref_id": order.RefID, "gross_cents": order.GrossCents, "status": order.Status, "error_msg": order.ErrorMsg, "created_at": order.CreatedAt}
}

func (handler *B2BShopHandler) Orders(scope string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		var tenantID, agentID int64
		id := middleware.MustClaims(ctx).TenantID
		switch scope {
		case "portal":
			tenantID = id
		case "agent":
			agentID = id
		case "admin":
		default:
			b2bResult(ctx, nil, b2bshop.ErrDisabled)
			return
		}
		if scope != "admin" && id <= 0 {
			b2bResult(ctx, nil, b2bshop.ErrDisabled)
			return
		}
		orders, total, err := handler.Svc.Orders(tenantID, agentID, ctx.Query("biz_type"), ctx.Query("status"), atoiDefault(ctx.Query("page"), 1), atoiDefault(ctx.Query("page_size"), 20))
		if scope == "admin" {
			b2bResult(ctx, gin.H{"items": orders, "total": total}, err)
			return
		}
		items := make([]gin.H, 0, len(orders))
		for _, order := range orders {
			item := customerOrder(order)
			if scope == "agent" {
				item["tenant_id"], item["agent_profit_cents"] = order.TenantID, order.AgentProfitCents
				delete(item, "idem_key")
			}
			items = append(items, item)
		}
		b2bResult(ctx, gin.H{"items": items, "total": total}, err)
	}
}

func (handler *B2BShopHandler) Overview(ctx *gin.Context) {
	overview, err := handler.Svc.Overview(middleware.MustClaims(ctx).TenantID)
	b2bResult(ctx, overview, err)
}

func (handler *B2BShopHandler) Dictionary(endpoint b2bshop.Endpoint) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		key := "pid"
		if endpoint == b2bshop.CategoryProperties {
			key = "cid"
		}
		id, err := strconv.ParseInt(ctx.DefaultQuery(key, "0"), 10, 64)
		if err != nil {
			b2bResult(ctx, nil, b2bshop.ErrInvalid)
			return
		}
		items, err := handler.Svc.Dictionary(ctx.Request.Context(), endpoint, id, ctx.Query("refresh") == "1")
		b2bResult(ctx, gin.H{"items": items}, err)
	}
}

func (handler *B2BShopHandler) Shop(ctx *gin.Context) {
	shop, remote, err := handler.Svc.Shop(ctx.Request.Context(), middleware.MustClaims(ctx).TenantID)
	b2bResult(ctx, gin.H{"shop": shop, "remote_company": remote}, err)
}

func b2bPurchaseResult(ctx *gin.Context, field string, value any, order b2bshop.Order, err error) {
	if errors.Is(err, b2bshop.ErrRejected) && order.Status == "refunded" {
		msg := order.ErrorMsg
		if msg == "" {
			msg = "黄页88拒绝请求"
		}
		ctx.JSON(http.StatusBadGateway, gin.H{"error": msg + "（费用已原路退回）", "order": customerOrder(order)})
		return
	}
	if err == b2bshop.ErrPending && order.ID > 0 {
		ctx.JSON(http.StatusConflict, gin.H{"error": err.Error(), "order": customerOrder(order)})
		return
	}
	b2bResult(ctx, gin.H{field: value, "order": customerOrder(order)}, err)
}

func (handler *B2BShopHandler) Open(ctx *gin.Context) {
	var input b2bshop.OpenInput
	if !b2bBind(ctx, &input) {
		return
	}
	claims := middleware.MustClaims(ctx)
	shop, order, err := handler.Svc.Open(ctx.Request.Context(), claims.TenantID, claims.UserID, input)
	b2bPurchaseResult(ctx, "shop", shop, order, err)
}

func (handler *B2BShopHandler) Profile(endpoint b2bshop.Endpoint) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		var input b2bshop.Params
		if ctx.Request.Method != http.MethodGet && !b2bBind(ctx, &input) {
			return
		}
		data, err := handler.Svc.Profile(ctx.Request.Context(), middleware.MustClaims(ctx).TenantID, endpoint, input)
		b2bResult(ctx, gin.H{"data": data}, err)
	}
}

func (handler *B2BShopHandler) Certs(ctx *gin.Context) {
	result, err := handler.Svc.Certs(ctx.Request.Context(), middleware.MustClaims(ctx).TenantID)
	b2bResult(ctx, result, err)
}

func (handler *B2BShopHandler) SubmitCert(enterprise bool) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		var input b2bshop.Params
		if !b2bBind(ctx, &input) {
			return
		}
		data, err := handler.Svc.SubmitCert(ctx.Request.Context(), middleware.MustClaims(ctx).TenantID, enterprise, ctx.Request.Method == http.MethodPut, input)
		b2bResult(ctx, gin.H{"data": data}, err)
	}
}

func (handler *B2BShopHandler) Media(endpoint b2bshop.Endpoint) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		var input b2bshop.Params
		var id int64
		if ctx.Param("id") != "" {
			if endpoint == b2bshop.ImageGet || endpoint == b2bshop.ImagePost {
				parsed, err := strconv.ParseInt(ctx.Param("id"), 10, 64)
				if err != nil || parsed < 0 {
					b2bResult(ctx, nil, b2bshop.ErrInvalid)
					return
				}
				id = parsed
			} else {
				id = b2bID(ctx, "id")
				if id == 0 {
					return
				}
			}
		}
		if ctx.Request.Method != http.MethodGet && !b2bBind(ctx, &input) {
			return
		}
		data, err := handler.Svc.Media(ctx.Request.Context(), middleware.MustClaims(ctx).TenantID, endpoint, id, atoiDefault(ctx.Query("limit"), 20), input)
		if ctx.Request.Method == http.MethodGet {
			b2bResult(ctx, gin.H{"items": b2bshop.Items(data)}, err)
			return
		}
		b2bResult(ctx, gin.H{"data": data}, err)
	}
}

func (handler *B2BShopHandler) News(ctx *gin.Context) {
	items, total, err := handler.Svc.News(middleware.MustClaims(ctx).TenantID, atoiDefault(ctx.Query("page"), 1), atoiDefault(ctx.Query("page_size"), 20))
	b2bResult(ctx, gin.H{"items": items, "total": total}, err)
}

func (handler *B2BShopHandler) NewsDetail(ctx *gin.Context) {
	id := b2bID(ctx, "id")
	if id == 0 {
		return
	}
	item, remote, err := handler.Svc.NewsDetail(ctx.Request.Context(), middleware.MustClaims(ctx).TenantID, id)
	b2bResult(ctx, gin.H{"item": item, "remote": remote}, err)
}

func (handler *B2BShopHandler) Publish(ctx *gin.Context) {
	var input b2bshop.NewsInput
	if !b2bBind(ctx, &input) {
		return
	}
	claims := middleware.MustClaims(ctx)
	item, order, err := handler.Svc.Publish(ctx.Request.Context(), claims.TenantID, claims.UserID, input)
	b2bPurchaseResult(ctx, "item", item, order, err)
}

func (handler *B2BShopHandler) EditNews(ctx *gin.Context) {
	id := b2bID(ctx, "id")
	if id == 0 {
		return
	}
	var input b2bshop.NewsFields
	if !b2bBind(ctx, &input) {
		return
	}
	item, err := handler.Svc.EditNews(ctx.Request.Context(), middleware.MustClaims(ctx).TenantID, id, input)
	b2bResult(ctx, gin.H{"item": item}, err)
}
