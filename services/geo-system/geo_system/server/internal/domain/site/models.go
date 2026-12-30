// Package site 管理"企业 AI 官网"聚合根:站点 + 页面 + 主题 + 文章集合 + 发布日志。
//
// 设计:
//   - 一个 tenant 可建多个 site(主站 + 落地页 + 子品牌)
//   - 一个 site 持有多个 page;每个 page 的内容由 layout JSON 描述区块列表
//   - theme 是系统级 + 租户自定义的双源池
//   - article_collection 给 ArticleList 区块绑定数据源
//   - publish_log 留发布历史,可回滚
//
// 多租户隔离:所有读写都强制按 tenant_id / site_id 过滤。
package site

import (
	"encoding/json"
	"time"

	"gorm.io/gorm"
)

// ─── 状态常量 ───────────────────────────────────────────────────────────────

const (
	StatusDraft     = "draft"
	StatusPublished = "published"
	StatusSuspended = "suspended"
)

// 文章集合排序方式。
const (
	SortNewest = "newest"
	SortOldest = "oldest"
	SortManual = "manual"
)

// 留资入口来源。
const (
	LeadSourceForm = "form" // 站点表单提交
	LeadSourceChat = "chat" // AI 客服对话内留资
	LeadSourceAPI  = "api"  // 外部 API 写入
)

// ─── Theme ─────────────────────────────────────────────────────────────────

// Theme 站点主题(系统级 + 租户自定义双源池)。
//
// Tokens 装 CSS Variables,运行时灌进站点 HTML:
//
//	{"primary":"#3b82f6","bg":"#fff","text":"#0f172a",
//	 "radius":"8px","font_family":"system-ui,..."}
type Theme struct {
	ID            int64           `gorm:"primaryKey" json:"id"`
	OwnerTenantID int64           `gorm:"not null;default:0" json:"owner_tenant_id"` // 0=系统级
	Code          string          `gorm:"size:40;not null;default:''" json:"code"`
	Name          string          `gorm:"size:80;not null" json:"name"`
	Industry      string          `gorm:"size:60;not null;default:''" json:"industry"`
	Tokens        json.RawMessage `gorm:"type:json;not null" json:"tokens"`
	PreviewURL    string          `gorm:"size:500;not null;default:''" json:"preview_url"`
	IsSystem      int8            `gorm:"not null;default:0" json:"is_system"`
	Enabled       int8            `gorm:"not null;default:1" json:"enabled"`
	SortOrder     int             `gorm:"not null;default:0" json:"sort_order"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

func (Theme) TableName() string { return "themes" }

// ─── Site ──────────────────────────────────────────────────────────────────

// Site 企业 AI 官网站点。
type Site struct {
	ID               int64           `gorm:"primaryKey" json:"id"`
	TenantID         int64           `gorm:"not null" json:"tenant_id"`
	Slug             string          `gorm:"size:60;not null" json:"slug"`
	Name             string          `gorm:"size:120;not null" json:"name"`
	TemplateCode     string          `gorm:"size:40;not null;default:''" json:"template_code"`
	ThemeID          int64           `gorm:"not null;default:0" json:"theme_id"`
	CustomDomain     string          `gorm:"size:255;not null;default:''" json:"custom_domain"`
	DomainVerifiedAt *time.Time      `json:"domain_verified_at,omitempty"`
	ICPNumber        string          `gorm:"size:40;not null;default:''" json:"icp_number"`
	GonganBeian      string          `gorm:"column:gongan_beian;size:64;not null;default:''" json:"gongan_beian"` // 公安网备号(企业自有域名访问其 AI 官网时页脚展示)
	Settings         json.RawMessage `gorm:"type:json" json:"settings,omitempty"`
	Status           string          `gorm:"size:20;not null;default:'draft'" json:"status"`
	PublishedAt      *time.Time      `json:"published_at,omitempty"`
	PublishedVersion int             `gorm:"not null;default:0" json:"published_version"`
	CreatedBy        int64           `gorm:"not null;default:0" json:"created_by"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
	DeletedAt        gorm.DeletedAt  `gorm:"index" json:"-"`
}

func (Site) TableName() string { return "sites" }

