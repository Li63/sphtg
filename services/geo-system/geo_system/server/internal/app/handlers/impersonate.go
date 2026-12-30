// impersonate.go 超管"代入企业"功能。
//
// 业务诉求:超管要看某家企业的 portal 视图、协助排查问题。复刻"以管理员身份登入"思路:
//  1. 超管在 admin 端点击"进入企业"
//  2. 后端找到该 tenant 下任意一个 org_admin(没有就退 org_user;再没有就报错)
//  3. 用该 user 签发 portal token,claim 携带 Impersonator = 当前超管 user_id
//  4. 把 token set 到 geo_portal_token cookie,返回前端跳到 /portal/
//  5. portal Me 接口透出 impersonator 字段,前端顶部 banner 显示 + 提供"退出"按钮
//
// 设计取舍:
//   - 不在新角色;portal 后端逻辑统一按 org_admin 跑,业务代码零改动
//   - admin cookie 不清除,关掉 portal tab 后超管仍可回 admin
//   - 临时 token TTL 短(2h),超时只能重新代入
package handlers

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/node"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/user"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

const impersonationTTL = 2 * time.Hour

// impersonateTicketTTL "代入 node 独立部署代理"的一次性 ticket 有效期(浏览器跳到节点后立即兑换)。
const impersonateTicketTTL = 2 * time.Minute

// impersonateTicketPrefix redis 中代入 ticket 的 key 前缀;value 为目标代理 tenant_id。
const impersonateTicketPrefix = "impersonate:agent:"

type ImpersonateHandler struct {
	Tenants   *tenant.Service
	Users     *user.Service
	Signer    *jwt.Signer
	Nodes     *node.Service // 判断代理是否为 node 独立部署 + 取节点地址(可空:不支持节点代入)
	Rdb       *redis.Client // 节点代入的一次性 ticket 存储(可空:不支持节点代入)
	SiteHTTPS bool
	Log       *zap.Logger
}

// Do POST /api/v1/admin/orgs/:id/impersonate
//
// 仅超管可用(路由层 AdminAuth 已 gate 过 super_admin)。
// 成功:set geo_portal_token cookie + 返回 token / 跳转路径,前端跳 /portal/。
func (h *ImpersonateHandler) Do(c *gin.Context) {
	cl := middleware.MustClaims(c)
	// 双保险:即便上层 middleware 没拦,这里也校验一次,避免被错挂载
	if jwt.Role(cl.Role) != jwt.RoleSuperAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "only super_admin can impersonate"})
		return
	}
	tid, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || tid <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad tenant id"})
		return
	}
	if h.Tenants == nil || h.Users == nil || h.Signer == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "impersonation not configured"})
		return
	}
	org, err := h.Tenants.Get(tid)
	if err != nil || org == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "tenant not found"})
		return
	}
	// 代入是"超管以 portal 身份进入某企业"的企业域操作,只能代入企业组织。
	// 代理组织(org_type=agent)有自己的 agent SPA,不可被当作企业代入。
	if org.OrgType != "enterprise" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "只能代入企业,目标不是企业组织"})
		return
	}

	// 找一个能登 portal 的 user:优先 org_admin,没有就 org_user
	target, err := h.pickPortalUser(tid)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该企业没有可登入的 portal 账号: " + err.Error()})
		return
	}

	tok, err := h.Signer.SignImpersonatedVersioned(target.ID, tid, jwt.Role(target.Role), target.SessionVersion, cl.UserID, impersonationTTL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// set portal cookie:与正常登录同一路径/标志,这样 portal 路由组直接生效
	expires := time.Now().Add(impersonationTTL)
	c.SetCookie(middleware.CookiePortal, tok, int(impersonationTTL.Seconds()), "/", "", h.SiteHTTPS, true)

	if h.Log != nil {
		h.Log.Info("admin impersonate",
			zap.Int64("super_admin_uid", cl.UserID),
			zap.Int64("tenant_id", tid),
			zap.Int64("target_uid", target.ID),
			zap.String("target_role", target.Role),
		)
	}

	c.JSON(http.StatusOK, gin.H{
		"ok":         true,
		"token":      tok,
		"expires_at": expires,
		"tenant": gin.H{
			"id":           org.ID,
			"name":         org.Name,
			"display_name": org.DisplayName,
		},
		"redirect": "/portal/",
	})
}

