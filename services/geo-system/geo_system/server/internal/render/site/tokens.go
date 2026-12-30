// tokens.go 主题 tokens 解析与 CSS Variables 生成。
//
// theme.tokens 数据库存的是 {string -> string} 的 JSON,例如:
//
//	{
//	  "primary": "#3b82f6",
//	  "bg": "#ffffff",
//	  "text": "#0f172a",
//	  "radius": "12px",
//	  "font_family": "system-ui, ..."
//	}
//
// 渲染时把这些 key 转成 CSS Variables 灌进站点 <style>:root{...}</style>。
//
// 安全:tokens 来源于受信端(超管或租户后台),但仍按白名单过滤,
// 避免 \r\n、闭合 </style>、CSS expression 等注入面。
package site

import (
	"encoding/json"
	"fmt"
	"html/template"
	"sort"
	"strings"
)

// ThemeTokens 强类型 token map。
//
// 不直接用 map[string]string 是为了 (1) 默认值合并、(2) 输出确定性顺序、(3) key 校验。
type ThemeTokens map[string]string

// DefaultTokens 默认主题(蓝色科技调,适用 SaaS / 通用)。
// 任何未提供的 token 都从这里兜底,保证站点不会渲染出 var(--g-site-primary) 但实际没值。
//
// 新增 token 后,记得:
//  1. 加到 tokenKeyAllowed 白名单
//  2. 在 templates 里用 var(--g-site-<key-with-dash>)
//  3. (推荐) 在 SystemThemes() 每套主题里显式填值,让企业切主题时这部分也跟着变
//
// "风格层"字段(heading_weight / heading_letter_spacing 等)由 StylePresets()
// 在 site.Settings.style_preset 设置时单独叠加;主题层只管颜色基调,风格层管质感。
func DefaultTokens() ThemeTokens {
	return ThemeTokens{
		"primary":       "#3b82f6",
		"primary_hover": "#2563eb",
		"primary_text":  "#ffffff",
		"bg":            "#ffffff",
		"bg_subtle":     "#f8fafc",
		"bg_dark":       "#0f172a", // 用于 hero --dark variant / 深色 section
		"text":          "#0f172a",
		"text_muted":    "#64748b",
		"text_inverted": "#f8fafc", // 用于深色 section 上的文字
		"border":        "#e2e8f0",
		"radius":        "12px",
		"radius_lg":     "20px",
		"font_family":   "system-ui, -apple-system, 'PingFang SC', 'Microsoft YaHei', sans-serif",
		"font_heading":  "system-ui, -apple-system, 'PingFang SC', 'Microsoft YaHei', sans-serif",
		"container_max": "1200px",
		"shadow":        "0 4px 12px rgba(15, 23, 42, 0.06)",
		"hero_overlay":  "linear-gradient(180deg, var(--g-site-bg) 0%, var(--g-site-bg-subtle) 100%)",
		// 风格层默认值(business_gray 风格)
		"heading_weight":         "700",
		"heading_letter_spacing": "-0.01em",
		"divider_color":          "#e2e8f0",
		"divider_style":          "solid",
	}
}

// tokenKeyAllowed 白名单(扩展 token 时把 key 加到这里)。
var tokenKeyAllowed = map[string]bool{
	"primary": true, "primary_hover": true, "primary_text": true,
	"bg": true, "bg_subtle": true, "bg_dark": true,
	"text": true, "text_muted": true, "text_inverted": true,
	"border": true,
	"radius": true, "radius_lg": true,
	"font_family":   true,
	"font_heading":  true,
	"container_max": true,
	"shadow":        true,
	"hero_overlay":  true,
	// 风格层
	"heading_weight":         true,
	"heading_letter_spacing": true,
	"divider_color":          true,
	"divider_style":          true,
}

// StylePresetCode 站点级"风格"枚举。
//
// 与 ThemeID(主题/颜色基调)正交:主题决定颜色,风格决定质感(字重 / 圆角 / 阴影 / 分隔)。
// 用户既可以选"医美主题(粉色)"再叠加"极简风格(细字重 / 无阴影)",得到组合效果。
type StylePresetCode string

const (
	StyleBusinessGray StylePresetCode = "business_gray" // 默认:实色重字重,商务沉稳
	StyleTechBlue     StylePresetCode = "tech_blue"     // 科技感:加大字重 + 软阴影 + 渐变
	StyleMinimal      StylePresetCode = "minimal"       // 极简:细字重 + 无阴影 + 直角分隔
	StyleWarm         StylePresetCode = "warm"          // 温暖:中等字重 + 大圆角 + 暖阴影
	StyleIllustration StylePresetCode = "illustration"  // 插画:重圆角 + 强阴影 + 多分隔
)

// AllStylePresets 给前端下拉用,顺序即推荐优先级。
func AllStylePresets() []StylePresetCode {
	return []StylePresetCode{
		StyleBusinessGray, StyleTechBlue, StyleMinimal, StyleWarm, StyleIllustration,
	}
}

