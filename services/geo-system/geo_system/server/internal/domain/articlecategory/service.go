// Package articlecategory 管理"企业自定义文章分类"。
//
// 设计:
//   - 每个企业自行维护(不预置全局分类)
//   - 同租户内 name 唯一
//   - 软删,删除前如果有文章引用,先把那些 article.category_id 置 0
//   - article_count 是冗余字段,update 文章时维护(暂未做实时同步,看用量再加)
package articlecategory

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Category 数据模型。
type Category struct {
	ID           int64          `gorm:"primaryKey" json:"id"`
	TenantID     int64          `gorm:"not null" json:"tenant_id"`
	Name         string         `gorm:"size:60;not null" json:"name"`
	Description  string         `gorm:"size:200;not null;default:''" json:"description"`
	SortOrder    int            `gorm:"not null;default:0" json:"sort_order"`
	ArticleCount int            `gorm:"not null;default:0" json:"article_count"`
	CreatedBy    int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
	DeletedAt    gorm.DeletedAt `gorm:"index" json:"-"`
}

func (Category) TableName() string { return "article_categories" }

// Service 持久化层。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

// List 列出企业全部分类(按 sort_order 升序)。
//
// article_count 是冗余字段且未做写时同步(给文章设/改分类不回写它),这里在查询时
// 实时聚合各分类下「未软删」的文章数,保证列表展示的数量准确(否则用户归类后仍显示 0)。
func (s *Service) List(tenantID int64) ([]Category, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var rows []Category
	if err := s.db.Where("tenant_id = ?", tenantID).
		Order("sort_order ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	// 实时统计:articles 表按 category_id 分组计数(排除软删行)。
	type catCount struct {
		CategoryID int64
		Cnt        int64
	}
	var counts []catCount
	if err := s.db.Table("articles").
		Select("category_id, COUNT(*) AS cnt").
		Where("tenant_id = ? AND category_id > 0 AND deleted_at IS NULL", tenantID).
		Group("category_id").Scan(&counts).Error; err != nil {
		return nil, err
	}
	cntByCat := make(map[int64]int64, len(counts))
	for _, c := range counts {
		cntByCat[c.CategoryID] = c.Cnt
	}
	for i := range rows {
		rows[i].ArticleCount = int(cntByCat[rows[i].ID])
	}
	return rows, nil
}

// Get 单查。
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

// Create 新建。同名查重。
func (s *Service) Create(in *Category) error {
	if in.TenantID <= 0 {
		return errors.New("tenant_id required")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return errors.New("name required")
	}
	if len(in.Name) > 60 {
		return errors.New("name too long (max 60)")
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

// Update 改 name/description/sort_order。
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
			return errors.New("name cannot be empty")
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

// Delete 软删。删除前把引用此分类的 articles.category_id 重置为 0。
func (s *Service) Delete(tenantID, id int64) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		// 把引用清零
		if err := tx.Table("articles").
			Where("tenant_id = ? AND category_id = ?", tenantID, id).
			Update("category_id", 0).Error; err != nil {
			return err
		}
		// 软删
		res := tx.Where("tenant_id = ?", tenantID).Delete(&Category{}, id)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errors.New("not found")
		}
		return nil
	})
}

// IsErrNotFound 暴露 gorm 错误判断。
func IsErrNotFound(err error) bool { return errors.Is(err, gorm.ErrRecordNotFound) }
