// Package node 代理独立部署(联邦节点)的中心侧能力:
//   - 节点授权 license(超管签发,节点鉴权)
//   - 发布包打包/下发(P6.2)
//   - 联邦计量(算力/媒体/分账,P6.3)
//
// 资金与能力以中心为唯一权威;节点只是白标前台 + 本地内容。
package node

import "time"

// License 节点授权(node_licenses)。超管为某代理签发,节点持有 license_key 向中心鉴权。
type License struct {
	ID                        int64      `gorm:"primaryKey" json:"id"`
	LicenseKey                string     `gorm:"column:license_key;size:64;not null" json:"-"` // 密钥,绝不在列表/常规响应里回显
	AgentTenantID             int64      `gorm:"column:agent_tenant_id;not null" json:"agent_tenant_id"`
	Label                     string     `gorm:"column:label;size:120;not null;default:''" json:"label"`
	Status                    string     `gorm:"column:status;size:20;not null;default:'active'" json:"status"`
	NodeVersion               string     `gorm:"column:node_version;size:40;not null;default:''" json:"node_version"`
	NodeBaseURL               string     `gorm:"column:node_base_url;size:255;not null;default:''" json:"node_base_url"` // 节点公网地址(心跳上报);代入代理端跳转用
	LastSeenAt                *time.Time `gorm:"column:last_seen_at" json:"last_seen_at,omitempty"`
	LastSeenIP                string     `gorm:"column:last_seen_ip;size:64;not null;default:''" json:"last_seen_ip"`
	ExpiresAt                 *time.Time `gorm:"column:expires_at" json:"expires_at,omitempty"`
	StationGroupEnabled       bool       `gorm:"column:station_group_enabled;not null;default:false" json:"station_group_enabled"`
	StationGroupDomains       string     `gorm:"column:station_group_domains;type:text" json:"-"`
	StationGroupInstanceQuota int        `gorm:"column:station_group_instance_quota;not null;default:0" json:"station_group_instance_quota"`
	StationGroupFingerprint   string     `gorm:"column:station_group_fingerprint;size:128;not null;default:''" json:"station_group_fingerprint,omitempty"`
	CreatedAt                 time.Time  `json:"created_at"`
	UpdatedAt                 time.Time  `json:"updated_at"`
}

func (License) TableName() string { return "node_licenses" }

// 授权状态。
const (
	StatusActive  = "active"
	StatusRevoked = "revoked"
)

// LicenseView 列表展示用(密钥脱敏,仅签发那一刻返回完整 key)。
type LicenseView struct {
	ID                        int64      `json:"id"`
	AgentTenantID             int64      `json:"agent_tenant_id"`
	Label                     string     `json:"label"`
	Status                    string     `json:"status"`
	KeyMasked                 string     `json:"key_masked"`
	NodeVersion               string     `json:"node_version"`
	NodeBaseURL               string     `json:"node_base_url"`
	LastSeenAt                *time.Time `json:"last_seen_at,omitempty"`
	LastSeenIP                string     `json:"last_seen_ip"`
	ExpiresAt                 *time.Time `json:"expires_at,omitempty"`
	StationGroupEnabled       bool       `json:"station_group_enabled"`
	StationGroupDomains       []string   `json:"station_group_domains,omitempty"`
	StationGroupInstanceQuota int        `json:"station_group_instance_quota"`
	StationGroupFingerprint   string     `json:"station_group_fingerprint,omitempty"`
	CreatedAt                 time.Time  `json:"created_at"`
}

func (l *License) View() LicenseView {
	domains, _ := decodeStationGroupDomains(l.StationGroupDomains)
	return LicenseView{
		ID:                        l.ID,
		AgentTenantID:             l.AgentTenantID,
		Label:                     l.Label,
		Status:                    l.Status,
		KeyMasked:                 maskKey(l.LicenseKey),
		NodeVersion:               l.NodeVersion,
		NodeBaseURL:               l.NodeBaseURL,
		LastSeenAt:                l.LastSeenAt,
		LastSeenIP:                l.LastSeenIP,
		ExpiresAt:                 l.ExpiresAt,
		StationGroupEnabled:       l.StationGroupEnabled,
		StationGroupDomains:       domains,
		StationGroupInstanceQuota: l.StationGroupInstanceQuota,
		StationGroupFingerprint:   l.StationGroupFingerprint,
		CreatedAt:                 l.CreatedAt,
	}
}

