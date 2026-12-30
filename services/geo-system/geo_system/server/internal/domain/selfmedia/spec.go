// Package selfmedia 编排"自媒体浏览器发文":企业自助登录各平台(交互式),
// 选文章发布到自己的自媒体账号,无需审核但全程留发布记录。
//
// 设计取舍:
//   - 平台发文的「怎么填编辑器」逻辑全部在各 platform.Publisher 子包里(每平台一份 Go 代码,
//     便于单平台修 bug),本包只做编排 + 发布前的「文章是否符合该平台规则」校验 + 登录/调度。
//   - 复用 platform_accounts(账号 + 加密 cookies)与 publish_records(发布记录/任务队列),不另起表。
package selfmedia

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// TableMode 定义文章含 GFM 表格时的平台投递策略。
//
// native:平台编辑器已确认保留真实 table 节点；passthrough:按用户要求
// 原样交给编辑器，但不声称平台最终保留表格结构；readable:先转成
// 「表头:值」列表，避免不支持表格的编辑器把 Markdown 管道符压成一整段。
type TableMode string

const (
	TableModeNative      TableMode = "native"
	TableModePassthrough TableMode = "passthrough"
	TableModeReadable    TableMode = "readable"
)

// AccountConfigOption 账号级发布参数的可选值。
type AccountConfigOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// AccountConfigField 描述一个平台账号的发布参数。
//
// 默认值会在表单、保存归一和发布装配时补齐；Sensitive=true 的电话、地址等只能保存到
// sensitive_config_cipher，门户响应只返回 has_value。
type AccountConfigField struct {
	Key         string                `json:"key"`
	Label       string                `json:"label"`
	Type        string                `json:"type"` // text/select/tags
	Required    bool                  `json:"required"`
	Sensitive   bool                  `json:"sensitive,omitempty"`
	Numeric     bool                  `json:"numeric,omitempty"`
	Dynamic     bool                  `json:"dynamic,omitempty"` // 选项需使用账号登录态从平台实时读取
	Default     string                `json:"default,omitempty"`
	Placeholder string                `json:"placeholder,omitempty"`
	Help        string                `json:"help,omitempty"`
	Options     []AccountConfigOption `json:"options,omitempty"`
}

// Spec 一个自媒体平台的「发文规则 + 登录元数据」。
//
// 这是发布前校验、交互式登录、前端展示的单一数据源 —— 纯 Go 按平台分块手写,不做前端可视化编辑。
// 「编辑器怎么填」这类发文机制不在此,在各 platform.Publisher 子包内。
type Spec struct {
	Code     string // 平台内部码,与 platform.Publisher.Code() 一致(baijiahao/toutiao/...)
	Name     string // 中文展示名
	LoginURL string // 交互式登录时打开的页面(未登录会自动跳到登录页)
	HomeURL  string // 后台首页(活性检测/登录成功后停留页)

	// AuthCookieNames 登录态判定:页面 cookie 里出现其中「任意一个」即视为已登录。
	// 为空(如搜狐/网易走 passport 体系、auth cookie 名不稳定)时回落「用户手动确认」。
	// ⚠ 这里只能放「登录后才会出现」的 cookie;访客态就会种的设备 cookie(如头条 ttwid)
	// 绝不能进这个列表,否则登录会话会在用户还没登录时就误判成功、存下残缺登录态。
	AuthCookieNames []string

	// RequiredCookieNames 落库门槛:登录收尾时这些 cookie 必须「全部」在 bundle 里,
	// 否则视为登录态尚未写全,继续等下一轮(与各 publisher 生产入口的必填校验对齐,
	// 如头条 checkRequiredCookies 要求 sessionid+sid_tt+ttwid 三件齐)。
	// 为空表示不做全量校验(多数平台单 cookie 即可)。
	RequiredCookieNames []string

	// 发布前校验规则(发文前检查文章是否符合):
	CoverRequired      bool      // 该平台强制要封面(无封面且无正文插图可当封面 → 拦)
	RequireInlineImage bool      // 该平台要求正文必须含插图
	TitleMin           int       // 标题最少字符数(rune);0=无下限
	TitleMax           int       // 标题最多字符数(rune);0=无上限
	ContentMin         int       // 正文最少字符数(rune);0=无下限
	TableMode          TableMode // GFM 表格投递策略；所有开放平台必须显式配置

	// Enabled 是否允许正式发布。未校准的平台保持 false，账号仍可通过 LoginEnabled 提前完成
	// 登录态采集和真站 dry-run；发布选择、调度和执行继续由 Enabled 严格拦截。
	Enabled bool

	// LoginEnabled 允许“只开放账号登录、尚不开放正式发布”。Enabled=true 时登录天然可用，
	// 无需重复设置；仅待验收平台显式设 true。
	LoginEnabled bool

	// PythonOnly 表示健康检查等辅助浏览器操作也没有 Go 实现。正式线上发布和
	// dry-run 无论此字段取值都统一走 Python 格式契约；Python 不健康时 fail closed，
	// 绝不能回落到缺少 BodyWriteResult/保存重载证明的旧 Go 发布器。
	PythonOnly bool

	// SafeDryRun 显式允许该平台使用 Python 执行器完成真站填表，
	// 并强制停在最终提交之前。所有平台均须逐一标记，禁止按引擎类型隐式放行。
	SafeDryRun bool

	// 服务端定时与账号级最终提交间隔。当前仅淘江湖启用；门户据此展示排期控件，
	// 调度器仍会在领取任务和最终提交检查点处做权威校验。
	ScheduleEnabled           bool
	MinPublishIntervalSeconds int
	MaxScheduleDays           int

	// Note 给运营/前端的备注(展示在平台卡片上)。
	Note string

	// AccountConfigFields 账号级发布参数定义。门户据此动态渲染编辑表单；
	// 服务端保存、派发和真正执行前均按同一份定义校验。
	AccountConfigFields []AccountConfigField
}

