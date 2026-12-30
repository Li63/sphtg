package handlers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/pricing"
)

// writeCreditPreflightError keeps the same response across billed portal routes.
func writeCreditPreflightError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	var shortage *pricing.CreditShortfall
	if errors.As(err, &shortage) {
		c.JSON(http.StatusPaymentRequired, gin.H{
			"code": "insufficient_credits", "error": shortage.Error(),
			"required_credits": shortage.Required, "available_credits": shortage.Available,
		})
		return true
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{"code": "credit_preflight_failed", "error": "算力检查失败，请稍后重试"})
	return true
}
