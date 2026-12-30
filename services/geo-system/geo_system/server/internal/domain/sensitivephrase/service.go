// Package sensitivephrase · 企业「敏感话术模板」CRUD(备语料)。
//
// 敏感话术模板 = 一组生成文章时禁止出现的词/短语(如医疗行业禁提"手术室 / X光")。
// 企业在备语料维护若干套模板;单篇/批量/自动任务生成时可【多选】启用,选中模板的词表
// 合并去重后传入 generation.Req.SensitivePhrases:prompt 负向硬约束 + 出口确定性删除双保险。
//
// 词表以 JSON 数组(["手术室","X光"])存 TEXT 列(兼容 MySQL 5.6,不用 JSON 列型),
// 读写经 Phrases()/normalize 收口,库里不会出现畸形串。
package sensitivephrase

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

// MaxPerTenant 每企业最多保留的敏感话术模板数量。
const MaxPerTenant = 50

// MaxPhrasesPerTemplate 单套模板最多词条数(与 generation.maxSensitivePhrases 的 prompt 注入上限呼应)。
const MaxPhrasesPerTemplate = 500

// Template 数据模型。PhrasesJSON 为词表 JSON 数组串;对外 API 统一投影成 phrases 数组。
type Template struct {
	ID          int64          `gorm:"primaryKey" json:"id"`
	SeqNo       int64          `gorm:"column:seq_no;not null;default:0" json:"seq_no"` // 每租户展示序号(装饰用,业务仍用 id)
	TenantID    int64          `gorm:"not null;index" json:"tenant_id"`
	Name        string         `gorm:"size:120;not null" json:"name"`
	Description string         `gorm:"size:500;not null;default:''" json:"description"`
	PhrasesJSON string         `gorm:"column:phrases;type:text;not null" json:"-"`
	Enabled     int8           `gorm:"not null;default:1" json:"enabled"` // 0=停用(生成表单不展示,存量引用跳过)
	CreatedBy   int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	DeletedAt   gorm.DeletedAt `gorm:"index" json:"-"`

	// Phrases 非持久化投影:List/Get 出库后由 decodePhrases 填充,Create/Update 入库前编码。
	Phrases []string `gorm:"-" json:"phrases"`
}

func (Template) TableName() string { return "sensitive_phrase_templates" }

// BeforeCreate 为新模板分配每租户展示序号 seq_no(并发安全,见 pkg/seqno)。
func (t *Template) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &t.SeqNo, t.TenantID, seqno.EntitySensitiveTemplates)
}

// Service 敏感话术模板域服务。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

func (s *Service) scoped(tenantID int64) *gorm.DB {
	return s.db.Where("tenant_id = ?", tenantID)
}