// specs 平台规则表(展示顺序):14 个已验收平台 + 5 个待真站验收平台，共 19 个。
//
// 标题长度/正文下限来自各 publisher 子包实测沉淀;auth cookie 名来自真站校准。
// 新接入 6 平台(weixin_mp/xiaohongshu/smzdm/qiehao/douyin/douyin_article)浏览器操作只在
// Python(geo-pybrowser)实现,无 Go 回落:引擎路由须保证这些 code 命中 python(systemsettings
// selfmedia_default=python；辅助健康检查对无 Go 实现的平台同样 fail closed。
// auth cookie 名已逐平台真站回填(dianping 下线、其余均有);搜狐/网易等老平台 auth 名不稳故留空回落 manual_confirm。
var specs = []Spec{
	{
		Code: "baijiahao", Name: "百家号",
		LoginURL: "https://baijiahao.baidu.com/builder/rc/login",
		HomeURL:  "https://baijiahao.baidu.com/builder/rc/home",
		// BDUSS 是百度主登录态 cookie。
		AuthCookieNames: []string{"BDUSS"},
		CoverRequired:   true, // 百家号无封面直接被平台拒
		TitleMin:        4, TitleMax: 30, ContentMin: 50,
		TableMode: TableModeNative,
		Enabled:   true, SafeDryRun: true,
		Note: "必须有封面图;标题 4-30 字",
	},
	{
		Code: "toutiao", Name: "今日头条",
		LoginURL: "https://mp.toutiao.com/",
		HomeURL:  "https://mp.toutiao.com/",
		// ttwid 是访客态就会种的设备 cookie,不能用作登录判定(曾导致登录会话秒判成功、
		// 存下缺 sessionid/sid_tt 的残缺登录态,首次发文即报登录失效);只认登录后才有的会话 cookie。
		AuthCookieNames: []string{"sessionid", "sid_tt"},
		// 发布器 checkRequiredCookies 要求三件齐(ttwid 页面加载即有,登录后必在)。
		RequiredCookieNames: []string{"sessionid", "sid_tt", "ttwid"},
		TitleMin:            2, TitleMax: 30, ContentMin: 50,
		TableMode: TableModeNative,
		Enabled:   true, SafeDryRun: true,
		Note: "标题 2-30 字(超长自动截断)",
	},
	{
		Code: "zhihu", Name: "知乎",
		LoginURL:        "https://www.zhihu.com/signin",
		HomeURL:         "https://www.zhihu.com/",
		AuthCookieNames: []string{"z_c0"},
		TitleMax:        100, ContentMin: 50,
		TableMode: TableModeReadable,
		Enabled:   true, SafeDryRun: true,
		Note: "标题 ≤100 字",
	},
	{
		Code: "csdn", Name: "CSDN",
		LoginURL: "https://passport.csdn.net/login",
		HomeURL:  "https://mp.csdn.net/",
		// CSDN 登录后置 UserToken/UserNick 等;未登录只有 c_*/dc_*。
		AuthCookieNames: []string{"UserToken", "UserName", "UserNick", "p-uid"},
		TitleMin:        5, TitleMax: 100, ContentMin: 50,
		TableMode: TableModeNative,
		Enabled:   true, SafeDryRun: true,
		Note: "标题 5-100 字;发布需至少一个标签",
	},
	// ── 以下 6 个为已验收的 Python 专用平台(浏览器操作走 geo-pybrowser)──────────────
	// 登录态判定:AuthCookieNames 已逐平台真站校准回填(见各条注释)。
	// 校验规则(标题/正文/封面/插图)已按真站校准调整。
	{
		Code: "weixin_mp", Name: "微信公众号",
		LoginURL: "https://mp.weixin.qq.com/",
		HomeURL:  "https://mp.weixin.qq.com/",
		// 真站校准(账号24):扫码登录后置 slave_sid/slave_user(+slave_bizuin/wxuin/data_ticket)。
		AuthCookieNames:     []string{"slave_sid", "slave_user"},
		RequiredCookieNames: []string{"slave_sid"},
		CoverRequired:       true,
		TitleMin:            1, TitleMax: 64, ContentMin: 50,
		TableMode: TableModeNative,
		Enabled:   true, PythonOnly: true, SafeDryRun: true,
		Note: "图文需封面;扫码登录(自动识别);标题 ≤64 字",
	},
	{
		Code: "xiaohongshu", Name: "小红书",
		LoginURL: "https://creator.xiaohongshu.com/login",
		HomeURL:  "https://creator.xiaohongshu.com/publish/publish",
		// 真站校准(账号25):登录后置 access-token-creator.xiaohongshu.com + galaxy_creator_session_id。
		AuthCookieNames:    []string{"access-token-creator.xiaohongshu.com", "galaxy_creator_session_id"},
		RequireInlineImage: true,
		TitleMax:           20, ContentMin: 1,
		TableMode: TableModeReadable,
		Enabled:   true, PythonOnly: true, SafeDryRun: true,
		Note: "图文笔记必须含图片;标题 ≤20 字;扫码登录(自动识别)",
	},
	{
		Code: "smzdm", Name: "什么值得买",
		LoginURL: "https://zhiyou.smzdm.com/user/login/",
		HomeURL:  "https://post.smzdm.com/",
		// 真站校准(账号26):登录后置 sess/user。⭐站点套腾讯云 WAF + 防水墙滑块(post.smzdm.com 裸访问
		// 触发「拖动滑块完成拼图」);但登录时手动过一次滑块后,WAF 清算 cookie(w_tsfp)随登录态落库,
		// 之后带 cookie 无头访问 post.smzdm.com 实测**完全放行零挑战**(devtest 账号26 验证),无需自动解滑块。
		AuthCookieNames: []string{"sess"},
		TitleMin:        5, TitleMax: 64, ContentMin: 50,
		TableMode: TableModeReadable,
		Enabled:   true, PythonOnly: true, SafeDryRun: true,
		Note: "原创文章;登录需手动拖过安全验证滑块(之后免验证);登录自动识别",
	},
	{
		Code: "qiehao", Name: "企鹅号",
		LoginURL: "https://om.qq.com/userAuth/index",
		HomeURL:  "https://om.qq.com/main/home",
		// 真站校准(2026-06-28):登录后置 omtoken/omaccesstoken/userid(.om.qq.com)。已登录控制台=/main/home。
		AuthCookieNames: []string{"omtoken", "omaccesstoken", "userid"},
		TitleMin:        5, TitleMax: 64, ContentMin: 50, // 主标题 5-64(真站 placeholder)
		TableMode: TableModeReadable,
		Enabled:   true, PythonOnly: true, SafeDryRun: true,
		Note: "企鹅号(om.qq.com),编辑器=ProseMirror;标题5-64字;⚠发文需账号实名认证",
	},
	{
		Code: "douyin", Name: "抖音图文",
		LoginURL: "https://creator.douyin.com/",
		HomeURL:  "https://creator.douyin.com/creator-micro/home",
		// 真站校准(2026-06-28,viewer 登录):字节登录态 sessionid/sessionid_ss/sid_tt(+sid_guard/uid_tt);
		// ttwid 访客态即有不能用作登录判定。发布图文=图片优先(creator-micro/content/upload?default-tab=3)。
		AuthCookieNames:     []string{"sessionid", "sessionid_ss", "sid_tt"},
		RequiredCookieNames: []string{"sessionid", "sid_tt"},
		RequireInlineImage:  true,
		TitleMax:            55, ContentMin: 1,
		TableMode: TableModeReadable,
		Enabled:   true, PythonOnly: true, SafeDryRun: true,
		Note: "抖音「发布图文」图片优先,必须含图片;扫码登录(自动识别)",
	},
	{
		Code: "douyin_article", Name: "抖音文章",
		LoginURL: "https://creator.douyin.com/",
		HomeURL:  "https://creator.douyin.com/creator-micro/home",
		// 与抖音图文同一字节登录态(同一抖音号);真站校准:发布文章=长文(content/post/article,TipTap),
		// 标题≤30、正文≤8000、封面设置必填(本地上传)。最贴合本系统生成的长文文章。
		AuthCookieNames:     []string{"sessionid", "sessionid_ss", "sid_tt"},
		RequiredCookieNames: []string{"sessionid", "sid_tt"},
		CoverRequired:       true, // 抖音文章「封面设置」必填(无封面无插图→拦)
		TitleMin:            1, TitleMax: 30, ContentMin: 1,
		TableMode: TableModeReadable,
		Enabled:   true, PythonOnly: true, SafeDryRun: true,
		Note: "抖音「发布文章」长文(≤8000字),封面必填;扫码登录(自动识别)",
	},
	{
		Code: "jianshu", Name: "简书",
		LoginURL:        "https://www.jianshu.com/sign_in",
		HomeURL:         "https://www.jianshu.com/writer",
		AuthCookieNames: []string{"remember_user_token"},
		TitleMin:        5, TitleMax: 100, ContentMin: 50,
		TableMode: TableModeReadable,
		Enabled:   true, SafeDryRun: true,
		Note: "标题 5-100 字;需绑定手机+微信才能公开发文",
	},
	{
		Code: "sohu", Name: "搜狐号",
		// 根地址现在是公开信息流，不能作为登录完成依据。直接进入创作中心；
		// 未登录时搜狐会跳 passport，登录后再回到该路径，桌面端即可稳定识别。
		LoginURL: "https://mp.sohu.com/mpfe/v4/contentManagement/first/page",
		HomeURL:  "https://mp.sohu.com/mpfe/v4/contentManagement/first/page",
		// 搜狐走 passport,auth cookie 名不稳定 → 登录态靠用户点「我已完成登录」收尾(与其它平台未勾「记住登录」时的回退一致)。
		AuthCookieNames: nil,
		TitleMin:        5, TitleMax: 72, ContentMin: 50,
		TableMode: TableModePassthrough,
		Enabled:   true, SafeDryRun: true,
		Note: "标题 5-72 字;封面可选(无封面自动取正文首图);登录完成后自动同步",
	},
	{
		Code: "netease", Name: "网易号",
		LoginURL: "https://mp.163.com/",
		HomeURL:  "https://mp.163.com/",
		// 登录态由 reg.163.com 颁发(多 cookie),名不稳定 → 靠用户点「我已完成登录」收尾。
		AuthCookieNames: nil,
		TitleMin:        5, TitleMax: 64, ContentMin: 50,
		TableMode: TableModeReadable,
		Enabled:   true, SafeDryRun: true,
		Note: "标题 5-64 字;需先入驻网易号;登录后点「我已完成登录」",
	},
	{
		Code: "bilibili", Name: "B站专栏",
		LoginURL:        "https://passport.bilibili.com/login",
		HomeURL:         "https://member.bilibili.com/platform/home",
		AuthCookieNames: []string{"SESSDATA", "bili_jct", "DedeUserID"},
		// 发布要 SESSDATA(会话)+bili_jct(CSRF),登录后三件同时颁发,存前校验全量。
		RequiredCookieNames: []string{"SESSDATA", "bili_jct", "DedeUserID"},
		TitleMin:            1, TitleMax: 40, ContentMin: 50,
		TableMode: TableModeReadable,
		Enabled:   true, SafeDryRun: true,
		Note: "需 B站账号等级 LV1+;发布弹字符验证码自动过码;每日投稿有上限(LV1-3)",
	},
	// ── 以下 5 个平台已完成代码接入与真站验收，统一走 Python 专用发布器。────────
	{
		Code: "taojianghu", Name: "淘江湖",
		LoginURL: "https://jianghu.taobao.com/",
		// 根路径在部分已登录账号上会落到平台的 Not Found 页面。收尾抓昵称需要二次导航时，
		// 使用已经完成真站验收的末级板块页，避免用户点「我已完成登录」后画面跳成 404。
		HomeURL: "https://jianghu.taobao.com/topicId/122601",
		// 淘宝统一登录 cookie 名会随登录链路变化；初次校准前由用户手动确认登录完成。
		AuthCookieNames: nil,
		TitleMin:        5, TitleMax: 80, ContentMin: 10,
		TableMode: TableModeReadable,
		Enabled:   true, PythonOnly: true, SafeDryRun: true,
		ScheduleEnabled: true, MinPublishIntervalSeconds: 330, MaxScheduleDays: 7,
		Note: "论坛帖子模式;当前仅开放已验收的“实用经验”末级板块",
		AccountConfigFields: []AccountConfigField{
			{Key: "topic_id", Label: "目标板块", Type: "select", Required: true, Numeric: true, Default: "122601", Help: "只展示已经完成真站发文验收的末级板块", Options: []AccountConfigOption{{Label: "兴趣经验 > 实用经验", Value: "122601"}}},
			{Key: "category_code", Label: "商品分类", Type: "select", Required: true, Dynamic: true, Default: "synthesis", Help: "选择目标板块后，从当前淘江湖账号实时读取可用分类；话题标签自动取文章关键词"},
		},
	},
	{
		Code: "eastmoney", Name: "东方财富",
		LoginURL:        "https://mp.eastmoney.com/collect/pc_writer/index.html#/",
		HomeURL:         "https://mp.eastmoney.com/collect/pc_writer/index.html#/",
		AuthCookieNames: nil,
		TitleMin:        1, TitleMax: 64, ContentMin: 50,
		TableMode: TableModeReadable,
		Enabled:   true, LoginEnabled: true, PythonOnly: true, SafeDryRun: true,
		Note: "新版财富号;默认按原创发布，AI 声明跟随发文选项;自动移除外链且不自动关联股票",
	},
	{
		Code: "topnews", Name: "顶端新闻",
		LoginURL:        "https://mp.topnews.cn/",
		HomeURL:         "https://mp.topnews.cn/#/scriptWrite",
		AuthCookieNames: nil,
		TitleMin:        2, TitleMax: 35, ContentMin: 50,
		TableMode: TableModeNative,
		Enabled:   true, LoginEnabled: true, PythonOnly: true, SafeDryRun: true,
		Note: "实名创作平台;分类、作品声明和封面策略由发布器根据文章内容自动处理",
	},
	{
		Code: "lieju", Name: "列举网",
		LoginURL:            "https://www.lieju.com/login/",
		HomeURL:             "https://www.lieju.com/member/",
		AuthCookieNames:     []string{"lieju_passport", "token_secret"},
		RequiredCookieNames: nil,
		TitleMin:            5, TitleMax: 30, ContentMin: 10,
		TableMode: TableModeReadable,
		Enabled:   true, LoginEnabled: true, PythonOnly: true, SafeDryRun: true,
		Note: "分类信息模式;已完成真站验收;普通会员当前最多 1 张图;电话和地址加密保存且不回显",
		AccountConfigFields: []AccountConfigField{
			{Key: "city_code", Label: "城市", Type: "select", Required: true, Numeric: true, Dynamic: true, Help: "从列举网城市站实时读取"},
			{Key: "category_code", Label: "末级栏目", Type: "select", Required: true, Numeric: true, Dynamic: true, Help: "选择城市后，从列举网实时读取可发布的末级栏目"},
			{Key: "zone_id", Label: "区域", Type: "select", Required: true, Numeric: true, Dynamic: true, Help: "选择栏目后，从发布表单实时读取"},
			{Key: "street_id", Label: "街道", Type: "select", Numeric: true, Dynamic: true, Help: "可选；部分区域没有街道选项"},
			{Key: "leibie", Label: "子类别", Type: "select", Dynamic: true, Help: "栏目有子类别时必须选择；没有时系统自动跳过"},
			{Key: "contact_phone", Label: "联系电话", Type: "text", Required: true, Sensitive: true, Placeholder: "请输入列举网发布表单所需电话", Help: "加密保存；页面不会回显明文"},
			{Key: "business_address", Label: "业务地址", Type: "text", Required: true, Sensitive: true, Placeholder: "请输入列举网发布表单所需地址", Help: "加密保存；页面不会回显明文"},
		},
	},
	{
		Code: "yidian", Name: "一点号",
		LoginURL:        "https://mp.yidianzixun.com/",
		HomeURL:         "https://mp.yidianzixun.com/",
		AuthCookieNames: nil,
		TitleMin:        5, TitleMax: 30, ContentMin: 50,
		TableMode: TableModeReadable,
		Enabled:   true, LoginEnabled: true, PythonOnly: true, SafeDryRun: true,
		Note: "已完成真站验收;新版编辑器无需选择频道，默认无需来源声明，AI 声明跟随发文选项",
	},
	{
		Code: "tonghuashun", Name: "同花顺",
		LoginURL:        "https://t.10jqka.com.cn/newcircle/creation/",
		HomeURL:         "https://t.10jqka.com.cn/newcircle/creation/",
		AuthCookieNames: nil,
		TitleMin:        1, TitleMax: 60, ContentMin: 50,
		CoverRequired: false, RequireInlineImage: false,
		TableMode: TableModeReadable,
		Enabled:   true, LoginEnabled: true, PythonOnly: true, SafeDryRun: true,
		Note: "同顺号创作平台;默认按财经图文发布，AI 声明跟随发文选项",
	},
}

