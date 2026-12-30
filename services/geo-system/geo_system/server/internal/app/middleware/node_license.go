package middleware

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"

	"github.com/yuanxujie/geo-system/internal/domain/node"
)

// NodeRateLimit 按「所属代理」对节点 AI/媒体代理调用做固定窗口限流(防恶意节点用中心 key/账户白嫖)。
// 须挂在 NodeLicense 之后(用其注入的 agent_tenant_id)。rdb 为 nil 时放行(降级不限流)。
func NodeRateLimit(rdb *redis.Client, limit int, window time.Duration) gin.HandlerFunc {
	winSec := int64(window.Seconds())
	if winSec <= 0 {
		winSec = 60
	}
	return func(c *gin.Context) {
		if rdb == nil || limit <= 0 {
			c.Next()
			return
		}
		agentID := NodeAgentTenantID(c)
		key := fmt.Sprintf("noderl:%d:%d", agentID, time.Now().Unix()/winSec)
		ctx := c.Request.Context()
		n, err := rdb.Incr(ctx, key).Result()
		if err != nil { // Redis 故障不应卡死业务:放行
			c.Next()
			return
		}
		if n == 1 {
			rdb.Expire(ctx, key, window)
		}
		if n > int64(limit) {
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "请求过于频繁,请稍候再试"})
			return
		}
		c.Next()
	}
}

// HeaderNodeLicense 节点鉴权头:节点请求中心 /api/v1/node/* 时携带。
const HeaderNodeLicense = "X-Node-License"

const (
	ctxNodeAgentTenantID = "node_agent_tenant_id"
	ctxNodeLicenseID     = "node_license_id"
)

// NodeLicense 校验节点授权(用于 /api/v1/node/*)。
// 成功把归属代理 id 与 license id 注入上下文;失败 401。
func NodeLicense(svc *node.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		lic, err := svc.Authenticate(c.GetHeader(HeaderNodeLicense), c.ClientIP())
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "节点授权无效或已吊销"})
			return
		}
		c.Set(ctxNodeAgentTenantID, lic.AgentTenantID)
		c.Set(ctxNodeLicenseID, lic.ID)
		c.Next()
	}
}

// NodeAgentTenantID 取当前节点归属代理 id(须在 NodeLicense 之后)。
func NodeAgentTenantID(c *gin.Context) int64 {
	if v, ok := c.Get(ctxNodeAgentTenantID); ok {
		if id, ok := v.(int64); ok {
			return id
		}
	}
	return 0
}

// NodeLicenseID 取当前节点授权 id(须在 NodeLicense 之后)。
func NodeLicenseID(c *gin.Context) int64 {
	if v, ok := c.Get(ctxNodeLicenseID); ok {
		if id, ok := v.(int64); ok {
			return id
		}
	}
	return 0
}
