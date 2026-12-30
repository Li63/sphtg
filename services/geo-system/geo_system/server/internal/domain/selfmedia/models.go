package selfmedia

import (
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/proxy"
)

// 登录会话状态机。
const (
	LoginStatusWaiting   = "waiting"
	LoginStatusSuccess   = "success"
	LoginStatusFailed    = "failed"
	LoginStatusExpired   = "expired"
	LoginStatusCancelled = "cancelled"
)

// 登录会话阶段。
const (
	LoginPhaseInteractive  = "interactive_login" // 用户在 viewer 里自助登录
	LoginPhaseFinalizing   = "finalizing"        // 收集 cookies 落库收尾
	LoginPhaseManualBrowse = "manual_browse"     // 使用账号登录态手动操作平台
	LoginPhaseManualSaving = "manual_saving"     // 收集并校验手动会话登录态
)

// LoginSession GORM 模型(selfmedia_login_sessions 表)。
type LoginSession struct {
	ID           int64   `gorm:"primaryKey" json:"id"`
	TenantID     int64   `gorm:"not null" json:"tenant_id"`
	PlatformCode string  `gorm:"size:40;not null" json:"platform_code"`
	AccountID    int64   `gorm:"not null;default:0" json:"account_id"`
	AccountIDs   []int64 `gorm:"-" json:"account_ids,omitempty"`
	// TargetAccountID 目标账号:0=新增登录账号 >0=重新登录或手动浏览的 platform_accounts.id。
	// 与 AccountID 分工:本列是会话开始前指定的目标(输入),AccountID 是会话成功后确认的账号 id(输出)。
	TargetAccountID int64 `gorm:"not null;default:0" json:"target_account_id"`
	// ExpectedCredentialVersion snapshots the account at session creation so an
	// older cloud/manual login cannot overwrite a newer desktop login.
	ExpectedCredentialVersion     uint64              `gorm:"not null;default:0" json:"expected_credential_version"`
	ExpectedPeerCredentialVersion uint64              `gorm:"not null;default:0" json:"-"`
	ProxyID                       int64               `gorm:"not null;default:0" json:"proxy_id"`
	Status                        string              `gorm:"size:20;not null;default:'waiting'" json:"status"`
	Phase                         string              `gorm:"size:32;not null;default:'interactive_login'" json:"phase"`
	Note                          string              `gorm:"size:500;not null;default:''" json:"note"`
	ManualConfirm                 int8                `gorm:"not null;default:0" json:"manual_confirm"`
	ExpiresAt                     *time.Time          `json:"expires_at,omitempty"`
	WorkerID                      string              `gorm:"size:64;not null;default:''" json:"-"`
	CreatedBy                     int64               `gorm:"not null;default:0" json:"created_by"`
	CreatedAt                     time.Time           `json:"created_at"`
	UpdatedAt                     time.Time           `json:"updated_at"`
	NetworkRoute                  *proxy.NetworkRoute `gorm:"-" json:"network_route,omitempty"`
}

func (LoginSession) TableName() string { return "selfmedia_login_sessions" }

// ChannelConfig 自动发布链路里的「自媒体通道」配置(JSON 持久化):
//   - 批量生成:内嵌在 batch_tasks.publish_config 的 selfmedia 字段;
//   - 自动任务模板:存 automation_templates.selfmedia 列(迁移 0103)。
//
// 消费方(batchpublish 对账 / automationexec)在文章就绪后按 AccountIDs 调 Dispatch
// 派发发布记录;免审核、免计费,服务层 EnsureEnabled 兜底未开通企业。
type ChannelConfig struct {
	Enabled    bool    `json:"enabled"`
	AccountIDs []int64 `json:"account_ids"`
	// ExecutionChannel 缺省为 online，保持存量自动任务的执行方式不变。
	// desktop 只创建桌面队列记录；不支持桌面发布的平台按账号跳过，不回退线上。
	ExecutionChannel string `json:"execution_channel,omitempty"`
	// DeclareAIGenerated 自动/批量发布时是否勾选平台「内容由 AI 生成」声明(对齐手动发布弹窗的同名开关)。
	// 由企业客户在创建自动任务/批量任务时自选,随 JSON 配置持久化;Dispatch 透传给 runPublish→Python publisher。
	// JSON 字段,老配置缺该键时默认 false(不勾,行为不变)。
	DeclareAIGenerated bool `json:"declare_ai_generated"`
}

// Active 通道是否真开启(开关 + 至少选一个账号)。
func (c *ChannelConfig) Active() bool {
	return c != nil && c.Enabled && len(c.AccountIDs) > 0
}