// specByCode O(1) 查表(init 构建)。
var specByCode = func() map[string]Spec {
	m := make(map[string]Spec, len(specs))
	for _, s := range specs {
		m[s.Code] = s
	}
	return m
}()

// All 返回全部平台规则(展示顺序),含未开放的。
func All() []Spec {
	out := make([]Spec, len(specs))
	copy(out, specs)
	return out
}

// Get 按 code 取规格。
func Get(code string) (Spec, bool) {
	s, ok := specByCode[code]
	return s, ok
}

// IsEnabled 该平台是否对企业开放选用。
func IsEnabled(code string) bool {
	s, ok := specByCode[code]
	return ok && s.Enabled
}

// CanLogin 是否允许创建/刷新平台账号登录态。正式发布已开放的平台天然允许登录；
// LoginEnabled 用于待验收平台先登录、后 dry-run，但不会绕过发布侧 Enabled 门禁。
func (s Spec) CanLogin() bool {
	return s.Enabled || s.LoginEnabled
}

func IsLoginEnabled(code string) bool {
	s, ok := specByCode[code]
	return ok && s.CanLogin()
}

// IsPythonOnly 该平台是否只在 Python(geo-pybrowser)实现、无 Go 回落。
// 引擎路由据此对这些平台强制走 Python(忽略 selfmedia_default),Python 不健康时返回可重试错误。
func IsPythonOnly(code string) bool {
	s, ok := specByCode[code]
	return ok && s.PythonOnly
}

