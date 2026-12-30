// seed.go 系统级主题 + 站点模板的"硬编码定义",启动期 upsert 到 themes 表。
//
// 设计:
//   - themes 入库:启动期按 code 幂等 upsert,允许超管在 admin 后续改 tokens
//   - templates 不入库:5 套模板是代码定义(TemplateSpec map),Fork 时直接用
//     这样改模板结构不需要 migration,新版本一发布即生效
//
// 5 套模板:saas / manufacturing / training / restaurant / general
package site

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ─── Themes 数据 ───────────────────────────────────────────────────────────

// SystemThemes 12 套系统级主题。
func SystemThemes() []Theme {
	return []Theme{
		mkTheme("saas", "SaaS · 极简蓝", "SaaS / 科技", map[string]string{
			"primary": "#3b82f6", "primary_hover": "#2563eb", "primary_text": "#ffffff",
			"bg": "#ffffff", "bg_subtle": "#f8fafc",
			"text": "#0f172a", "text_muted": "#64748b", "border": "#e2e8f0",
			"radius": "10px", "radius_lg": "20px",
			"font_family": "system-ui, -apple-system, 'PingFang SC', 'Microsoft YaHei', sans-serif",
		}, 1),
		mkTheme("manufacturing", "制造业 · 沉稳工业", "制造业 / 工业", map[string]string{
			"primary": "#0f172a", "primary_hover": "#1e293b", "primary_text": "#fbbf24",
			"bg": "#ffffff", "bg_subtle": "#f1f5f9",
			"text": "#0f172a", "text_muted": "#475569", "border": "#cbd5e1",
			"radius": "4px", "radius_lg": "8px",
			"font_family": "system-ui, -apple-system, 'PingFang SC', 'Microsoft YaHei', sans-serif",
		}, 2),
		mkTheme("training", "培训 · 暖橙活力", "教育 / 培训", map[string]string{
			"primary": "#f97316", "primary_hover": "#ea580c", "primary_text": "#ffffff",
			"bg": "#fffbf5", "bg_subtle": "#fff5e6",
			"text": "#1c1917", "text_muted": "#78716c", "border": "#fde68a",
			"radius": "16px", "radius_lg": "28px",
			"font_family": "system-ui, -apple-system, 'PingFang SC', 'Microsoft YaHei', sans-serif",
		}, 3),
		mkTheme("restaurant", "餐饮 · 食欲红", "餐饮 / 本地生活", map[string]string{
			"primary": "#dc2626", "primary_hover": "#b91c1c", "primary_text": "#ffffff",
			"bg": "#fffaf5", "bg_subtle": "#fef3ec",
			"text": "#1c1917", "text_muted": "#78716c", "border": "#fbd5b5",
			"radius": "20px", "radius_lg": "32px",
			"font_family": "'PingFang SC', 'Microsoft YaHei', 'Hiragino Sans GB', system-ui, sans-serif",
		}, 4),
		mkTheme("lawfirm", "律所 · 专业稳重", "律所 / 法律", map[string]string{
			"primary": "#7c2d12", "primary_hover": "#9a3412", "primary_text": "#fff7ed",
			"bg": "#ffffff", "bg_subtle": "#faf7f5",
			"bg_dark": "#1c1209", "text_inverted": "#fef3c7",
			"text": "#1c1917", "text_muted": "#57534e", "border": "#e7e5e4",
			"radius": "2px", "radius_lg": "6px",
			"font_family":  "Georgia, 'Source Han Serif SC', 'Songti SC', serif",
			"font_heading": "Georgia, 'Source Han Serif SC', 'Songti SC', serif",
		}, 5),
		mkTheme("consulting", "咨询 · 商务深蓝", "咨询 / 智库", map[string]string{
			"primary": "#1e293b", "primary_hover": "#0f172a", "primary_text": "#fef3c7",
			"bg": "#ffffff", "bg_subtle": "#f8fafc",
			"text": "#0f172a", "text_muted": "#64748b", "border": "#cbd5e1",
			"radius": "6px", "radius_lg": "12px",
			"font_family": "system-ui, -apple-system, 'PingFang SC', sans-serif",
		}, 6),
		mkTheme("ecommerce", "电商 · 活力橙红", "电商 / 零售", map[string]string{
			"primary": "#ef4444", "primary_hover": "#dc2626", "primary_text": "#ffffff",
			"bg": "#ffffff", "bg_subtle": "#fff7ed",
			"text": "#171717", "text_muted": "#525252", "border": "#fed7aa",
			"radius": "14px", "radius_lg": "24px",
			"font_family": "system-ui, -apple-system, 'PingFang SC', sans-serif",
		}, 7),
		mkTheme("beauty", "医美 · 优雅粉金", "医美 / 美业", map[string]string{
			"primary": "#be185d", "primary_hover": "#9d174d", "primary_text": "#ffffff",
			"bg": "#fffafa", "bg_subtle": "#fdf2f8",
			"text": "#1c1917", "text_muted": "#9ca3af", "border": "#fbcfe8",
			"radius": "22px", "radius_lg": "32px",
			"font_family": "'PingFang SC', 'Microsoft YaHei', system-ui, sans-serif",
		}, 8),
		mkTheme("healthcare", "医疗 · 洁净蓝白", "医疗 / 健康", map[string]string{
			"primary": "#0891b2", "primary_hover": "#0e7490", "primary_text": "#ffffff",
			"bg": "#ffffff", "bg_subtle": "#f0f9ff",
			"text": "#0f172a", "text_muted": "#64748b", "border": "#bae6fd",
			"radius": "8px", "radius_lg": "16px",
			"font_family": "system-ui, -apple-system, 'PingFang SC', sans-serif",
		}, 9),
		mkTheme("logistics", "物流 · 高效灰蓝", "物流 / 仓储", map[string]string{
			"primary": "#2563eb", "primary_hover": "#1d4ed8", "primary_text": "#ffffff",
			"bg": "#ffffff", "bg_subtle": "#eff6ff",
			"text": "#1e293b", "text_muted": "#64748b", "border": "#cbd5e1",
			"radius": "6px", "radius_lg": "12px",
			"font_family": "system-ui, -apple-system, 'PingFang SC', sans-serif",
		}, 10),
		mkTheme("finance", "金融 · 沉稳藏蓝金", "金融 / 投资", map[string]string{
			"primary": "#1e3a8a", "primary_hover": "#1e40af", "primary_text": "#fde68a",
			"bg": "#ffffff", "bg_subtle": "#f8fafc",
			"bg_dark": "#0a1530", "text_inverted": "#fde68a",
			"text": "#0f172a", "text_muted": "#475569", "border": "#cbd5e1",
			"radius": "4px", "radius_lg": "8px",
			"font_family":  "Georgia, 'Source Han Serif SC', 'PingFang SC', sans-serif",
			"font_heading": "Georgia, 'Source Han Serif SC', 'PingFang SC', sans-serif",
		}, 11),
		mkTheme("general", "通用 · 清新薄荷", "通用 / 多行业", map[string]string{
			"primary": "#14b8a6", "primary_hover": "#0d9488", "primary_text": "#ffffff",
			"bg": "#ffffff", "bg_subtle": "#f0fdfa",
			"text": "#0f172a", "text_muted": "#64748b", "border": "#ccfbf1",
			"radius": "12px", "radius_lg": "22px",
			"font_family": "system-ui, -apple-system, 'PingFang SC', 'Microsoft YaHei', sans-serif",
		}, 99),
	}
}

