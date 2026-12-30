// node_impersonate.go 节点侧「代入入口」(仅 node 独立部署挂载)。
//
// 跨部署代入链路:
//  1. 超管在中心点「代入代理端」,中心发现该代理是 node 部署 → 生成一次性 ticket,
//     返回节点入口外链(本端点),前端整页跳转过来。
//  2. 本端点(节点上,公开无登录态)拿 ticket,用节点自己的 X-Node-License 回中心兑换。
//  3. 中心校验 ticket 未用/未过期、且绑定的代理 = 本节点归属代理 → 通过。
//  4. 节点据此在【本地】签发节点超管会话(节点不设子代理,代入落到节点 admin 控制台),
//     写 admin cookie,302 跳 /admin/。
//
// 安全:中心永不主动连节点;ticket 一次性 + 2 分钟过期 + 绑定代理校验;
// 会话由节点用自己的 JWT 密钥本地签发(中心签的 token 在节点不被信任)。
package handlers

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/domain/user"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// nodeImpersonateTTL 节点本地代入会话有效期(与中心代入企业一致,短 TTL)。
const nodeImpersonateTTL = 2 * time.Hour

var errNoNodeSuperAdmin = errors.New("node has no enabled super_admin")

// NodeImpersonateHandler 节点侧代入入口 handler;仅 node 模式(fedClient 非 nil)挂载。
type NodeImpersonateHandler struct {
	Fed       *node.FedClient
	Users     *user.Service
	Signer    *jwt.Signer
	SiteHTTPS bool
	Log       *zap.Logger
}

// Enter GET /api/v1/public/node-impersonate?ticket=...
// 失败一律 302 回 /admin/ 并带 impersonate_error,让节点登录页给出可读提示(不泄漏细节)。
func (h *NodeImpersonateHandler) Enter(c *gin.Context) {
	ticket := strings.TrimSpace(c.Query("ticket"))
	if ticket == "" {
		c.Redirect(http.StatusFound, "/admin/?impersonate_error=missing_ticket")
		return
	}
	if h.Fed == nil || h.Signer == nil || h.Users == nil {
		c.Redirect(http.StatusFound, "/admin/?impersonate_error=not_configured")
		return
	}
	// 回中心兑换(节点自己的 X-Node-License 在 FedClient 内携带,中心据此核对代理归属)。
	if err := h.Fed.RedeemImpersonate(ticket); err != nil {
		if h.Log != nil {
			h.Log.Warn("node impersonate redeem failed", zap.Error(err))
		}
		c.Redirect(http.StatusFound, "/admin/?impersonate_error=invalid_ticket")
		return
	}
	su, err := h.nodeSuperAdmin()
	if err != nil {
		if h.Log != nil {
			h.Log.Warn("node impersonate: no super_admin to enter", zap.Error(err))
		}
		c.Redirect(http.StatusFound, "/admin/?impersonate_error=no_admin")
		return
	}
	// 节点本地签发节点超管会话(节点运营者本人即该超管,中心代入等价于其本人登入)。
	tok, err := h.Signer.SignVersioned(su.ID, 0, jwt.RoleSuperAdmin, su.SessionVersion, nodeImpersonateTTL)
	if err != nil {
		c.Redirect(http.StatusFound, "/admin/?impersonate_error=sign_failed")
		return
	}
	c.SetCookie(middleware.CookieAdmin, tok, int(nodeImpersonateTTL.Seconds()), "/", "", h.SiteHTTPS, true)
	if h.Log != nil {
		h.Log.Info("node impersonate entered (via central)", zap.Int64("node_super_admin_uid", su.ID))
	}
	c.Redirect(http.StatusFound, "/admin/")
}

// nodeSuperAdmin 取节点本地启用的超管账号(节点 install 建的运营者账号)。
func (h *NodeImpersonateHandler) nodeSuperAdmin() (*user.User, error) {
	status := int8(1)
	rows, _, err := h.Users.List(user.ListOpts{
		Role:     string(jwt.RoleSuperAdmin),
		Status:   &status,
		Page:     1,
		PageSize: 1,
	})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errNoNodeSuperAdmin
	}
	u := rows[0]
	return &u, nil
}
