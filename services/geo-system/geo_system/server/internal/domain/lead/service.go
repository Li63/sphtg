// Package lead 管理"留资记录"。
//
// 数据来源:
//   - ContactForm 区块表单提交(source=form)
//   - AI 客服对话中识别意向后引导留资(source=chat)
//   - 外部 API(source=api)
//
// 设计原则:
//   - 多租户严格 tenant_id 过滤
//   - 记录采集端的上下文(UTM/Referer/IP/UA)以便后续转化分析
//   - status 是简单状态机:new → contacted → closed / invalid
package lead

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/pkg/seqno"
)

// 状态。
const (
	StatusNew       = "new"
	StatusContacted = "contacted"
	StatusClosed    = "closed"
	StatusInvalid   = "invalid"
)

// 入口来源。
const (
	SourceForm = "form"
	SourceChat = "chat"
	SourceAPI  = "api"
	// SourceChatAuto AI 客服自动识别对话中的联系方式入库(R11),区别于 chat(访客手填留资表单)。
	SourceChatAuto = "chat_auto"
	// SourceWechatFollow 通过企业自有微信公众号关注获取的客资(R1):关注即视作意向线索。
	SourceWechatFollow = "wechat_follow"
)

// Lead 留资记录。
type Lead struct {
	ID          int64           `gorm:"primaryKey" json:"id"`
	SeqNo       int64           `gorm:"column:seq_no;not null;default:0" json:"seq_no"` // 每租户展示序号(装饰用,业务仍用 id)
	TenantID    int64           `gorm:"not null" json:"tenant_id"`
	SiteID      int64           `gorm:"not null;default:0" json:"site_id"`
	PagePath    string          `gorm:"size:200;not null;default:''" json:"page_path"`
	GoalID      int64           `gorm:"not null;default:0" json:"goal_id"` // 关联 conversion_goals.id
	Source      string          `gorm:"size:40;not null;default:'form'" json:"source"`
	Name        string          `gorm:"size:80;not null;default:''" json:"name"`
	Phone       string          `gorm:"size:40;not null;default:''" json:"phone"`
	Email       string          `gorm:"size:120;not null;default:''" json:"email"`
	Message     string          `gorm:"type:text;not null" json:"message"`
	Extra       json.RawMessage `gorm:"type:json" json:"extra,omitempty"`
	VisitorID   string          `gorm:"size:36;not null;default:'';column:visitor_id" json:"visitor_id"`
	SourceIP    string          `gorm:"size:45;not null;default:''" json:"source_ip"`
	UserAgent   string          `gorm:"size:500;not null;default:''" json:"user_agent"`
	Referer     string          `gorm:"size:500;not null;default:''" json:"referer"`
	UTMSource   string          `gorm:"size:120;not null;default:''" json:"utm_source"`
	UTMMedium   string          `gorm:"size:120;not null;default:''" json:"utm_medium"`
	UTMCampaign string          `gorm:"size:120;not null;default:''" json:"utm_campaign"`
	Status      string          `gorm:"size:20;not null;default:'new'" json:"status"`
	AssigneeID  int64           `gorm:"not null;default:0" json:"assignee_id"`
	Note        string          `gorm:"type:text" json:"note,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

func (Lead) TableName() string { return "leads" }

// BeforeCreate 为新留资记录分配每租户展示序号 seq_no(并发安全,见 pkg/seqno)。
func (l *Lead) BeforeCreate(tx *gorm.DB) error {
	return seqno.Assign(tx, &l.SeqNo, l.TenantID, seqno.EntityLeads)
}

// ListOpts 列表参数。
type ListOpts struct {
	TenantID int64
	SiteID   int64
	Status   string
	Source   string
	Keyword  string
	Page     int
	PageSize int
}

// Service 留资域服务。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

// Create 新建留资。message 必填(避免空 lead 灌库)。
func (s *Service) Create(l *Lead) error {
	if l.TenantID <= 0 {
		return errors.New("tenant_id required")
	}
	l.Phone = strings.TrimSpace(l.Phone)
	l.Email = strings.TrimSpace(l.Email)
	l.Message = strings.TrimSpace(l.Message)
	if l.Phone == "" && l.Email == "" && l.Message == "" {
		return errors.New("phone/email/message at least one required")
	}
	if l.Source == "" {
		l.Source = SourceForm
	}
	if l.Status == "" {
		l.Status = StatusNew
	}
	return s.db.Create(l).Error
}

// List 列表。
func (s *Service) List(opts ListOpts) ([]Lead, int64, error) {
	if opts.TenantID <= 0 {
		return nil, 0, errors.New("tenant_id required")
	}
	q := s.db.Model(&Lead{}).Where("tenant_id = ?", opts.TenantID)
	if opts.SiteID > 0 {
		q = q.Where("site_id = ?", opts.SiteID)
	}
	if opts.Status != "" {
		q = q.Where("status = ?", opts.Status)
	}
	if opts.Source != "" {
		q = q.Where("source = ?", opts.Source)
	}
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		like := "%" + k + "%"
		q = q.Where("name LIKE ? OR phone LIKE ? OR email LIKE ? OR message LIKE ?",
			like, like, like, like)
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
	var rows []Lead
	err := q.Order("id DESC").Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}

// Get 单条。
func (s *Service) Get(tenantID, id int64) (*Lead, error) {
	if tenantID <= 0 || id <= 0 {
		return nil, errors.New("tenant_id and id required")
	}
	var l Lead
	if err := s.db.Where("tenant_id = ?", tenantID).First(&l, id).Error; err != nil {
		return nil, err
	}
	return &l, nil
}

// Update 更新允许字段(状态 / 负责人 / 备注)。
func (s *Service) Update(tenantID, id int64, updates map[string]any) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	delete(updates, "tenant_id")
	delete(updates, "id")
	updates["updated_at"] = time.Now()
	res := s.db.Model(&Lead{}).Where("tenant_id = ? AND id = ?", tenantID, id).Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("not found")
	}
	return nil
}

// FindRecentByVisitorOrContact 找同访客或同号码/邮箱的最近一条客资(R11 去重用)。
// 优先按 visitor_id 命中(同一访客同次/跨次会话视作同一线索),否则按 phone/email 命中。无则 (nil,nil)。
func (s *Service) FindRecentByVisitorOrContact(tenantID int64, visitorID, phone, email string) (*Lead, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	visitorID = strings.TrimSpace(visitorID)
	phone = strings.TrimSpace(phone)
	email = strings.TrimSpace(email)
	q := s.db.Model(&Lead{}).Where("tenant_id = ?", tenantID)
	switch {
	case visitorID != "":
		q = q.Where("visitor_id = ?", visitorID)
	case phone != "":
		q = q.Where("phone = ?", phone)
	case email != "":
		q = q.Where("email = ?", email)
	default:
		return nil, nil
	}
	var l Lead
	err := q.Order("id DESC").First(&l).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// EnrichFromChat 把对话里新抽到的联系方式补进已存在的客资(只补空字段,不覆盖已有;幂等)。
// 同时追加一条留言(原文),便于人工回看。强制租户隔离。
func (s *Service) EnrichFromChat(tenantID, id int64, phone, email, appendMsg string) error {
	if tenantID <= 0 || id <= 0 {
		return errors.New("tenant_id and id required")
	}
	var l Lead
	if err := s.db.Where("tenant_id = ?", tenantID).First(&l, id).Error; err != nil {
		return err
	}
	updates := map[string]any{}
	if l.Phone == "" && strings.TrimSpace(phone) != "" {
		updates["phone"] = strings.TrimSpace(phone)
	}
	if l.Email == "" && strings.TrimSpace(email) != "" {
		updates["email"] = strings.TrimSpace(email)
	}
	if m := strings.TrimSpace(appendMsg); m != "" {
		if strings.TrimSpace(l.Message) == "" {
			updates["message"] = m
		} else if !strings.Contains(l.Message, m) {
			updates["message"] = l.Message + "\n" + m
		}
	}
	if len(updates) == 0 {
		return nil
	}
	updates["updated_at"] = time.Now()
	return s.db.Model(&Lead{}).Where("tenant_id = ? AND id = ?", tenantID, id).Updates(updates).Error
}

// IsErrNotFound 暴露 gorm.ErrRecordNotFound 判断。
func IsErrNotFound(err error) bool { return errors.Is(err, gorm.ErrRecordNotFound) }
