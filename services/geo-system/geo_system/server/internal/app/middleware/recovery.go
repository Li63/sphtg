package middleware

import (
	"net/http"
	"reflect"
	"runtime/debug"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// Recovery 捕获 panic 并打 stack 到 zap。
//
// 与 gin.Recovery() 区别:
//   - 用 zap 结构化日志而非 fmt.Fprintln
//   - 响应固定 JSON 而非 plain text
func Recovery(log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if r := recover(); r != nil {
				panicType := reflect.TypeOf(r)
				panicTypeName := "unknown"
				if panicType != nil {
					panicTypeName = panicType.String()
				}
				route := c.FullPath()
				if route == "" {
					route = "unmatched"
				}
				log.Error("panic recovered",
					zap.String("event", "panic_recovered"),
					zap.String("panic_type", panicTypeName),
					zap.String("method", c.Request.Method),
					zap.String("route", route),
					zap.ByteString("stack", debug.Stack()),
				)
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
					"error": "internal server error",
				})
			}
		}()
		c.Next()
	}
}