// ─── Page ──────────────────────────────────────────────────────────────────

// Page 站点页面。Layout 装区块列表(详见 BlockNode)。
type Page struct {
	ID             int64           `gorm:"primaryKey" json:"id"`
	SiteID         int64           `gorm:"not null" json:"site_id"`
	Path           string          `gorm:"size:200;not null" json:"path"`
	Name           string          `gorm:"size:80;not null" json:"name"`
	TemplateCode   string          `gorm:"size:40;not null;default:''" json:"template_code"`
	Layout         json.RawMessage `gorm:"type:json;not null" json:"layout"`
	SEOTitle       string          `gorm:"size:200;not null;default:''" json:"seo_title"`
	SEODescription string          `gorm:"size:500;not null;default:''" json:"seo_description"`
	OGImageURL     string          `gorm:"size:500;not null;default:''" json:"og_image_url"`
	// SchemaJSONLD schema.org 结构化数据(JSON-LD)。手写或 AI 生成;非空时渲染端注入页面 <head>。
	// 可空(NULL)= 该页无结构化数据。
	SchemaJSONLD json.RawMessage `gorm:"column:schema_jsonld;type:json" json:"schema_jsonld,omitempty"`
	SortOrder    int             `gorm:"not null;default:0" json:"sort_order"`
	Status       string          `gorm:"size:20;not null;default:'draft'" json:"status"`
	IsHome       int8            `gorm:"not null;default:0" json:"is_home"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
	DeletedAt    gorm.DeletedAt  `gorm:"index" json:"-"`
}

func (Page) TableName() string { return "pages" }

// BlockNode 是 Page.Layout JSON 数组里每一项的结构。
// 不直接做 GORM 字段,纯结构便于服务端与前端共用。
//
// Type:区块代号(hero / feature_grid / article_list / ...)
// Props:区块自有属性(标题/副标/列数/绑定的 collection_id 等)
// Binding:每个 prop 的绑定模式 — "auto" 表示自动从企业资料/文章库读;
//
//	"manual" 表示用 Props 里存的值。
type BlockNode struct {
	Type    string            `json:"type"`
	Props   map[string]any    `json:"props,omitempty"`
	Binding map[string]string `json:"binding,omitempty"`
	Variant string            `json:"variant,omitempty"`
	Extras  map[string]any    `json:"extras,omitempty"`
}

// ─── ArticleCollection ─────────────────────────────────────────────────────

// ArticleCollection 给 ArticleList 区块绑定数据源。
//
// Filter 过滤规则示例:
//
//	{"article_type":"指南","limit":6}
//
// ManualIDs 手动追加 / 置顶的 article id 数组。
type ArticleCollection struct {
	ID          int64           `gorm:"primaryKey" json:"id"`
	TenantID    int64           `gorm:"not null" json:"tenant_id"`
	SiteID      int64           `gorm:"not null" json:"site_id"`
	Name        string          `gorm:"size:120;not null" json:"name"`
	Description string          `gorm:"size:500;not null;default:''" json:"description"`
	Filter      json.RawMessage `gorm:"type:json" json:"filter,omitempty"`
	ManualIDs   json.RawMessage `gorm:"type:json;column:manual_ids" json:"manual_ids,omitempty"`
	Sort        string          `gorm:"size:20;not null;default:'newest'" json:"sort"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	DeletedAt   gorm.DeletedAt  `gorm:"index" json:"-"`
}

func (ArticleCollection) TableName() string { return "article_collections" }

// ─── PublishLog ────────────────────────────────────────────────────────────

// PublishLog 站点发布历史。
type PublishLog struct {
	ID          int64           `gorm:"primaryKey" json:"id"`
	SiteID      int64           `gorm:"not null" json:"site_id"`
	Version     int             `gorm:"not null;default:0" json:"version"`
	Snapshot    json.RawMessage `gorm:"type:json;not null" json:"snapshot"`
	PublishedBy int64           `gorm:"not null;default:0" json:"published_by"`
	Note        string          `gorm:"size:500;not null;default:''" json:"note"`
	CreatedAt   time.Time       `json:"created_at"`
}

func (PublishLog) TableName() string { return "site_publish_logs" }
