// Package auth 管理登录鉴权。
//
// 流程：
//   - admin 端登录:tenant_id=0,username + password,身份必须是 super_admin → 签 adminTTL 的 JWT
//   - portal 端登录:tenant_id + username + password,身份是 org_admin / org_user → 签 portalTTL
//   - JWT 通过 HttpOnly Cookie 发回浏览器(防 XSS 窃取);也支持 Authorization: Bearer
//   - 登出:把 token 加入 Redis 黑名单直到原 ttl 过期
package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/user"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// 登录失败原因(给前端 i18n 用稳定 code)。
const (
	ErrCodeBadCredential   = "bad_credential"
	ErrCodeUserDisabled    = "user_disabled"
	ErrCodeOrgDisabled     = "org_disabled"
	ErrCodeOrgExpired      = "org_expired"
	ErrCodeRoleMismatch    = "role_mismatch"
	ErrCodeMissingTenant   = "missing_tenant"
	ErrCodeUnknownChannel  = "unknown_channel"
	ErrCodeMissingPassword = "missing_password"
	ErrCodeWrongEntrance   = "wrong_entrance" // 企业从非所属入口登录(超管直属走中心、代理旗下走代理域名)
)

// Service 鉴权域服务。
type Service struct {
	db     *gorm.DB
	rdb    *redis.Client
	signer *jwt.Signer
	users  *user.Service

	adminTTL  time.Duration
	portalTTL time.Duration

	// agentHasEntrance 判断某代理是否已配置可解析的登录入口(由 app 注入 branding.HasEntrance)。
	// 入口隔离开启时用于灰度降级:未配置入口的代理,其旗下企业暂允许走中心登录,避免锁死。
	agentHasEntrance func(agentTenantID int64) bool
}

// SetAgentEntranceChecker 注入"代理是否已配置登录入口"的回调(避免 auth 反向依赖 branding 包)。
func (s *Service) SetAgentEntranceChecker(fn func(agentTenantID int64) bool) { s.agentHasEntrance = fn }

// NewService 构造鉴权域服务。
// adminTTL 给超管(/admin)用,portalTTL 给企业用户(/portal)用,通常前者更短。
func NewService(db *gorm.DB, rdb *redis.Client, signer *jwt.Signer, us *user.Service,
	adminTTL, portalTTL time.Duration) *Service {
	return &Service{
		db: db, rdb: rdb, signer: signer, users: us,
		adminTTL: adminTTL, portalTTL: portalTTL,
	}
}

// LoginInput 登录入参。
//
// 切到 email 全局唯一登录后:
//   - Email 必填(替代旧的 username + tenant_id 组合)
//   - Channel 只用来做角色守卫(admin 渠道仅放 super_admin)
type LoginInput struct {
	Channel  string // admin / portal / agent
	Email    string
	Password string
	IP       string
	// EntranceAgentID 本次登录所经入口归属的代理 id(由 handler 按访问 host 解析:
	// 命中某代理白标域名=该代理 id;平台中心域名/未命中=0)。仅 portal 渠道用于归属隔离。
	EntranceAgentID int64
	// EnforceEntrance 是否启用入口归属隔离(由 handler 读系统设置开关传入)。
	// 关闭时完全不做入口校验(保持改造前行为),便于安全灰度。
	EnforceEntrance bool
}

// LoginResult 登录返回。
type LoginResult struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	User      UserView  `json:"user"`
}

// AuthenticatedUser 是密码和入口校验通过后的最小身份结果。
// 桌面设备注册复用该结果，但不会因此拿到完整 Portal JWT。
type AuthenticatedUser struct {
	User           UserView
	Role           jwt.Role
	SessionVersion uint64
}

