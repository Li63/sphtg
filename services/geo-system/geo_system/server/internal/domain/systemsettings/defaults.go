// defaults.go 集中声明本系统所有运行时可调配置项。
//
// 添加新配置:在这里追加一条 Spec,deploy 升级后 RegisterDefaults 会自动写默认值进库。
// 业务代码读配置:settings.Bool("security", "allow_self_signup") / settings.String(...) / settings.Int(...)
package systemsettings

// Category 常量集中收口,业务代码引用以防止拼错。
const (
	CatGeneral   = "general"
	CatPortalNav = "portal_nav"
	CatSecurity  = "security"
	CatPublish   = "publish"
	CatEmbedder  = "embedder"
	CatCaptcha   = "captcha" // 打码平台(验证码识别)vendor 配置
)

// 配置 key 常量(用 <category>_<key> 命名,便于在业务代码里清晰引用)。
const (
	KeyAllowSelfSignup      = "allow_self_signup"
	KeyPasswordMinLen       = "password_min_length"
	KeyAdminIPWhitelist     = "admin_ip_whitelist"
	KeyLoginAttemptsPer5Min = "login_attempts_per_5min"
	// 企业登录入口归属隔离总开关:开启后企业只能从其所属入口登录
	// (超管直属走平台中心、代理旗下走该代理白标域名)。默认关闭以安全灰度:
	// 开启前需确保有客户的代理都已配置可解析的域名,否则其客户将无入口可登。
	KeyPortalEntranceIsolation = "portal_entrance_isolation"

	KeySiteName                = "site_name"
	KeySiteLogoURL             = "site_logo_url"
	KeyContactInfo             = "contact_info"
	KeyPortalNavArchiveName    = "archive_name"
	KeyPortalNavArchiveDesc    = "archive_desc"
	KeyPortalNavCorpusName     = "corpus_name"
	KeyPortalNavCorpusDesc     = "corpus_desc"
	KeyPortalNavEndorseName    = "endorse_name"
	KeyPortalNavEndorseDesc    = "endorse_desc"
	KeyPortalNavMatrixName     = "matrix_name"
	KeyPortalNavMatrixDesc     = "matrix_desc"
	KeyPortalNavStorefrontName = "storefront_name"
	KeyPortalNavStorefrontDesc = "storefront_desc"
	KeyPortalNavMetricName     = "metric_name"
	KeyPortalNavMetricDesc     = "metric_desc"
	KeyPortalNavShortVideoName = "short_video_name"

	// 备案信息(国内合规):展示在各控制台页脚/登录页与企业 AI 官网底部。
	// 这里是"平台级"备案,作为兜底;实际展示按访问域名归属解析:
	//   企业自有已验证域名 → 企业(Site)备案;代理白标已验证域名/子域名 → 代理(AgentBranding)备案;
	//   平台默认域名(含直属客户、依赖中心且未绑定自有域名的代理) → 这里的平台备案。
	KeyICPNumber   = "icp_number"   // 工信部 ICP 备案号,如 "京ICP备12345678号-1"
	KeyGonganBeian = "gongan_beian" // 公安网备号,如 "京公网安备 11010802012345号"

	// 新建企业默认试用期(天)。超管/代理建企业、自助注册若未显式设置到期时都用此值。
	// 绝不默认"永久";永久仅允许超管在续期弹窗里显式设置。
	KeyTrialDays = "trial_days"

	// 节点代理级「名下客户自助充值入口」总闸(仅独立节点形态有意义)。
	// true=节点统一关闭名下所有企业客户的自助充值入口(只能由节点代理手动充值);false=允许(默认)。
	// 门禁在 payment.CreateRecharge 下单时动态判定,对已有/新客户同时即时生效。
	// 中心形态由各中心代理在 agent 端 agent_recharge_enabled 自治,故此 key 在中心 admin 配置页隐藏、
	// 仅节点可见可写(见 handlers/settings.go nodeOnlyItem)。默认 false(=允许充值)。
	KeyNodeRechargeOff = "node_recharge_off"

	// 节点代理级「名下客户余额兑换算力入口」总闸(仅独立节点形态有意义;与 node_recharge_off 对称,迁移0151)。
	// true=节点统一关闭名下所有企业客户的自助兑换入口(隐藏门户兑换 UI,只能由节点代理手动处理);false=允许(默认)。
	// 门禁在 pricing.BuyCreditsNode 兑换时动态判定,对已有/新客户同时即时生效。
	// 中心形态由各中心代理在 agent 端 agent_credit_exchange_enabled 自治,故此 key 在中心 admin 配置页隐藏、
	// 仅节点可见可写(见 handlers/settings.go nodeOnlyItem)。默认 false(=允许兑换)。
	KeyNodeCreditExchangeOff = "node_credit_exchange_off"

	// 节点代理级「名下客户运营学堂显隐」总闸(仅独立节点形态有意义;与上两闸同构,迁移0153 的节点侧对等物)。
	// true=节点统一隐藏名下所有企业客户的「运营学堂」(菜单/页面/接口);false=显示(默认,仍须节点已在
	// 商学院·推送渠道配置 enabled 公众号才真正可见)。PortalMe 下发 wechat_ops_enabled 时动态判定。
	// 中心形态由各中心代理在 agent 端 agent_academy_enabled 自治,故此 key 仅节点可见可写。默认 false。
	KeyNodeAcademyOff = "node_academy_off"

	// 节点级「商学院·公众号推送渠道」总闸(仅独立节点形态有意义;迁移0161 能力位的节点侧对等物,
	// 节点=自己部署的超管,故做成节点自管开关)。true=整体关闭公众号板块,表现同"未配置公众号":
	// admin 商学院隐藏「推送渠道」配置标签、公众号解析(ResolveForTenant)落空 → 名下客户的
	// 「运营学堂」整体隐藏、扫码绑定/业务推送停发;false=开启(默认,现状语义)。
	// 中心形态由超管在代理管理逐代理授权 wechat_mp_agent_enabled,故此 key 仅节点可见可写。默认 false。
	KeyNodeWechatMpOff = "node_wechat_mp_off"

	// 节点级「站群功能」总闸(仅独立节点形态有意义;迁移0166 能力位的节点侧对等物,节点=自管超管)。
	// true=本节点整体关闭站群(菜单/账号配置/分配/接口全隐藏+拒);false=开启(默认)。
	// 中心形态由超管在代理管理逐代理授权 station_group_agent_enabled,故此 key 仅节点可见可写。默认 false。
	KeyNodeStationGroupOff = "node_station_group_off"

	// 企业 AI 官网自定义域名:CNAME 目标。
	// 企业拿到 portal 的「自定义域名」提示后,要把自己的域名 CNAME 指向这个值。
	// 例:cname.geo.example.com。平台运维要在 DNS 商把 cname.geo.example.com
	// 的 A 记录指向 server 公网 IP(或 CNAME 指向负载均衡)。
	KeyStorefrontCNAMETarget = "storefront_cname_target"

	KeyPublishMinInterval     = "publish_min_interval_sec"
	KeyPublishMaxConcurrency  = "publish_max_concurrency"
	KeyPublishHealthCheckCron = "publish_health_check_minute"
	// 定时巡检的"窗口"——last_check_at 距今超过这么多小时的账号才纳入候选,
	// 避免短时间内重复消耗 chromium。默认 24h。
	KeyPublishHealthCheckStaleHour = "publish_health_check_stale_hour"
	// 单轮巡检最多处理的账号条数,超出留下一轮。默认 50。
	KeyPublishHealthCheckBatch = "publish_health_check_batch"
	// 临发预检的"信任窗口"——账号最近 CheckHealth 成功且距今未超此秒数 → 跳过预检,
	// 避免连发 N 篇文章触发 N 次 chromium。默认 300(5 分钟)。0 = 关闭临发预检。
	KeyPublishPreflightFreshnessSec = "publish_preflight_freshness_sec"

	// 内置 Embedding 模型(bge-small-zh) — GitHub 加速器 host。
	// 国内服务器下载 onnxruntime release 时拼成 `<host>/<原 github URL>` 使用。
	// 默认 https://cdn.gh-proxy.org;ghproxy.com 已死,运维可改为内网镜像。
	KeyEmbedderGHProxyHost = "gh_proxy_host"

	// 内置 Embedding 模型权重的自定义下载 URL。
	// 国内 server 访问 Qdrant 官方 GCS 通常被 reset/慢,运维需要自己上传 tar.gz
	// 到 OSS / 内网镜像后填这个 URL。空 = 仍用 GCS 官方源。
	// 文件必须是 fastembed 的 .tar.gz 打包格式,解压后顶层目录为 fast-bge-small-zh-v1.5/。
	KeyEmbedderModelURL = "model_url"

	// 内置 onnxruntime 共享库的自定义下载 URL。
	// 默认走 GitHub release(配合 gh_proxy_host 加速),如果运维要直接指向自家镜像
	// (跳过 GitHub),填这个完整 URL。空 = 仍用 GitHub + 加速器。
	KeyEmbedderOnnxRuntimeURL = "onnxruntime_url"

	// 打码平台(验证码识别)vendor:超管在系统设置里配,运行时 5s 生效。默认关闭 → 发文遇码回落人工。
	KeyCaptchaEnabled   = "captcha_enabled"
	KeyCaptchaVendor    = "captcha_vendor"
	KeyCaptchaEndpoint  = "captcha_endpoint"
	KeyCaptchaToken     = "captcha_token" // ⚠敏感:Spec.Secret=true(不回显 + 空值保留)
	KeyCaptchaTimeoutMs = "captcha_timeout_ms"
)