func mkTheme(code, name, industry string, tokens map[string]string, sort int) Theme {
	b, _ := json.Marshal(tokens)
	return Theme{
		Code: code, Name: name, Industry: industry,
		Tokens: b, IsSystem: 1, Enabled: 1, SortOrder: sort,
	}
}

// ─── Templates 数据(代码定义,不入库) ──────────────────────────────────────

// TemplateSpec 模板规格:一个站点初始的 Pages 列表 + 默认绑定的主题 code。
type TemplateSpec struct {
	Code        string
	Name        string
	Industry    string
	Description string
	ThemeCode   string     // fork 时按这个 code 查 themes 表拿 id
	Pages       []PageSpec // 创建出来的页面
}

// PageSpec 单页规格。
type PageSpec struct {
	Path           string
	Name           string
	IsHome         bool
	Layout         []BlockNode // 区块列表
	SEOTitle       string
	SEODescription string
}

// SystemTemplates 12 套系统级模板。
func SystemTemplates() map[string]TemplateSpec {
	return map[string]TemplateSpec{
		"saas":          saasTemplate(),
		"manufacturing": manufacturingTemplate(),
		"training":      trainingTemplate(),
		"restaurant":    restaurantTemplate(),
		"lawfirm":       lawfirmTemplate(),
		"consulting":    consultingTemplate(),
		"ecommerce":     ecommerceTemplate(),
		"beauty":        beautyTemplate(),
		"healthcare":    healthcareTemplate(),
		"logistics":     logisticsTemplate(),
		"finance":       financeTemplate(),
		"general":       generalTemplate(),
	}
}

