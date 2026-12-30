// Package stationgroup 是 GEO 中心的「站群」控制面域：
// 管理站群接入账号(url+key，加密存储)，并作为调用 web_group 实例授权 API 的出口。
//
// web_group 是可部署的站群产品；GEO 通过账号(base_url+api_key)对接一个或多个实例。
// 代理能否配置/使用站群，由功能闸控制(见 P3)；账号 key 经 master_key(AAD=station-group)加密，永不下发前端。
package stationgroup

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/pricing"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"github.com/yuanxujie/geo-system/internal/pkg/safehttp"
)

// cipherAAD 域分隔：站群 api_key 密文只能被同 AAD 的解密器解开。
const cipherAAD = "station-group"

// 归属范围。
const (
	ScopeCentral = "central"
	ScopeAgent   = "agent"
	ScopeNode    = "node"
)

// Account 站群接入账号(url+key)。
type Account struct {
	ID           int64          `gorm:"primaryKey" json:"id"`
	OwnerScope   string         `gorm:"column:owner_scope" json:"owner_scope"`
	OwnerID      int64          `gorm:"column:owner_id" json:"owner_id"`
	Name         string         `gorm:"column:name" json:"name"`
	BaseURL      string         `gorm:"column:base_url" json:"base_url"`
	APIKeyCipher string         `gorm:"column:api_key_cipher" json:"-"` // 绝不外发
	Status       int8           `gorm:"column:status" json:"status"`
	LastHealthAt *time.Time     `gorm:"column:last_health_at" json:"last_health_at"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
	DeletedAt    gorm.DeletedAt `gorm:"index" json:"-"`
}

// TableName 指定表名。
func (Account) TableName() string { return "station_group_accounts" }

// Service 站群账号域服务。
type Service struct {
	db           *gorm.DB
	cipher       *crypto.Cipher
	allowedHosts []string
	pricing      *pricing.Service
}

// NewService 构造。allowedHosts 仅供显式开发环境白名单使用。
func NewService(db *gorm.DB, c *crypto.Cipher, allowedHosts ...string) *Service {
	return &Service{db: db, cipher: c, allowedHosts: append([]string(nil), allowedHosts...)}
}

func (s *Service) SetPricing(p *pricing.Service) { s.pricing = p }

// SaveInput 建/改账号入参。
type SaveInput struct {
	ID         int64
	OwnerScope string
	OwnerID    int64
	Name       string
	BaseURL    string
	PlainKey   string // 明文 api_key；改账号时留空 = 不改 key
	Status     *int8
}

// Save 新建或更新账号（按归属隔离由调用方保证）。
func (s *Service) Save(in SaveInput) (*Account, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if in.Name == "" || in.BaseURL == "" {
		return nil, errors.New("name 与 base_url 必填")
	}
	if err := safehttp.ValidateURL(in.BaseURL, safehttp.Options{
		RequireHTTPS: true,
		AllowedHosts: s.allowedHosts,
	}); err != nil {
		return nil, fmt.Errorf("base_url %w", err)
	}

	if in.ID == 0 {
		if in.PlainKey == "" {
			return nil, errors.New("新建账号须提供 api_key")
		}
		ct, err := s.cipher.EncryptWithAAD([]byte(in.PlainKey), []byte(cipherAAD))
		if err != nil {
			return nil, err
		}
		acc := &Account{
			OwnerScope:   in.OwnerScope,
			OwnerID:      in.OwnerID,
			Name:         in.Name,
			BaseURL:      in.BaseURL,
			APIKeyCipher: ct,
			Status:       1,
		}
		if err := s.db.Create(acc).Error; err != nil {
			return nil, err
		}
		return acc, nil
	}

	var acc Account
	if err := s.db.First(&acc, in.ID).Error; err != nil {
		return nil, err
	}
	// 归属校验：不允许跨归属改。
	if in.OwnerScope != "" && (acc.OwnerScope != in.OwnerScope || acc.OwnerID != in.OwnerID) {
		return nil, errors.New("无权修改该账号")
	}
	acc.Name = in.Name
	acc.BaseURL = in.BaseURL
	if in.PlainKey != "" {
		ct, err := s.cipher.EncryptWithAAD([]byte(in.PlainKey), []byte(cipherAAD))
		if err != nil {
			return nil, err
		}
		acc.APIKeyCipher = ct
	}
	if in.Status != nil {
		acc.Status = *in.Status
	}
	if err := s.db.Save(&acc).Error; err != nil {
		return nil, err
	}
	return &acc, nil
}

// List 按归属列账号（不含 key）。
func (s *Service) List(scope string, ownerID int64) ([]Account, error) {
	q := s.db.Order("id desc")
	if scope != "" {
		q = q.Where("owner_scope = ?", scope)
	}
	if scope == ScopeAgent {
		q = q.Where("owner_id = ?", ownerID)
	}
	var rows []Account
	err := q.Find(&rows).Error
	return rows, err
}

// Get 取启用账号，供实际站群调用使用。
func (s *Service) Get(id int64) (*Account, error) {
	var acc Account
	if err := s.db.Where("status = 1").First(&acc, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &acc, nil
}

// GetAny 取账号，不限制启停状态，供管理操作使用。
func (s *Service) GetAny(id int64) (*Account, error) {
	var acc Account
	if err := s.db.First(&acc, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &acc, nil
}

// GetOwned 取账号并校验归属；管理操作允许读取停用账号。
func (s *Service) GetOwned(id int64, scope string, ownerID int64) (*Account, error) {
	acc, err := s.GetAny(id)
	if err != nil || acc == nil {
		return nil, err
	}
	if acc.OwnerScope != scope || (scope == ScopeAgent && acc.OwnerID != ownerID) {
		return nil, errors.New("无权访问该账号")
	}
	return acc, nil
}

// Delete 软删账号（按归属校验后）。
func (s *Service) Delete(id int64, scope string, ownerID int64) error {
	acc, err := s.GetOwned(id, scope, ownerID)
	if err != nil {
		return err
	}
	if acc == nil {
		return errors.New("账号不存在")
	}
	return s.db.Delete(&Account{}, id).Error
}

// ClientFor 由启用账号构造 web_group 授权 API 客户端（解密 key）。
func (s *Service) ClientFor(acc *Account) (*Client, error) {
	if acc == nil || acc.Status != 1 {
		return nil, errors.New("站群账号已停用")
	}
	plain, err := s.cipher.DecryptWithAAD(acc.APIKeyCipher, []byte(cipherAAD))
	if err != nil {
		return nil, err
	}
	return NewClient(acc.BaseURL, string(plain), s.allowedHosts...), nil
}

// MarkHealth 记录最近一次探活时间。
func (s *Service) MarkHealth(id int64, t time.Time) {
	_ = s.db.Model(&Account{}).Where("id = ?", id).Update("last_health_at", t).Error
}
