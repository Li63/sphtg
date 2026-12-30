package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
)

func (h *MetricHandler) AdminListAccountProxyRoutes(c *gin.Context) {
	cl := middleware.MustClaims(c)
	routes, err := h.Svc.ListAccountProxyRoutes(c.Request.Context(), cl.TenantID)
	writeAccountProxyResponse(c, routes, err)
}

func (h *MetricHandler) AdminSetAccountProxy(c *gin.Context) {
	cl := middleware.MustClaims(c)
	accountID, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	var body struct {
		ProxyID json.RawMessage `json:"proxy_id"`
	}
	var proxyID int64
	if c.ShouldBindJSON(&body) != nil || json.Unmarshal(body.ProxyID, &proxyID) != nil || proxyID < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "代理 ID 非法"})
		return
	}
	result, err := h.Svc.SetAccountProxy(c.Request.Context(), cl.TenantID, accountID, proxyID, cl.UserID)
	writeAccountProxyResponse(c, result, err)
}

func (h *MetricHandler) AdminRebalanceAccountProxies(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var body struct {
		DryRun bool `json:"dry_run"`
	}
	if c.ShouldBindJSON(&body) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "代理分配参数非法"})
		return
	}
	result, err := h.Svc.RebalanceAccountProxies(c.Request.Context(), cl.TenantID, cl.UserID, body.DryRun)
	writeAccountProxyResponse(c, result, err)
}

func writeAccountProxyResponse(c *gin.Context, result any, err error) {
	switch {
	case err == nil:
		c.JSON(http.StatusOK, result)
	case errors.Is(err, metric.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "账号不存在"})
	case errors.Is(err, metric.ErrAccountBusy):
		c.JSON(http.StatusConflict, gin.H{"error": "该账号当前正在执行询问或登录会话，请稍后再切换代理"})
	case errors.Is(err, metric.ErrProxyUnavailable):
		c.JSON(http.StatusBadRequest, gin.H{"error": "没有可用的健康代理，请检查代理池"})
	case errors.Is(err, metric.ErrAccountProxyMode):
		c.JSON(http.StatusBadRequest, gin.H{"error": "仅支持共享代理模式下的中枢运营账号"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "处理测评账号代理路由失败"})
	}
}