// ─── 5 套模板的具体定义 ───────────────────────────────────────────────────

// header / footer / contact 各模板都用,抽工厂减少重复
func headerNav(brand string) BlockNode {
	return BlockNode{Type: "header_nav", Props: map[string]any{
		"brand_name": brand,
		"nav_links": []any{
			map[string]any{"label": "首页", "url": "/"},
			map[string]any{"label": "关于", "url": "/about"},
			map[string]any{"label": "服务", "url": "/services"},
			map[string]any{"label": "资讯", "url": "/articles"},
			map[string]any{"label": "联系", "url": "/contact"},
		},
		"cta_label": "立即咨询", "cta_url": "/contact",
	}}
}

func footerBlock() BlockNode {
	return BlockNode{Type: "footer", Props: map[string]any{
		"columns": []any{
			map[string]any{"title": "产品", "links": []any{
				map[string]any{"label": "首页", "url": "/"},
				map[string]any{"label": "服务", "url": "/services"},
			}},
			map[string]any{"title": "公司", "links": []any{
				map[string]any{"label": "关于我们", "url": "/about"},
				map[string]any{"label": "资讯", "url": "/articles"},
			}},
		},
	}}
}

func contactForm(goalID int64) BlockNode {
	return BlockNode{Type: "contact_form", Props: map[string]any{
		"title":           "联系我们",
		"subtitle":        "留下联系方式,我们 24 小时内回复",
		"submit_label":    "提交",
		"success_message": "已收到您的留言,我们尽快联系您",
		"goal_id":         float64(goalID),
	}}
}