// IsKnownPlatform 是否已知自媒体平台(开放 + 未开放都算)。
func IsKnownPlatform(code string) bool {
	_, ok := specByCode[code]
	return ok
}

// AllCodes 全部已知平台 code(开放 + 未开放)—— 账号列表/记录列表按此集合过滤,
// 避免 metric 扫码登录写入的豆包/DeepSeek 等 AI 测评账号混进自媒体账号。
func AllCodes() []string {
	out := make([]string, 0, len(specs))
	for _, s := range specs {
		out = append(out, s.Code)
	}
	return out
}

// Validate 发布前校验:文章是否符合该平台规则。返回「不符合原因」列表(空=通过)。
//
//	hasInlineImage：正文是否含至少一张图(用于「封面必填」平台在无独立封面时回退正文首图)。
func (s Spec) Validate(title, content, coverURL string, hasInlineImage bool) []string {
	reasons := s.ValidateStaticContent(title, content)
	return append(reasons, s.ValidateMedia(coverURL, hasInlineImage)...)
}

// ValidateForAccount 在已知账号发布参数时执行完整内容校验。
//
// 保留 Validate 的历史语义，供尚未装配账号配置的调用方使用；发布派发和执行路径应优先
// 调用本方法，避免把平台的账号级媒体模式误当成全局规则。
func (s Spec) ValidateForAccount(title, content, coverURL string, hasInlineImage bool, accountConfig map[string]string) []string {
	reasons := s.ValidateStaticContent(title, content)
	return append(reasons, s.ValidateMediaForAccount(coverURL, hasInlineImage, accountConfig)...)
}

