// schemas.go 区块属性 schema 定义。
//
// 每个 block type 配一份 PropsSchema(字段清单 + 类型 + 默认值 + 说明),供:
//  1. 编辑器右侧属性面板按 schema 渲染 — 字段全部可见,而不是只有 fork 时填的几个
//  2. AI 帮我写 propGuide 知道字段语义(已在 handlers/aihelper.go 用)
//  3. fork 时初始化默认 props,保证用户进编辑器就有完整字段
//
// 字段类型(FieldType):
//
//	"text"     单行文本
//	"textarea" 多行文本
//	"url"      链接(站内路径/锚点/外链)
//	"image"    图片 URL(支持图库选择)
//	"color"    颜色值 #rrggbb
//	"number"   数字
//	"select"   下拉选择(配 Options)
//	"bool"     开关
//	"list"     列表(配 ItemFields 描述每项结构)
package site

// FieldType 字段类型枚举。
type FieldType string

const (
	FieldText     FieldType = "text"
	FieldTextarea FieldType = "textarea"
	FieldURL      FieldType = "url"
	FieldImage    FieldType = "image"
	FieldColor    FieldType = "color"
	FieldNumber   FieldType = "number"
	FieldSelect   FieldType = "select"
	FieldBool     FieldType = "bool"
	FieldList     FieldType = "list"
)

// PropField 单个字段的定义。
type PropField struct {
	Key        string      `json:"key"`
	Label      string      `json:"label"`
	Type       FieldType   `json:"type"`
	Default    any         `json:"default,omitempty"`
	Required   bool        `json:"required,omitempty"`
	Help       string      `json:"help,omitempty"`
	Options    []string    `json:"options,omitempty"`     // for select
	ItemFields []PropField `json:"item_fields,omitempty"` // for list:每项内部结构
	Max        int         `json:"max,omitempty"`         // for list:最多几项
}

// BlockSchema 一个 block type 的完整 schema。
type BlockSchema struct {
	Type        string      `json:"type"`
	Label       string      `json:"label"`
	Description string      `json:"description"`
	Variants    []string    `json:"variants,omitempty"`
	Fields      []PropField `json:"fields"`
}

// overrideFields 所有 block 通用的"高级配色"字段(对应前端「配色」分组)。
//
// 命名以下划线开头是为了与"用户业务字段"区分,渲染端(engine.go extractOverrideStyle)检测到
// 这些值时给 section 注入 inline style="--g-site-primary: ...; --g-site-border: ...;" 局部覆盖
// 站点级 theme;不填(空字符串)时不注入对应变量,完全继承 site theme。每个 key 都精确映射到
// 一个站点级 CSS 变量(见 extractOverrideStyle 的 pairs),不用改任何模板 —— 只要 block 用了
// var(--g-site-*) 取色,override 就自动在该区块内局部生效、不影响其它区块。
//
// 设计原则:仍是"精选部位"而非全量开放 —— 挑用户最常想单独调的 8 个部位(按钮底/按钮字/标题/
// 正文/次级文字/区块背景/卡片背景/边框)。全部留空 = 完全继承站点主题,零回归。
func overrideFields() []PropField {
	return []PropField{
		{Key: "_override_primary", Label: "主色 / 按钮底色", Type: FieldColor,
			Help: "覆盖站点主色(按钮底色、链接、强调色),留空 = 继承"},
		{Key: "_override_button_text", Label: "按钮文字色", Type: FieldColor,
			Help: "主按钮上的文字颜色,留空 = 继承(默认白色)"},
		{Key: "_override_heading", Label: "标题文字色", Type: FieldColor,
			Help: "覆盖标题颜色,留空 = 跟随正文文字色"},
		{Key: "_override_text", Label: "正文文字色", Type: FieldColor,
			Help: "覆盖正文颜色,留空 = 继承。深色背景时配浅色文字"},
		{Key: "_override_text_muted", Label: "次级 / 说明文字色", Type: FieldColor,
			Help: "副标题、说明、元信息等次级文字,留空 = 继承"},
		{Key: "_override_bg", Label: "区块背景色", Type: FieldColor,
			Help: "覆盖区块背景,留空 = 继承。设为深色时务必同时把正文/标题文字色设为浅色,否则文字看不清"},
		{Key: "_override_surface", Label: "卡片 / 内层背景色", Type: FieldColor,
			Help: "卡片、引用、代码块等内层面的背景,留空 = 继承"},
		{Key: "_override_border", Label: "边框 / 分隔线色", Type: FieldColor,
			Help: "卡片边框、分隔线颜色,留空 = 继承"},
	}
}