func saasTemplate() TemplateSpec {
	return TemplateSpec{
		Code: "saas", Name: "SaaS · 极简蓝", Industry: "SaaS / 科技", ThemeCode: "saas",
		Description: "适合 B2B SaaS 产品官网,主推产品价值 + 转化",
		Pages: []PageSpec{
			{Path: "/", Name: "首页", IsHome: true, SEOTitle: "AI 写作 · 内容矩阵 · 多平台覆盖",
				Layout: []BlockNode{
					headerNav(""),
					{Type: "hero", Props: map[string]any{
						"title":     "用 AI 重塑你的内容生产",
						"subtitle":  "从关键词矩阵到多平台分发,一站式提升企业内容触达",
						"cta_label": "开始免费试用", "cta_url": "/contact",
					}},
					{Type: "logo_cloud", Props: map[string]any{"title": "数百家企业的选择",
						"logos": []any{}}},
					{Type: "feature_grid", Props: map[string]any{
						"title": "为什么选择我们", "columns": "3",
						"features": []any{
							map[string]any{"icon": "⚡", "title": "AI 高速生成", "desc": "10 秒生成一篇 SEO 友好的长文"},
							map[string]any{"icon": "🎯", "title": "精准关键词", "desc": "5 维矩阵覆盖搜索意图"},
							map[string]any{"icon": "📈", "title": "多平台覆盖", "desc": "百家号 / 头条 / 知乎一键分发"},
						},
					}},
					{Type: "stats_counter", Props: map[string]any{
						"items": []any{
							map[string]any{"value": "300", "suffix": "+", "label": "服务企业"},
							map[string]any{"value": "50", "suffix": "万", "label": "生成文章"},
							map[string]any{"value": "99.9", "suffix": "%", "label": "API 可用性"},
						},
					}},
					{Type: "article_list", Props: map[string]any{"title": "最新行业洞察", "limit": float64(6)}},
					{Type: "cta", Props: map[string]any{"title": "准备好了吗?",
						"subtitle":     "免费试用 7 天,无需信用卡",
						"button_label": "立即体验", "button_url": "/contact"}},
					footerBlock(),
				}},
			{Path: "/about", Name: "关于我们", SEOTitle: "关于我们",
				Layout: []BlockNode{headerNav(""),
					{Type: "hero", Props: map[string]any{"title": "关于我们", "subtitle": "用 AI 让企业内容更高效"}},
					{Type: "feature_split", Props: map[string]any{
						"title": "我们的使命", "desc": "让每家企业都能拥有专业级的内容引擎",
						"bullets": []any{"扎根 SEO/GEO 5 年", "深度服务 300+ 企业", "持续迭代的 AI 模型"},
					}},
					footerBlock()}},
			{Path: "/services", Name: "服务", SEOTitle: "我们提供的服务",
				Layout: []BlockNode{headerNav(""),
					{Type: "hero", Props: map[string]any{"title": "我们的服务", "subtitle": "覆盖内容生产全链路"}},
					{Type: "feature_grid", Props: map[string]any{"columns": "2",
						"features": []any{
							map[string]any{"icon": "📝", "title": "AI 文章生成", "desc": "基于知识库 + RAG 的长文生成"},
							map[string]any{"icon": "🚀", "title": "多平台发布", "desc": "百家号/头条/知乎/微信公众号"},
							map[string]any{"icon": "🌐", "title": "企业 AI 官网", "desc": "可视化拖拽 + 自定义域名"},
							map[string]any{"icon": "🤖", "title": "AI 客服助手", "desc": "基于企业知识库的 7x24 应答"},
						}}},
					footerBlock()}},
			{Path: "/articles", Name: "资讯", SEOTitle: "行业洞察",
				Layout: []BlockNode{headerNav(""),
					{Type: "hero", Props: map[string]any{"title": "行业洞察", "subtitle": "持续输出 SEO/GEO 一手实践"}},
					{Type: "article_list", Props: map[string]any{"limit": float64(12), "layout": "cards"}},
					footerBlock()}},
			{Path: "/contact", Name: "联系", SEOTitle: "联系我们",
				Layout: []BlockNode{headerNav(""), contactForm(0), footerBlock()}},
		},
	}
}

func manufacturingTemplate() TemplateSpec {
	return TemplateSpec{
		Code: "manufacturing", Name: "制造业 · 沉稳工业", Industry: "制造业 / 工业",
		ThemeCode:   "manufacturing",
		Description: "适合制造业 / 工业企业,强调实力与产能",
		Pages: []PageSpec{
			{Path: "/", Name: "首页", IsHome: true,
				Layout: []BlockNode{
					headerNav(""),
					{Type: "hero", Variant: "dark", Props: map[string]any{
						"title":     "智能制造 · 精工品质",
						"subtitle":  "20 年工业积淀,服务全球客户",
						"cta_label": "查看产能", "cta_url": "/services"}},
					{Type: "stats_counter", Props: map[string]any{
						"title": "用数字说话",
						"items": []any{
							map[string]any{"value": "20", "suffix": "年", "label": "行业经验"},
							map[string]any{"value": "200000", "suffix": "件", "label": "年产能"},
							map[string]any{"value": "ISO 9001", "label": "质量认证"},
							map[string]any{"value": "30", "suffix": "+", "label": "出口国家"},
						}}},
					{Type: "feature_split", Props: map[string]any{
						"title":   "全流程自主可控",
						"desc":    "从原料到成品,每一道工序皆在自有产线完成",
						"bullets": []any{"原料溯源", "5 道质检", "全程可追溯", "OEM / ODM 接单"}}},
					{Type: "feature_grid", Props: map[string]any{
						"title": "核心产品线", "columns": "3",
						"features": []any{
							map[string]any{"icon": "🔧", "title": "精密机械"},
							map[string]any{"icon": "⚙️", "title": "工业自动化"},
							map[string]any{"icon": "🏭", "title": "智能产线"},
						}}},
					{Type: "logo_cloud", Props: map[string]any{"title": "服务客户"}},
					{Type: "cta", Props: map[string]any{
						"title": "需要定制?", "subtitle": "工程师 1V1 对接,48 小时给出方案",
						"button_label": "提交需求", "button_url": "/contact"}},
					footerBlock(),
				}},
			{Path: "/services", Name: "产品", SEOTitle: "产品与服务",
				Layout: []BlockNode{headerNav(""),
					{Type: "hero", Variant: "dark", Props: map[string]any{"title": "产品中心"}},
					{Type: "feature_grid", Props: map[string]any{"columns": "2",
						"features": []any{
							map[string]any{"icon": "🔩", "title": "精密零件", "desc": "公差 ±0.005mm,航天级品控"},
							map[string]any{"icon": "🦾", "title": "工业机器人", "desc": "6 轴 / 多关节,可二次开发"},
							map[string]any{"icon": "📦", "title": "自动化包装线", "desc": "ODM 定制,产能可达 1200 件/小时"},
							map[string]any{"icon": "🧪", "title": "材料研发", "desc": "新型合金,适合极端工况"},
						}}},
					footerBlock()}},
			{Path: "/about", Name: "关于", Layout: []BlockNode{headerNav(""),
				{Type: "hero", Props: map[string]any{"title": "关于我们"}},
				{Type: "feature_split", Props: map[string]any{"title": "二十年坚守"}},
				{Type: "testimonial_list", Props: map[string]any{"title": "客户证言"}},
				footerBlock()}},
			{Path: "/articles", Name: "新闻", Layout: []BlockNode{headerNav(""),
				{Type: "hero", Props: map[string]any{"title": "新闻动态"}},
				{Type: "article_list", Props: map[string]any{"layout": "list", "limit": float64(10)}},
				footerBlock()}},
			{Path: "/contact", Name: "联系", Layout: []BlockNode{headerNav(""), contactForm(0), footerBlock()}},
		},
	}
}

