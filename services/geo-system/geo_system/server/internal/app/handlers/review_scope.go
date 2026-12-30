// review_scope.go 超管审核列表的"归属范围"过滤(配合各审核页的「审核范围」选择器)。
//
// 超管审核默认看「直属客户」,也可切到某个代理代为审核其旗下企业。各审核域(媒体广场/文章/
// 自动任务/测评模板)的 admin 列表统一接收 owner 查询参数,解析成 OwnerScope 后下沉到各 service,
// 由子查询按 organizations.parent_agent_id 过滤。
package handlers

import (
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// OwnerScope 归属范围过滤条件。
//   - DirectOnly=true        只看超管直属客户(parent_agent_id=0)
//   - AgentTenantID>0        只看该代理名下企业(parent_agent_id=该代理)
//   - 两者皆零值             全部(向后兼容:不传 owner 的老调用方维持"看全部")
type OwnerScope struct {
	AgentTenantID int64
	DirectOnly    bool
}

// parseOwnerScope 解析 owner 查询参数:
//
//	""/"all" → 全部;"direct" → 直属客户;数字 → 指定代理。
//
// 非法值兜底为"全部"。前端审核页默认传 owner=direct(默认看直属客户)。
func parseOwnerScope(c *gin.Context) OwnerScope {
	switch owner := strings.TrimSpace(c.Query("owner")); owner {
	case "", "all":
		return OwnerScope{}
	case "direct":
		return OwnerScope{DirectOnly: true}
	default:
		if id, err := strconv.ParseInt(owner, 10, 64); err == nil && id > 0 {
			return OwnerScope{AgentTenantID: id}
		}
		return OwnerScope{}
	}
}
