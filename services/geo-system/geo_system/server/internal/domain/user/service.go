// Package user 管理用户与五角色(跨"平台 / 企业 / 代理"三域)。
//
// 五角色：
//   - super_admin:            平台超管 (tenant_id=0)
//   - org_admin / org_user:   企业域 (tenant_id = org_type='enterprise' 的组织)
//   - agent_admin / agent_user: 代理域 (tenant_id = org_type='agent' 的组织)
//
// 同一张 users 表承载三域账号,role 与所属组织 org_type 必须配对:
// agent_* 只能落在代理组织,org_* 只能落在企业组织。Create 是所有建号入口的
// 唯一收口点,在此做 role↔org_type 一致性校验(见 SetOrgTypeResolver / Create)。
// 任何按"业务用户"做的列表/计数都应按 role 区分域,不能用 tenant_id>0 近似。
//
// 密码用 bcrypt cost=12 存储。
package user

import (
	"errors"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

// User 用户(对应 SQL 表 users)。
type User struct {
	ID             int64          `gorm:"primaryKey" json:"id"`
	TenantID       int64          `gorm:"not null;default:0" json:"tenant_id"`
	Username       string         `gorm:"size:80;not null" json:"username"`
	Email          string         `gorm:"size:120;not null;default:''" json:"email"`
	Phone          string         `gorm:"size:40;not null;default:''" json:"phone"`
	PasswordHash   string         `gorm:"size:120;not null" json:"-"`
	Role           string         `gorm:"size:20;not null" json:"role"`
	DisplayName    string         `gorm:"size:120;not null;default:''" json:"display_name"`
	AvatarURL      string         `gorm:"size:255;not null;default:''" json:"avatar_url"`
	Status         int8           `gorm:"not null;default:1" json:"status"`
	SessionVersion uint64         `gorm:"not null;default:0" json:"-"`
	LastLoginAt    *time.Time     `json:"last_login_at,omitempty"`
	LastLoginIP    string         `gorm:"size:45;not null;default:''" json:"last_login_ip"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
	DeletedAt      gorm.DeletedAt `gorm:"index" json:"-"`

	// GeneratedPassword 非持久化:仅当创建时未提供密码、由系统自动生成时,在创建响应里回显一次(明文)。
	// 库内只存 bcrypt 哈希,该字段绝不入库(gorm:"-")、平时不出现(omitempty)。
	GeneratedPassword string `gorm:"-" json:"generated_password,omitempty"`
}

func (User) TableName() string { return "users" }

// 唯一性冲突的友好错误（handler 直接把 .Error() 回给前端，无需再翻译 MySQL 原文）。
//
// 注意：现有 (xxx, deleted_at) 复合唯一索引对活跃行（deleted_at=NULL）不生效，
// 故 Create 在插入前做一次活跃行预检，这是当前唯一真正能拦重复的防线；
// 待"仅活跃行唯一"的生成列索引上线后，DB 约束成为硬兜底，预检负责给友好提示。
var (
	ErrEmailTaken    = errors.New("该邮箱已被使用")
	ErrUsernameTaken = errors.New("该账号名在所属组织内已存在")
)

// mapDupErr 把数据库唯一索引冲突（1062 Duplicate entry）按命中的索引名映射为友好错误，
// 作为预检之后的并发兜底。用字符串匹配以避免领域层耦合具体数据库驱动。
func mapDupErr(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if !strings.Contains(msg, "Duplicate entry") && !errors.Is(err, gorm.ErrDuplicatedKey) {
		return err
	}
	switch {
	case strings.Contains(msg, "email"):
		return ErrEmailTaken
	case strings.Contains(msg, "username"):
		return ErrUsernameTaken
	default:
		return err
	}
}

// CreateInput 创建参数。密码必填且明文,这里 bcrypt。
type CreateInput struct {
	TenantID    int64
	Username    string
	Email       string
	Password    string
	Role        jwt.Role
	DisplayName string
}

// ListOpts 列表查询参数。
type ListOpts struct {
	TenantID     *int64   // nil=不限(超管列表用);非 nil 强制按租户过滤
	Role         string   // 精确匹配单个角色
	ExcludeRoles []string // 排除这些角色(超管"企业用户管理"用它默认剔除代理域 agent_*)
	Keyword      string
	Status       *int8
	Page         int
	PageSize     int
}

// Service 用户域服务。
type Service struct {
	db                 *gorm.DB
	accountSyncEnqueue func(tx *gorm.DB, userID int64) error
	// orgTypeOf 取某租户的 org_type;由 app 装配时注入(回调而非直接依赖 tenant 包,避免包循环依赖)。
	// 为 nil 时 Create 跳过 role↔org_type 一致性校验(降级,不阻断建号)。
	orgTypeOf func(tenantID int64) (string, error)
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

// SetAccountSyncEnqueuer records account changes in the caller's transaction.
func (s *Service) SetAccountSyncEnqueuer(fn func(tx *gorm.DB, userID int64) error) {
	s.accountSyncEnqueue = fn
}

func (s *Service) enqueueAccount(tx *gorm.DB, id int64) error {
	if s.accountSyncEnqueue == nil {
		return nil
	}
	return s.accountSyncEnqueue(tx, id)
}

// SetOrgTypeResolver 注入"按租户 id 取 org_type"的回调,启用建号时的 role↔org_type 一致性校验。
func (s *Service) SetOrgTypeResolver(fn func(tenantID int64) (string, error)) { s.orgTypeOf = fn }

// Create 新建用户。
func (s *Service) Create(in CreateInput) (*User, error) {
	in.Username = strings.TrimSpace(in.Username)
	// email 统一小写规范化,避免 Alice@x.com 与 alice@x.com 绕过唯一性(与 signup 一致)。
	in.Email = strings.ToLower(strings.TrimSpace(in.Email))
	// username 留空时回落用邮箱作账号名:邮箱全局唯一,天然不会与同租户其它账号撞名,
	// 免去手填一个还要保证唯一的账号名(超管/代理建号减负)。
	if in.Username == "" {
		in.Username = in.Email
	}
	if in.Username == "" || in.Password == "" {
		return nil, errors.New("username and password required")
	}
	if !in.Role.Valid() {
		return nil, errors.New("invalid role")
	}
	if in.Role == jwt.RoleSuperAdmin && in.TenantID != 0 {
		return nil, errors.New("super_admin must have tenant_id=0")
	}
	if in.Role != jwt.RoleSuperAdmin && in.TenantID <= 0 {
		return nil, errors.New("non-super_admin must have tenant_id>0")
	}
	// role 与所属组织 org_type 必须配对:agent_* 只能在代理组织,org_* 只能在企业组织。
	// 这是"代理 / 企业"两域在 users 表里的唯一隔离点,防止造出登录后归属错乱的错配账号。
	if in.Role != jwt.RoleSuperAdmin && s.orgTypeOf != nil {
		ot, err := s.orgTypeOf(in.TenantID)
		if err != nil {
			return nil, errors.New("所属组织不存在")
		}
		switch in.Role {
		case jwt.RoleAgentAdmin, jwt.RoleAgentUser:
			if ot != "agent" {
				return nil, errors.New("代理角色只能归属代理组织")
			}
		case jwt.RoleOrgAdmin, jwt.RoleOrgUser:
			if ot != "enterprise" {
				return nil, errors.New("企业角色只能归属企业组织")
			}
		}
	}
	// 插入前预检活跃行重复（现有 DB 唯一约束对活跃行不生效，这里是主要防线）。
	// email 为空不参与唯一性（历史上允许空邮箱账号）。
	if in.Email != "" {
		if _, err := s.GetByEmail(in.Email); err == nil {
			return nil, ErrEmailTaken
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	if _, err := s.GetByUsername(in.TenantID, in.Username); err == nil {
		return nil, ErrUsernameTaken
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), 12)
	if err != nil {
		return nil, err
	}
	display := strings.TrimSpace(in.DisplayName)
	if display == "" {
		display = in.Username
	}
	u := &User{
		TenantID:     in.TenantID,
		Username:     in.Username,
		Email:        in.Email,
		PasswordHash: string(hash),
		Role:         string(in.Role),
		DisplayName:  display,
		Status:       1,
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(u).Error; err != nil {
			return err
		}
		return s.enqueueAccount(tx, u.ID)
	}); err != nil {
		return nil, mapDupErr(err)
	}
	return u, nil
}

// SetPassword 重置密码(管理员操作)。
func (s *Service) SetPassword(id int64, newPassword string) error {
	if newPassword == "" {
		return errors.New("password required")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), 12)
	if err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&User{}).Where("id = ?", id).Updates(map[string]any{
			"password_hash": string(hash), "session_version": gorm.Expr("session_version + 1"), "updated_at": time.Now(),
		})
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		return s.enqueueAccount(tx, id)
	})
}

// SetStatus 启停用户。
func (s *Service) SetStatus(id int64, status int8) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&User{}).Where("id = ?", id).Updates(map[string]any{
			"status": status, "session_version": gorm.Expr("session_version + 1"), "updated_at": time.Now(),
		})
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		return s.enqueueAccount(tx, id)
	})
}

// SetRole 改用户角色。仅更新 role 列;角色合法性与"跨域提权"防护由调用方(handler)负责,
// 例如代理改企业子账号角色时只允许在 org_admin/org_user 间切换,绝不可改成 agent_*/super_admin。
func (s *Service) SetRole(id int64, role jwt.Role) error {
	if !role.Valid() {
		return errors.New("invalid role")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&User{}).Where("id = ? AND role <> ?", id, string(role)).Updates(map[string]any{
			"role": string(role), "session_version": gorm.Expr("session_version + 1"), "updated_at": time.Now(),
		})
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		return s.enqueueAccount(tx, id)
	})
}

// Delete 软删。
func (s *Service) Delete(id int64) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Delete(&User{}, id).Error; err != nil {
			return err
		}
		return s.enqueueAccount(tx, id)
	})
}

// Get 取单个用户。
func (s *Service) Get(id int64) (*User, error) {
	var u User
	if err := s.db.First(&u, id).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

// GetByUsername 用 tenant_id + username 查(老接口,保留给后续可能场景)。
// 登录已切到 GetByEmail。
func (s *Service) GetByUsername(tenantID int64, username string) (*User, error) {
	var u User
	if err := s.db.Where("tenant_id = ? AND username = ?", tenantID, username).First(&u).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

// GetByEmail 用全局唯一 email 查用户(登录用)。
//
// email 在 0002 migration 后全局 UNIQUE,登录不再需要先选租户。
// 拿到的 user.TenantID 决定后续业务上下文。
func (s *Service) GetByEmail(email string) (*User, error) {
	var u User
	if err := s.db.Where("email = ?", email).First(&u).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

// List 分页列表。
func (s *Service) List(opts ListOpts) ([]User, int64, error) {
	q := s.db.Model(&User{})
	if opts.TenantID != nil {
		q = q.Where("tenant_id = ?", *opts.TenantID)
	}
	if opts.Role != "" {
		q = q.Where("role = ?", opts.Role)
	}
	if len(opts.ExcludeRoles) > 0 {
		q = q.Where("role NOT IN ?", opts.ExcludeRoles)
	}
	if opts.Status != nil {
		q = q.Where("status = ?", *opts.Status)
	}
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		like := "%" + k + "%"
		q = q.Where("username LIKE ? OR email LIKE ? OR display_name LIKE ?", like, like, like)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 || opts.PageSize > 200 {
		opts.PageSize = 20
	}
	var rows []User
	err := q.Order("id DESC").Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}

// VerifyPassword bcrypt 比对(登录用)。
func VerifyPassword(hash, plain string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) == nil
}

// MarkLogin 更新最后登录时间与 IP(登录成功后)。
func (s *Service) MarkLogin(id int64, ip string) error {
	now := time.Now()
	return s.db.Model(&User{}).Where("id = ?", id).Updates(map[string]any{
		"last_login_at": now,
		"last_login_ip": ip,
		"updated_at":    now,
	}).Error
}