func trainingTemplate() TemplateSpec {
	return TemplateSpec{
		Code: "training", Name: "培训 · 暖橙活力", Industry: "教育 / 培训",
		ThemeCode:   "training",
		Description: "适合企业内训 / 公开课 / 考试机构",
		Pages: []PageSpec{
			{Path: "/", Name: "首页", IsHome: true,
				Layout: []BlockNode{
					headerNav(""),
					{Type: "hero", Props: map[string]any{
						"title":     "让学习变得高效有趣",
						"subtitle":  "10 年经验,陪伴 50 万学员成长",
						"cta_label": "免费试听", "cta_url": "/contact"}},
					{Type: "feature_grid", Props: map[string]any{
						"title": "为什么选择我们", "columns": "3",
						"features": []any{
							map[string]any{"icon": "🎓", "title": "名师团队", "desc": "100+ 一线大厂讲师"},
							map[string]any{"icon": "📚", "title": "体系课程", "desc": "从入门到精通的学习路径"},
							map[string]any{"icon": "💼", "title": "就业服务", "desc": "结课内推 800+ 合作企业"},
						}}},
					{Type: "testimonial_list", Props: map[string]any{"title": "学员怎么说"}},
					{Type: "faq", Props: map[string]any{
						"title": "常见问题",
						"items": []any{
							map[string]any{"q": "课程能退费吗?", "a": "学习未过 30% 进度可全额退款"},
							map[string]any{"q": "是否包就业?", "a": "结课后提供 6 个月内推服务,不限次"},
						}}},
					{Type: "cta", Props: map[string]any{"title": "开启你的进阶之路",
						"button_label": "免费试听一节", "button_url": "/contact"}},
					footerBlock(),
				}},
			{Path: "/services", Name: "课程", Layout: []BlockNode{headerNav(""),
				{Type: "hero", Props: map[string]any{"title": "全部课程"}},
				{Type: "feature_grid", Props: map[string]any{"columns": "3"}},
				footerBlock()}},
			{Path: "/about", Name: "关于", Layout: []BlockNode{headerNav(""),
				{Type: "hero", Props: map[string]any{"title": "关于我们"}},
				{Type: "stats_counter", Props: map[string]any{"items": []any{
					map[string]any{"value": "50", "suffix": "万", "label": "学员"},
					map[string]any{"value": "10", "suffix": "年", "label": "教研沉淀"},
					map[string]any{"value": "98", "suffix": "%", "label": "好评率"}}}},
				footerBlock()}},
			{Path: "/articles", Name: "知识库", Layout: []BlockNode{headerNav(""),
				{Type: "hero", Props: map[string]any{"title": "免费学习资料"}},
				{Type: "article_list", Props: map[string]any{"limit": float64(12)}},
				footerBlock()}},
			{Path: "/contact", Name: "试听", Layout: []BlockNode{headerNav(""), contactForm(0), footerBlock()}},
		},
	}
}

