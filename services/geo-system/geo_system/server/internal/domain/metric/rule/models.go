// Package rule 测效果平台规则 domain。
//
// 与 publishrule(发文章规则)平行,管理端可视化编辑;Prober 一律走数据驱动,
// 新增平台 = 加一条 metric_rules 记录 + 起一个新代号,不改 Go 代码。
//
// 详细 DSL 定义见 docs/metric-rule-spec.md(后续提交)。
package rule

import (
	"encoding/json"
	"time"

	"gorm.io/gorm"
)

// Rule metric_rules 表的 GORM 模型。
//
// JSON 字段保留 RawMessage,Engine(prober/rule_prober.go) 在跑的时候 unmarshal,
// 这样 admin 端的可视化编辑器和后端编程视角看到的是同一份 JSON,改动同步。
type Rule struct {
	ID           int64  `gorm:"primaryKey" json:"id"`
	PlatformCode string `gorm:"size:40;not null;uniqueIndex" json:"platform_code"`
	PlatformName string `gorm:"size:80;not null" json:"platform_name"`
	Enabled      int8   `gorm:"not null;default:1" json:"enabled"`
	IsSystem     int8   `gorm:"not null;default:0" json:"is_system"`
	// UserModified admin 是否在后台改过此规则(改内容/改启停)。
	// 1=改过 → 启动期 seed 不覆盖,保留 admin 调参;0=seed 托管 → 发版自动刷到最新内置规则。
	// 替代原 updated_at-created_at 启发式(会被 seed 自身覆盖污染,见迁移 0079)。
	UserModified      int8            `gorm:"column:user_modified;not null;default:0" json:"user_modified"`
	HomeURL           string          `gorm:"size:500;not null" json:"home_url"`
	LoginURL          string          `gorm:"size:500;not null;default:''" json:"login_url"`
	InputSelectors    json.RawMessage `gorm:"type:json;not null" json:"input_selectors"`
	SendSelectors     json.RawMessage `gorm:"type:json;not null" json:"send_selectors"`
	ResponseSelectors json.RawMessage `gorm:"type:json;not null" json:"response_selectors"`
	LoggedInSelectors json.RawMessage `gorm:"type:json;not null" json:"logged_in_selectors"`
	// LoggedInCheckJS 可选:返回 bool 的 JS 表达式。
	// 非空时优先于 LoggedInSelectors,可写复杂判断(同时检查"登录按钮消失 + textarea 出现")。
	// 豆包用:登录 modal 关闭后右上没有"登录"文字 + 主页 textarea 渲染 → 登录成功。
	LoggedInCheckJS string `gorm:"column:logged_in_check_js;type:text" json:"logged_in_check_js"`
	// LoginPrepareSteps 可选:打开 LoginURL 后、开始截二维码前要做的额外动作。
	// 豆包:点击"登录"按钮触发弹窗。复用 PrepareStep DSL。
	LoginPrepareSteps json.RawMessage `gorm:"type:json" json:"login_prepare_steps,omitempty"`
	// **必须显式 column tag**:GORM 默认会把 QRCodeSelectors → qr_code_selectors
	// (按"连续大写后接小写"的拆词规则),与 migration 0013 的列名 qrcode_selectors 不匹配,
	// 导致 INSERT 报 "Unknown column 'qr_code_selectors'"。
	QRCodeSelectors json.RawMessage `gorm:"column:qrcode_selectors;type:json;not null" json:"qrcode_selectors"`
	// QRCapture 高阶二维码定位 DSL(可选,优先级高于 QRCodeSelectors)。
	// 见 rule.QRCaptureConfig:文本锚点 + 尺寸 + 抓取策略顺序 + SVG 阈值。
	// 让新平台只配规则不改代码;留空时 prober 走默认策略(等价于现在的硬编码)。
	QRCapture json.RawMessage `gorm:"column:qr_capture;type:json" json:"qr_capture,omitempty"`
	// LoginCheck 高阶登录态判定 DSL(可选,优先级高于 LoggedInCheckJS/LoggedInSelectors)。
	// 见 rule.LoginCheckConfig:no_text/has_visible/has_text/not_on_url/js 组合。
	LoginCheck       json.RawMessage `gorm:"column:login_check;type:json" json:"login_check,omitempty"`
	CaptchaConfig    json.RawMessage `gorm:"type:json" json:"captcha_config,omitempty"`
	PrepareSteps     json.RawMessage `gorm:"type:json" json:"prepare_steps,omitempty"`
	DoneDetection    json.RawMessage `gorm:"type:json;not null" json:"done_detection"`
	ScreenshotConfig json.RawMessage `gorm:"type:json;not null" json:"screenshot_config"`
	// ShareConfig 分享链接抓取 DSL(可选)。配置 enabled=true 后,Ask 在答复完成后
	// 自动在平台 UI 上创建"对话分享链接"并抓回 URL,**取代截图**(此时不再截图)。
	// 留空 / enabled=false = 不抓分享链接,继续走截图老路(向后兼容无分享平台)。
	ShareConfig json.RawMessage `gorm:"column:share_config;type:json" json:"share_config,omitempty"`
	// CitationSelectors 抓取「联网搜索信源」的 CSS 选择器数组(命中平台答复里的搜索结果卡片/引用区)。
	// 留空=不抓信源(向后兼容)。⚠ 各平台真实 DOM 选择器需真站逆向后由 admin 配置,内置规则暂留空。
	CitationSelectors json.RawMessage `gorm:"column:citation_selectors;type:json" json:"citation_selectors,omitempty"`
	// AnswerAPI 网络层答案抽取 DSL(可选)。个别平台(纳米AI)答案由自定义渲染器绘制不进 light DOM,
	// 但走流式 API;配了它,prober 抓该 API 响应体解析出答案(DOM 抽取为空时兜底)。见 [AnswerAPIConfig]。
	// 留空 = 不启用(走 DOM 抽取,行为零变)。⚠ 仅 Python 引擎支持(go-rod 路径不抓响应体)。
	AnswerAPI json.RawMessage `gorm:"column:answer_api;type:json" json:"answer_api,omitempty"`
	// CitationAPI 网络层信源抽取 DSL(可选)。个别平台(元宝)联网搜索信源 URL 不在 DOM 只走对话流 API;
	// 配了它,prober 抓该 API 响应体按 docs 数组解析出信源(DOM citation_selectors 拿不到时的网络层来源)。
	// 留空 = 走 DOM citation_selectors。见 [CitationAPIConfig]。⚠ 仅 Python 引擎支持。
	CitationAPI json.RawMessage `gorm:"column:citation_api;type:json" json:"citation_api,omitempty"`
	// AccountNameJS 可选:返回账号显示名的 JS(登录后抓平台用户名,存为账号备注/account_name);
	// 空 = Python 走通用启发式(头像邻近/user 类短文本)。⚠ 仅 Python 引擎用(登录 collect 时取)。
	AccountNameJS string `gorm:"column:account_name_js;type:text" json:"account_name_js"`
	// AccountNameAPI 网络层账号名抽取 DSL(可选):平台 profile API 带鉴权(裸 fetch 401/404),
	// 故被动捕获页面登录后自身请求的响应,按 name_path 取昵称(doubao/deepseek/nano_ai)。见 [AccountNameAPIConfig]。
	AccountNameAPI json.RawMessage `gorm:"column:account_name_api;type:json" json:"account_name_api,omitempty"`
	HealthCheck    json.RawMessage `gorm:"type:json" json:"health_check,omitempty"`
	AskTimeoutSec  int             `gorm:"not null;default:240" json:"ask_timeout_sec"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	DeletedAt      gorm.DeletedAt  `gorm:"index" json:"-"`
}

func (Rule) TableName() string { return "metric_rules" }

// CaptchaConfig DSL 类型定义,供 RuleProber unmarshal 使用。
type CaptchaConfig struct {
	Selectors  []string          `json:"selectors"`
	Keywords   []string          `json:"keywords"`
	Strategies []CaptchaStrategy `json:"strategies,omitempty"`
}

// CaptchaStrategy defines one verifiable image challenge DOM shape. The Python
// executor only operates it while every required element is visible.
type CaptchaStrategy struct {
	Kind             string `json:"kind"`
	FrameURLContains string `json:"frame_url_contains,omitempty"`
	ImageSelector    string `json:"image_selector"`
	HandleSelector   string `json:"handle_selector,omitempty"`
	TrackSelector    string `json:"track_selector,omitempty"`
	SubImageSelector string `json:"sub_image_selector,omitempty"`
	PromptSelector   string `json:"prompt_selector,omitempty"`
	AnswerSelector   string `json:"answer_selector,omitempty"`
	SubmitSelector   string `json:"submit_selector,omitempty"`
	TypeCode         int    `json:"type_code,omitempty"`
}

// PrepareStep 发送询问前的预备动作,DSL action 之一。
//
// 支持的 action:
//   - click_by_text  按 innerText 查找按钮,ensure_active=true 时确认激活状态
//   - click          按 CSS selector 点击
//   - hover          真实 CDP 鼠标移到 selector 末位匹配元素上(触发"hover 才挂载"的工具栏,
//     如豆包每条消息的分享图标);合成 mouseover 触发不了,必须真鼠标
//   - wait_ms        等待固定毫秒
//   - eval           执行任意 JS(逃生口,谨慎使用)
type PrepareStep struct {
	Action       string   `json:"action"`
	Texts        []string `json:"texts,omitempty"`
	Selector     string   `json:"selector,omitempty"`
	Value        int      `json:"value,omitempty"`
	Script       string   `json:"script,omitempty"`
	EnsureActive bool     `json:"ensure_active,omitempty"`
}

// DoneDetection 流式完成检测 DSL。
//
// mode:
//
//	content_stable  内容稳定性:命中 selectors 的 innerText 长度连续 stable_for_ms
//	                不变 + 曾经达到过 min_length 视为完成
//	extra_js        每 interval_ms 跑一次 ExtraJS,返回 true 立即视为完成
//	both            两者并存,以先满足者为准(推荐)
//
// ExtraJS 用作"按钮签名监视" / "麦克风 SVG 检测" 等平台特有早停信号。
type DoneDetection struct {
	Mode        string `json:"mode"` // content_stable / extra_js / both
	StableForMs int    `json:"stable_for_ms"`
	IntervalMs  int    `json:"interval_ms"`
	MinLength   int    `json:"min_length"`
	ExtraJS     string `json:"extra_js,omitempty"`
	// SendStrategy 可选发送策略。空值保持既有 selector 点击行为；cdp_click 让执行器
	// 通过 CDP 的原生鼠标点击发送；cdp_enter 在任何 click 前仅发送一次可信 Enter。
	SendStrategy string `json:"send_strategy,omitempty"`
	// InputClearsOnSend 平台「发送成功后输入框是否会被清空」,供 prober 选发送确认策略
	// (见 prober.inputClearsForDone / trySendWithFallback)。与 Mode(流式完成检测方式)是【正交】语义:
	//   nil  = 不显式标注,按默认推导(Mode!="content_stable" 即视为会清空);
	//   显式 = 覆盖默认。自定义 contenteditable「发送后不清空」的平台(文心/Kimi)应显式置 false,
	//          这样即便日后改 Mode(如补 doneJS 改 both)也不会回归到「重复发送/误点停止键」的 bug。
	InputClearsOnSend *bool `json:"input_clears_on_send,omitempty"`
	// GeneratingJS 可选:返回 bool 的 JS(IIFE),true=平台【仍在生成/联网搜索中】。
	// WaitContentStable 据此实现「生成中绝不判完成」门禁:为 true 时重置软稳定计时器与 doneJS 连击、
	// 跳过所有完成判定,直到生成停止后才允许 content_stable/ExtraJS 触发。
	// 根治 content_stable(Kimi/文心)与 both(豆包)在『中途联网搜索/渲染停顿(文本平台期)』被
	// 误判答完的早停 bug —— 路径2 的「文本静止 StableFor」无法区分『停顿』与『真答完』,这个信号补上区分。
	// 留空 = 不启用门禁(generating 恒 false),对该平台行为与改造前【逐字节一致】。
	// ⚠ 求值出错/返回非 true 一律按「非生成」降级(退回原 path1/path2,靠 HardStableForMs 兜底),故 selector
	//   拿不准时务必写成「命中才 true,否则 false」,绝不可恒真(恒真会把每次提问拖到 HardStableForMs)。
	GeneratingJS string `json:"generating_js,omitempty"`
	// HardStableForMs 绝对兜底(毫秒):内容长度【彻底不变】持续超过此时长,即便 GeneratingJS 仍报「生成中」
	// 也强制判完成。防 GeneratingJS 选择器写错恒真把提问空耗到总超时(AskTimeoutSec≈240s)。
	// 仅在配了 GeneratingJS 时有意义;取值须满足 StableForMs ≪ HardStableForMs < 总超时(建议 30000~45000)。
	// 0 = 禁用硬兜底(但若配了 GeneratingJS 而漏配此值,WaitContentStable 会给一个 45s 安全默认)。
	HardStableForMs int `json:"hard_stable_for_ms,omitempty"`
	// StableSelectors 可选:【仅完成检测的长度探针】专用的选择器集(留空=复用 ResponseSelectors)。
	// 动机:Kimi 等平台联网搜索时,宽泛的 ResponseSelectors 容器(.chat-content-item)会把「搜索结果卡片」
	// 那行字也计入长度,且其在搜索期间静止 → content_stable 误判答完。把探针收窄到【纯答案容器】(.markdown)
	// 后,搜索期答案长度=0 不达 MinLength 门槛,从根上避免该早停。正文抽取仍用完整 ResponseSelectors,互不影响。
	StableSelectors []string `json:"stable_selectors,omitempty"`
	// RequireStableResponse 要求 DOM 正文必须先通过完成检测才可投影；用于拒绝超时后
	// 偶然抽到的局部段落。网络层已完整解析的答案不受影响。
	RequireStableResponse bool `json:"require_stable_response,omitempty"`
}

// AnswerAPIConfig 网络层答案抽取 DSL。
//
// 个别平台(纳米AI bot.n.cn)答案由自定义渲染器(easy-render)绘制,**不进 light DOM**(实测终态
// 0 DOM 文本 + 空白截图),但答案完整走流式 API。配了它,Python prober 在答复期注册响应监听抓取
// 匹配 URL 的响应体,按 Format 解析出答案,作为 DOM 抽取为空时的兜底(DOM 能抽到照旧,行为零变)。
//
// 示例(纳米AI):{url_pattern:"nami_ai/chat", format:"sse", text_path:"message.content",
//
//	type_path:"message.type", type_value:"toolStatus", prefer_longest:true}
type AnswerAPIConfig struct {
	URLPattern string `json:"url_pattern"`          // 匹配答案流 API 的 URL 子串,如 "nami_ai/chat"
	Format     string `json:"format"`               // sse(data: 行 JSON)/ jsonl / json
	TextPath   string `json:"text_path"`            // 答案文本字段的点路径,如 "message.content"
	TypePath   string `json:"type_path,omitempty"`  // 可选:消息类型字段路径,如 "message.type"
	TypeValue  string `json:"type_value,omitempty"` // 可选:只取该类型增量,如 "toolStatus"(过滤掉思考态)
	// PreferLongest 流末尾常带一条「全文」消息(等于增量拼接的全文);true=取最长单条(全文,推荐),
	// false=拼接所有增量。纳米AI 实测 186 条增量 + 1 条全文,取最长即完整答案、无需去重。
	PreferLongest bool `json:"prefer_longest,omitempty"`
	// RenderViaReload 答案流完成后重载当前会话 URL 让 DOM 渲染答案(供截图/分享/DOM抽取)。
	// 纳米AI 命门:发送时的客户端导航在无头下不触发 React 挂载(页面空白),但**直接重载会话 URL 就渲染**。
	RenderViaReload bool `json:"render_via_reload,omitempty"`
}

// UnmarshalAnswerAPI 解析 AnswerAPIConfig。空 raw 返回零值(URLPattern=="" → 不启用网络层抽取)。
// 解析失败同样返回零值,尽量让 prober 继续走 DOM 抽取,不因配置语法错卡死。
func UnmarshalAnswerAPI(raw json.RawMessage) AnswerAPIConfig {
	var c AnswerAPIConfig
	if len(raw) == 0 {
		return c
	}
	_ = json.Unmarshal(raw, &c)
	return c
}

// AccountNameAPIConfig 网络层账号名抽取 DSL。
//
// 平台 profile/user-info API 带鉴权(token/签名),裸 fetch 取不到(401/404);故 Python 登录时被动
// 捕获页面登录后自身请求该 API 的响应,按 NamePath 解析出账号昵称,存为账号名(= 前端账号备注)。
//
// 示例:doubao {url_pattern:"/alice/profile/self", name_path:"data.profile_brief.nickname"}
//
//	deepseek {url_pattern:"/api/v0/users/current", name_path:"data.biz_data.id_profile.name"}
//	nano_ai {url_pattern:"/api/user/info", name_path:"data.username"}
type AccountNameAPIConfig struct {
	URLPattern string `json:"url_pattern"` // 匹配 profile API 的 URL 子串
	NamePath   string `json:"name_path"`   // 昵称字段点路径
}

// UnmarshalAccountNameAPI 解析 AccountNameAPIConfig。空 raw 返回零值(URLPattern=="" → 不启用)。
func UnmarshalAccountNameAPI(raw json.RawMessage) AccountNameAPIConfig {
	var c AccountNameAPIConfig
	if len(raw) == 0 {
		return c
	}
	_ = json.Unmarshal(raw, &c)
	return c
}

// CitationAPIConfig 网络层信源抽取 DSL。
//
// 个别平台(腾讯元宝)联网搜索的信源真实 URL **不在 DOM**(引用列表只渲染源名/图标,URL 在 JS 状态),
// 但信源完整地走对话流 API。配了它,Python prober 抓匹配 URL 的响应体,按 Format 解析出
// data 里 type==TypeValue 的对象的 DocsPath 数组,逐条取 URLField/TitleField 得 {link,title}。
//
// 示例(元宝):{url_pattern:"/api/chat/", format:"sse", type_path:"type", type_value:"searchGuid",
//
//	docs_path:"docs", url_field:"url", title_field:"title"}
type CitationAPIConfig struct {
	URLPattern string `json:"url_pattern"`
	Format     string `json:"format"`                // sse / jsonl / json
	TypePath   string `json:"type_path,omitempty"`   // 可选:消息类型字段路径
	TypeValue  string `json:"type_value,omitempty"`  // 可选:只取该类型对象(如 searchGuid)
	DocsPath   string `json:"docs_path"`             // 信源数组字段路径,如 "docs"
	URLField   string `json:"url_field"`             // 每条信源的 URL 字段,如 "url"
	TitleField string `json:"title_field,omitempty"` // 每条信源的标题字段,如 "title"
}

// UnmarshalCitationAPI 解析 CitationAPIConfig。空 raw 返回零值(URLPattern=="" → 不启用)。
func UnmarshalCitationAPI(raw json.RawMessage) CitationAPIConfig {
	var c CitationAPIConfig
	if len(raw) == 0 {
		return c
	}
	_ = json.Unmarshal(raw, &c)
	return c
}

// ScreenshotConfig 截图 DSL。
//
// mode:
//
//	fullpage     直接 page.Screenshot(fullPage=true)
//	long_expand  注入 ExpandCSS + 多次滚屏 + fullpage(适合虚拟列表)
//	element      只截 Selector 命中的元素
//
// 进阶字段(只在 long_expand 下生效):
//   - EmulatePrint     截图前 attach CDP Emulation.setEmulatedMedia('print'),
//     触发 DeepSeek 等平台的 @media print 规则
//     (例如 ds-virtual-list--printable 自动展开虚拟列表)。
//     finally 恢复成空 media。
//   - CropSelector     截图前用 JS 量这个 selector 的 boundingClientRect,
//     在 CDP captureScreenshot 时传 clip 参数只截该矩形,
//     豆包用它排除左侧 sidebar / 历史会话列表。
//     失败回退到 fullpage,不阻塞。
type ScreenshotConfig struct {
	Mode          string `json:"mode"`
	ExpandCSS     string `json:"expand_css,omitempty"`
	ScrollRepeats int    `json:"scroll_repeats,omitempty"`
	Selector      string `json:"selector,omitempty"`
	EmulatePrint  bool   `json:"emulate_print,omitempty"`
	CropSelector  string `json:"crop_selector,omitempty"`
}

// ShareConfig 分享链接抓取 DSL。
//
// 业务:AI 答复完成后,在平台 UI 上「点分享按钮 → 全选 → 创建/复制分享链接」,
// 再从弹窗里的链接元素(LinkSelector)或剪贴板(被复制时由钩子拦截)抓回分享 URL。
// 测评结果因此保留「可回看的官方分享链接」而非截图——这正是改版目标。
//
// Steps 复用 [PrepareStep] DSL(click_by_text / click / wait_ms / eval),按顺序执行
// 点击序列(分享按钮→全选→创建/复制)。链接读取优先级:
//   - LinkSelector 非空:读该元素的 .value / href / textContent(DeepSeek/千问 弹窗 footer)
//   - 否则走剪贴板钩子兜底(豆包/元宝 点"复制链接"型,链接进剪贴板)
//
// 任何一步失败都安全降级为空字符串,绝不影响主 Ask 流程(与截图容错一致)。
type ShareConfig struct {
	Enabled       bool          `json:"enabled,omitempty"`
	Steps         []PrepareStep `json:"steps,omitempty"`
	LinkSelector  string        `json:"link_selector,omitempty"`  // 从该元素读分享 URL(.value / href / textContent)
	FromClipboard bool          `json:"from_clipboard,omitempty"` // 提示链接来自剪贴板;无 LinkSelector 时自动走剪贴板钩子
	LinkRegex     string        `json:"link_regex,omitempty"`     // 可选:用此正则提取 URL;留空用通用 https?:// 提取
	WaitMs        int           `json:"wait_ms,omitempty"`        // Steps 跑完后等多少毫秒再读链接(默认 1500)
}

// HealthCheck 健康检查 DSL。
// HealthCheck 账号 cookies 健康检测配置。
//
// 判定优先级(在 RuleProber.CheckHealth):
//  1. banned_selector 命中 → banned
//  2. expired_selector 命中 → expired
//  3. AllOf/AnyOf(LoginCheckConfig DSL)非空 → 走 DSL 组合判定:
//     - AllOf 必须全过 + AnyOf 至少一条命中(AnyOf 空视为通过) → healthy
//     - 否则 → expired(理由记到 note)
//  4. DSL 都空时回退老 SuccessSelector 单条命中 → healthy
//  5. 否则 → unknown
//
// 老的 success_selector "单 selector 命中即 healthy" 在豆包/DeepSeek 误报严重
// —— 主页 textarea 未登录时也在 DOM 里(被 login modal 盖住),导致
// status=healthy 但 cookies 实际已失效。DSL 复用扫码登录的 LoginCheckConfig 类型,
// 同一份"是否真登录上了"的判定逻辑跑两遍,标准对齐。
type HealthCheck struct {
	URL             string `json:"url"`
	SuccessSelector string `json:"success_selector,omitempty"`
	ExpiredSelector string `json:"expired_selector,omitempty"`
	BannedSelector  string `json:"banned_selector,omitempty"`
	// AllOf/AnyOf 复用 LoginCheckConfig 同名字段语义 —— 见 [LoginCheckConfig]。
	// 配了 DSL 就走 DSL,SuccessSelector 仅在 DSL 完全为空时做兜底。
	AllOf []LoginCheckRule `json:"all_of,omitempty"`
	AnyOf []LoginCheckRule `json:"any_of,omitempty"`
}

// DSLEmpty AllOf+AnyOf 都空,调用方走老 SuccessSelector 兜底。
func (h HealthCheck) DSLEmpty() bool {
	return len(h.AllOf) == 0 && len(h.AnyOf) == 0
}

// UnmarshalCaptcha 解析 CaptchaConfig 字段,空 raw 返回零值。
func UnmarshalCaptcha(raw json.RawMessage) (CaptchaConfig, error) {
	var c CaptchaConfig
	if len(raw) == 0 {
		return c, nil
	}
	return c, json.Unmarshal(raw, &c)
}

// UnmarshalPrepareSteps 解析 PrepareSteps,空返回 nil。
func UnmarshalPrepareSteps(raw json.RawMessage) ([]PrepareStep, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var s []PrepareStep
	return s, json.Unmarshal(raw, &s)
}

// UnmarshalDone 解析 DoneDetection。
func UnmarshalDone(raw json.RawMessage) (DoneDetection, error) {
	var d DoneDetection
	if len(raw) == 0 {
		return d, nil
	}
	return d, json.Unmarshal(raw, &d)
}

// UnmarshalScreenshot 解析 ScreenshotConfig。
func UnmarshalScreenshot(raw json.RawMessage) (ScreenshotConfig, error) {
	var s ScreenshotConfig
	if len(raw) == 0 {
		return s, nil
	}
	return s, json.Unmarshal(raw, &s)
}

// UnmarshalShare 解析 ShareConfig。空 raw 返回零值(Enabled=false → 不抓分享链接,走截图老路)。
// 解析失败同样返回零值,尽量让 prober 继续跑,不因配置语法错卡死。
func UnmarshalShare(raw json.RawMessage) ShareConfig {
	var s ShareConfig
	if len(raw) == 0 {
		return s
	}
	_ = json.Unmarshal(raw, &s)
	return s
}

// UnmarshalHealthCheck 解析。
func UnmarshalHealthCheck(raw json.RawMessage) (HealthCheck, error) {
	var h HealthCheck
	if len(raw) == 0 {
		return h, nil
	}
	return h, json.Unmarshal(raw, &h)
}

// UnmarshalStringArray 通用:把 RawMessage 解为 []string。
func UnmarshalStringArray(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

// ── QRCaptureConfig:二维码抓取 DSL ─────────────────────────────────────────
//
// 把"豆包 SVG circle 阈值"、"文本锚点"、"抓取策略优先级"等本来 hardcode 在
// prober/rule_prober.go 的 magic 全部移到规则里,新平台只配规则不改代码。
//
// 设计原则:零配置走默认策略(等价于本次重构前的行为),配了字段就按字段走。
//
// Strategies 支持的取值(顺序决定优先级):
//   - "selector"        按 QRCodeSelectors 截元素截图(已有字段,复用)
//   - "text_anchor"     按 TextAnchors 在页面里找含特定文本的容器,往上溯
//     AncestorLookup 层找 svg/canvas(豆包 SVG 二维码必用)
//   - "canvas"          扫页面找"正方形 canvas",toDataURL
//   - "svg_circles"     扫页面找"正方形 svg ≥ SVGMinCircles 个 <circle>"
//   - "img_base64"      扫页面找"正方形 img.src=data:image/..."
//   - "iframe_traverse" 进入子 frame 再跑 canvas/svg_circles/img_base64(DeepSeek 微信扫码)
//   - "iframe_rect"     直接截子 frame 元素的 rect 区域(跨域兜底)
//
// TextAnchors 是"二维布尔":外层 OR,内层 AND。
// 比如 [["豆包App"], ["豆包","扫一扫"]] = "豆包App" 单独命中,或"豆包"和"扫一扫"
// 必须同时出现在同一容器(豆包登录 modal 的实际文本就是后者)。
type QRCaptureConfig struct {
	TextAnchors    [][]string `json:"text_anchors,omitempty"`
	SizeMin        int        `json:"size_min,omitempty"`
	SizeMax        int        `json:"size_max,omitempty"`
	Strategies     []string   `json:"strategies,omitempty"`
	SVGMinCircles  int        `json:"svg_min_circles,omitempty"`
	AncestorLookup int        `json:"ancestor_lookup,omitempty"`
}

// DefaultQRCapture 留空字段的兜底值。
//
// 默认策略链跟现有 captureQRFromList 一致:selector → text_anchor → canvas → svg_circles
// → img_base64 → iframe_traverse → iframe_rect。SVG circle 阈值留 0(任意 svg 都接受);
// 配置了 SVGMinCircles 的平台(豆包)才会用阈值过滤。
func DefaultQRCapture() QRCaptureConfig {
	return QRCaptureConfig{
		SizeMin:        80,
		SizeMax:        420,
		AncestorLookup: 6,
		SVGMinCircles:  0,
		Strategies: []string{
			"selector", "text_anchor", "canvas",
			"svg_circles", "img_base64", "iframe_traverse", "iframe_rect",
		},
	}
}

// UnmarshalQRCapture 解析 QRCaptureConfig,空 raw 返回 DefaultQRCapture。
// 解析失败也返回默认值,确保 prober 永远拿到一份可用配置。
func UnmarshalQRCapture(raw json.RawMessage) QRCaptureConfig {
	cfg := DefaultQRCapture()
	if len(raw) == 0 {
		return cfg
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return DefaultQRCapture()
	}
	if cfg.SizeMin <= 0 {
		cfg.SizeMin = 80
	}
	if cfg.SizeMax <= 0 {
		cfg.SizeMax = 420
	}
	if cfg.AncestorLookup <= 0 {
		cfg.AncestorLookup = 6
	}
	if len(cfg.Strategies) == 0 {
		cfg.Strategies = DefaultQRCapture().Strategies
	}
	return cfg
}

// ── LoginCheckConfig:登录态判定 DSL ────────────────────────────────────────
//
// 替代"每个平台手写一段 JS"的旧方式。
// 用结构化条件 + AND/OR 组合,新平台 90% 情况可以零代码配出来。
//
// 求值优先级(在 prober 里):
//  1. LoginCheckConfig(本类型,新)
//  2. LoggedInCheckJS  (老,保留 fallback)
//  3. LoggedInSelectors + !isOnLoginPage(更老,兜底)
//
// 三层兼容,不影响旧规则。
type LoginCheckConfig struct {
	AllOf []LoginCheckRule `json:"all_of,omitempty"`
	AnyOf []LoginCheckRule `json:"any_of,omitempty"`
	// JS fallback:AllOf/AnyOf 都空时,执行这段 JS,期望返回 bool。
	// 给"实在没法用 DSL 表达"的场景留逃生口(应当极少用到)。
	JS string `json:"js,omitempty"`
}

// LoginCheckRule 单条登录态判定规则。
//
// Kind 支持的枚举:
//   - "no_text"     给定文本任一**不可见**(豆包:严格相等"登录"/"登入"按钮不存在)
//   - "has_visible" 给定 selectors 至少一个匹配**可见**元素(DeepSeek:userAvatar)
//   - "has_text"    给定文本任一**可见**(部分平台:"个人中心"/"我的"等)
//   - "has_nav_text" 元宝左上导航精确文案可见，允许普通 div/span，排除历史/正文
//   - "not_on_url"  当前 URL 不以给定前缀开头(防 login 页本身的 textarea 误判)
//
// Match 决定文本匹配模式(对 no_text / has_text 生效):
//   - "equal"(默认):严格相等。否则"扫码登录""立即登录"等都会误命中"登录"
//     —— 这是 sale/client doubao-login.ts#checkLoggedIn 反复验证过的关键细节,
//     用模糊匹配豆包登录态会永远判不为成功。
//   - "contains":包含匹配(允许 t.length <= target.length+6),给"个人中心(用户名)"
//     等正向场景用。
//
// MinWidth/MinHeight 是元素可见性下限,默认 1×1。
type LoginCheckRule struct {
	Kind      string   `json:"kind"`
	Texts     []string `json:"texts,omitempty"`
	Selectors []string `json:"selectors,omitempty"`
	URLPrefix string   `json:"url_prefix,omitempty"`
	Match     string   `json:"match,omitempty"` // equal(默认) / contains
	MinWidth  int      `json:"min_width,omitempty"`
	MinHeight int      `json:"min_height,omitempty"`
}

// UnmarshalLoginCheck 解析 LoginCheckConfig。
// 空 raw 返回零值(调用方会回退到 LoggedInCheckJS/LoggedInSelectors)。
// 解析失败同样返回零值——尽量让 prober 继续跑,不因配置语法错卡死。
func UnmarshalLoginCheck(raw json.RawMessage) LoginCheckConfig {
	var c LoginCheckConfig
	if len(raw) == 0 {
		return c
	}
	_ = json.Unmarshal(raw, &c)
	return c
}

// IsEmpty 三个分支全空 = 配置等价于"没配",调用方走 fallback 链。
func (c LoginCheckConfig) IsEmpty() bool {
	return len(c.AllOf) == 0 && len(c.AnyOf) == 0 && c.JS == ""
}