// UserView 暴露给前端的安全子集。
type UserView struct {
	ID          int64  `json:"id"`
	TenantID    int64  `json:"tenant_id"`
	Username    string `json:"username"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	DisplayName string `json:"display_name"`
	AvatarURL   string `json:"avatar_url"`
}

// Login 主登录逻辑。
//
// 错误消息一律返回面向用户的中文友好文案;code 字段保留稳定英文标识用于前端定位。
// 注意: 凭据相关的失败统一对外为"邮箱或密码不正确",避免泄露"账号是否存在"。
func (s *Service) Login(in LoginInput) (*LoginResult, string, error) {
	authenticated, code, err := s.Authenticate(in)
	if err != nil {
		return nil, code, err
	}
	ttl := s.ttlFor(in.Channel)
	token, err := s.signer.SignVersioned(authenticated.User.ID, authenticated.User.TenantID, authenticated.Role, authenticated.SessionVersion, ttl)
	if err != nil {
		return nil, "", err
	}
	return &LoginResult{
		Token:     token,
		ExpiresAt: time.Now().Add(ttl),
		User:      authenticated.User,
	}, "", nil
}

// Authenticate 只校验邮箱密码、角色和企业入口，不签发 Portal JWT。
// 用于桌面设备登录等需要最小权限凭据的入口；错误码与 Login 保持一致。
func (s *Service) Authenticate(in LoginInput) (*AuthenticatedUser, string, error) {
	in.Email = strings.TrimSpace(strings.ToLower(in.Email))
	if in.Email == "" || in.Password == "" {
		return nil, ErrCodeMissingPassword, errors.New("请输入邮箱和密码")
	}
	switch in.Channel {
	case "admin", "portal", "agent":
	default:
		return nil, ErrCodeUnknownChannel, fmt.Errorf("未知的登录入口: %s", in.Channel)
	}

	u, err := s.users.GetByEmail(in.Email)
	if err != nil {
		return nil, ErrCodeBadCredential, errors.New("邮箱或密码不正确")
	}
	if u.Status != 1 {
		return nil, ErrCodeUserDisabled, errors.New("该账号已被停用,请联系管理员")
	}
	if !user.VerifyPassword(u.PasswordHash, in.Password) {
		return nil, ErrCodeBadCredential, errors.New("邮箱或密码不正确")
	}

	role := jwt.Role(u.Role)
	switch in.Channel {
	case "admin":
		if role != jwt.RoleSuperAdmin {
			return nil, ErrCodeRoleMismatch, errors.New("当前账号不是超级管理员,请使用企业端登录")
		}
	case "portal":
		if role != jwt.RoleOrgAdmin && role != jwt.RoleOrgUser {
			return nil, ErrCodeRoleMismatch, errors.New("当前账号不是企业用户,请使用对应入口登录")
		}
		// 入口归属隔离(由系统开关 EnforceEntrance 控制,默认关闭以安全灰度):
		//   - 超管直属(parent_agent_id=0)→ 只能走平台中心入口(EntranceAgentID=0)
		//   - 代理旗下(parent_agent_id=X)→ 只能走该代理的白标域名入口(EntranceAgentID=X)
		// 防止超管直属客户从代理域名登录、或代理客户从中心登录而混淆归属。
		if in.EnforceEntrance {
			var parentAgentID int64
			res := s.db.Table("organizations").Select("parent_agent_id").
				Where("id = ?", u.TenantID).Scan(&parentAgentID)
			if res.Error != nil {
				return nil, "", res.Error
			}
			// 查不到组织(数据异常)不 fail-open 到"中心直属",直接按入口不匹配拒绝。
			if res.RowsAffected == 0 {
				return nil, ErrCodeWrongEntrance, errWrongEntrance
			}
			if parentAgentID != in.EntranceAgentID {
				// 灰度降级:代理尚未配置可解析入口时,其旗下企业暂允许走中心(EntranceAgentID=0),
				// 以免一刀切隔离把"代理没配域名"的存量客户锁死;代理配好域名后该豁免自动消失。
				degradeOpen := in.EntranceAgentID == 0 && parentAgentID > 0 &&
					s.agentHasEntrance != nil && !s.agentHasEntrance(parentAgentID)
				if !degradeOpen {
					return nil, ErrCodeWrongEntrance, errWrongEntrance
				}
			}
		}
	case "agent":
		if role != jwt.RoleAgentAdmin && role != jwt.RoleAgentUser {
			return nil, ErrCodeRoleMismatch, errors.New("当前账号不是代理用户,请使用对应入口登录")
		}
	}

	_ = s.users.MarkLogin(u.ID, in.IP)

	return &AuthenticatedUser{
		Role:           role,
		SessionVersion: u.SessionVersion,
		User: UserView{
			ID:          u.ID,
			TenantID:    u.TenantID,
			Username:    u.Username,
			Email:       u.Email,
			Role:        u.Role,
			DisplayName: u.DisplayName,
			AvatarURL:   u.AvatarURL,
		},
	}, "", nil
}

// errWrongEntrance 入口归属不匹配的统一提示:不暴露该企业归属哪个渠道/代理,
// 只引导联系其服务商获取正确的登录网址。
var errWrongEntrance = errors.New("无法从当前入口登录,请联系您的服务商获取专属登录网址")

// Logout 把 token 加进 Redis 黑名单直到原 ttl 过期。
func (s *Service) Logout(ctx context.Context, token string) error {
	claims, err := s.signer.Parse(token)
	if err != nil {
		return nil // 已失效则视为登出成功
	}
	if s.rdb == nil {
		return nil
	}
	exp := time.Until(claims.ExpiresAt.Time)
	if exp <= 0 {
		return nil
	}
	return s.rdb.Set(ctx, blacklistKey(token), "1", exp).Err()
}

// IsBlacklisted 中间件鉴权时调用。
func (s *Service) IsBlacklisted(ctx context.Context, token string) bool {
	if s.rdb == nil {
		return false
	}
	n, _ := s.rdb.Exists(ctx, blacklistKey(token)).Result()
	return n > 0
}

// Parse 暴露 signer.Parse 给中间件用,避免中间件直接持有 signer。
func (s *Service) Parse(token string) (*jwt.GeoClaims, error) {
	return s.signer.Parse(token)
}

// IsSessionCurrent 用数据库中的用户状态与会话版本校验 JWT。
//
// 该检查刻意不做缓存：停用、重置密码或改变角色后，旧 token 必须在下一次请求
// 立即失效。迁移前签发的 token 没有 ver 字段，解析值为 0；只要用户当前版本仍为
// 默认 0 就继续兼容，一旦发生上述安全变更即失效。
func (s *Service) IsSessionCurrent(ctx context.Context, claims *jwt.GeoClaims) bool {
	if claims == nil || claims.UserID <= 0 {
		return false
	}
	var current user.User
	err := s.db.WithContext(ctx).
		Select("id", "tenant_id", "role", "status", "session_version").
		First(&current, claims.UserID).Error
	if err != nil {
		return false
	}
	return sessionMatches(&current, claims)
}

func sessionMatches(current *user.User, claims *jwt.GeoClaims) bool {
	return current != nil && claims != nil &&
		current.ID == claims.UserID &&
		current.Status == 1 &&
		current.TenantID == claims.TenantID &&
		current.Role == claims.Role &&
		current.SessionVersion == claims.SessionVersion
}

// ttlFor 根据 channel 选 TTL。
func (s *Service) ttlFor(channel string) time.Duration {
	if channel == "admin" {
		return s.adminTTL
	}
	return s.portalTTL
}

func blacklistKey(token string) string {
	// 用 token 的尾段做 key,避免 token 全长(可能 > 512)放进 redis key
	if len(token) > 32 {
		return "geo:auth:bl:" + token[len(token)-32:]
	}
	return "geo:auth:bl:" + token
}
