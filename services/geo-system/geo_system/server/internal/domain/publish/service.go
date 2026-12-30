// Package publish 持有 publish_records 表的 GORM 模型与状态/审核常量。
//
// 历史:本包曾包含"平台规则发文(体系A)"的浏览器自动发布服务
// (PublishNow / PublishWithAutomation / 审核 / 账号健康检查 / publishqueue 等)。
// 2026-05 该功能整体下线后,本包瘦身为**纯数据模型**:
//   - 媒体广场(meiti)把投放订单存进 publish_records(platform_code='meiti'),
//     并直接用 publish.Record 作为 GORM 模型 + 复用这里的状态/审核常量;
//   - handlers/mediasquare.go 的订单视图也嵌入 publish.Record。
//
// 因此保留 Record + 常量;其余发布逻辑全部移除(见迁移 0048 删除 platform_publish_rules)。
package publish

import (
	"encoding/json"
	"time"
)

// Record GORM 模型(publish_records 表)。
//
// 审核态:
//   - ReviewStatus = auto_approved:自动任务/自动放行,创建即视为已批准
//   - ReviewStatus = pending:需要超管审核(媒体广场投放默认走这里)
//   - ReviewStatus = approved/rejected:审核后写入
type Record struct {
	ID                   int64      `gorm:"primaryKey" json:"id"`
	TenantID             int64      `gorm:"not null" json:"tenant_id"`
	ArticleID            int64      `gorm:"not null" json:"article_id"`
	PlatformCode         string     `gorm:"size:40;not null" json:"platform_code"`
	AccountID            int64      `gorm:"not null;default:0" json:"account_id"`
	Mode                 string     `gorm:"size:20;not null;default:'manual'" json:"mode"`
	PublishedURL         string     `gorm:"size:500;not null;default:''" json:"published_url"`
	PlatformPostID       string     `gorm:"size:120;not null;default:''" json:"platform_post_id"`
	Status               string     `gorm:"size:20;not null;default:'pending'" json:"status"`
	AttemptID            string     `gorm:"size:64;not null;default:''" json:"attempt_id,omitempty"`
	ManualAttemptNo      uint32     `gorm:"not null;default:0" json:"manual_attempt_no"`
	WorkflowVersion      string     `gorm:"size:80;not null;default:'1.0.0'" json:"-"`
	ExecutionChannel     string     `gorm:"size:16;not null;default:'online'" json:"execution_channel"`
	ExecutorRevision     string     `gorm:"size:40;not null;default:''" json:"executor_revision,omitempty"`
	PageRulesVersion     string     `gorm:"size:32;not null;default:''" json:"-"`
	AccountSubjectHash   string     `gorm:"size:64;not null;default:''" json:"-"`
	DeviceID             string     `gorm:"size:36;not null;default:''" json:"device_id,omitempty"`
	CurrentAgent         string     `gorm:"size:64;not null;default:''" json:"current_agent,omitempty"`
	CurrentStep          string     `gorm:"size:200;not null;default:''" json:"current_step,omitempty"`
	ControlMode          string     `gorm:"size:24;not null;default:'agent'" json:"control_mode,omitempty"`
	ProgressPercent      uint8      `gorm:"not null;default:0" json:"progress_percent"`
	EventSequence        uint64     `gorm:"not null;default:0" json:"event_sequence"`
	LastHeartbeatAt      *time.Time `json:"last_heartbeat_at,omitempty"`
	ManualInterventionAt *time.Time `json:"manual_intervention_at,omitempty"`
	FinalSubmitStartedAt *time.Time `json:"final_submit_started_at,omitempty"`
	ReviewStatus         string     `gorm:"size:20;not null;default:'auto_approved'" json:"review_status"`
	ReviewNote           string     `gorm:"size:500;not null;default:''" json:"review_note"`
	ReviewedBy           int64      `gorm:"not null;default:0" json:"reviewed_by"`
	ReviewedAt           *time.Time `json:"reviewed_at,omitempty"`
	AutomationTemplateID int64      `gorm:"not null;default:0" json:"automation_template_id"`
	ProxyID              int64      `gorm:"not null;default:0" json:"proxy_id"`
	// DeclareAIGenerated 发文时是否勾选平台「内容由 AI 生成」声明,由企业客户在门户发文时自选(迁移 0139)。
	DeclareAIGenerated bool       `gorm:"not null;default:0" json:"declare_ai_generated"`
	ErrorCode          string     `gorm:"size:60;not null;default:''" json:"error_code"`
	ErrorMessage       string     `gorm:"size:500;not null;default:''" json:"error_message"`
	PublishedAt        *time.Time `json:"published_at,omitempty"`
	// ScheduledAt 是服务端允许开始执行的最早时间；nil 表示立即进入既有队列。
	// 当前仅淘江湖使用，最终发出时间仍取决于浏览器填表耗时。
	ScheduledAt *time.Time      `json:"scheduled_at,omitempty"`
	Extra       json.RawMessage `gorm:"type:json" json:"extra,omitempty"`
	CreatedBy   int64           `gorm:"not null;default:0" json:"created_by"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

func (Record) TableName() string { return "publish_records" }

const (
	StatusPending = "pending"
	StatusRunning = "running"
	StatusSuccess = "success"
	StatusFailed  = "failed"
	StatusUnknown = "unknown"

	ExecutionOnline  = "online"
	ExecutionDesktop = "desktop"

	ModeManual = "manual"
	ModeAuto   = "auto"

	ReviewAutoApproved = "auto_approved"
	ReviewPending      = "pending"
	ReviewApproved     = "approved"
	ReviewRejected     = "rejected"
)