// DoCustomer POST /api/v1/agent/customers/:id/impersonate
//
// 「代理代入其名下企业」:代理以企业 portal 身份进入,协助排查/演示。与超管的 Do 同机制,
// 区别仅在鉴权——这里按归属(enterprise.parent_agent_id == 代理 tenant_id)放行,而非 super_admin。
// 路由层已 gate agent_admin/agent_user;此处再校验目标确为本代理名下的启用中企业。
// impersonator 记为发起的代理 user_id,portal Me 据此显示代入横幅(已支持任意 impersonator,不限超管)。
func (h *ImpersonateHandler) DoCustomer(c *gin.Context) {
	cl := middleware.MustClaims(c)
	// 双保险:仅代理身份可经此端点代入(路由层已限定,这里防被错挂载到别的组)。
	if jwt.Role(cl.Role) != jwt.RoleAgentAdmin && jwt.Role(cl.Role) != jwt.RoleAgentUser {
		c.JSON(http.StatusForbidden, gin.H{"error": "only agent can impersonate its customer"})
		return
	}
	tid, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || tid <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad tenant id"})
		return
	}
	if h.Tenants == nil || h.Users == nil || h.Signer == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "impersonation not configured"})
		return
	}
	org, err := h.Tenants.Get(tid)
	// 越权护栏:必须是企业且归属本代理,否则一律 404(不泄露他家企业是否存在)。
	if err != nil || org == nil || org.OrgType != "enterprise" || org.ParentAgentID != cl.TenantID {
		c.JSON(http.StatusNotFound, gin.H{"error": "客户不存在"})
		return
	}
	// 与 portal TenantGate 对齐:停用/到期的企业代入后首个请求即被拦,这里提前给可读提示。
	if org.Status != 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该企业已停用,无法代入"})
		return
	}
	if org.Expired() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该企业服务已到期,无法代入"})
		return
	}

	target, err := h.pickPortalUser(tid)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该企业没有可登入的 portal 账号: " + err.Error()})
		return
	}

	tok, err := h.Signer.SignImpersonatedVersioned(target.ID, tid, jwt.Role(target.Role), target.SessionVersion, cl.UserID, impersonationTTL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	expires := time.Now().Add(impersonationTTL)
	c.SetCookie(middleware.CookiePortal, tok, int(impersonationTTL.Seconds()), "/", "", h.SiteHTTPS, true)

	if h.Log != nil {
		h.Log.Info("agent impersonate customer",
			zap.Int64("agent_uid", cl.UserID),
			zap.Int64("agent_tenant_id", cl.TenantID),
			zap.Int64("tenant_id", tid),
			zap.Int64("target_uid", target.ID),
			zap.String("target_role", target.Role),
		)
	}

	c.JSON(http.StatusOK, gin.H{
		"ok":         true,
		"token":      tok,
		"expires_at": expires,
		"tenant": gin.H{
			"id":           org.ID,
			"name":         org.Name,
			"display_name": org.DisplayName,
		},
		"redirect": "/portal/",
	})
}

