// Package jwt 提供本系统的 JWT 签发与校验。
//
// 设计：
//   - 单 secret（HS256），每个 token 携带 user_id / tenant_id / role
//   - Issuer 固定为 config.JWT.Issuer
//   - Subject = user_id (string)
//   - 业务 claim 字段独立放在 GeoClaims，便于扩展
package jwt

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
)

// Role 角色枚举。super_admin 走 admin SPA;org_* 走 portal SPA;agent_* 走 agent SPA。
type Role string

const (
	RoleSuperAdmin Role = "super_admin"
	RoleOrgAdmin   Role = "org_admin"
	RoleOrgUser    Role = "org_user"
	RoleAgentAdmin Role = "agent_admin" // 代理管理员(org_type=agent 的租户)
	RoleAgentUser  Role = "agent_user"  // 代理普通成员
)

// Valid 校验 role 字符串是否合法。
func (r Role) Valid() bool {
	switch r {
	case RoleSuperAdmin, RoleOrgAdmin, RoleOrgUser, RoleAgentAdmin, RoleAgentUser:
		return true
	}
	return false
}

// GeoClaims 业务自定义 claim。
//
// Impersonator > 0 表示这是超管"代入企业"签发的临时 token:
//   - UserID / TenantID / Role 反映"被代入的身份"(用于业务逻辑沿用同一份代码)
//   - Impersonator 反映"代入者超管的 user_id",前端用它显示提示条 & 提供退出入口
//
// portal 路由组照常走 RoleOrgAdmin/OrgUser 鉴权;impersonation 不引入新角色,降低改动面。
type GeoClaims struct {
	UserID   int64  `json:"uid"`
	TenantID int64  `json:"tid"`
	Role     string `json:"role"`
	// SessionVersion 与 users.session_version 对齐。停用、重置密码或改角色时，
	// 数据库版本递增，已签发 token 会在下一次鉴权时立即失效。老 token 没有
	// ver 字段，解码后为 0，与迁移默认值兼容。
	SessionVersion uint64 `json:"ver,omitempty"`
	Impersonator   int64  `json:"imp,omitempty"`
	gojwt.RegisteredClaims
}

// Signer 持有签发/校验所需的密钥与默认配置。
type Signer struct {
	secret []byte
	issuer string
}

// New 构造 Signer。secret 不能为空字符串。
func New(secret, issuer string) (*Signer, error) {
	if secret == "" {
		return nil, errors.New("jwt secret is empty")
	}
	if issuer == "" {
		issuer = "geo-server"
	}
	return &Signer{secret: []byte(secret), issuer: issuer}, nil
}

// Sign 签发 token。ttl 必须 > 0。
func (s *Signer) Sign(uid, tid int64, role Role, ttl time.Duration) (string, error) {
	return s.SignVersioned(uid, tid, role, 0, ttl)
}

// SignVersioned 签发携带用户会话版本的普通 token。
func (s *Signer) SignVersioned(uid, tid int64, role Role, sessionVersion uint64, ttl time.Duration) (string, error) {
	return s.SignImpersonatedVersioned(uid, tid, role, sessionVersion, 0, ttl)
}

// SignVersionedAudience signs a token scoped to a non-Portal audience such as
// the desktop device API. Audience-scoped tokens are rejected by Parse and by
// parsers requiring a different audience.
func (s *Signer) SignVersionedAudience(uid, tid int64, role Role, sessionVersion uint64, audience string, ttl time.Duration) (string, error) {
	return s.sign(uid, tid, role, sessionVersion, 0, audience, ttl)
}

// SignImpersonated 签发 token,可携带 impersonator(超管代入企业时用)。
// impersonatorUID = 0 等价于普通登录 token。
func (s *Signer) SignImpersonated(uid, tid int64, role Role, impersonatorUID int64, ttl time.Duration) (string, error) {
	return s.SignImpersonatedVersioned(uid, tid, role, 0, impersonatorUID, ttl)
}

// SignImpersonatedVersioned 签发携带用户会话版本的代入 token。
func (s *Signer) SignImpersonatedVersioned(uid, tid int64, role Role, sessionVersion uint64, impersonatorUID int64, ttl time.Duration) (string, error) {
	return s.sign(uid, tid, role, sessionVersion, impersonatorUID, "", ttl)
}

func (s *Signer) sign(uid, tid int64, role Role, sessionVersion uint64, impersonatorUID int64, audience string, ttl time.Duration) (string, error) {
	if !role.Valid() {
		return "", fmt.Errorf("invalid role: %s", role)
	}
	if ttl <= 0 {
		return "", errors.New("ttl must be positive")
	}
	jtiBytes := make([]byte, 16)
	if _, err := rand.Read(jtiBytes); err != nil {
		return "", fmt.Errorf("generate token id: %w", err)
	}
	now := time.Now()
	claims := &GeoClaims{
		UserID:         uid,
		TenantID:       tid,
		Role:           string(role),
		SessionVersion: sessionVersion,
		Impersonator:   impersonatorUID,
		RegisteredClaims: gojwt.RegisteredClaims{
			Issuer:    s.issuer,
			Subject:   fmt.Sprintf("%d", uid),
			ID:        base64.RawURLEncoding.EncodeToString(jtiBytes),
			IssuedAt:  gojwt.NewNumericDate(now),
			NotBefore: gojwt.NewNumericDate(now),
			ExpiresAt: gojwt.NewNumericDate(now.Add(ttl)),
		},
	}
	if strings.TrimSpace(audience) != "" {
		claims.Audience = gojwt.ClaimStrings{strings.TrimSpace(audience)}
	}
	t := gojwt.NewWithClaims(gojwt.SigningMethodHS256, claims)
	return t.SignedString(s.secret)
}

// Parse 校验 token 并返回 claims。
func (s *Signer) Parse(token string) (*GeoClaims, error) {
	return s.parse(token, "")
}

// ParseAudience verifies issuer, signature, expiry and the exact required
// audience. It is used by the desktop token boundary and must not be replaced
// with the ordinary Portal parser.
func (s *Signer) ParseAudience(token, audience string) (*GeoClaims, error) {
	if strings.TrimSpace(audience) == "" {
		return nil, errors.New("audience is required")
	}
	return s.parse(token, strings.TrimSpace(audience))
}

func (s *Signer) parse(token, audience string) (*GeoClaims, error) {
	claims := &GeoClaims{}
	options := []gojwt.ParserOption{gojwt.WithIssuer(s.issuer), gojwt.WithValidMethods([]string{gojwt.SigningMethodHS256.Alg()})}
	if audience != "" {
		options = append(options, gojwt.WithAudience(audience))
	}
	t, err := gojwt.ParseWithClaims(token, claims, func(t *gojwt.Token) (any, error) {
		if _, ok := t.Method.(*gojwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return s.secret, nil
	}, options...)
	if err != nil {
		return nil, err
	}
	if !t.Valid {
		return nil, errors.New("invalid token")
	}
	if !Role(claims.Role).Valid() {
		return nil, fmt.Errorf("invalid role in claims: %s", claims.Role)
	}
	if audience == "" && len(claims.Audience) != 0 {
		return nil, errors.New("audience-scoped token is not a portal token")
	}
	return claims, nil
}
