// Package keywordtarget · 关键词矩阵(主词 main / 副词 sub)。
//
// 设计目标:
//   - 每条关键词都是一个"覆盖目标",有 target_count(默认 1000)与 published_count
//   - 通过 IncrPublished(name, n) 在文章发布时累计
//   - 支持 AI 生成候选(由 handler 调用 LLM,这里只持久化)
package keywordtarget

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

const (
	KindMain = "main"
	KindSub  = "sub"
)

// Target 关键词矩阵的一项。
type Target struct {
	ID             int64           `gorm:"primaryKey" json:"id"`
	SeqNo          int64           `gorm:"column:seq_no;not null;default:0" json:"seq_no"` // 每租户展示序号(装饰用,业务仍用 id)
	TenantID       int64           `gorm:"not null" json:"tenant_id"`
	Name           string          `gorm:"size:200;not null" json:"name"`
	Kind           string          `gorm:"size:20;not null;default:'main'" json:"kind"`
	TargetCount    uint            `gorm:"not null;default:1000" json:"target_count"`
	PublishedCount uint            `gorm:"not null;default:0" json:"published_count"`
	Tags           json.RawMessage `gorm:"type:json" json:"tags,omitempty"`
	CreatedBy      int64           `gorm:"not null;default:0" json:"created_by"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	DeletedAt      gorm.DeletedAt  `gorm:"index" json:"-"`
}

func (Target) TableName() string { return "keyword_targets" }

// BeforeCreate 为新关键词目标分配每租户展示序号 seq_no(并发安全,见 pkg/seqno)。
func (t *Target) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &t.SeqNo, t.TenantID, seqno.EntityKeywordTargets)
}

// CreateInput 创建参数。
type CreateInput struct {
	TenantID    int64
	Name        string
	Kind        string
	TargetCount uint
	Tags        json.RawMessage
	CreatedBy   int64
}

// UpdateInput 更新参数。
type UpdateInput struct {
	ID          int64
	TenantID    int64
	Name        *string
	Kind        *string
	TargetCount *uint
	Tags        json.RawMessage
}

// ListOpts 列表参数。
type ListOpts struct {
	TenantID int64
	Kind     string
	Keyword  string
	Page     int
	PageSize int
}

// Service 关键词矩阵域服务。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

func (s *Service) scoped(tenantID int64) *gorm.DB {
	return s.db.Where("tenant_id = ?", tenantID)
}

// List 分页/筛选列表。
func (s *Service) List(opts ListOpts) ([]Target, int64, error) {
	if opts.TenantID <= 0 {
		return nil, 0, errors.New("tenant_id required")
	}
	q := s.scoped(opts.TenantID).Model(&Target{})
	if opts.Kind != "" {
		q = q.Where("kind = ?", opts.Kind)
	}
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		q = q.Where("name LIKE ?", "%"+k+"%")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 || opts.PageSize > 200 {
		opts.PageSize = 50
	}
	var rows []Target
	if err := q.Order("id DESC").
		Offset((opts.Page - 1) * opts.PageSize).
		Limit(opts.PageSize).
		Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// Create 新建。
func (s *Service) Create(in CreateInput) (*Target, error) {
	if in.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, errors.New("name required")
	}
	if in.Kind != KindMain && in.Kind != KindSub {
		in.Kind = KindMain
	}
	if in.TargetCount == 0 {
		in.TargetCount = 1000
	}
	var dup int64
	if err := s.scoped(in.TenantID).Model(&Target{}).
		Where("name = ?", in.Name).Count(&dup).Error; err != nil {
		return nil, err
	}
	if dup > 0 {
		return nil, errors.New("已存在同名关键词")
	}
	t := &Target{
		TenantID:    in.TenantID,
		Name:        in.Name,
		Kind:        in.Kind,
		TargetCount: in.TargetCount,
		Tags:        in.Tags,
		CreatedBy:   in.CreatedBy,
	}
	if err := s.db.Create(t).Error; err != nil {
		return nil, err
	}
	return t, nil
}

// Update 修改。
func (s *Service) Update(in UpdateInput) (*Target, error) {
	if in.ID <= 0 || in.TenantID <= 0 {
		return nil, errors.New("id and tenant_id required")
	}
	updates := map[string]any{"updated_at": time.Now()}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return nil, errors.New("name cannot be empty")
		}
		var dup int64
		if err := s.scoped(in.TenantID).Model(&Target{}).
			Where("name = ? AND id != ?", name, in.ID).Count(&dup).Error; err != nil {
			return nil, err
		}
		if dup > 0 {
			return nil, errors.New("已存在同名关键词")
		}
		updates["name"] = name
	}
	if in.Kind != nil {
		k := *in.Kind
		if k != KindMain && k != KindSub {
			return nil, errors.New("kind must be main/sub")
		}
		updates["kind"] = k
	}
	if in.TargetCount != nil {
		updates["target_count"] = *in.TargetCount
	}
	if in.Tags != nil {
		updates["tags"] = in.Tags
	}
	res := s.scoped(in.TenantID).Model(&Target{}).Where("id = ?", in.ID).Updates(updates)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, errors.New("not found")
	}
	var t Target
	if err := s.scoped(in.TenantID).First(&t, in.ID).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// BulkDelete 批量软删,返回成功删除的条数。
func (s *Service) BulkDelete(tenantID int64, ids []int64) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.scoped(tenantID).Where("id IN ?", ids).Delete(&Target{})
	return res.RowsAffected, res.Error
}

// Delete 软删。
func (s *Service) Delete(tenantID, id int64) error {
	res := s.scoped(tenantID).Delete(&Target{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("not found")
	}
	return nil
}

// IncrPublished 文章发布成功后累计计数。文章关联的多个关键词逐个 +1。
func (s *Service) IncrPublished(tenantID int64, ids []int64, delta uint) error {
	if len(ids) == 0 || delta == 0 {
		return nil
	}
	return s.scoped(tenantID).Model(&Target{}).
		Where("id IN ?", ids).
		UpdateColumn("published_count", gorm.Expr("published_count + ?", delta)).Error
}