// DoAgent POST /api/v1/admin/orgs/:id/.. → 实际挂在 /api/v1/admin/agents/:id/impersonate
//
// 「代入代理端」:超管以代理身份进入 agent 视图。自动区分两种部署形态:
//   - 中心托管代理(无有效 node license):本地签 agent token + 写 agent cookie,跳 /agent/(同源)。
//   - node 独立部署代理(有有效 license):代理端实际在节点上,中心不能直接签节点会话。
//     改为发一张一次性 ticket,前端跳到节点入口;节点持自己的 X-Node-License 回中心兑换,
//     校验通过后在节点本地签发节点超管会话(决策:节点不设子代理,代入落到节点 admin 控制台)。
func (h *ImpersonateHandler) DoAgent(c *gin.Context) {
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleSuperAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "only super_admin can impersonate"})
		return
	}
	tid, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || tid <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad agent id"})
		return
	}
	if h.Tenants == nil || h.Signer == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "impersonation not configured"})
		return
	}
	org, err := h.Tenants.Get(tid)
	if err != nil || org == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "agent not found"})
		return
	}
	if org.OrgType != "agent" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "只能代入代理,目标不是代理组织"})
		return
	}
	// 与 TenantGate 对齐的前置校验:停用/到期的代理代入后首个 /agent/* 即被 403,
	// 这里提前拦下并给可读提示,避免写 cookie 后跳转再撞死胡同。
	if org.Status != 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该代理已停用,无法代入"})
		return
	}
	if org.Expired() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该代理服务已到期,无法代入"})
		return
	}

	// node 独立部署?有有效 license 即视为节点部署,走跨部署 ticket 跳转。
	if h.Nodes != nil {
		lic, lerr := h.Nodes.ActiveLicenseForAgent(tid)
		if lerr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询节点授权失败,请重试"})
			return
		}
		if lic != nil {
			base := strings.TrimRight(strings.TrimSpace(lic.NodeBaseURL), "/")
			if base == "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "该代理为独立部署节点,但尚未上报节点地址,请确认节点已部署并联通中心后重试"})
				return
			}
			if h.Rdb == nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "节点代入未配置(redis 不可用)"})
				return
			}
			ticket, gerr := genImpersonateTicket()
			if gerr != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": gerr.Error()})
				return
			}
			// ticket → 目标代理 tenant_id,短 TTL 一次性;兑换时校验绑定的代理与节点 license 一致。
			if serr := h.Rdb.Set(c.Request.Context(), impersonateTicketPrefix+ticket, tid, impersonateTicketTTL).Err(); serr != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": serr.Error()})
				return
			}
			if h.Log != nil {
				h.Log.Info("admin impersonate agent (node)",
					zap.Int64("super_admin_uid", cl.UserID), zap.Int64("agent_tenant_id", tid))
			}
			c.JSON(http.StatusOK, gin.H{
				"ok":       true,
				"external": true, // 前端据此知道 redirect 是绝对外链(节点),需整页跳转
				"redirect": base + "/api/v1/public/node-impersonate?ticket=" + ticket,
				"tenant": gin.H{
					"id":           org.ID,
					"name":         org.Name,
					"display_name": org.DisplayName,
				},
			})
			return
		}
	}

	// 中心托管:找该代理租户下可登 agent 端的账号(优先 agent_admin,回落 agent_user)。
	target, err := h.pickAgentUser(tid)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "该代理没有可登入的 agent 账号: " + err.Error()})
		return
	}
	tok, err := h.Signer.SignImpersonatedVersioned(target.ID, tid, jwt.Role(target.Role), target.SessionVersion, cl.UserID, impersonationTTL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	expires := time.Now().Add(impersonationTTL)
	c.SetCookie(middleware.CookieAgent, tok, int(impersonationTTL.Seconds()), "/", "", h.SiteHTTPS, true)
	if h.Log != nil {
		h.Log.Info("admin impersonate agent (central)",
			zap.Int64("super_admin_uid", cl.UserID),
			zap.Int64("agent_tenant_id", tid),
			zap.Int64("target_uid", target.ID),
			zap.String("target_role", target.Role),
		)
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":         true,
		"token":      tok,
		"expires_at": expires,
		"tenant": gin.H{
			"id":           org.ID,
			"name":         org.Name,
			"display_name": org.DisplayName,
		},
		"redirect": "/agent/",
	})
}

// pickAgentUser 优先 agent_admin,fallback 到 agent_user;status=1(启用)。
func (h *ImpersonateHandler) pickAgentUser(tid int64) (*user.User, error) {
	for _, role := range []string{string(jwt.RoleAgentAdmin), string(jwt.RoleAgentUser)} {
		status := int8(1)
		rows, _, err := h.Users.List(user.ListOpts{
			TenantID: &tid,
			Role:     role,
			Status:   &status,
			Page:     1,
			PageSize: 1,
		})
		if err == nil && len(rows) > 0 {
			u := rows[0]
			return &u, nil
		}
	}
	return nil, &impersonateNoUserErr{}
}

// genImpersonateTicket 生成 16 字节随机 ticket 的 hex(32 字符)。
func genImpersonateTicket() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// pickPortalUser 优先 org_admin,fallback 到 org_user;status=1(启用)。
func (h *ImpersonateHandler) pickPortalUser(tid int64) (*user.User, error) {
	for _, role := range []string{string(jwt.RoleOrgAdmin), string(jwt.RoleOrgUser)} {
		status := int8(1)
		rows, _, err := h.Users.List(user.ListOpts{
			TenantID: &tid,
			Role:     role,
			Status:   &status,
			Page:     1,
			PageSize: 1,
		})
		if err == nil && len(rows) > 0 {
			u := rows[0]
			return &u, nil
		}
	}
	return nil, &impersonateNoUserErr{}
}

type impersonateNoUserErr struct{}

func (impersonateNoUserErr) Error() string { return "no enabled portal user under this tenant" }