func withOverrides(base []PropField) []PropField {
	return append(base, overrideFields()...)
}

// BlockSchemas 返回所有 block 的 schema。
//
// variants 命名规范:小写 + 下划线;default 永远是第一个(渲染端默认 fallback)。
// 一个 block 至少 2-3 个 variants,确保用户在不同行业/不同 layout 偏好下都能找到合适形态。
func BlockSchemas() []BlockSchema {
	return []BlockSchema{
		{
			Type: "header_nav", Label: "顶部导航",
			Description: "页面顶部固定导航栏",
			Variants:    []string{"default", "transparent_overlay", "with_search"},
			Fields: withOverrides([]PropField{
				{Key: "brand_name", Label: "品牌名", Type: FieldText, Help: "留空自动用企业名"},
				{Key: "logo_url", Label: "Logo", Type: FieldImage, Help: "留空自动用企业 Logo;建议 320×120 透明背景 PNG / SVG,体积 ≤ 200KB"},
				{Key: "nav_links", Label: "导航链接", Type: FieldList, Max: 8,
					ItemFields: []PropField{
						{Key: "label", Label: "文字", Type: FieldText},
						{Key: "url", Label: "链接", Type: FieldURL, Help: "如 /about 或 #anchor"},
					}},
				{Key: "cta_label", Label: "右侧按钮文字", Type: FieldText, Default: "立即咨询"},
				{Key: "cta_url", Label: "右侧按钮链接", Type: FieldURL, Default: "/contact"},
			}),
		},
		{
			Type: "hero", Label: "Hero 首屏",
			Description: "首屏视觉冲击区,主标题 + 副标 + 主 CTA",
			Variants:    []string{"default", "dark", "split", "centered", "fullbleed", "image_left", "gradient_bands"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "主标题", Type: FieldText, Required: true, Help: "10-20 字,讲清核心价值"},
				{Key: "subtitle", Label: "副标题", Type: FieldTextarea, Help: "20-50 字补充说明"},
				{Key: "cta_label", Label: "主按钮文字", Type: FieldText, Default: "了解更多"},
				{Key: "cta_url", Label: "主按钮链接", Type: FieldURL, Default: "#contact"},
				{Key: "background", Label: "背景图", Type: FieldImage, Help: "建议 1920×800 横版,体积 ≤ 500KB"},
				{Key: "secondary_cta_label", Label: "次按钮文字", Type: FieldText},
				{Key: "secondary_cta_url", Label: "次按钮链接", Type: FieldURL},
			}),
		},
		{
			Type: "feature_grid", Label: "特性网格",
			Description: "卖点 / 服务 / 优势的网格展示",
			Variants:    []string{"default", "icon_cards", "numbered_steps", "bordered_compact"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "为什么选择我们"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "columns", Label: "列数", Type: FieldSelect, Default: "3", Options: []string{"2", "3", "4"}},
				{Key: "features", Label: "特性列表", Type: FieldList, Max: 12,
					ItemFields: []PropField{
						{Key: "icon", Label: "图标(emoji 或图片URL)", Type: FieldText},
						{Key: "title", Label: "标题", Type: FieldText, Required: true},
						{Key: "desc", Label: "说明", Type: FieldTextarea},
					}},
			}),
		},
		{
			Type: "feature_split", Label: "左图右文",
			Description: "图文并排,详细介绍某项能力",
			Variants:    []string{"default", "image_left", "stacked"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Required: true},
				{Key: "desc", Label: "描述", Type: FieldTextarea},
				{Key: "image_url", Label: "配图", Type: FieldImage, Help: "建议 4:3 横版,体积 ≤ 400KB"},
				{Key: "image_position", Label: "图片位置", Type: FieldSelect, Default: "right",
					Options: []string{"left", "right"}},
				{Key: "bullets", Label: "卖点列表(每行一条)", Type: FieldList, Max: 8,
					ItemFields: []PropField{
						{Key: "text", Label: "文字", Type: FieldText, Required: true},
					}},
				{Key: "cta_label", Label: "按钮文字", Type: FieldText},
				{Key: "cta_url", Label: "按钮链接", Type: FieldURL},
			}),
		},
		{
			Type: "logo_cloud", Label: "Logo 墙",
			Description: "合作伙伴 / 客户 Logo 列表",
			Variants:    []string{"default", "marquee", "bordered"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "他们都在使用"},
				{Key: "logos", Label: "Logo 列表", Type: FieldList, Max: 30,
					ItemFields: []PropField{
						{Key: "url", Label: "Logo 图片", Type: FieldImage, Required: true,
							Help: "建议 200×80 透明背景,体积 ≤ 100KB"},
						{Key: "alt", Label: "客户名", Type: FieldText},
						{Key: "link", Label: "点击跳转", Type: FieldURL},
					}},
			}),
		},
		{
			Type: "testimonial_list", Label: "客户证言",
			Description: "真实客户引用 + 头像 + 身份",
			Variants:    []string{"default", "single_quote", "card_grid"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "客户怎么说"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "items", Label: "证言列表", Type: FieldList, Max: 12,
					ItemFields: []PropField{
						{Key: "quote", Label: "引用内容", Type: FieldTextarea, Required: true},
						{Key: "name", Label: "客户名字", Type: FieldText, Required: true},
						{Key: "role", Label: "职位", Type: FieldText},
						{Key: "company", Label: "公司", Type: FieldText},
						{Key: "avatar", Label: "头像", Type: FieldImage, Help: "建议 200×200 正方形,体积 ≤ 80KB"},
					}},
			}),
		},
		{
			Type: "stats_counter", Label: "数据墙",
			Description: "数字+说明,凸显实力",
			Variants:    []string{"default", "large_numbers", "inline_row"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText},
				{Key: "items", Label: "数据列表", Type: FieldList, Max: 8,
					ItemFields: []PropField{
						{Key: "value", Label: "数值", Type: FieldText, Required: true, Help: "如 1000 或 ISO 9001"},
						{Key: "suffix", Label: "后缀", Type: FieldText, Help: "如 + / 万 / %"},
						{Key: "label", Label: "说明", Type: FieldText, Required: true},
					}},
			}),
		},
		{
			Type: "faq", Label: "FAQ 折叠",
			Description: "常见问题原生 details 实现,无 JS",
			Variants:    []string{"default", "two_column", "accordion_card"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "常见问题"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "items", Label: "问答列表", Type: FieldList, Max: 20,
					ItemFields: []PropField{
						{Key: "q", Label: "问题", Type: FieldText, Required: true},
						{Key: "a", Label: "回答", Type: FieldTextarea, Required: true},
					}},
			}),
		},
		{
			Type: "article_list", Label: "文章列表",
			Description: "绑定文章集合,自动拉取已发布文章",
			Variants:    []string{"cards", "list", "magazine", "featured_one"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "最新行业洞察"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "collection_id", Label: "文章集合 ID", Type: FieldNumber, Help: "在「文章集合」页创建后填 ID"},
				{Key: "limit", Label: "展示数量", Type: FieldNumber, Default: float64(6)},
				// layout 字段保留,作为 variants 的同义快捷;新代码优先用 .Variant
				{Key: "layout", Label: "布局(兼容旧字段)", Type: FieldSelect, Default: "cards",
					Options: []string{"cards", "list"}},
			}),
		},
		{
			Type: "cta", Label: "行动号召",
			Description: "促使访客立即行动的横幅",
			Variants:    []string{"band", "centered", "split", "phone_first"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "主标题", Type: FieldText, Required: true},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "button_label", Label: "按钮文字", Type: FieldText, Default: "立即咨询"},
				{Key: "button_url", Label: "按钮链接", Type: FieldURL, Default: "#contact"},
				{Key: "phone", Label: "联系电话(phone_first variant 用)", Type: FieldText, Help: "留空自动用企业电话"},
			}),
		},
		{
			Type: "contact_form", Label: "留资表单",
			Description: "提交后写入 leads 表,可在留资页查看",
			Variants:    []string{"default", "with_map", "single_field"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "联系我们"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea, Default: "留下联系方式,我们尽快回复"},
				{Key: "submit_label", Label: "提交按钮文字", Type: FieldText, Default: "提交"},
				{Key: "success_message", Label: "成功提示", Type: FieldText, Default: "已收到您的留言,我们尽快联系您"},
				{Key: "goal_id", Label: "转化目标 ID", Type: FieldNumber, Help: "0 = 不绑定"},
				{Key: "map_embed_url", Label: "地图 iframe / 图片 URL(with_map variant 用)", Type: FieldText,
					Help: "推荐高德/百度地图嵌入 URL,或一张静态地图截图 URL"},
			}),
		},
		{
			Type: "team_grid", Label: "团队成员",
			Description: "律所/咨询/医美/医疗/金融常用,展示核心团队",
			Variants:    []string{"default", "cards", "compact_row"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "核心团队"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "columns", Label: "列数", Type: FieldSelect, Default: "4", Options: []string{"3", "4"}},
				{Key: "members", Label: "成员列表", Type: FieldList, Max: 16,
					ItemFields: []PropField{
						{Key: "name", Label: "姓名", Type: FieldText, Required: true},
						{Key: "role", Label: "职位", Type: FieldText},
						{Key: "avatar", Label: "头像", Type: FieldImage, Help: "建议 400×400 正方形,体积 ≤ 100KB"},
						{Key: "bio", Label: "简介", Type: FieldTextarea, Help: "30-80 字介绍"},
						{Key: "badges", Label: "资质标签(逗号分隔)", Type: FieldList, Max: 4,
							ItemFields: []PropField{{Key: "text", Label: "标签", Type: FieldText}}},
					}},
			}),
		},
		{
			Type: "process_steps", Label: "流程步骤",
			Description: "医美/装修/咨询/培训/服务业流程说明",
			Variants:    []string{"horizontal", "vertical", "numbered_card"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "服务流程"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "orientation", Label: "方向(兼容旧字段)", Type: FieldSelect, Default: "horizontal",
					Options: []string{"horizontal", "vertical"}},
				{Key: "steps", Label: "步骤列表", Type: FieldList, Max: 8,
					ItemFields: []PropField{
						{Key: "title", Label: "步骤名", Type: FieldText, Required: true},
						{Key: "desc", Label: "说明", Type: FieldTextarea},
					}},
			}),
		},
		{
			Type: "case_gallery", Label: "案例画廊",
			Description: "医美/装修/律所/建筑/设计 展示真实项目",
			Variants:    []string{"default", "masonry", "magazine"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "精选案例"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "columns", Label: "列数", Type: FieldSelect, Default: "3", Options: []string{"2", "3", "4"}},
				{Key: "items", Label: "案例列表", Type: FieldList, Max: 16,
					ItemFields: []PropField{
						{Key: "cover", Label: "封面图", Type: FieldImage, Required: true,
							Help: "建议 4:3 或 16:9,体积 ≤ 400KB"},
						{Key: "title", Label: "标题", Type: FieldText, Required: true},
						{Key: "category", Label: "分类标签", Type: FieldText},
						{Key: "desc", Label: "说明", Type: FieldTextarea},
						{Key: "link", Label: "详情链接", Type: FieldURL},
					}},
			}),
		},
		{
			Type: "menu_showcase", Label: "菜单展示",
			Description: "餐饮/茶饮/烘焙 招牌菜单展示",
			Variants:    []string{"default", "compact", "image_first"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "招牌推荐"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "categories", Label: "分类列表", Type: FieldList, Max: 6,
					ItemFields: []PropField{
						{Key: "name", Label: "分类名(如:招牌菜/特价)", Type: FieldText, Required: true},
						{Key: "items", Label: "菜品列表", Type: FieldList, Max: 20,
							ItemFields: []PropField{
								{Key: "name", Label: "菜名", Type: FieldText, Required: true},
								{Key: "price", Label: "价格(数字)", Type: FieldText},
								{Key: "desc", Label: "描述", Type: FieldText},
								{Key: "image", Label: "图片", Type: FieldImage, Help: "建议 1:1,体积 ≤ 200KB"},
								{Key: "tag", Label: "标签(如:新品/招牌)", Type: FieldText},
							}},
					}},
			}),
		},
		{
			Type: "product_grid", Label: "商品网格",
			Description: "品牌官网型电商商品展示",
			Variants:    []string{"default", "bordered", "with_quick_add"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "热销商品"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "columns", Label: "列数", Type: FieldSelect, Default: "4", Options: []string{"3", "4", "5"}},
				{Key: "products", Label: "商品列表", Type: FieldList, Max: 20,
					ItemFields: []PropField{
						{Key: "cover", Label: "商品图", Type: FieldImage, Required: true,
							Help: "建议 1:1 正方形,体积 ≤ 300KB"},
						{Key: "name", Label: "商品名", Type: FieldText, Required: true},
						{Key: "price", Label: "现价", Type: FieldText, Required: true},
						{Key: "original_price", Label: "原价(划线)", Type: FieldText},
						{Key: "badge", Label: "角标(如:热销/限量)", Type: FieldText},
						{Key: "tag", Label: "品类标签", Type: FieldText},
						{Key: "link", Label: "详情链接", Type: FieldURL},
					}},
			}),
		},
		// ─── F-1 通用增强(5) ───────────────────────────────────
		{
			Type: "pricing_table", Label: "价格表",
			Description: "SaaS / 教育培训 / 服务类必备:多档套餐对比 + 卖点 + CTA",
			Variants:    []string{"default", "highlighted_middle", "compact"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "灵活的方案"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "plans", Label: "套餐", Type: FieldList, Max: 4,
					ItemFields: []PropField{
						{Key: "name", Label: "套餐名", Type: FieldText, Required: true},
						{Key: "price", Label: "价格", Type: FieldText, Required: true, Help: "如 ¥299 / 联系"},
						{Key: "price_unit", Label: "单位", Type: FieldText, Help: "/ 月 / 年 / 次"},
						{Key: "desc", Label: "一句话简介", Type: FieldText},
						{Key: "features", Label: "包含特性", Type: FieldList, Max: 12,
							ItemFields: []PropField{{Key: "text", Label: "卖点", Type: FieldText}}},
						{Key: "cta_label", Label: "按钮文字", Type: FieldText, Default: "选择此方案"},
						{Key: "cta_url", Label: "按钮链接", Type: FieldURL, Default: "#contact"},
						{Key: "highlighted", Label: "推荐(高亮)", Type: FieldBool},
					}},
			}),
		},
		{
			Type: "comparison_table", Label: "对比表",
			Description: "自家 vs 竞品 / 不同方案对比表(SaaS / 制造业规格)",
			Variants:    []string{"default", "highlight_first"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "为什么选择我们"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "columns", Label: "列名(从左到右)", Type: FieldList, Max: 4,
					ItemFields: []PropField{{Key: "text", Label: "列名", Type: FieldText, Required: true}}},
				{Key: "rows", Label: "对比项", Type: FieldList, Max: 16,
					ItemFields: []PropField{
						{Key: "feature", Label: "特性", Type: FieldText, Required: true},
						{Key: "values", Label: "各列值(顺序对应)", Type: FieldList, Max: 4,
							ItemFields: []PropField{{Key: "text", Label: "值(✓ / ✗ / 文本)", Type: FieldText}}},
					}},
			}),
		},
		{
			Type: "inline_lead", Label: "嵌入式留资",
			Description: "比 contact_form 更轻;紧凑一行 + 简短表单,落地页用",
			Variants:    []string{"default", "wide_band"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Required: true, Default: "30 秒了解,稍后我们联系您"},
				{Key: "subtitle", Label: "副标", Type: FieldText},
				{Key: "field_name", Label: "姓名占位", Type: FieldText, Default: "您的称呼"},
				{Key: "field_phone", Label: "手机占位", Type: FieldText, Default: "手机号"},
				{Key: "submit_label", Label: "按钮文字", Type: FieldText, Default: "立即咨询"},
				{Key: "success_message", Label: "成功提示", Type: FieldText, Default: "已收到,稍后致电"},
				{Key: "goal_id", Label: "转化目标 ID", Type: FieldNumber, Help: "0 = 不绑定"},
			}),
		},
		{
			Type: "video_section", Label: "视频展示",
			Description: "粘贴外链(YouTube / B 站 / 直链 mp4);媒体库不支持视频,只支持外链",
			Variants:    []string{"default", "side_by_side"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "看一段视频了解我们"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "video_url", Label: "视频地址", Type: FieldText, Required: true,
					Help: "粘贴 YouTube / Bilibili / Vimeo 嵌入链接,或直链 .mp4;不支持上传"},
				{Key: "poster_url", Label: "封面图(占位)", Type: FieldImage,
					Help: "未播放时显示;建议 16:9,体积 ≤ 200KB"},
				{Key: "desc", Label: "视频说明", Type: FieldTextarea},
				{Key: "aspect_ratio", Label: "比例", Type: FieldSelect, Default: "16/9",
					Options: []string{"16/9", "4/3", "1/1", "9/16"}},
			}),
		},
		{
			Type: "timeline", Label: "时间线",
			Description: "公司大事记 / 服务里程碑 / 行业历程",
			Variants:    []string{"vertical", "horizontal"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "我们的历程"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "items", Label: "节点列表", Type: FieldList, Max: 20,
					ItemFields: []PropField{
						{Key: "year", Label: "年份 / 时间", Type: FieldText, Required: true,
							Help: "如 2024 / 2024Q3 / 2024.06"},
						{Key: "title", Label: "事件名", Type: FieldText, Required: true},
						{Key: "desc", Label: "说明", Type: FieldTextarea},
						{Key: "image", Label: "图片(可选)", Type: FieldImage, Help: "1:1 或 4:3,体积 ≤ 200KB"},
					}},
			}),
		},

		// ─── F-2 本地与品牌(4) ───────────────────────────────────
		{
			Type: "contact_map", Label: "联系方式 + 地图",
			Description: "本地服务 / 连锁 / 医美:地址 + 电话 + 地图 + 营业时间",
			Variants:    []string{"with_form", "info_only"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "找到我们"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "address", Label: "地址", Type: FieldText, Help: "留空自动用企业地址"},
				{Key: "phone", Label: "电话", Type: FieldText, Help: "留空自动用企业电话"},
				{Key: "email", Label: "邮箱", Type: FieldText, Help: "留空自动用企业邮箱"},
				{Key: "open_hours", Label: "营业时间", Type: FieldText, Help: "留空自动用企业营业时间"},
				{Key: "lat", Label: "纬度", Type: FieldText,
					Help: "填了经纬度即显示内嵌地图(OpenStreetMap)。WGS84 十进制,如 39.9042。注意:勿直接复制高德/百度地图坐标(坐标系不同会偏移数百米),请用 WGS84/GPS 坐标"},
				{Key: "lng", Label: "经度", Type: FieldText,
					Help: "与纬度配套。WGS84 十进制,如 116.4074"},
				{Key: "zoom", Label: "地图缩放", Type: FieldText,
					Help: "可选,默认 15;数字越大越近(1~19)"},
				{Key: "map_embed_url", Label: "地图地址(可选/兼容)", Type: FieldText,
					Help: "可留空。未填经纬度时的兜底:可粘贴可嵌入的高德 / 百度地图链接,或一张静态地图截图图片 URL(注意:普通地图网页链接无法嵌入)"},
			}),
		},
		{
			Type: "news_list", Label: "新闻动态",
			Description: "公司新闻 / 行业资讯;可手动填或绑定文章集合",
			Variants:    []string{"default", "with_cover", "compact_list"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "新闻动态"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "items", Label: "新闻列表", Type: FieldList, Max: 20,
					ItemFields: []PropField{
						{Key: "date", Label: "日期", Type: FieldText, Help: "YYYY-MM-DD"},
						{Key: "title", Label: "标题", Type: FieldText, Required: true},
						{Key: "desc", Label: "摘要", Type: FieldTextarea},
						{Key: "link", Label: "详情链接", Type: FieldURL},
						{Key: "cover", Label: "封面(可选)", Type: FieldImage, Help: "4:3,体积 ≤ 200KB"},
					}},
			}),
		},
		{
			Type: "jobs_list", Label: "招聘列表",
			Description: "在招岗位 + 投递入口",
			Variants:    []string{"default", "grouped_by_dept"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "加入我们"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea, Default: "正在招聘以下岗位,期待你的加入"},
				{Key: "jobs", Label: "岗位列表", Type: FieldList, Max: 30,
					ItemFields: []PropField{
						{Key: "position", Label: "岗位名", Type: FieldText, Required: true},
						{Key: "department", Label: "部门", Type: FieldText},
						{Key: "location", Label: "工作地", Type: FieldText},
						{Key: "type", Label: "类型", Type: FieldText, Help: "全职 / 兼职 / 实习 / 远程"},
						{Key: "desc", Label: "JD 摘要", Type: FieldTextarea},
						{Key: "link", Label: "投递链接", Type: FieldURL},
					}},
			}),
		},
		{
			Type: "qr_group", Label: "二维码组",
			Description: "微信公众号 / 视频号 / 客服 / 社群二维码集合",
			Variants:    []string{"default", "horizontal_row"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "关注我们"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "items", Label: "二维码列表", Type: FieldList, Max: 6,
					ItemFields: []PropField{
						{Key: "label", Label: "名称", Type: FieldText, Required: true, Help: "如 公众号 / 视频号 / 客服"},
						{Key: "image", Label: "二维码图片", Type: FieldImage, Required: true,
							Help: "建议 400×400 黑白二维码,体积 ≤ 80KB"},
						{Key: "desc", Label: "说明", Type: FieldText, Help: "如 扫码关注获取行业报告"},
					}},
			}),
		},

		// ─── F-3 行业纵深(4) ───────────────────────────────────
		{
			Type: "credentials", Label: "资质 / 荣誉",
			Description: "律所 / 医疗 / 培训 / 制造资质墙",
			Variants:    []string{"default", "grid_compact"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "资质与荣誉"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "items", Label: "证书列表", Type: FieldList, Max: 30,
					ItemFields: []PropField{
						{Key: "image", Label: "证书图", Type: FieldImage, Required: true,
							Help: "竖版 3:4 或方形,体积 ≤ 200KB"},
						{Key: "name", Label: "证书名", Type: FieldText, Required: true},
						{Key: "issuer", Label: "颁发机构", Type: FieldText},
						{Key: "year", Label: "年份", Type: FieldText},
					}},
			}),
		},
		{
			Type: "course_list", Label: "课程列表",
			Description: "培训机构 / 在线教育的课程清单",
			Variants:    []string{"default", "syllabus"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "全部课程"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "courses", Label: "课程列表", Type: FieldList, Max: 20,
					ItemFields: []PropField{
						{Key: "name", Label: "课程名", Type: FieldText, Required: true},
						{Key: "duration", Label: "时长", Type: FieldText, Help: "如 4 周 / 12 课时"},
						{Key: "price", Label: "价格", Type: FieldText},
						{Key: "level", Label: "难度", Type: FieldText, Help: "入门 / 进阶 / 高级"},
						{Key: "image", Label: "封面", Type: FieldImage, Help: "16:9,体积 ≤ 200KB"},
						{Key: "desc", Label: "课程介绍", Type: FieldTextarea},
						{Key: "cta_url", Label: "详情链接", Type: FieldURL},
					}},
			}),
		},
		{
			Type: "integrations_grid", Label: "合作生态 / 集成",
			Description: "SaaS 生态合作 / 系统集成展示",
			Variants:    []string{"default", "bordered"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "无缝集成"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "integrations", Label: "集成列表", Type: FieldList, Max: 30,
					ItemFields: []PropField{
						{Key: "logo", Label: "Logo", Type: FieldImage, Required: true,
							Help: "建议 200×80 透明背景,体积 ≤ 80KB"},
						{Key: "name", Label: "产品名", Type: FieldText, Required: true},
						{Key: "desc", Label: "集成说明", Type: FieldText},
					}},
			}),
		},
		{
			Type: "factory_showcase", Label: "工厂 / 实力展示",
			Description: "制造业:工厂图 + 设备参数 + 视频",
			Variants:    []string{"default", "spec_first"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "实力工厂"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "images", Label: "实景图", Type: FieldList, Max: 12,
					ItemFields: []PropField{
						{Key: "url", Label: "图片", Type: FieldImage, Required: true,
							Help: "16:9 横版,体积 ≤ 400KB"},
						{Key: "caption", Label: "图说", Type: FieldText},
					}},
				{Key: "specs", Label: "规格参数", Type: FieldList, Max: 12,
					ItemFields: []PropField{
						{Key: "label", Label: "项", Type: FieldText, Required: true},
						{Key: "value", Label: "值", Type: FieldText, Required: true},
					}},
				{Key: "video_url", Label: "视频地址(可选)", Type: FieldText,
					Help: "粘贴 YouTube / Bilibili 嵌入链接,或直链 .mp4"},
			}),
		},

		// ─── F-4 追加建议(4) ───────────────────────────────────
		{
			Type: "announcement_bar", Label: "公告横条",
			Description: "顶部限时公告 / 政策提示 / 活动条幅",
			Variants:    []string{"default", "warning", "celebrate"},
			Fields: withOverrides([]PropField{
				{Key: "text", Label: "文案", Type: FieldText, Required: true, Default: "重要通知:..."},
				{Key: "cta_label", Label: "按钮文字", Type: FieldText, Help: "可空"},
				{Key: "cta_url", Label: "按钮链接", Type: FieldURL},
				{Key: "dismissible", Label: "允许关闭", Type: FieldBool, Default: true},
			}),
		},
		{
			Type: "spec_table", Label: "规格参数表",
			Description: "制造业 / 电子产品 / 工程产品 规格参数清单",
			Variants:    []string{"default", "two_column"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "技术规格"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "groups", Label: "分组", Type: FieldList, Max: 8,
					ItemFields: []PropField{
						{Key: "name", Label: "分组名", Type: FieldText, Help: "如 性能 / 尺寸 / 接口"},
						{Key: "rows", Label: "参数项", Type: FieldList, Max: 30,
							ItemFields: []PropField{
								{Key: "label", Label: "项", Type: FieldText, Required: true},
								{Key: "value", Label: "值", Type: FieldText, Required: true},
							}},
					}},
			}),
		},
		{
			Type: "before_after", Label: "前后对比",
			Description: "医美 / 装修 / 健身 / 培训 前后效果对比",
			Variants:    []string{"side_by_side", "grid"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "真实效果对比"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "items", Label: "对比项", Type: FieldList, Max: 10,
					ItemFields: []PropField{
						{Key: "before", Label: "前", Type: FieldImage, Required: true,
							Help: "建议 4:3 或 1:1,体积 ≤ 300KB"},
						{Key: "after", Label: "后", Type: FieldImage, Required: true},
						{Key: "label", Label: "案例标题", Type: FieldText},
						{Key: "desc", Label: "说明", Type: FieldTextarea},
					}},
			}),
		},
		{
			Type: "award_showcase", Label: "荣誉墙",
			Description: "媒体报道 / 奖项 / 评级展示(信任建立)",
			Variants:    []string{"default", "logo_first"},
			Fields: withOverrides([]PropField{
				{Key: "title", Label: "标题", Type: FieldText, Default: "媒体与荣誉"},
				{Key: "subtitle", Label: "副标", Type: FieldTextarea},
				{Key: "items", Label: "条目", Type: FieldList, Max: 16,
					ItemFields: []PropField{
						{Key: "logo", Label: "媒体 / 机构 Logo", Type: FieldImage, Required: true,
							Help: "建议 200×80 透明背景,体积 ≤ 80KB"},
						{Key: "quote", Label: "引用 / 称号", Type: FieldText},
						{Key: "source", Label: "来源", Type: FieldText, Help: "如 36氪 / 福布斯"},
					}},
			}),
		},

		{
			Type: "footer", Label: "页脚",
			Description: "底部品牌信息 + 链接分组",
			Variants:    []string{"default", "minimal", "multi_column_logos"},
			Fields: withOverrides([]PropField{
				{Key: "brand_name", Label: "品牌名", Type: FieldText, Help: "留空自动用企业名"},
				{Key: "tagline", Label: "品牌标语", Type: FieldText, Help: "留空自动用企业 slogan/简介"},
				{Key: "columns", Label: "链接分组", Type: FieldList, Max: 4,
					ItemFields: []PropField{
						{Key: "title", Label: "组标题", Type: FieldText, Required: true},
						{Key: "links", Label: "链接", Type: FieldList, Max: 8,
							ItemFields: []PropField{
								{Key: "label", Label: "文字", Type: FieldText},
								{Key: "url", Label: "链接", Type: FieldURL},
							}},
					}},
				{Key: "copyright", Label: "版权信息", Type: FieldText, Help: "留空自动用 © {品牌名}"},
			}),
		},
	}
}

// BlockSchemaByType 查找,找不到返 nil。
func BlockSchemaByType(t string) *BlockSchema {
	for _, s := range BlockSchemas() {
		if s.Type == t {
			ss := s
			return &ss
		}
	}
	return nil
}