// StylePresets 5 套风格预设。
//
// 每套覆盖以下"质感"字段(仅这些,不动颜色,确保和任何行业主题都能叠加):
//   - heading_weight / heading_letter_spacing
//   - radius / radius_lg
//   - shadow
//   - divider_color / divider_style
//
// 在 engine.go 渲染时,LoadTokensWithStyle 会把对应风格的字段覆盖到 theme tokens 上。
func StylePresets() map[StylePresetCode]map[string]string {
	return map[StylePresetCode]map[string]string{
		StyleBusinessGray: {
			"heading_weight":         "700",
			"heading_letter_spacing": "-0.01em",
			"radius":                 "8px",
			"radius_lg":              "14px",
			"shadow":                 "0 4px 12px rgba(15, 23, 42, 0.06)",
			"divider_style":          "solid",
		},
		StyleTechBlue: {
			"heading_weight":         "800",
			"heading_letter_spacing": "-0.02em",
			"radius":                 "12px",
			"radius_lg":              "20px",
			"shadow":                 "0 8px 24px rgba(15, 23, 42, 0.08), 0 2px 6px rgba(15, 23, 42, 0.04)",
			"divider_style":          "solid",
		},
		StyleMinimal: {
			"heading_weight":         "500",
			"heading_letter_spacing": "0em",
			"radius":                 "0px",
			"radius_lg":              "2px",
			"shadow":                 "none",
			"divider_style":          "solid",
		},
		StyleWarm: {
			"heading_weight":         "600",
			"heading_letter_spacing": "-0.005em",
			"radius":                 "16px",
			"radius_lg":              "28px",
			"shadow":                 "0 6px 20px rgba(180, 83, 9, 0.08)",
			"divider_style":          "dashed",
		},
		StyleIllustration: {
			"heading_weight":         "800",
			"heading_letter_spacing": "-0.015em",
			"radius":                 "22px",
			"radius_lg":              "36px",
			"shadow":                 "0 10px 28px rgba(67, 56, 202, 0.12)",
			"divider_style":          "dashed",
		},
	}
}

// ApplyStylePreset 把风格预设的字段覆盖到 tokens 上。
//
// 空字符串 / 未知 code → 不动 tokens(返回原样)。
// 旧站点没设 style_preset 时 code="",这里直接 noop —— 保持 theme 原有 radius / shadow 不被强制覆盖,
// 是向后兼容的关键路径。
func (t ThemeTokens) ApplyStylePreset(code StylePresetCode) ThemeTokens {
	if code == "" {
		return t
	}
	preset, ok := StylePresets()[code]
	if !ok {
		return t
	}
	for k, v := range preset {
		if !tokenKeyAllowed[k] {
			continue
		}
		if v = sanitizeTokenValue(v); v != "" {
			t[k] = v
		}
	}
	return t
}

// LoadTokens 从 theme.tokens 的 JSON 字节中解析 + 默认兜底。
//
// raw 为空 / 解析失败 → 用 DefaultTokens 兜底(不报错,避免单条数据问题搞挂渲染)。
func LoadTokens(raw []byte) ThemeTokens {
	out := DefaultTokens()
	if len(raw) == 0 {
		return out
	}
	var parsed map[string]string
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return out
	}
	for k, v := range parsed {
		k = strings.ToLower(strings.TrimSpace(k))
		if !tokenKeyAllowed[k] {
			continue
		}
		if v = sanitizeTokenValue(v); v != "" {
			out[k] = v
		}
	}
	return out
}

// sanitizeTokenValue 阻断 CSS 注入面。
//
// 注意 CSS Variables 写在 <style> 块里,内部不是 HTML escape 上下文,
// 必须自己挡掉 \r \n 和能闭合 style 块的字符串。
func sanitizeTokenValue(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	// 阻断换行 + style 标签闭合 + CSS 危险关键字
	if strings.ContainsAny(v, "\r\n") {
		return ""
	}
	lower := strings.ToLower(v)
	// 危险串:除标签闭合 / 脚本 / expression 外,还要挡住能突破 ":root{ ... }" 块的字符——
	//   "}" 提前闭合 :root 后注入任意规则;";" 在 :root 内追加额外声明;"{" / "@" 构造新规则 / at-rule;
	//   任意形式的 url(( 单/双/无引号 )可让 html 根元素加载外部资源(埋点 / 数据外带)。
	// 合法 token 值只有颜色(#hex/rgb/rgba/hsl)、尺寸(px/rem/%)、字体名、阴影、linear-gradient、var(),
	// 这些都不含 } { ; @ 或 url(,故全量拦截不误伤(已对照 DefaultTokens / StylePresets 全部字段确认)。
	dangerous := []string{"</style", "<script", "javascript:", "expression(", "url(", "}", "{", ";", "@"}
	for _, d := range dangerous {
		if strings.Contains(lower, d) {
			return ""
		}
	}
	// 简单长度上限
	if len(v) > 240 {
		return ""
	}
	return v
}

// CSSVariables 把 tokens 拼成 ":root{--g-site-X:Y;...}" 中的内部部分,
// 返回值是 template.CSS,在模板里用 {{.CSSVars}} 输出时不会被 html/template 转义。
func (t ThemeTokens) CSSVariables() template.CSS {
	// 排序,输出确定性,便于缓存命中
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "--g-site-%s:%s;", strings.ReplaceAll(k, "_", "-"), t[k])
	}
	return template.CSS(b.String())
}
