// Package imagecategory 管理「企业自定义图库分类」。
//
// 设计(与 articlecategory 对齐):
//   - 每个企业自行维护;同租户内 name 唯一(count 预检 + 唯一索引兜底)
//   - 软删;删除前把引用此分类的 media_items.category_id 重置为 0(回到默认分类),不丢图
//   - category_id = 0 是「默认分类」虚拟桶,不在本表建行 → 不可删除 / 不可改名,
//     由 handler 在列表里固定置顶展示;本服务只管理 id>0 的真实分类
package imagecategory

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// DefaultCategoryID 默认分类的虚拟 id。media_items.category_id=0 即归属默认分类。
const DefaultCategoryID int64 = 0

// Category 数据模型(表 image_categories)。
type Category struct {
	ID          int64          `gorm:"primaryKey" json:"id"`
	TenantID    int64          `gorm:"not null" json:"tenant_id"`
	Name        string         `gorm:"size:60;not null" json:"name"`
	Description string         `gorm:"size:200;not null;default:''" json:"description"`
	SortOrder   int            `gorm:"not null;default:0" json:"sort_order"`
	CreatedBy   int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	DeletedAt   gorm.DeletedAt `gorm:"index" json:"-"`
}

func (Category) TableName() string { return "image_categories" }

// Service 持久化层。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

// List 列出企业全部用户分类(按 sort_order 升序;不含默认分类虚拟桶)。
func (s *Service) List(tenantID int64) ([]Category, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var rows []Category
	err := s.db.Where("tenant_id = ?", tenantID).
		Order("sort_order ASC, id ASC").Find(&rows).Error
	return rows, err
}

// Get 单查(强租户隔离)。
func (s *Service) Get(tenantID, id int64) (*Category, error) {
	if tenantID <= 0 || id <= 0 {
		return nil, errors.New("tenant_id and id required")
	}
	var c Category
	if err := s.db.Where("tenant_id = ?", tenantID).First(&c, id).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

// Exists 校验某分类 id 是否属于该租户。id=0(默认分类)恒为 true。
// 供生成文章「从图库分类选图」时校验所选分类合法。
func (s *Service) Exists(tenantID, id int64) (bool, error) {
	if tenantID <= 0 {
		return false, errors.New("tenant_id required")
	}
	if id == DefaultCategoryID {
		return true, nil
	}
	var n int64
	if err := s.db.Model(&Category{}).
		Where("tenant_id = ? AND id = ?", tenantID, id).Count(&n).Error; err != nil {
		return false, err
	}
	return n > 0, nil
}

// Create 新建。同名查重。
func (s *Service) Create(in *Category) error {
	if in.TenantID <= 0 {
		return errors.New("tenant_id required")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return errors.New("name required")
	}
	if len([]rune(in.Name)) > 60 {
		return errors.New("分类名过长(最多 60 字)")
	}
	var dup int64
	if err := s.db.Model(&Category{}).
		Where("tenant_id = ? AND name = ?", in.TenantID, in.Name).
		Count(&dup).Error; err != nil {
		return err
	}
	if dup > 0 {
		return errors.New("已存在同名分类")
	}
	return s.db.Create(in).Error
}

// Update 改 name/description/sort_order(默认分类 id=0 不会进到这里)。
func (s *Service) Update(tenantID, id int64, updates map[string]any) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	allowed := map[string]bool{"name": true, "description": true, "sort_order": true}
	filtered := make(map[string]any, len(updates))
	for k, v := range updates {
		if allowed[k] {
			filtered[k] = v
		}
	}
	if name, ok := filtered["name"].(string); ok {
		name = strings.TrimSpace(name)
		if name == "" {
			return errors.New("分类名不能为空")
		}
		if len([]rune(name)) > 60 {
			return errors.New("分类名过长(最多 60 字)")
		}
		var dup int64
		if err := s.db.Model(&Category{}).
			Where("tenant_id = ? AND name = ? AND id <> ?", tenantID, name, id).
			Count(&dup).Error; err != nil {
			return err
		}
		if dup > 0 {
			return errors.New("已存在同名分类")
		}
		filtered["name"] = name
	}
	if len(filtered) == 0 {
		return nil
	}
	filtered["updated_at"] = time.Now()
	return s.db.Model(&Category{}).
		Where("tenant_id = ? AND id = ?", tenantID, id).Updates(filtered).Error
}

// Delete 软删某用户分类。删除前把引用此分类的 media_items.category_id 重置为 0(回到默认分类),
// 整段走事务:要么图片全部转移 + 分类删除,要么都不动,杜绝「分类没了但图片悬挂在已删 id」。
//
// 拒绝删除默认分类(id<=0):默认分类是虚拟桶,无可删对象。
func (s *Service) Delete(tenantID, id int64) error {
	if tenantID <= 0 {
		return errors.New("tenant_id required")
	}
	if id <= DefaultCategoryID {
		return errors.New("默认分类不可删除")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		// 1. 该分类下图片转移到默认分类(0)。用 Table 直接 update,绕过 media 软删模型也能命中。
		if err := tx.Table("media_items").
			Where("tenant_id = ? AND category_id = ?", tenantID, id).
			Update("category_id", DefaultCategoryID).Error; err != nil {
			return err
		}
		// 2. 软删分类。
		res := tx.Where("tenant_id = ?", tenantID).Delete(&Category{}, id)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errors.New("分类不存在")
		}
		return nil
	})
}

// IsErrNotFound 暴露 gorm 错误判断。
func IsErrNotFound(err error) bool { return errors.Is(err, gorm.ErrRecordNotFound) }