// maskKey 脱敏:前 8 位 + 后 4 位,中间省略。
func maskKey(k string) string {
	if len(k) <= 12 {
		return "****"
	}
	return k[:8] + "…" + k[len(k)-4:]
}

// Release 发布包构建记录(node_releases)。
type Release struct {
	ID        int64  `gorm:"primaryKey" json:"id"`
	Version   string `gorm:"column:version;size:60;not null" json:"version"`
	Filename  string `gorm:"column:filename;size:200;not null;default:''" json:"filename"`
	SizeBytes int64  `gorm:"column:size_bytes;not null;default:0" json:"size_bytes"`
	SHA256    string `gorm:"column:sha256;size:64;not null;default:''" json:"sha256"`
	Target    string `gorm:"column:target;size:40;not null;default:''" json:"target"`
	Status    string `gorm:"column:status;size:20;not null;default:'building'" json:"status"`
	// Distributable 是否分发给节点:仅 status=ready 且本位为 true 的包会被节点 Latest() 拉到并提示更新。
	// 默认 false——构建即分发太危险,需超管在发布包列表显式开启分发,作为「内部验证→统一放量」的闸门。
	Distributable bool   `gorm:"column:distributable;not null;default:false" json:"distributable"`
	ErrorMsg      string `gorm:"column:error_msg;size:500;not null;default:''" json:"error_msg"`
	Notes         string `gorm:"column:notes;size:500;not null;default:''" json:"notes"`
	// Changelog 对外「更新内容/更新日志」:随 fed 下发给节点/代理,节点一键更新时展示本版更新了什么。
	// 区别于 Notes(内部备注)。可在构建后单独编辑。
	Changelog string     `gorm:"column:changelog;type:text;not null" json:"changelog"`
	BuiltBy   int64      `gorm:"column:built_by;not null;default:0" json:"built_by"`
	BuiltAt   *time.Time `gorm:"column:built_at" json:"built_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

func (Release) TableName() string { return "node_releases" }

// 发布包状态。
const (
	ReleaseBuilding = "building"
	ReleaseReady    = "ready"
	ReleaseFailed   = "failed"
)

// ContentReport 节点内容统计上报(node_content_reports)。每 license 一行。
type ContentReport struct {
	ID             int64      `gorm:"primaryKey" json:"id"`
	LicenseID      int64      `gorm:"column:license_id;not null" json:"license_id"`
	AgentTenantID  int64      `gorm:"column:agent_tenant_id;not null" json:"agent_tenant_id"`
	Tenants        int        `gorm:"column:tenants;not null;default:0" json:"tenants"`
	Articles       int        `gorm:"column:articles;not null;default:0" json:"articles"`
	KnowledgeItems int        `gorm:"column:knowledge_items;not null;default:0" json:"knowledge_items"`
	Images         int        `gorm:"column:images;not null;default:0" json:"images"`
	NodeVersion    string     `gorm:"column:node_version;size:40;not null;default:''" json:"node_version"`
	ReportedAt     *time.Time `gorm:"column:reported_at" json:"reported_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func (ContentReport) TableName() string { return "node_content_reports" }

// ContentStats 节点上报的内容统计载荷。
type ContentStats struct {
	Tenants        int    `json:"tenants"`
	Articles       int    `json:"articles"`
	KnowledgeItems int    `json:"knowledge_items"`
	Images         int    `json:"images"`
	NodeVersion    string `json:"node_version"`
	BaseURL        string `json:"base_url"` // 节点公网地址(本地 Site.URL);中心据此支持"代入代理端"跳转
}