// AllSpecs 系统所有可调配置项的清单。
//
// Label 为中文展示名(配置页字段标签),Type 仅做 UI 渲染提示(input vs switch vs number);
// 业务代码读时显式调 Int/Bool/String,Type 用于校验失败兜底。
//
// 注:CatPublish(文章发布调度)相关项已从配置页移除——自有账号文章发布(体系A)已下线,
// 唯一读取这些项的 platformaccount.HealthScheduler 已不再启动(dormant)。Key* 常量仍保留供该
// 休眠代码引用编译,但不再在系统配置里向超管展示(避免暴露已废弃的发布调度参数)。
func AllSpecs() []Spec {
	return []Spec{
		// ─── general ────────────────────────────────────────────
		// 站点名称默认留空(白标):未命中代理品牌时 /public/branding 回空,前端回落中性文案,
		// 绝不把平台名当默认带到独立节点。平台/节点各自在「系统设置」填写自己的站点名。
		{Category: CatGeneral, Key: KeySiteName, Label: "站点名称", Type: "string", Default: "",
			Description: "站点名称,显示在浏览器标题、登录页 logo 旁;留空则回落中性文案"},
		{Category: CatGeneral, Key: KeySiteLogoURL, Label: "站点 Logo", Type: "string", Default: "",
			Description: "自定义 logo URL;留空用内置图标"},
		{Category: CatGeneral, Key: KeyContactInfo, Label: "联系方式", Type: "string", Default: "",
			Description: "联系方式(邮箱/微信);展示在登录页 / 关于页"},
		{Category: CatPortalNav, Key: KeyPortalNavArchiveName, Label: "01 企业认证 · 栏目名称", Type: "string", Default: "", Description: "留空使用默认名称“企业认证”;最长 40 字"},
		{Category: CatPortalNav, Key: KeyPortalNavArchiveDesc, Label: "01 企业认证 · 首页描述", Type: "string", Default: "", Description: "留空使用默认描述“完善企业信息、企业认证”;最长 120 字"},
		{Category: CatPortalNav, Key: KeyPortalNavCorpusName, Label: "02 创作准备 · 栏目名称", Type: "string", Default: "", Description: "留空使用默认名称“创作准备”;最长 40 字"},
		{Category: CatPortalNav, Key: KeyPortalNavCorpusDesc, Label: "02 创作准备 · 首页描述", Type: "string", Default: "", Description: "留空使用默认描述“上传知识库 + 维护提示词”;最长 120 字"},
		{Category: CatPortalNav, Key: KeyPortalNavEndorseName, Label: "03 文章创作 · 栏目名称", Type: "string", Default: "", Description: "留空使用默认名称“文章创作”;最长 40 字"},
		{Category: CatPortalNav, Key: KeyPortalNavEndorseDesc, Label: "03 文章创作 · 首页描述", Type: "string", Default: "", Description: "留空使用默认描述“AI 流式生成 / 批量产文 / 一键发布”;最长 120 字"},
		{Category: CatPortalNav, Key: KeyPortalNavMatrixName, Label: "04 内容发布 · 栏目名称", Type: "string", Default: "", Description: "留空使用默认名称“内容发布”;最长 40 字"},
		{Category: CatPortalNav, Key: KeyPortalNavMatrixDesc, Label: "04 内容发布 · 首页描述", Type: "string", Default: "", Description: "留空使用默认描述“配账号 → 多平台投放”;最长 120 字"},
		{Category: CatPortalNav, Key: KeyPortalNavStorefrontName, Label: "05 官网与获客 · 栏目名称", Type: "string", Default: "", Description: "留空使用默认名称“官网与获客”;最长 40 字"},
		{Category: CatPortalNav, Key: KeyPortalNavStorefrontDesc, Label: "05 官网与获客 · 首页描述", Type: "string", Default: "", Description: "留空使用默认描述“企业 AI 官网 + 文章集合”;最长 120 字"},
		{Category: CatPortalNav, Key: KeyPortalNavMetricName, Label: "06 效果监测 · 栏目名称", Type: "string", Default: "", Description: "留空使用默认名称“效果监测”;最长 40 字"},
		{Category: CatPortalNav, Key: KeyPortalNavMetricDesc, Label: "06 效果监测 · 首页描述", Type: "string", Default: "", Description: "留空使用默认描述“效果看板 + AI 综合报告”;最长 120 字"},
		{Category: CatPortalNav, Key: KeyPortalNavShortVideoName, Label: "07 短视频制作 · 栏目名称", Type: "string", Default: "", Description: "留空使用默认名称“短视频制作”;最长 40 字;编号 07 固定不变"},
		{Category: CatGeneral, Key: KeyTrialDays, Label: "新企业默认试用期(天)", Type: "int", Default: "90",
			Description: "新建企业默认试用期(天)。超管/代理建企业、自助注册若未显式设置到期时都用此值;绝不默认永久(永久仅超管可在续期里显式设置)"},
		// 仅独立节点形态展示/可写(中心 admin 隐藏,见 handlers/settings.go nodeOnlyItem);中心形态由各中心代理在 agent 端自治。
		{Category: CatGeneral, Key: KeyNodeRechargeOff, Label: "关闭名下客户自助充值入口", Type: "bool", Default: "false",
			Description: "开启后:你(节点代理)名下所有企业客户都将无法自助扫码充值(走平台支付接口),只能由你手动给客户充值;对已有及新客户同时即时生效。默认关闭(=名下客户均可自助充值)"},
		// 仅独立节点形态展示/可写(中心 admin 隐藏,见 handlers/settings.go nodeOnlyItem);中心形态由各中心代理在 agent 端自治。
		{Category: CatGeneral, Key: KeyNodeCreditExchangeOff, Label: "关闭名下客户余额兑换算力入口", Type: "bool", Default: "false",
			Description: "开启后:你(节点代理)名下所有企业客户都将无法在门户把余额兑换成算力值(整块兑换 UI 隐藏),只能由你手动处理;对已有及新客户同时即时生效。默认关闭(=名下客户均可自助兑换)"},
		// 仅独立节点形态展示/可写(中心 admin 隐藏,见 handlers/settings.go nodeOnlyItem);中心形态由各中心代理在 agent 端自治。
		{Category: CatGeneral, Key: KeyNodeAcademyOff, Label: "隐藏名下客户运营学堂", Type: "bool", Default: "false",
			Description: "开启后:你(节点)名下所有企业客户的门户都不再显示「运营学堂」(关注公众号收通知 + 运营内容);对已有及新客户同时即时生效。默认关闭(=显示;但仍须你在「商学院·推送渠道」配置并启用公众号后客户才真正可见)"},
		// 仅独立节点形态展示/可写(中心 admin 隐藏,见 handlers/settings.go nodeOnlyItem);中心形态由超管在代理管理逐代理授权(迁移0161)。
		{Category: CatGeneral, Key: KeyNodeWechatMpOff, Label: "关闭商学院公众号推送渠道", Type: "bool", Default: "false",
			Description: "开启后公众号板块完全不显示,表现同未配置公众号:商学院隐藏「推送渠道(微信公众号)」配置标签,名下客户的「运营学堂」整体隐藏,扫码绑定与微信业务推送即时停发。默认关闭(=公众号板块开启)"},
		// 仅独立节点形态展示/可写(中心 admin 隐藏,见 handlers/settings.go nodeOnlyItem);中心形态由超管在代理管理逐代理授权(迁移0166)。
		{Category: CatGeneral, Key: KeyNodeStationGroupOff, Label: "关闭站群功能", Type: "bool", Default: "false",
			Description: "开启后本节点站群功能完全不显示:站群账号配置/子站分配/相关接口全隐藏并拒绝。默认关闭(=站群功能开启)"},
		{Category: CatGeneral, Key: KeyStorefrontCNAMETarget, Label: "企业官网 CNAME 目标", Type: "string", Default: "",
			Description: "企业 AI 官网 CNAME 目标域名(企业把自定义域名 CNAME 指向这里;如 cname.geo.example.com)。需要平台运维先把这个域名的 A 记录指向 server IP。留空则不向企业展示 CNAME 提示"},
		{Category: CatGeneral, Key: KeyICPNumber, Label: "ICP 备案号", Type: "string", Default: "",
			Description: "工信部 ICP 备案号(平台默认,展示在各控制台页脚/登录页与企业 AI 官网底部)。如「京ICP备12345678号-1」;留空则不展示。点击固定跳工信部备案系统 beian.miit.gov.cn"},
		{Category: CatGeneral, Key: KeyGonganBeian, Label: "公安网备号", Type: "string", Default: "",
			Description: "公安机关互联网站安全备案号(平台默认)。如「京公网安备 11010802012345号」;留空则不展示。系统自动提取其中数字拼成公安备案查询链接并展示警徽图标"},

		// ─── security ───────────────────────────────────────────
		{Category: CatSecurity, Key: KeyAllowSelfSignup, Label: "允许企业自助注册", Type: "bool", Default: "false",
			Description: "是否允许企业在 portal /register 页自助注册;关闭后只能超管手动建"},
		{Category: CatSecurity, Key: KeyPortalEntranceIsolation, Label: "企业登录入口隔离", Type: "bool", Default: "false",
			Description: "企业登录入口隔离:开启后超管直属企业只能从平台中心登录、代理旗下企业只能从对应代理的白标域名登录(未配域名的代理其客户暂仍可走中心,配好后自动收紧)。开启前请确保有客户的代理都已配置并验证域名"},
		{Category: CatSecurity, Key: KeyPasswordMinLen, Label: "密码最少位数", Type: "int", Default: "8",
			Description: "用户密码最少位数"},
		{Category: CatSecurity, Key: KeyAdminIPWhitelist, Label: "超管登录 IP 白名单", Type: "string", Default: "",
			Description: "超管登录 IP 白名单(逗号分隔);留空 = 不限制"},
		{Category: CatSecurity, Key: KeyLoginAttemptsPer5Min, Label: "登录失败次数上限(每 5 分钟)", Type: "int", Default: "10",
			Description: "单 IP 5 分钟内允许登录失败的最大次数(0 = 不限制)"},

		// ─── embedder(内置 Embedding 模型) ───────────────────────
		{Category: CatEmbedder, Key: KeyEmbedderGHProxyHost, Label: "GitHub 加速器地址", Type: "string", Default: "https://cdn.gh-proxy.org",
			Description: "GitHub 加速器 host,下载 onnxruntime release 时拼成 <host>/<github URL>。" +
				"国内服务器必填;改完立即生效不需要重启。常用值:https://cdn.gh-proxy.org、https://mirror.ghproxy.com、自建内网镜像"},
		{Category: CatEmbedder, Key: KeyEmbedderModelURL, Label: "Embedding 模型下载地址", Type: "string", Default: "",
			Description: "自定义模型权重下载 URL(完整 .tar.gz 链接)。" +
				"留空 = 用 Qdrant 官方 GCS(海外可用,国内通常超时)。" +
				"国内服务器请先从可访问位置下载 fast-bge-small-zh-v1.5.tar.gz 上传到自家 OSS,填完整 URL"},
		{Category: CatEmbedder, Key: KeyEmbedderOnnxRuntimeURL, Label: "onnxruntime 下载地址", Type: "string", Default: "",
			Description: "自定义 onnxruntime 下载 URL(完整 .tgz/.zip 链接,跳过 GitHub + 加速器)。" +
				"留空 = 走 GitHub release + 上面的加速器。仅在 GitHub 完全不通或要走内网镜像时填"},

		// ─── captcha(打码平台·验证码识别) ─────────────────────────
		{Category: CatCaptcha, Key: KeyCaptchaEnabled, Label: "启用打码", Type: "bool", Default: "false",
			Description: "启用后发文遇验证码(点选/旋转/滑块)先调打码平台识别再自动过码;关闭或未配 Token 一律回落人工兜底。默认关闭。只解决识别层,行为风控(拖拽轨迹)仍可能拦截大批量"},
		{Category: CatCaptcha, Key: KeyCaptchaVendor, Label: "打码服务商", Type: "string", Default: "geepass",
			Description: "打码平台标识,目前支持 geepass(极通识别)。留空同 geepass"},
		{Category: CatCaptcha, Key: KeyCaptchaEndpoint, Label: "识别 API 地址", Type: "string", Default: "https://api.geepass.cn/api/recognize/captcha",
			Description: "打码平台识别接口 URL;留空用服务商默认。换服务商时同步改此项与上面的服务商标识"},
		{Category: CatCaptcha, Key: KeyCaptchaToken, Label: "API Token", Type: "string", Default: "", Secret: true,
			Description: "打码平台 API Token(服务商个人中心→可访问性→添加 token)。出于安全不回显已配置的值:留空=保持不变,填新值=覆盖"},
		{Category: CatCaptcha, Key: KeyCaptchaTimeoutMs, Label: "单次识别超时(毫秒)", Type: "int", Default: "20000",
			Description: "单次打码识别请求超时(毫秒),默认 20000。过大会拖慢整篇发文(发文总超时 5 分钟)"},
	}
}

// CategoryLabel 配置分类的中文展示名(系统配置页标签页标题)。未知分类回退原值。
// 注:billing / metric 分类的 key 在各自领域包定义,这里用字符串字面量避免反向 import 成环。
func CategoryLabel(cat string) string {
	switch cat {
	case CatGeneral:
		return "通用"
	case CatSecurity:
		return "安全"
	case CatPortalNav:
		return "企业导航"
	case CatEmbedder:
		return "内置模型(Embedding)"
	case CatCaptcha:
		return "打码(验证码识别)"
	case "billing":
		return "计费与算力"
	case "metric":
		return "效果监测(测评)"
	case "selfmedia":
		return "自媒体发文"
	case CatPublish:
		return "文章发布调度"
	default:
		return cat
	}
}

// CategoryOrder 配置分类在配置页标签页的展示顺序(越小越靠前;未列出的排最后)。
func CategoryOrder(cat string) int {
	switch cat {
	case CatGeneral:
		return 1
	case CatSecurity:
		return 2
	case CatPortalNav:
		return 3
	case CatEmbedder:
		return 4
	case CatCaptcha:
		return 7
	case "billing":
		return 4
	case "metric":
		return 5
	case "selfmedia":
		return 6
	default:
		return 99
	}
}
