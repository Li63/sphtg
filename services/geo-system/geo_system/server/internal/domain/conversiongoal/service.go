// Package conversiongoal · 企业转化目标 CRUD(每企业最多 10 条) + AI 生成。
//
// 转化目标:企业关心的"用户行为终点"(留资、咨询、加微信、下单等),
// 是文章生成时 prompt 中"为何文案要面向 XX"的重要锚点。
package conversiongoal

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

// MaxPerTenant 每企业最多保留的转化目标数量。
const MaxPerTenant = 10

// Goal 数据模型。
//
// ContactResult 是新版必填字段:文章末尾 CTA 必须把它原样输出,
// 避免 LLM 编造一个不存在的微信号 / 二维码 / 链接。
// 旧数据可能为空字符串,编辑保存时一定会被校验为非空。
type Goal struct {
	ID            int64          `gorm:"primaryKey" json:"id"`
	SeqNo         int64          `gorm:"column:seq_no;not null;default:0" json:"seq_no"` // 每租户展示序号(装饰用,业务仍用 id)
	TenantID      int64          `gorm:"not null" json:"tenant_id"`
	Name          string         `gorm:"size:120;not null" json:"name"`
	Description   string         `gorm:"size:500;not null;default:''" json:"description"`
	ContactResult string         `gorm:"size:500;not null;default:''" json:"contact_result"`
	SortOrder     int            `gorm:"not null;default:0" json:"sort_order"`
	CreatedBy     int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
	DeletedAt     gorm.DeletedAt `gorm:"index" json:"-"`
}

func (Goal) TableName() string { return "conversion_goals" }

// BeforeCreate 为新转化目标分配每租户展示序号 seq_no(并发安全,见 pkg/seqno)。
func (g *Goal) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &g.SeqNo, g.TenantID, seqno.EntityConversionGoals)
}

// CreateInput 新建参数。
type CreateInput struct {
	TenantID      int64
	Name          string
	Description   string
	ContactResult string
	SortOrder     *int
	CreatedBy     int64
}

// UpdateInput 更新参数。
type UpdateInput struct {
	ID            int64
	TenantID      int64
	Name          *string
	Description   *string
	ContactResult *string
	SortOrder     *int
}

// Service 转化目标域服务。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

func (s *Service) scoped(tenantID int64) *gorm.DB {
	return s.db.Where("tenant_id = ?", tenantID)
}

// Get 按 (tenantID, id) 取单条;未找到返回 gorm.ErrRecordNotFound。
func (s *Service) Get(tenantID, id int64) (*Goal, error) {
	if tenantID <= 0 || id <= 0 {
		return nil, errors.New("tenant_id and id required")
	}
	var g Goal
	if err := s.scoped(tenantID).First(&g, id).Error; err != nil {
		return nil, err
	}
	return &g, nil
}

// List 列出企业全部转化目标(按 sort_order 升序)。
func (s *Service) List(tenantID int64) ([]Goal, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var rows []Goal
	if err := s.scoped(tenantID).Order("sort_order ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// Create 新建。会校验数量上限与同名冲突。
func (s *Service) Create(_ context.Context, in CreateInput) (*Goal, error) {
	if in.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, errors.New("name required")
	}
	if len(in.Name) > 120 {
		return nil, errors.New("name too long (max 120)")
	}
	in.ContactResult = strings.TrimSpace(in.ContactResult)
	if in.ContactResult == "" {
		return nil, errors.New("contact_result required(请填写可联系到企业的具体结果,例如微信号/电话/链接/二维码图)")
	}
	if len([]rune(in.ContactResult)) > 500 {
		return nil, errors.New("contact_result too long (max 500)")
	}
	var count int64
	if err := s.scoped(in.TenantID).Model(&Goal{}).Count(&count).Error; err != nil {
		return nil, err
	}
	if int(count) >= MaxPerTenant {
		return nil, errors.New("已达上限(10 条),请先删除一些")
	}
	var dup int64
	if err := s.scoped(in.TenantID).Model(&Goal{}).Where("name = ?", in.Name).Count(&dup).Error; err != nil {
		return nil, err
	}
	if dup > 0 {
		return nil, errors.New("已存在同名转化目标")
	}
	sort := int(count)
	if in.SortOrder != nil {
		sort = *in.SortOrder
	}
	g := &Goal{
		TenantID:      in.TenantID,
		Name:          in.Name,
		Description:   strings.TrimSpace(in.Description),
		ContactResult: in.ContactResult,
		SortOrder:     sort,
		CreatedBy:     in.CreatedBy,
	}
	if err := s.db.Create(g).Error; err != nil {
		return nil, err
	}
	return g, nil
}

// Update 修改名称/描述/排序;不传则保持。
func (s *Service) Update(in UpdateInput) (*Goal, error) {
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
		if err := s.scoped(in.TenantID).Model(&Goal{}).
			Where("name = ? AND id != ?", name, in.ID).Count(&dup).Error; err != nil {
			return nil, err
		}
		if dup > 0 {
			return nil, errors.New("已存在同名转化目标")
		}
		updates["name"] = name
	}
	if in.Description != nil {
		updates["description"] = strings.TrimSpace(*in.Description)
	}
	if in.ContactResult != nil {
		cr := strings.TrimSpace(*in.ContactResult)
		if cr == "" {
			return nil, errors.New("contact_result cannot be empty(请填写可联系到企业的具体结果)")
		}
		if len([]rune(cr)) > 500 {
			return nil, errors.New("contact_result too long (max 500)")
		}
		updates["contact_result"] = cr
	}
	if in.SortOrder != nil {
		updates["sort_order"] = *in.SortOrder
	}
	res := s.scoped(in.TenantID).Model(&Goal{}).Where("id = ?", in.ID).Updates(updates)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, errors.New("not found")
	}
	var g Goal
	if err := s.scoped(in.TenantID).First(&g, in.ID).Error; err != nil {
		return nil, err
	}
	return &g, nil
}

// BulkDelete 批量软删,返回成功删除的条数。
func (s *Service) BulkDelete(tenantID int64, ids []int64) (int64, error) {
	if tenantID <= 0 {
		return 0, errors.New("tenant_id required")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.scoped(tenantID).Where("id IN ?", ids).Delete(&Goal{})
	return res.RowsAffected, res.Error
}

// Delete 软删。
func (s *Service) Delete(tenantID, id int64) error {
	res := s.scoped(tenantID).Delete(&Goal{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("not found")
	}
	return nil
}
