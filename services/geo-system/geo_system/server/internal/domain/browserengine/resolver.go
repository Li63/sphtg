package browserengine

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

// 引擎取值。
const (
	EngineGo     = "go"
	EnginePython = "python"
)

// Action 区分两条动作链路,各自有独立的 default/覆盖 key 组。
type Action int

const (
	// ActionMetric AI 测评询问。
	ActionMetric Action = iota
	// ActionSelfmedia 自媒体发文。
	ActionSelfmedia
)

// HealthChecker 由 pybrowser.Client / Supervisor 实现(Healthy()),做熔断。
type HealthChecker interface{ Healthy() bool }

type settingsReader interface {
	String(category, key string) string
	Bool(category, key string) bool
}

// Resolver 解析「某动作×某租户×某平台」该用 go 还是 python。
// 读 systemsettings(热刷新);python 子进程不健康时强制回落 go(熔断)。
type Resolver struct {
	settings settingsReader
	py       HealthChecker
}

// NewResolver 构造。py 传 *pybrowser.Client 或 *pybrowser.Supervisor(任一实现 Healthy())。
func NewResolver(s *systemsettings.Service, py HealthChecker) *Resolver {
	return &Resolver{settings: s, py: py}
}

func (r *Resolver) keys(a Action) (def, plat, tenant, tenantPlat string) {
	if a == ActionMetric {
		return KeyMetricDefault, KeyMetricPlatform, KeyMetricTenant, KeyMetricTenantPlatform
	}
	return KeySelfmediaDefault, KeySelfmediaPlatform, KeySelfmediaTenant, KeySelfmediaTenantPlatform
}

// UsePython 返回是否走 Python。优先级(高→低):
//  1. 企业×平台覆盖  2. 企业覆盖  3. 平台覆盖  4. 动作默认  5. "go"
//
// 任一层解析出 python 后,再过熔断:子进程不健康 → 一律回落 go
// (绝不让任务因 python 挂掉而失败)。
func (r *Resolver) WantsPython(a Action, tenantID int64, code string) bool {
	if r == nil || r.settings == nil {
		return false
	}
	defK, platK, tenK, tpK := r.keys(a)

	chosen := EngineGo
	if v := strings.TrimSpace(r.settings.String(Category, defK)); v != "" {
		chosen = v
	}
	if v := lookupMap(r.settings.String(Category, platK), code); v != "" {
		chosen = v
	}
	if v := lookupMap(r.settings.String(Category, tenK), strconv.FormatInt(tenantID, 10)); v != "" {
		chosen = v
	}
	if v := lookupMap(r.settings.String(Category, tpK), strconv.FormatInt(tenantID, 10)+":"+code); v != "" {
		chosen = v
	}
	if !strings.EqualFold(strings.TrimSpace(chosen), EnginePython) {
		return false
	}
	return true
}

// UsePython keeps the historical health-gated decision used by login,
// self-media and optional shadow traffic. Metric primary execution uses
// WantsPython instead: a transient /healthz miss must fail closed in the
// selected Python transport, never silently replay the query through Go.
func (r *Resolver) UsePython(a Action, tenantID int64, code string) bool {
	if !r.WantsPython(a, tenantID, code) {
		return false
	}
	// 熔断:python 选中但子进程不健康 → 回落 go。
	if r.py == nil || !r.py.Healthy() {
		return false
	}
	return true
}

// PythonHealthy 报告 Python 子进程当前是否可用(供「无 Go 回落」的 python-only 平台决策:
// 健康则强制走 python,不健康则让调用方返回可重试错误,绝不回落到必然 ErrUnsupported 的 go)。
func (r *Resolver) PythonHealthy() bool {
	return r != nil && r.py != nil && r.py.Healthy()
}

func lookupMap(raw, key string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" {
		return ""
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return "" // 配置坏 → 当未配置,安全回落
	}
	return strings.TrimSpace(m[key])
}

// ShadowEnabled 影子双跑开关(只在 metric 用)。
func (r *Resolver) ShadowEnabled() bool {
	return r != nil && r.settings != nil && r.settings.Bool(Category, KeyMetricShadow)
}