// ValidateStaticContent 校验不会被异步配图改变的标题与正文规则；派发入队时永远执行。
func (s Spec) ValidateStaticContent(title, content string) []string {
	var reasons []string

	tl := utf8.RuneCountInString(title)
	switch {
	case tl == 0:
		reasons = append(reasons, "标题为空")
	case s.TitleMin > 0 && tl < s.TitleMin:
		reasons = append(reasons, fmt.Sprintf("标题过短(该平台要求至少 %d 字)", s.TitleMin))
	case s.TitleMax > 0 && tl > s.TitleMax:
		reasons = append(reasons, fmt.Sprintf("标题过长(该平台上限 %d 字)", s.TitleMax))
	}

	if s.ContentMin > 0 && utf8.RuneCountInString(content) < s.ContentMin {
		reasons = append(reasons, fmt.Sprintf("正文过短(该平台要求至少 %d 字)", s.ContentMin))
	}

	return reasons
}

// ValidateMedia 校验可被异步封面/插图任务补齐的媒体规则。
func (s Spec) ValidateMedia(coverURL string, hasInlineImage bool) []string {
	return s.ValidateMediaForAccount(coverURL, hasInlineImage, nil)
}

// ValidateMediaForAccount 校验账号配置生效后的媒体规则。
func (s Spec) ValidateMediaForAccount(coverURL string, hasInlineImage bool, accountConfig map[string]string) []string {
	var reasons []string
	if s.CoverRequired && coverURL == "" && !hasInlineImage {
		reasons = append(reasons, "该平台要求必须有封面图(文章无封面且正文无插图可回退)")
	}

	if s.RequireInlineImage && !hasInlineImage {
		reasons = append(reasons, "该平台要求正文必须包含至少一张插图")
	}

	return reasons
}

