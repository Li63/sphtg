// Package audit · 代理操作审计日志。
//
// 由 agentG 审计中间件对「成功的写请求」自动落库;代理看本代理、超管看全部。
package audit

import (
	"time"

	"gorm.io/gorm"
)

// Log 一条审计记录(表 agent_audit_logs)。
type Log struct {
	ID            int64     `gorm:"primaryKey" json:"id"`
	ActorUserID   int64     `gorm:"column:actor_user_id;not null;default:0" json:"actor_user_id"`
	AgentTenantID int64     `gorm:"column:agent_tenant_id;not null;default:0" json:"agent_tenant_id"`
	Action        string    `gorm:"size:16;not null;default:''" json:"action"`
	Path          string    `gorm:"size:255;not null;default:''" json:"path"`
	Status        int       `gorm:"not null;default:0" json:"status"`
	IP            string    `gorm:"size:45;not null;default:''" json:"ip"`
	CreatedAt     time.Time `json:"created_at"`
}

func (Log) TableName() string { return "agent_audit_logs" }

// Service 审计域服务。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

// Write 写一条审计(best-effort,中间件异步调用)。
func (s *Service) Write(l *Log) error {
	if l.CreatedAt.IsZero() {
		l.CreatedAt = time.Now()
	}
	return s.db.Create(l).Error
}

// ListOpts 查询参数。
type ListOpts struct {
	AgentTenantID int64 // >0 只看该代理;0=全部(超管)
	Page          int
	PageSize      int
}

// List 分页列表(id DESC)。
func (s *Service) List(opts ListOpts) ([]Log, int64, error) {
	q := s.db.Model(&Log{})
	if opts.AgentTenantID > 0 {
		q = q.Where("agent_tenant_id = ?", opts.AgentTenantID)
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
	var rows []Log
	err := q.Order("id DESC").Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}
