// Package browserengine 决定「某动作(测评/自媒体)× 某租户 × 某平台」该用哪个浏览器执行器:
//
//	python geo-pybrowser 子进程(默认;产品方向全转 Python)
//	go     内置 go-rod(回落/稳态,行为与改造前逐字节一致;python 子进程不健康时自动熔断回落到它)
//
// flag 全部落 systemsettings(新 category browser_engine),享 5s 热刷新、免 golang-migrate 迁移
// (per-租户/平台覆盖用 JSON map 承载,不新增 organizations 列)。
// ⭐默认引擎 = python(产品方向:全转 Python geo-pybrowser);go 仅作 python 子进程不健康时的自动熔断回落。
// (RegisterDefaults 只对缺失行写默认,既有 DB 的值不被覆盖;改这里只影响全新部署/全新库。)
package browserengine

import "github.com/yuanxujie/geo-system/internal/domain/systemsettings"

// Category systemsettings 分类名。
const Category = "browser_engine"

const (
	// 动作默认引擎:go|python
	KeyMetricDefault    = "metric_default"
	KeySelfmediaDefault = "selfmedia_default"
	// 平台级覆盖:JSON map {platform_code: "go"|"python"},空={}
	KeyMetricPlatform    = "metric_platform_overrides"
	KeySelfmediaPlatform = "selfmedia_platform_overrides"
	// 租户级覆盖:JSON map {"<tenantID>": "go"|"python"},空={}
	KeyMetricTenant    = "metric_tenant_overrides"
	KeySelfmediaTenant = "selfmedia_tenant_overrides"
	// 租户×平台覆盖:JSON map {"<tenantID>:<code>": "go"|"python"},粒度最细、优先级最高
	KeyMetricTenantPlatform    = "metric_tenant_platform_overrides"
	KeySelfmediaTenantPlatform = "selfmedia_tenant_platform_overrides"
	// 影子双跑开关(仅 metric;开后主路径成功落库后再用相反引擎跑一次、只 log 差异)
	KeyMetricShadow = "metric_shadow"
)

// Settings 注册默认值(默认 python;app 启动期 RegisterDefaults，只对缺失行写入)。
func Settings() []systemsettings.Spec {
	return []systemsettings.Spec{
		{Category: Category, Key: KeyMetricDefault, Label: "测评浏览器引擎(默认)", Type: "string", Default: "python",
			Description: "AI 测评询问用哪个浏览器执行器:python=geo-pybrowser(默认),go=内置 rod。任务选定 python 后固定执行器,不可达时安全失败且不回落重发"},
		{Category: Category, Key: KeySelfmediaDefault, Label: "自媒体浏览器引擎(默认)", Type: "string", Default: "python",
			Description: "自媒体发文用哪个浏览器执行器:python=geo-pybrowser(默认)或 go(回落)。python 子进程不健康时自动回落 go"},
		{Category: Category, Key: KeyMetricPlatform, Label: "测评·平台级引擎覆盖", Type: "string", Default: "{}",
			Description: `JSON,按平台 code 覆盖,如 {"doubao":"python"};留空 {} 用默认`},
		{Category: Category, Key: KeySelfmediaPlatform, Label: "自媒体·平台级引擎覆盖", Type: "string", Default: "{}",
			Description: `JSON {code:"python"};留空 {} 用默认`},
		{Category: Category, Key: KeyMetricTenant, Label: "测评·企业级引擎覆盖", Type: "string", Default: "{}",
			Description: `JSON,按企业 ID 覆盖(灰度白名单),如 {"1024":"python"}`},
		{Category: Category, Key: KeySelfmediaTenant, Label: "自媒体·企业级引擎覆盖", Type: "string", Default: "{}",
			Description: `JSON {tenantID:"python"};留空 {} 用默认`},
		{Category: Category, Key: KeyMetricTenantPlatform, Label: "测评·企业×平台引擎覆盖", Type: "string", Default: "{}",
			Description: `JSON,键 "<企业ID>:<平台code>",如 {"1024:doubao":"python"};粒度最细,优先级最高`},
		{Category: Category, Key: KeySelfmediaTenantPlatform, Label: "自媒体·企业×平台引擎覆盖", Type: "string", Default: "{}",
			Description: `JSON {"<tid>:<code>":"python"};留空 {} 用默认`},
		{Category: Category, Key: KeyMetricShadow, Label: "测评·影子双跑(仅日志)", Type: "bool", Default: "false",
			Description: "开启后:测评主路径成功落库后,若 python 子进程健康,异步用相反引擎再跑一次、只在日志里比对差异(不计费、不落库)"},
	}
}