// DecodeAccountConfig 解析 platform_accounts.extra_config 中的字符串配置。
// 历史空值/非对象安全回落为空 map；保存入口会用 NormalizeAccountConfig 严格校验新值。
func DecodeAccountConfig(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) == 0 || string(raw) == "null" {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

// AccountConfigWithDefaults 返回账号发布参数的副本，并为缺失或空白字段补齐平台默认值。
// 调用方仍需执行 NormalizeAccountConfig 或 ValidateAccountConfig 校验非默认输入。
func (s Spec) AccountConfigWithDefaults(values map[string]string) map[string]string {
	out := make(map[string]string, len(values)+len(s.AccountConfigFields))
	for key, value := range values {
		out[key] = value
	}
	for _, field := range s.AccountConfigFields {
		if strings.TrimSpace(out[field.Key]) == "" && strings.TrimSpace(field.Default) != "" {
			out[field.Key] = strings.TrimSpace(field.Default)
		}
	}
	return out
}

// NormalizeAccountConfig 校验并归一门户提交的账号发布参数。
// 返回值可含 Sensitive 字段，调用方必须按字段定义拆分到明文/加密列，不得整体落 extra_config。
func (s Spec) NormalizeAccountConfig(values map[string]string) (map[string]string, error) {
	allowed := make(map[string]AccountConfigField, len(s.AccountConfigFields))
	for _, field := range s.AccountConfigFields {
		allowed[field.Key] = field
	}
	out := make(map[string]string, len(values))
	for key, raw := range values {
		field, ok := allowed[key]
		if !ok {
			return nil, fmt.Errorf("不支持的发布参数:%s", key)
		}
		value := strings.TrimSpace(raw)
		if utf8.RuneCountInString(value) > 1000 {
			return nil, fmt.Errorf("%s 最长 1000 个字", field.Label)
		}
		if field.Numeric && value != "" {
			for _, r := range value {
				if r < '0' || r > '9' {
					return nil, fmt.Errorf("%s 只能填写数字", field.Label)
				}
			}
		}
		if field.Dynamic && !field.Numeric && value != "" && !safeOptionToken.MatchString(value) {
			return nil, fmt.Errorf("%s 的值无效", field.Label)
		}
		if field.Dynamic && (value == "0" || value == "-1") {
			return nil, fmt.Errorf("%s 的值无效", field.Label)
		}
		if field.Type == "tags" {
			parts := strings.FieldsFunc(value, func(r rune) bool {
				return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n'
			})
			seen := map[string]bool{}
			normalized := make([]string, 0, len(parts))
			for _, part := range parts {
				part = strings.TrimSpace(part)
				if part == "" || seen[part] {
					continue
				}
				seen[part] = true
				normalized = append(normalized, part)
			}
			value = strings.Join(normalized, ",")
		}
		if value != "" && len(field.Options) > 0 {
			valid := false
			for _, option := range field.Options {
				if value == option.Value {
					valid = true
					break
				}
			}
			if !valid {
				return nil, fmt.Errorf("%s 的值无效", field.Label)
			}
		}
		if value != "" {
			out[key] = value
		}
	}
	out = s.AccountConfigWithDefaults(out)
	if reasons := s.ValidateAccountConfig(out); len(reasons) > 0 {
		return nil, errorsFromReasons(reasons)
	}
	return out, nil
}

// ValidateAccountConfig 返回账号发布参数缺失/无效原因；派发和真正执行前均调用。
func (s Spec) ValidateAccountConfig(values map[string]string) []string {
	var reasons []string
	for _, field := range s.AccountConfigFields {
		value := strings.TrimSpace(values[field.Key])
		if field.Required && value == "" {
			reasons = append(reasons, fmt.Sprintf("请先配置账号发布参数「%s」", field.Label))
			continue
		}
		if value == "" || len(field.Options) == 0 {
			if field.Dynamic && (value == "0" || value == "-1") {
				reasons = append(reasons, fmt.Sprintf("账号发布参数「%s」无效，请重新选择", field.Label))
			}
			continue
		}
		valid := false
		for _, option := range field.Options {
			if value == option.Value {
				valid = true
				break
			}
		}
		if !valid {
			reasons = append(reasons, fmt.Sprintf("账号发布参数「%s」无效", field.Label))
		}
	}
	return reasons
}

func errorsFromReasons(reasons []string) error {
	return fmt.Errorf("%s", strings.Join(reasons, ";"))
}
