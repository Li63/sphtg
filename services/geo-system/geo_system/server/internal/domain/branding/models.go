// Package branding 代理套牌品牌 + 二级域名/自有域名。
//
// 职责:
//   - 代理在自己后台维护品牌(名称/logo/主题色)与域名(二级域名 / 自有域名)。
//   - 公开端点按 host 解析品牌:代理客户访问 <代理域名> 即见代理品牌(与登录无关)。
//   - 自有域名复用 sites 的 autocert(HTTP-01)自动签 HTTPS;HostPolicy 放行已校验域名。
//
// 品牌优先级(前端套用):代理品牌 > 企业自身 logo > 平台默认。
package branding

import (
	"encoding/json"
	"strings"
	"time"
)

// AgentBranding 代理套牌品牌(agent_brandings)。每个代理租户一行。
type AgentBranding struct {
	ID               int64      `gorm:"primaryKey" json:"id"`
	AgentTenantID    int64      `gorm:"column:agent_tenant_id;not null" json:"agent_tenant_id"`
	BrandName        string     `gorm:"column:brand_name;size:120;not null;default:''" json:"brand_name"`
	LogoURL          string     `gorm:"column:logo_url;size:500;not null;default:''" json:"logo_url"`
	ThemeTokens      string     `gorm:"column:theme_tokens_json;type:text" json:"-"` // JSON: {"primary":"#hex"}
	Subdomain        string     `gorm:"column:subdomain;size:63;not null;default:''" json:"subdomain"`
	CustomDomain     string     `gorm:"column:custom_domain;size:255;not null;default:''" json:"custom_domain"`
	DomainVerifiedAt *time.Time `gorm:"column:domain_verified_at" json:"domain_verified_at,omitempty"`
	// 备案号:代理白标域名(已验证自有域名 / 子域名)访问时,页脚展示代理自己的备案。
	// 留空则该代理旗下站点/控制台回落平台默认备案(见 systemsettings general)。
	ICPNumber   string `gorm:"column:icp_number;size:64;not null;default:''" json:"icp_number"`
	GonganBeian string `gorm:"column:gongan_beian;size:64;not null;default:''" json:"gongan_beian"`
	// PortalNavConfig 企业控制台导航栏目名称/描述自定义(JSON,按 section key 覆盖,空=默认)。
	// 形如 {"archive":{"name":"...","desc":"..."}, ...}。解析见 PortalNav()。
	PortalNavConfig string    `gorm:"column:portal_nav_config;type:text" json:"-"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func (AgentBranding) TableName() string { return "agent_brandings" }

// NavOverride 单个导航栏目的名称/描述覆盖(留空字段表示该字段不覆盖、回落默认)。
type NavOverride struct {
	Name string `json:"name,omitempty"`
	Desc string `json:"desc,omitempty"`
}

// ValidPortalNavKeys 可被代理自定义的控制台栏目 key(与 portal-web 侧栏分组 / 首页流水线 key 一致)。
// 仅这些 key 的覆盖会被存储/下发,杜绝任意键膨胀。
var ValidPortalNavKeys = map[string]bool{
	"archive": true, "corpus": true, "endorse": true,
	"matrix": true, "storefront": true, "metric": true,
}

// PortalNav 解析 portal_nav_config(解析失败/空 → nil)。仅保留合法 key 且至少有一个非空字段的项。
func (b *AgentBranding) PortalNav() map[string]NavOverride {
	if b.PortalNavConfig == "" {
		return nil
	}
	raw := map[string]NavOverride{}
	if err := json.Unmarshal([]byte(b.PortalNavConfig), &raw); err != nil {
		return nil
	}
	out := map[string]NavOverride{}
	for k, v := range raw {
		if !ValidPortalNavKeys[k] {
			continue
		}
		v.Name = strings.TrimSpace(v.Name)
		v.Desc = strings.TrimSpace(v.Desc)
		if v.Name == "" && v.Desc == "" {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// PrimaryColor 从 theme_tokens_json 取主色(无则空)。
func (b *AgentBranding) PrimaryColor() string {
	return b.tokens()["primary"]
}

// Tokens 解析主题 CSS 变量(解析失败返回空 map)。
func (b *AgentBranding) tokens() map[string]string {
	if b.ThemeTokens == "" {
		return map[string]string{}
	}
	m := map[string]string{}
	if err := json.Unmarshal([]byte(b.ThemeTokens), &m); err != nil {
		return map[string]string{}
	}
	return m
}

// PrimaryColorJSON 把主色封成 theme_tokens_json 存储用的 JSON 串。color 为空时返回 ""。
func PrimaryColorJSON(color string) string {
	if color == "" {
		return ""
	}
	b, _ := json.Marshal(map[string]string{"primary": color})
	return string(b)
}

// Resolved 公开按 host 解析出的品牌(未命中代理品牌时返回 nil,前端回落平台默认)。
type Resolved struct {
	AgentTenantID int64             `json:"agent_tenant_id"`
	BrandName     string            `json:"brand_name"`
	LogoURL       string            `json:"logo_url"`
	PrimaryColor  string            `json:"primary_color"`
	ThemeTokens   map[string]string `json:"theme_tokens,omitempty"`
	ICPNumber     string            `json:"icp_number"`
	GonganBeian   string            `json:"gongan_beian"`
}
