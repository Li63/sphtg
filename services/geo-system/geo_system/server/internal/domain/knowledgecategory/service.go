// Package knowledgecategory 管理「企业自定义知识库分类」。
//
// 设计(与 imagecategory / articlecategory 完全对齐):
//   - 每个企业自行维护;同租户内 name 去重靠 Create/Update 的 count 预检。
//     ⚠ 表上的 uk_tenant_name_alive(tenant_id,name,deleted_at) 对活跃行(deleted_at=NULL)不生效
//     (MySQL 多个 NULL 互不相等),并发/双击下仍可能落两条同名活跃分类(同 [[user-uniqueness-null-index-noop]]);
//     前端建按钮带 loading 防双击,真要 DB 强约束需改「仅活跃行唯一的生成列」。该唯一键的实际作用是允许软删后重建同名。
//   - 软删;删除前把引用此分类的 knowledge_items.category_id 重置为 0(回到默认分类),不丢知识
//   - category_id = 0 是「默认分类」虚拟桶,不在本表建行 → 不可删除 / 不可改名,
//     由 handler 在列表里固定置顶展示;本服务只管理 id>0 的真实分类
package knowledgecategory

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// DefaultCategoryID 默认分类的虚拟 id。knowledge_items.category_id=0 即归属默认分类。
const DefaultCategoryID int64 = 0

// Category 数据模型(表 knowledge_categories)。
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

func (Category) TableName() string { return "knowledge_categories" }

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
// 供生成 / 上传知识时校验所选分类合法。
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

// ItemCounts 返回每个分类(含默认分类 key=0)的知识条目数。
// 用 Table 直查 knowledge_items,避免与 knowledge 域产生包级循环依赖。
func (s *Service) ItemCounts(tenantID int64) (map[int64]int64, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	type row struct {
		CategoryID int64
		N          int64
	}
	var rows []row
	if err := s.db.Table("knowledge_items").
		Select("category_id, COUNT(*) AS n").
		Where("tenant_id = ? AND deleted_at IS NULL", tenantID).
		Group("category_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, r := range rows {
		out[r.CategoryID] = r.N
	}
	return out, nil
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
	if len([]rune(in.Description)) > 200 {
		return errors.New("分类说明过长(最多 200 字)")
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

// EnsureByName 取(或创建)指定名称的分类,返回其 id。
//
// 已存在同名(活跃)分类则复用;并发/双击下 Create 撞「已存在同名分类」时重查一次拿 id。
// 给「一键插入默认知识库 / 新建企业自动播种」把模板分类名(品牌/案例/服务)解析成 category_id 复用,
// 避免在多处复制粘贴 List→匹配→Create 逻辑。
//
// 已知接受的并发缺口:(tenant_id,name,deleted_at) 唯一键对活跃行(NULL)在 MySQL 不生效
// (见 [[user-uniqueness-null-index-noop]]),跨客户端同时 ensure 极小概率落两条同名活跃分类
// (其一 0 条目、孤立无害,不丢知识 / 不破隔离)。此处不额外加锁,保持轻量。
func (s *Service) EnsureByName(tenantID, userID int64, name string) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, errors.New("name required")
	}
	cats, err := s.List(tenantID)
	if err != nil {
		return 0, err
	}
	for _, c := range cats {
		if c.Name == name {
			return c.ID, nil
		}
	}
	cat := &Category{TenantID: tenantID, Name: name, CreatedBy: userID}
	if err := s.Create(cat); err != nil {
		// 并发/双击下可能撞「已存在同名分类」,重查一次拿到 id。
		if cats2, e2 := s.List(tenantID); e2 == nil {
			for _, c := range cats2 {
				if c.Name == name {
					return c.ID, nil
				}
			}
		}
		return 0, err
	}
	return cat.ID, nil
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
	if desc, ok := filtered["description"].(string); ok && len([]rune(desc)) > 200 {
		return errors.New("分类说明过长(最多 200 字)")
	}
	if len(filtered) == 0 {
		return nil
	}
	filtered["updated_at"] = time.Now()
	res := s.db.Model(&Category{}).
		Where("tenant_id = ? AND id = ?", tenantID, id).Updates(filtered)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("分类不存在")
	}
	return nil
}

// Delete 软删某用户分类。删除前把引用此分类的 knowledge_items.category_id 重置为 0,
// 整段走事务:要么知识条目全部转移 + 分类删除,要么都不动,杜绝悬挂引用。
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
		// 1. 该分类下知识条目转移到默认分类(0)。用 Table 直接 update,绕过软删模型也能命中。
		if err := tx.Table("knowledge_items").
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