// normalizePhrases 清洗词表:去首尾空白/空串/重复(保序),校验条数与单词长度。
func normalizePhrases(in []string) ([]string, error) {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, p := range in {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if len([]rune(p)) > 60 {
			return nil, errors.New("单条敏感话术过长(60 字以内):" + string([]rune(p)[:20]) + "…")
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, errors.New("请至少填写一条敏感话术(禁用词)")
	}
	if len(out) > MaxPhrasesPerTemplate {
		return nil, errors.New("单套模板词条过多(上限 500 条),请拆分为多套模板")
	}
	return out, nil
}

func encodePhrases(phrases []string) (string, error) {
	b, err := json.Marshal(phrases)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (t *Template) decodePhrases() {
	t.Phrases = []string{}
	if strings.TrimSpace(t.PhrasesJSON) == "" {
		return
	}
	var arr []string
	if err := json.Unmarshal([]byte(t.PhrasesJSON), &arr); err == nil {
		t.Phrases = arr
	}
}

// List 列出企业全部敏感话术模板(seq_no 升序),含词表投影。
func (s *Service) List(tenantID int64) ([]Template, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	var rows []Template
	if err := s.scoped(tenantID).Order("seq_no ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].decodePhrases()
	}
	return rows, nil
}

// Get 按 (tenantID, id) 取单条。
func (s *Service) Get(tenantID, id int64) (*Template, error) {
	if tenantID <= 0 || id <= 0 {
		return nil, errors.New("tenant_id and id required")
	}
	var t Template
	if err := s.scoped(tenantID).First(&t, id).Error; err != nil {
		return nil, err
	}
	t.decodePhrases()
	return &t, nil
}

// CreateInput 新建参数。
type CreateInput struct {
	TenantID    int64
	Name        string
	Description string
	Phrases     []string
	CreatedBy   int64
}

// Create 新建模板。校验数量上限/同名/词表合法性。
func (s *Service) Create(in CreateInput) (*Template, error) {
	if in.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, errors.New("请填写模板名称")
	}
	if len([]rune(in.Name)) > 60 {
		return nil, errors.New("模板名称过长(60 字以内)")
	}
	phrases, err := normalizePhrases(in.Phrases)
	if err != nil {
		return nil, err
	}
	var count int64
	if err := s.scoped(in.TenantID).Model(&Template{}).Count(&count).Error; err != nil {
		return nil, err
	}
	if int(count) >= MaxPerTenant {
		return nil, errors.New("敏感话术模板已达上限(50 套),请先删除一些")
	}
	var dup int64
	if err := s.scoped(in.TenantID).Model(&Template{}).Where("name = ?", in.Name).Count(&dup).Error; err != nil {
		return nil, err
	}
	if dup > 0 {
		return nil, errors.New("已存在同名敏感话术模板")
	}
	pj, err := encodePhrases(phrases)
	if err != nil {
		return nil, err
	}
	t := &Template{
		TenantID:    in.TenantID,
		Name:        in.Name,
		Description: strings.TrimSpace(in.Description),
		PhrasesJSON: pj,
		Enabled:     1,
		CreatedBy:   in.CreatedBy,
	}
	if err := s.db.Create(t).Error; err != nil {
		return nil, err
	}
	t.Phrases = phrases
	return t, nil
}

// UpdateInput 更新参数;nil 字段保持不变。
type UpdateInput struct {
	ID          int64
	TenantID    int64
	Name        *string
	Description *string
	Phrases     *[]string
	Enabled     *int8
}

// Update 修改名称/描述/词表/启停。
func (s *Service) Update(in UpdateInput) (*Template, error) {
	if in.ID <= 0 || in.TenantID <= 0 {
		return nil, errors.New("id and tenant_id required")
	}
	updates := map[string]any{"updated_at": time.Now()}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return nil, errors.New("模板名称不能为空")
		}
		if len([]rune(name)) > 60 {
			return nil, errors.New("模板名称过长(60 字以内)")
		}
		var dup int64
		if err := s.scoped(in.TenantID).Model(&Template{}).
			Where("name = ? AND id != ?", name, in.ID).Count(&dup).Error; err != nil {
			return nil, err
		}
		if dup > 0 {
			return nil, errors.New("已存在同名敏感话术模板")
		}
		updates["name"] = name
	}
	if in.Description != nil {
		updates["description"] = strings.TrimSpace(*in.Description)
	}
	if in.Phrases != nil {
		phrases, err := normalizePhrases(*in.Phrases)
		if err != nil {
			return nil, err
		}
		pj, err := encodePhrases(phrases)
		if err != nil {
			return nil, err
		}
		updates["phrases"] = pj
	}
	if in.Enabled != nil {
		v := int8(0)
		if *in.Enabled != 0 {
			v = 1
		}
		updates["enabled"] = v
	}
	res := s.scoped(in.TenantID).Model(&Template{}).Where("id = ?", in.ID).Updates(updates)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, errors.New("模板不存在")
	}
	return s.Get(in.TenantID, in.ID)
}

// Delete 软删。
func (s *Service) Delete(tenantID, id int64) error {
	res := s.scoped(tenantID).Delete(&Template{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("模板不存在")
	}
	return nil
}

// PhrasesForTemplates 按模板 id 集合展开合并词表(仅本租户、enabled=1 的模板;缺失/停用的 id 静默跳过)。
// 供生成入口(单篇/批量/自动任务)把所选模板折算成 generation.Req.SensitivePhrases。
// 返回合并去重(保序)后的词表;ids 为空返回 nil。
func (s *Service) PhrasesForTemplates(tenantID int64, ids []int64) ([]string, error) {
	if tenantID <= 0 || len(ids) == 0 {
		return nil, nil
	}
	var rows []Template
	if err := s.scoped(tenantID).Where("id IN ? AND enabled = 1", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, 64)
	var out []string
	for i := range rows {
		rows[i].decodePhrases()
		for _, p := range rows[i].Phrases {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if _, dup := seen[p]; dup {
				continue
			}
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	return out, nil
}