func restaurantTemplate() TemplateSpec {
	return TemplateSpec{
		Code: "restaurant", Name: "餐饮 · 食欲红", Industry: "餐饮 / 本地生活",
		ThemeCode:   "restaurant",
		Description: "连锁餐饮 / 单店 / 茶饮;fullbleed Hero + 招牌菜单",
		Pages: []PageSpec{
			{Path: "/", Name: "首页", IsHome: true,
				Layout: []BlockNode{
					headerNav(""),
					{Type: "hero", Variant: "fullbleed", Props: map[string]any{
						"title":     "好味道,看得见",
						"subtitle":  "30 年祖传秘方,每一道都是诚意",
						"cta_label": "查看菜单", "cta_url": "#menu",
						"secondary_cta_label": "找门店", "secondary_cta_url": "/contact"}},
					{Type: "menu_showcase", Props: map[string]any{
						"title": "招牌推荐",
						"categories": []any{
							map[string]any{"name": "招牌菜", "items": []any{
								map[string]any{"name": "招牌红烧肉", "price": "58", "desc": "祖传秘方,肥而不腻", "tag": "招牌"},
								map[string]any{"name": "酸菜鱼", "price": "68", "desc": "鱼肉鲜嫩,酸辣开胃"},
								map[string]any{"name": "麻婆豆腐", "price": "28", "desc": "正宗川味,麻辣鲜香"},
								map[string]any{"name": "宫保鸡丁", "price": "38", "desc": "辣中带甜,荔枝口"},
							}},
							map[string]any{"name": "特价套餐", "items": []any{
								map[string]any{"name": "双人套餐", "price": "128", "desc": "4 菜 1 汤 + 2 杯饮品", "tag": "热卖"},
								map[string]any{"name": "家庭套餐", "price": "228", "desc": "6 菜 1 汤,适合 4 人"},
							}},
						}}},
					{Type: "stats_counter", Props: map[string]any{
						"items": []any{
							map[string]any{"value": "30", "suffix": "年", "label": "传承"},
							map[string]any{"value": "50", "suffix": "+", "label": "门店"},
							map[string]any{"value": "10", "suffix": "万", "label": "好评"},
							map[string]any{"value": "4.9", "label": "平均评分"},
						}}},
					{Type: "testimonial_list", Props: map[string]any{"title": "食客说"}},
					{Type: "cta", Props: map[string]any{
						"title": "找最近的门店", "subtitle": "全国 50+ 门店等你",
						"button_label": "查看门店", "button_url": "/contact"}},
					footerBlock(),
				}},
			{Path: "/services", Name: "菜单",
				Layout: []BlockNode{headerNav(""),
					{Type: "hero", Props: map[string]any{"title": "招牌菜单"}},
					{Type: "feature_grid", Props: map[string]any{"columns": "3"}},
					footerBlock()}},
			{Path: "/about", Name: "故事", Layout: []BlockNode{headerNav(""),
				{Type: "hero", Props: map[string]any{"title": "我们的故事"}},
				{Type: "feature_split", Props: map[string]any{"title": "从一家小店开始"}},
				footerBlock()}},
			{Path: "/articles", Name: "动态", Layout: []BlockNode{headerNav(""),
				{Type: "hero", Props: map[string]any{"title": "新品 · 活动"}},
				{Type: "article_list", Props: map[string]any{"limit": float64(9)}},
				footerBlock()}},
			{Path: "/contact", Name: "门店", Layout: []BlockNode{headerNav(""), contactForm(0), footerBlock()}},
		},
	}
}

