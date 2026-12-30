// Package template 自动测效果任务模板。
//
// 设计与 internal/domain/automation 对齐:
//   - 企业用户(org_admin/org_user)在 portal 建模板 → review_status=pending
//   - 超管在 admin 端 Approve / Reject;Approve 后用户才能 Enable
//   - enabled=1 + review_status=approved 时,metric scheduler 按 cron 派发
//     metric_tasks(直接复用 service.CreateTask + StartTask 流程,经过同样的 prober)
package template

import (
	"encoding/json"
	"time"

	"gorm.io/gorm"
)

// 审核状态。
const (
	ReviewPending  = "pending"
	ReviewApproved = "approved"
	ReviewRejected = "rejected"
)

// Template 自动评测任务模板。
type Template struct {
	ID                 int64           `gorm:"primaryKey" json:"id"`
	TenantID           int64           `gorm:"not null" json:"tenant_id"`
	Name               string          `gorm:"size:200;not null" json:"name"`
	Description        string          `gorm:"size:500;not null;default:''" json:"description"`
	BrandName          string          `gorm:"size:120;not null;default:''" json:"brand_name"`
	BrandAliases       json.RawMessage `gorm:"type:json" json:"brand_aliases,omitempty"`
	ProductDescription string          `gorm:"size:500;not null;default:''" json:"product_description"`
	BrandDescription   string          `gorm:"type:text" json:"brand_description"`
	Region             string          `gorm:"size:80;not null;default:''" json:"region"`
	SourceURL          string          `gorm:"size:500;not null;default:''" json:"source_url"`
	ConversionGoalID   int64           `gorm:"not null;default:0" json:"conversion_goal_id"`
	ExtraParams        json.RawMessage `gorm:"type:json" json:"extra_params,omitempty"`
	Platforms          string          `gorm:"size:200;not null" json:"platforms"`
	QuestionCount      int             `gorm:"not null;default:5" json:"question_count"`
	// GORM 默认会把 IDs 拆成 i_ds,显式 column 对齐 migration 的 knowledge_base_ids
	KnowledgeBaseIDs json.RawMessage `gorm:"column:knowledge_base_ids;type:json" json:"knowledge_base_ids,omitempty"`
	// 选词配置(0074):与 metric_tasks 同源,自动派发时拷进 task。
	KeywordGroupIDs     json.RawMessage `gorm:"column:keyword_group_ids;type:json" json:"keyword_group_ids,omitempty"`
	KeywordStrategy     string          `gorm:"size:20;not null;default:'all'" json:"keyword_strategy"`
	KeywordPickCount    int             `gorm:"not null;default:0" json:"keyword_pick_count"`
	KeywordRotateCursor int             `gorm:"not null;default:0" json:"keyword_rotate_cursor"` // 轮流(rotate)游标,派发后前移
	// 出题模式(0106):ai=每个拓词交 LLM 改写成自然提问(默认);direct=直接用拓词原文当提问(跳过 LLM)。派发时透传进 task。
	QuestionMode string `gorm:"size:16;not null;default:'ai'" json:"question_mode"`
	// 测评类型(0113 双轨):unbranded=可见度(禁品牌名,默认)/branded=口碑品牌词(须含品牌名)。派发时透传进 task。
	EvalKind     string         `gorm:"size:16;not null;default:'unbranded'" json:"eval_kind"`
	ScheduleCron string         `gorm:"size:80;not null" json:"schedule_cron"`
	LastRunAt    *time.Time     `json:"last_run_at,omitempty"`
	NextRunAt    *time.Time     `json:"next_run_at,omitempty"`
	ReviewStatus string         `gorm:"size:20;not null;default:'pending'" json:"review_status"`
	ReviewNote   string         `gorm:"size:500;not null;default:''" json:"review_note"`
	ReviewedBy   int64          `gorm:"not null;default:0" json:"reviewed_by"`
	ReviewedAt   *time.Time     `json:"reviewed_at,omitempty"`
	Enabled      int8           `gorm:"not null;default:0" json:"enabled"`
	CreatedBy    int64          `gorm:"not null;default:0" json:"created_by"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
	DeletedAt    gorm.DeletedAt `gorm:"index" json:"-"`
}

func (Template) TableName() string { return "metric_automation_templates" }
