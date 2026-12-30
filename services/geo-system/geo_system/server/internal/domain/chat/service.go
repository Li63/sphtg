// Package chat 管理"站点 AI 客服":配置、会话、消息。
//
// 设计:
//   - chat_settings:每个 site 一份配置(enabled / agent_name / system_prompt_extra / 月度上限)
//   - chat_sessions:一次访问对话(visitor_id 来自浏览器 cookie 中 UUID)
//   - chat_messages:对话流水(role/content/citations/feedback)
//
// 安全:
//   - 知识库可见性由 knowledge_chunks.visibility 字段控制,只检索 'site_public'
//   - LLM system prompt 显式约束"不要透露未提供给你的信息"
package chat

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// ─── 模型 ─────────────────────────────────────────────────────────────────

// Settings 站点级 AI 客服配置(每 site 一份)。
type Settings struct {
	ID                  int64           `gorm:"primaryKey" json:"id"`
	SiteID              int64           `gorm:"uniqueIndex;not null" json:"site_id"`
	TenantID            int64           `gorm:"not null" json:"tenant_id"`
	Enabled             int8            `gorm:"not null;default:0" json:"enabled"`
	AgentName           string          `gorm:"size:60;not null;default:'小元'" json:"agent_name"`
	AgentAvatarURL      string          `gorm:"size:500;not null;default:''" json:"agent_avatar_url"`
	WelcomeMessage      string          `gorm:"size:500;not null" json:"welcome_message"`
	ShowPresetQuestions int8            `gorm:"not null;default:1" json:"show_preset_questions"`
	PresetQuestions     json.RawMessage `gorm:"type:json" json:"preset_questions,omitempty"`
	SystemPromptExtra   string          `gorm:"type:text" json:"system_prompt_extra"`
	ConversionGoalID    int64           `gorm:"not null;default:0" json:"conversion_goal_id"`
	// AutoCaptureLead 是否自动识别对话中的联系方式并入库(R11,迁移 0123)。1=开(默认) 0=关。
	AutoCaptureLead     int8            `gorm:"not null;default:1" json:"auto_capture_lead"`
	WorkingHours        json.RawMessage `gorm:"type:json" json:"working_hours,omitempty"`
	MonthlyMessageLimit int             `gorm:"not null;default:5000" json:"monthly_message_limit"`
	MonthlyUsed         int             `gorm:"not null;default:0" json:"monthly_used"`
	MonthlyResetAt      *time.Time      `json:"monthly_reset_at,omitempty"`
	RAGTopK             int             `gorm:"not null;default:5;column:rag_top_k" json:"rag_top_k"`
	TriggerPages        json.RawMessage `gorm:"type:json" json:"trigger_pages,omitempty"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
}

func (Settings) TableName() string { return "chat_settings" }

// Session 一次访问对话。
type Session struct {
	ID            int64      `gorm:"primaryKey" json:"id"`
	TenantID      int64      `gorm:"not null" json:"tenant_id"`
	SiteID        int64      `gorm:"not null" json:"site_id"`
	VisitorID     string     `gorm:"size:36;not null;default:'';column:visitor_id" json:"visitor_id"`
	VisitorIP     string     `gorm:"size:45;not null;default:''" json:"visitor_ip"`
	UserAgent     string     `gorm:"size:500;not null;default:''" json:"user_agent"`
	Locale        string     `gorm:"size:20;not null;default:''" json:"locale"`
	Referer       string     `gorm:"size:500;not null;default:''" json:"referer"`
	StartedAt     time.Time  `json:"started_at"`
	LastMessageAt *time.Time `json:"last_message_at,omitempty"`
	MessageCount  int        `gorm:"not null;default:0" json:"message_count"`
	LeadID        int64      `gorm:"not null;default:0" json:"lead_id"`
	Resolved      string     `gorm:"size:20;not null;default:''" json:"resolved"`
	CreatedAt     time.Time  `json:"created_at"`
}

func (Session) TableName() string { return "chat_sessions" }

// Message 单条消息。
type Message struct {
	ID        int64           `gorm:"primaryKey" json:"id"`
	SessionID int64           `gorm:"not null" json:"session_id"`
	Role      string          `gorm:"size:20;not null" json:"role"` // user / assistant / system
	Content   string          `gorm:"type:mediumtext;not null" json:"content"`
	Citations json.RawMessage `gorm:"type:json" json:"citations,omitempty"`
	Tokens    int             `gorm:"not null;default:0" json:"tokens"`
	LatencyMs int             `gorm:"not null;default:0;column:latency_ms" json:"latency_ms"`
	Feedback  string          `gorm:"size:10;not null;default:''" json:"feedback"`
	CreatedAt time.Time       `json:"created_at"`
}

func (Message) TableName() string { return "chat_messages" }

// 常量
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleSystem    = "system"
)

// ─── Service ─────────────────────────────────────────────────────────────

// Service 持久化层。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

// GetOrInitSettings 取站点配置;若没有 → 创建默认值。
func (s *Service) GetOrInitSettings(tenantID, siteID int64) (*Settings, error) {
	if tenantID <= 0 || siteID <= 0 {
		return nil, errors.New("tenant_id and site_id required")
	}
	var st Settings
	err := s.db.Where("site_id = ?", siteID).First(&st).Error
	if err == nil {
		return &st, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	st = Settings{
		TenantID:            tenantID,
		SiteID:              siteID,
		Enabled:             0,
		AgentName:           "小元",
		WelcomeMessage:      "您好,我是 AI 助手,有什么可以帮您?",
		MonthlyMessageLimit: 5000,
		RAGTopK:             5,
		AutoCaptureLead:     1, // 默认自动抓客资
	}
	if err := s.db.Create(&st).Error; err != nil {
		return nil, err
	}
	return &st, nil
}

// SaveSettings 全量保存配置(只允许已存在的 site_id)。
func (s *Service) SaveSettings(in *Settings) error {
	if in.SiteID <= 0 || in.TenantID <= 0 {
		return errors.New("tenant_id and site_id required")
	}
	in.AgentName = strings.TrimSpace(in.AgentName)
	if in.AgentName == "" {
		in.AgentName = "小元"
	}
	if in.RAGTopK <= 0 || in.RAGTopK > 20 {
		in.RAGTopK = 5
	}
	if in.MonthlyMessageLimit < 0 {
		in.MonthlyMessageLimit = 5000
	}
	// upsert
	var exist Settings
	err := s.db.Where("site_id = ?", in.SiteID).First(&exist).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return s.db.Create(in).Error
	}
	if err != nil {
		return err
	}
	in.ID = exist.ID
	return s.db.Model(&Settings{}).Where("id = ?", exist.ID).Updates(map[string]any{
		"enabled":               in.Enabled,
		"agent_name":            in.AgentName,
		"agent_avatar_url":      in.AgentAvatarURL,
		"welcome_message":       in.WelcomeMessage,
		"show_preset_questions": in.ShowPresetQuestions,
		"preset_questions":      in.PresetQuestions,
		"system_prompt_extra":   in.SystemPromptExtra,
		"conversion_goal_id":    in.ConversionGoalID,
		"auto_capture_lead":     in.AutoCaptureLead,
		"working_hours":         in.WorkingHours,
		"monthly_message_limit": in.MonthlyMessageLimit,
		"rag_top_k":             in.RAGTopK,
		"trigger_pages":         in.TriggerPages,
		"updated_at":            time.Now(),
	}).Error
}

// CreateSession 新建一次访问对话。
func (s *Service) CreateSession(sess *Session) error {
	if sess.TenantID <= 0 || sess.SiteID <= 0 {
		return errors.New("tenant_id and site_id required")
	}
	if sess.StartedAt.IsZero() {
		sess.StartedAt = time.Now()
	}
	return s.db.Create(sess).Error
}

// GetSession 单查。
func (s *Service) GetSession(id int64) (*Session, error) {
	var sess Session
	if err := s.db.First(&sess, id).Error; err != nil {
		return nil, err
	}
	return &sess, nil
}

// ListSessions 列表(portal 回放用)。
type SessionListOpts struct {
	TenantID int64
	SiteID   int64
	Page     int
	PageSize int
}

func (s *Service) ListSessions(opts SessionListOpts) ([]Session, int64, error) {
	if opts.TenantID <= 0 {
		return nil, 0, errors.New("tenant_id required")
	}
	q := s.db.Model(&Session{}).Where("tenant_id = ?", opts.TenantID)
	if opts.SiteID > 0 {
		q = q.Where("site_id = ?", opts.SiteID)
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
	var rows []Session
	err := q.Order("id DESC").
		Offset((opts.Page - 1) * opts.PageSize).Limit(opts.PageSize).Find(&rows).Error
	return rows, total, err
}

// SetSessionLead 把会话关联到某条客资(R11)。强制 leadID 与 session 同租户,防跨租户串号。
// 仅在 session.lead_id 仍为空时写入(首次绑定;后续同会话客资走 enrich 不重绑)。
func (s *Service) SetSessionLead(sessionID, leadID, tenantID int64) error {
	if sessionID <= 0 || leadID <= 0 || tenantID <= 0 {
		return errors.New("session_id, lead_id, tenant_id required")
	}
	return s.db.Model(&Session{}).
		Where("id = ? AND tenant_id = ? AND lead_id = 0", sessionID, tenantID).
		Update("lead_id", leadID).Error
}

// AppendMessage 写一条消息;同时更新 session.message_count + last_message_at。
func (s *Service) AppendMessage(sessionID int64, m *Message) error {
	if sessionID <= 0 {
		return errors.New("session_id required")
	}
	m.SessionID = sessionID
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now()
	}
	now := m.CreatedAt
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(m).Error; err != nil {
			return err
		}
		return tx.Model(&Session{}).Where("id = ?", sessionID).Updates(map[string]any{
			"message_count":   gorm.Expr("message_count + 1"),
			"last_message_at": now,
		}).Error
	})
}

// RecentMessages 取会话最近 N 条消息(给 LLM 拼 history 用,按时间正序返回)。
func (s *Service) RecentMessages(sessionID int64, limit int) ([]Message, error) {
	if limit <= 0 || limit > 50 {
		limit = 12
	}
	var rows []Message
	err := s.db.Where("session_id = ?", sessionID).Order("id DESC").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	// reverse(LLM 需要时间正序)
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, nil
}

// SetFeedback 给某条 assistant 消息打 up/down。
func (s *Service) SetFeedback(msgID int64, value string) error {
	if value != "up" && value != "down" && value != "" {
		return errors.New("invalid feedback value")
	}
	return s.db.Model(&Message{}).Where("id = ? AND role = ?", msgID, RoleAssistant).
		Update("feedback", value).Error
}

// IncMonthlyUsed 本月计数自增(消息触发)。返回 (used, limit, overLimit)。
func (s *Service) IncMonthlyUsed(siteID int64) (int, int, bool, error) {
	var st Settings
	if err := s.db.Where("site_id = ?", siteID).First(&st).Error; err != nil {
		return 0, 0, false, err
	}
	// 月度滚动:超过 31 天重置
	now := time.Now()
	if st.MonthlyResetAt == nil || now.Sub(*st.MonthlyResetAt) > 31*24*time.Hour {
		st.MonthlyUsed = 0
		st.MonthlyResetAt = &now
	}
	st.MonthlyUsed++
	over := st.MonthlyMessageLimit > 0 && st.MonthlyUsed > st.MonthlyMessageLimit
	err := s.db.Model(&Settings{}).Where("id = ?", st.ID).Updates(map[string]any{
		"monthly_used":     st.MonthlyUsed,
		"monthly_reset_at": st.MonthlyResetAt,
	}).Error
	return st.MonthlyUsed, st.MonthlyMessageLimit, over, err
}

// IsErrNotFound 暴露给 handler。
func IsErrNotFound(err error) bool { return errors.Is(err, gorm.ErrRecordNotFound) }