func generalTemplate() TemplateSpec {
	return TemplateSpec{
		Code: "general", Name: "通用 · 清新薄荷", Industry: "通用 / 多行业",
		ThemeCode:   "general",
		Description: "兜底骨架,适合任意行业,后续在编辑器自由调整",
		Pages: []PageSpec{
			{Path: "/", Name: "首页", IsHome: true,
				Layout: []BlockNode{
					headerNav(""),
					{Type: "hero", Props: map[string]any{
						"title":     "欢迎来到我们的网站",
						"subtitle":  "为客户创造持续价值",
						"cta_label": "了解更多", "cta_url": "/about"}},
					{Type: "feature_grid", Props: map[string]any{
						"title": "我们的优势", "columns": "3"}},
					{Type: "article_list", Props: map[string]any{"limit": float64(6)}},
					{Type: "cta", Props: map[string]any{"button_label": "联系我们", "button_url": "/contact"}},
					footerBlock(),
				}},
			{Path: "/about", Name: "关于", Layout: []BlockNode{headerNav(""),
				{Type: "hero", Props: map[string]any{"title": "关于我们"}},
				{Type: "feature_split", Props: map[string]any{"title": "我们是谁"}},
				footerBlock()}},
			{Path: "/services", Name: "服务", Layout: []BlockNode{headerNav(""),
				{Type: "hero", Props: map[string]any{"title": "服务范围"}},
				{Type: "feature_grid", Props: map[string]any{"columns": "2"}},
				footerBlock()}},
			{Path: "/articles", Name: "资讯", Layout: []BlockNode{headerNav(""),
				{Type: "hero", Props: map[string]any{"title": "最新资讯"}},
				{Type: "article_list", Props: map[string]any{"limit": float64(12)}},
				footerBlock()}},
			{Path: "/contact", Name: "联系", Layout: []BlockNode{headerNav(""), contactForm(0), footerBlock()}},
		},
	}
}

// ─── Seed + Fork ──────────────────────────────────────────────────────────

// SeedSystem 启动期把系统主题 upsert 到 themes 表。
// 模板不入表,只在内存。
//
// 幂等:存在则更新 name/industry/tokens,不动 enabled/sort_order(允许超管手动调)。
func (s *Service) SeedSystem() error {
	for _, t := range SystemThemes() {
		var exist Theme
		err := s.db.Where("code = ?", t.Code).First(&exist).Error
		if err == nil {
			updates := map[string]any{
				"name":      t.Name,
				"industry":  t.Industry,
				"tokens":    t.Tokens,
				"is_system": int8(1),
			}
			if err := s.db.Model(&Theme{}).Where("id = ?", exist.ID).Updates(updates).Error; err != nil {
				return fmt.Errorf("update theme %s: %w", t.Code, err)
			}
			continue
		}
		// 不存在 → insert
		nt := t
		if err := s.db.Create(&nt).Error; err != nil {
			return fmt.Errorf("create theme %s: %w", t.Code, err)
		}
	}
	return nil
}

// ForkOptions 从模板 fork 出一个新站点的参数。
type ForkOptions struct {
	TenantID     int64
	UserID       int64
	TemplateCode string
	Slug         string // 留空 → 自动取 tenant 名 + 时间戳
	Name         string // 留空 → 用模板 Name + 默认后缀
	BrandName    string // 替换 header_nav 的 brand_name
	GoalID       int64  // 注入 contact_form.goal_id
}

