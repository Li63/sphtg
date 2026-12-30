// user.go 持有用户 CRUD handlers。
//
// 路由分布:
//
//	/api/v1/admin/users         super_admin 管理"平台超管 + 企业账号";代理账号(agent_*)
//	                            归「代理管理」页,默认从本列表/操作中剔除(见 AdminList / manageableUser)
//	/api/v1/portal/users        org_admin 列本租户用户
//
// users 表跨"平台 / 企业 / 代理"三域(见 domain/user 包注释),本 handler 按 role 维度
// 做域隔离,避免代理团队账号混入企业用户管理面或被越界操作。
package handlers

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/user"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

type userService interface {
	List(user.ListOpts) ([]user.User, int64, error)
	Create(user.CreateInput) (*user.User, error)
	Get(int64) (*user.User, error)
	SetPassword(int64, string) error
	SetStatus(int64, int8) error
	Delete(int64) error
}

type UserHandler struct {
	Svc userService
}

// AdminList GET /api/v1/admin/users — super_admin 可指定 tenant_id 过滤。
//
// 默认剔除代理域账号(agent_admin/agent_user),只列平台超管 + 企业账号;
// 代理账号有专属的「代理管理」页。需查代理账号可显式传 role=agent_admin/agent_user。
func (h *UserHandler) AdminList(c *gin.Context) {
	opts := user.ListOpts{
		Role:     c.Query("role"),
		Keyword:  c.Query("keyword"),
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 20),
	}
	// 未显式按 role 过滤时,默认排除代理域账号,避免代理团队成员混入企业用户管理列表。
	if opts.Role == "" {
		opts.ExcludeRoles = []string{string(jwt.RoleAgentAdmin), string(jwt.RoleAgentUser)}
	}
	if t := c.Query("tenant_id"); t != "" {
		if tid, err := strconv.ParseInt(t, 10, 64); err == nil {
			opts.TenantID = &tid
		}
	}
	if s := c.Query("status"); s != "" {
		if v, err := strconv.Atoi(s); err == nil {
			vv := int8(v)
			opts.Status = &vv
		}
	}
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// PortalList GET /api/v1/portal/users — 仅 org_admin 查看本租户只读成员。
func (h *UserHandler) PortalList(c *gin.Context) {
	cl, ok := portalOwnerClaims(c)
	if !ok {
		return
	}
	tid := cl.TenantID
	opts := user.ListOpts{
		TenantID: &tid,
		Role:     string(jwt.RoleOrgUser),
		Keyword:  c.Query("keyword"),
		Page:     atoiDefault(c.Query("page"), 1),
		PageSize: atoiDefault(c.Query("page_size"), 20),
	}
	rows, total, err := h.Svc.List(opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

// PortalCreateReq 企业所有者创建只读成员的请求。账号名固定回落为全局唯一邮箱，
// 角色固定为 org_user；客户端不能提交 tenant_id 或 role 来扩大权限。
type PortalCreateReq struct {
	Email       string `json:"email" binding:"required,email"`
	Password    string `json:"password" binding:"omitempty,min=8"`
	DisplayName string `json:"display_name" binding:"required"`
}

// CreateReq 新建用户请求。
// Username 可留空(回落用 email 作账号名);Password 可留空(系统自动生成强随机密码,响应回显一次)。
type CreateReq struct {
	TenantID    int64  `json:"tenant_id"`
	Username    string `json:"username"`
	Email       string `json:"email" binding:"omitempty,email"`
	Password    string `json:"password" binding:"omitempty,min=8"`
	Role        string `json:"role" binding:"required"`
	DisplayName string `json:"display_name"`
}

// AdminCreate POST /api/v1/admin/users。
func (h *UserHandler) AdminCreate(c *gin.Context) {
	var req CreateReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	pw, generated, err := genPasswordIfBlank(req.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	u, err := h.Svc.Create(user.CreateInput{
		TenantID:    req.TenantID,
		Username:    req.Username,
		Email:       req.Email,
		Password:    pw,
		Role:        jwt.Role(req.Role),
		DisplayName: req.DisplayName,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	u.GeneratedPassword = generated
	c.JSON(http.StatusOK, u)
}

// PortalCreate POST /api/v1/portal/users — org_admin 在本租户新增 org_user。
func (h *UserHandler) PortalCreate(c *gin.Context) {
	cl, ok := portalOwnerClaims(c)
	if !ok {
		return
	}
	var req PortalCreateReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	pw, generated, err := genPasswordIfBlank(req.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	u, err := h.Svc.Create(user.CreateInput{
		TenantID:    cl.TenantID,
		Username:    req.Email,
		Email:       req.Email,
		Password:    pw,
		Role:        jwt.RoleOrgUser,
		DisplayName: req.DisplayName,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	u.GeneratedPassword = generated
	c.JSON(http.StatusOK, struct {
		*user.User
		InitialPassword string `json:"initial_password,omitempty"`
	}{User: u, InitialPassword: generated})
}

// portalOwnerClaims 对成员管理 handler 做纵深角色校验。全局只读守卫是第一道边界，
// handler 自身仍不能假设路由永远按当前方式装配。
func portalOwnerClaims(c *gin.Context) (*jwt.GeoClaims, bool) {
	cl := middleware.MustClaims(c)
	if jwt.Role(cl.Role) != jwt.RoleOrgAdmin {
		c.JSON(http.StatusForbidden, gin.H{
			"error": "仅企业所有者可管理成员",
			"code":  middleware.ErrCodeReadOnlyMember,
		})
		return nil, false
	}
	return cl, true
}

// portalManagedMember 只允许企业所有者操作本租户 org_user；不能作用于其他
// 所有者、代理账号、平台账号或跨租户成员。
func (h *UserHandler) portalManagedMember(c *gin.Context) (*user.User, bool) {
	cl, ok := portalOwnerClaims(c)
	if !ok {
		return nil, false
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的用户 ID"})
		return nil, false
	}
	u, err := h.Svc.Get(id)
	if err != nil || u.TenantID != cl.TenantID {
		c.JSON(http.StatusNotFound, gin.H{"error": "成员不存在"})
		return nil, false
	}
	if u.Role != string(jwt.RoleOrgUser) {
		c.JSON(http.StatusForbidden, gin.H{"error": "只能管理本企业普通成员"})
		return nil, false
	}
	return u, true
}

// PortalSetStatus PATCH /api/v1/portal/users/:id/status。
func (h *UserHandler) PortalSetStatus(c *gin.Context) {
	u, ok := h.portalManagedMember(c)
	if !ok {
		return
	}
	var req struct {
		Status int8 `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Status != 0 && req.Status != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "status 必须为 0 或 1"})
		return
	}
	if err := h.Svc.SetStatus(u.ID, req.Status); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PortalResetPassword POST /api/v1/portal/users/:id/reset-password。
// 密码留空时生成强随机密码，并仅在本次响应返回明文。
func (h *UserHandler) PortalResetPassword(c *gin.Context) {
	u, ok := h.portalManagedMember(c)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password" binding:"omitempty,min=8"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	pw, generated, err := genPasswordIfBlank(req.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SetPassword(u.ID, pw); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	resp := gin.H{"ok": true}
	if generated != "" {
		resp["generated_password"] = generated
		// 滚动发布兼容最初的前端字段名；generated_password 是正式契约。
		resp["initial_password"] = generated
	}
	c.JSON(http.StatusOK, resp)
}

// manageableUser 取 :id 目标用户并施加"用户管理面"域守卫:
//   - 代理账号(agent_*)归「代理管理」页,这里一律拒绝,防止越界操作代理团队成员;
//   - 调用者(super_admin 自己)不可经此停用/删除自己,防止把自己锁在门外。
//
// 仅校验"目标是否可在企业用户管理面操作",不放开任何越权(本路由已限 super_admin)。
func (h *UserHandler) manageableUser(c *gin.Context) (*user.User, bool) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	u, err := h.Svc.Get(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "用户不存在"})
		return nil, false
	}
	if u.Role == string(jwt.RoleAgentAdmin) || u.Role == string(jwt.RoleAgentUser) {
		c.JSON(http.StatusForbidden, gin.H{"error": "代理账号请到「代理管理」页操作"})
		return nil, false
	}
	return u, true
}

// ResetPassword POST /api/v1/admin/users/:id/reset-password。
func (h *UserHandler) ResetPassword(c *gin.Context) {
	u, ok := h.manageableUser(c)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password" binding:"required,min=8"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SetPassword(u.ID, req.Password); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetStatus PATCH /api/v1/admin/users/:id/status。
func (h *UserHandler) SetStatus(c *gin.Context) {
	u, ok := h.manageableUser(c)
	if !ok {
		return
	}
	if u.ID == middleware.MustClaims(c).UserID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不能停用自己"})
		return
	}
	var req struct {
		Status int8 `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.Svc.SetStatus(u.ID, req.Status); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Delete DELETE /api/v1/admin/users/:id。
func (h *UserHandler) Delete(c *gin.Context) {
	u, ok := h.manageableUser(c)
	if !ok {
		return
	}
	if u.ID == middleware.MustClaims(c).UserID {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不能删除自己"})
		return
	}
	if err := h.Svc.Delete(u.ID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
