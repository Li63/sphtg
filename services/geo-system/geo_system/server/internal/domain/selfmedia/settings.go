package selfmedia

import (
	"strconv"

	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

const (
	settingsCategory            = "selfmedia"
	keyPublishConcurrency       = "publish_concurrency"
	keyPerTenantConcurrency     = "per_tenant_concurrency"
	keySnapshotKeepDays         = "snapshot_keep_days"
	keyRequireProxy             = "require_proxy"
	keyProxyPlatformCap         = "proxy_platform_cap"
	keySafeProbeTargets         = "safe_probe_targets"
	keySafeProbeInterval        = "safe_probe_interval_minutes"
	keySafeProbeState           = "safe_probe_state"
	keyFailureCircuitState      = "platform_failure_circuit_state"
	keyRolloutGateConfig        = "rollout_gate_config"
	keyRolloutGateState         = "rollout_gate_state"
	keyDesktopRolloutGateConfig = "desktop_rollout_gate_config"
	keyDesktopRolloutGateState  = "desktop_rollout_gate_state"
	keyOnlineRolloutOpenAll     = "online_rollout_open_all"
	keyOnlinePageRulesRoutes    = "online_page_rules_routes"
)

// defaultProxyPlatformCap 共享代理「同平台最多挂几个企业账号」上限。
// 1 = 同平台一代理一账号(最稳);调大=更省代理但同平台矩阵号风险随之上升。
const defaultProxyPlatformCap = 1

// 默认并发(可在系统设置里运行时改;loadConcurrency 读不到时回落)。
const (
	defaultPublishConcurrency   = 16 // 全局总并发:整台服务器同时跑的发文数(所有企业共享)
	defaultPerTenantConcurrency = 1  // 单租户并发:单企业同时跑的发文数(公平,防独占)
	defaultSnapshotKeepDays     = 7
)

// Settings 注册到 system_settings 的默认项(app 启动期 RegisterDefaults)。
//
// 两层限流与 metric 同口径:全局 publish_concurrency + 单租户 per_tenant_concurrency。
func Settings() []systemsettings.Spec {
	return []systemsettings.Spec{
		{Category: settingsCategory, Key: keyPublishConcurrency, Label: "自媒体发文全局并发", Type: "int", Default: strconv.Itoa(defaultPublishConcurrency), Description: "整台服务器同时跑的自媒体发文数上限(所有企业共享;浏览器发文较重)"},
		{Category: settingsCategory, Key: keyPerTenantConcurrency, Label: "自媒体发文单企业并发", Type: "int", Default: strconv.Itoa(defaultPerTenantConcurrency), Description: "单个企业同时跑的自媒体发文数上限(防一个企业独占所有 worker)。同账号互斥、文章去重和每日额度另由数据库行锁在领取阶段跨线上/桌面统一保证；建议先验证账号互斥和完成率，再逐级调整"},
		{Category: settingsCategory, Key: keySnapshotKeepDays, Label: "发文截图保留天数", Type: "int", Default: strconv.Itoa(defaultSnapshotKeepDays), Description: "发文过程截图保留多少天后清理(0=永不删)"},
		{Category: settingsCategory, Key: keyRequireProxy, Label: "自媒体发文强制代理 IP", Type: "bool", Default: "false", Description: "普通共享模式是否强制要求代理 IP(true=拿不到代理时登录/发布直接失败;false=允许无代理 fallback)。固定出口企业无论此开关如何都禁止服务器直连"},
		{Category: settingsCategory, Key: keyProxyPlatformCap, Label: "共享代理·同平台账号上限", Type: "int", Default: strconv.Itoa(defaultProxyPlatformCap), Description: "普通共享模式下,一条代理在同一个平台最多挂多少个企业账号(1=最稳;调大更省代理但同平台矩阵号风控风险上升)。企业开了「固定出口 IP」后不受此上限限制"},
		{Category: settingsCategory, Key: keySafeProbeInterval, Label: "发布安全探针间隔(分钟)", Type: "int", Default: "360", Description: "按配置的专用账号和文章定期执行 safe dry-run；只填充、保存和回读，永不点击最终发布"},
		{Category: settingsCategory, Key: keySafeProbeTargets, Label: "发布安全探针目标", Type: "string", Default: "{}", Description: "JSON 对象：平台码映射 tenant_id/account_id/article_id/declare_ai；只允许使用专用测试账号和文章。未配置的平台不会自动探测"},
		{Category: settingsCategory, Key: keySafeProbeState, Label: "发布安全探针状态(系统维护)", Type: "string", Default: "{}", Description: "系统写入的各平台最新 safe dry-run 状态，绑定当时配置的 tenant_id/account_id/article_id；普通登录健康检查或其他账号 dry-run 不能覆盖或解除门禁"},
		{Category: settingsCategory, Key: keyFailureCircuitState, Label: "发布故障熔断状态(系统维护)", Type: "string", Default: "{}", Description: "不可变的平台故障样本与熔断截止时间；重试或删除发布记录不会提前解除熔断"},
		{Category: settingsCategory, Key: keyRolloutGateConfig, Label: "真实发布灰度门禁", Type: "string", Default: "{}", Description: "JSON 对象：平台码映射 phase(disabled/canary/open/manual_open)；canary/open 使用单账号单记录灰度与安全 dry-run，manual_open 需人工验收批准并仅允许线上任务。默认无许可"},
		{Category: settingsCategory, Key: keyRolloutGateState, Label: "真实发布灰度状态(系统维护)", Type: "string", Default: "{}", Description: "系统写入的单记录灰度结果和24小时观察起点；配置损坏、状态缺失或灰度失败均禁止平台扩大真实发布"},
		{Category: settingsCategory, Key: keyDesktopRolloutGateConfig, Label: "桌面真实发布灰度门禁", Type: "string", Default: "{}", Description: "仅桌面任务使用的平台单账号单记录灰度配置；与线上 rollout_gate_config 独立，默认无许可"},
		{Category: settingsCategory, Key: keyDesktopRolloutGateState, Label: "桌面真实发布灰度状态(系统维护)", Type: "string", Default: "{}", Description: "仅桌面任务使用的灰度结果和24小时观察起点；不改变线上 rollout_gate_state"},
		{Category: settingsCategory, Key: keyOnlineRolloutOpenAll, Label: "线上发文全局放行", Type: "bool", Default: "false", Description: "默认关闭。开启后仅线上队列覆盖全部企业、平台及现有任务的灰度放行；桌面门禁和账号互斥、去重、熔断、图片、额度、安全探针失败拦截、最终提交检查点仍生效。关闭后尚未最终提交的全局放行任务停止"},
		{Category: settingsCategory, Key: keyOnlinePageRulesRoutes, Label: "线上发文页面规则路由", Type: "string", Default: "{}", Description: "仅新认领任务使用；JSON 平台码到已审阅版本及账号 ID 白名单或 all_accounts 的映射。空对象保持既有线上流程，不改变发布门禁"},
	}
}

// DesktopPublishEnabled controls creation of new desktop records. It does not
// bypass the independent per-record real-publishing rollout gate at claim.
func (s *Service) DesktopPublishEnabled(_ int64, platformCode string) bool {
	state, err := s.DesktopAcceptance(platformCode)
	return err == nil && state.Status == DesktopAcceptanceAccepted
}

// orDefault systemsettings.Int 返回 0(未配/非法)时回退默认值。
func orDefault(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}