// ForkFromTemplate 把系统模板复制成一份属于 tenant 的新 site + 多个 pages。
//
// 流程:
//  1. 找模板 spec
//  2. 找对应 theme(按 spec.ThemeCode)
//  3. 创建 Site
//  4. 创建所有 Page(replace brand / goal_id)
//  5. 返回创建好的 Site
func (s *Service) ForkFromTemplate(opt ForkOptions) (*Site, error) {
	if opt.TenantID <= 0 {
		return nil, errors.New("tenant_id required")
	}
	specs := SystemTemplates()
	spec, ok := specs[opt.TemplateCode]
	if !ok {
		return nil, fmt.Errorf("unknown template code: %s", opt.TemplateCode)
	}
	theme, err := s.GetThemeByCode(spec.ThemeCode)
	if err != nil {
		return nil, fmt.Errorf("theme %s not found(maybe SeedSystem not run): %w", spec.ThemeCode, err)
	}
	// slug 留空即可:CreateSite 会据租户生成「全局唯一」slug(企业零感知,不再手填)。
	// 不在此处预生成,避免与 CreateSite 的唯一性逻辑各拼一套、口径漂移。
	slug := strings.TrimSpace(opt.Slug)
	name := strings.TrimSpace(opt.Name)
	if name == "" {
		name = spec.Name
	}

	st := &Site{
		TenantID:     opt.TenantID,
		Slug:         slug,
		Name:         name,
		TemplateCode: spec.Code,
		ThemeID:      theme.ID,
		Status:       StatusDraft,
		CreatedBy:    opt.UserID,
	}
	if err := s.CreateSite(st); err != nil {
		return nil, fmt.Errorf("create site: %w", err)
	}

	// 创建页面
	for i, ps := range spec.Pages {
		layoutCopy := injectFork(ps.Layout, opt.BrandName, opt.GoalID)
		layoutJSON, err := json.Marshal(layoutCopy)
		if err != nil {
			return nil, fmt.Errorf("marshal layout for %s: %w", ps.Path, err)
		}
		p := &Page{
			SiteID:         st.ID,
			Path:           ps.Path,
			Name:           ps.Name,
			TemplateCode:   spec.Code,
			Layout:         layoutJSON,
			SEOTitle:       ps.SEOTitle,
			SEODescription: ps.SEODescription,
			IsHome:         boolToInt8(ps.IsHome),
			Status:         StatusDraft,
			SortOrder:      i,
		}
		if err := s.CreatePage(p); err != nil {
			return nil, fmt.Errorf("create page %s: %w", ps.Path, err)
		}
	}
	return st, nil
}

// injectFork 把品牌名 / goal_id 写到对应 block props 里,**并把行业特定话术清空**,
// 保留区块结构和 variant / 列数 / 列表项结构示例;顶层 text/textarea 类(title/subtitle/desc 等)
// 设空,渲染时走模板默认值 / Org binding 兜底,AI 重写时也不会被行业模板话术带偏。
//
// 保留的部分:
//   - block.Variant(布局变体)
//   - 列数/方向/数据源等参数(columns / orientation / limit / layout / sort 等)
//   - 列表型字段中各 item 的子内容(features / items / testimonials / steps / 等),
//     这些是"占位结构示例",让用户进编辑器看到"应该填几条"
//
// 清空的部分:
//   - 顶层 title / subtitle / desc / description / tagline / cta_label / button_label
//     / cta_url / button_url / success_message 等 — 用户在编辑器手填或 AI 帮我写
//
// 例外注入:
//   - header_nav / footer 的 brand_name = 企业名
//   - contact_form 的 goal_id = AI 一键生成时选的转化目标
func injectFork(nodes []BlockNode, brand string, goalID int64) []BlockNode {
	// 行业特定话术需要清空的 prop key 白名单(顶层文案,不包括列表内子项)
	clearKeys := map[string]bool{
		"title":               true,
		"subtitle":            true,
		"desc":                true,
		"description":         true,
		"tagline":             true,
		"cta_label":           true,
		"cta_url":             true,
		"button_label":        true,
		"button_url":          true,
		"secondary_cta_label": true,
		"secondary_cta_url":   true,
		"submit_label":        true,
		"success_message":     true,
		"copyright":           true,
		"welcome_message":     true,
	}
	out := make([]BlockNode, 0, len(nodes))
	for _, n := range nodes {
		cp := BlockNode{Type: n.Type, Variant: n.Variant}
		cp.Props = make(map[string]any, len(n.Props))
		for k, v := range n.Props {
			if clearKeys[k] {
				// 跳过 — fork 后 prop 为空,模板渲染时走 Org binding 或留空
				continue
			}
			cp.Props[k] = v
		}
		switch n.Type {
		case "header_nav", "footer":
			if brand != "" {
				cp.Props["brand_name"] = brand
			}
		case "contact_form":
			if goalID > 0 {
				cp.Props["goal_id"] = float64(goalID)
			}
		}
		out = append(out, cp)
	}
	return out
}

func boolToInt8(b bool) int8 {
	if b {
		return 1
	}
	return 0
}
