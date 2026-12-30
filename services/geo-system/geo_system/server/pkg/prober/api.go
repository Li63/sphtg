// Package prober 是 internal/domain/metric/prober 的 thin re-export 层。
//
// **存在意义**:Go 的 internal/ 包跨 module 不可见,而 geo_probe 调试沙箱
// 是独立 module (E:\yxj_geo\geo_probe\),需要复用生产用的二维码抓取 + 登录态
// 求值 + stealth 注入等逻辑。本包用 type alias + 函数转发,让沙箱能直接调用
// 跟生产 worker **完全同一份实现**,不会出现"沙箱里 work 但生产不 work"的偏差。
//
// 任何新方法只在 internal 实现一次,这里加一行转发即可。
package prober

import (
	"context"

	"github.com/go-rod/rod"
	"go.uber.org/zap"

	intp "github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	intr "github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// ── 类型别名(供沙箱用) ─────────────────────────────────────────────────

type (
	Rule             = intr.Rule
	PrepareStep      = intr.PrepareStep
	LoginCheckConfig = intr.LoginCheckConfig
	LoginCheckRule   = intr.LoginCheckRule
	QRCaptureConfig  = intr.QRCaptureConfig
	CookieBundle     = platform.CookieBundle
)

// ── 函数转发 ──────────────────────────────────────────────────────────

// UnmarshalPrepareSteps 解析 PrepareSteps JSON;空返回 nil。
func UnmarshalPrepareSteps(raw []byte) ([]PrepareStep, error) {
	return intr.UnmarshalPrepareSteps(raw)
}

// UnmarshalLoginCheck 解析 LoginCheckConfig JSON,失败返回零值。
func UnmarshalLoginCheck(raw []byte) LoginCheckConfig {
	return intr.UnmarshalLoginCheck(raw)
}

// UnmarshalQRCapture 解析 QRCaptureConfig JSON,空/失败返回默认值。
func UnmarshalQRCapture(raw []byte) QRCaptureConfig {
	return intr.UnmarshalQRCapture(raw)
}

// UnmarshalStringArray 通用:把 JSON 数组解为 []string。
func UnmarshalStringArray(raw []byte) []string {
	return intr.UnmarshalStringArray(raw)
}

// InjectStealth 在 page 上注入反检测脚本(visibilityState=visible / plugins
// 非空 / chrome.runtime / WebGL vendor 等),跟生产 worker 完全一致。
func InjectStealth(page *rod.Page) error {
	return intp.InjectStealth(page)
}

// RunPrepareStep 跑一条 PrepareStep(click_by_text / click / wait_ms / eval)。
func RunPrepareStep(ctx context.Context, page *rod.Page, step PrepareStep) error {
	return intp.RunPrepareStep(ctx, page, step)
}

// EvalLoginCheck 求值登录态 DSL,跟生产 worker 完全同一份实现。
func EvalLoginCheck(page *rod.Page, cfg LoginCheckConfig) bool {
	return intp.EvalLoginCheck(page, cfg)
}

// CaptureQR 按 QRCaptureConfig 抓二维码。返回 data: URL 或纯 base64。
func CaptureQR(page *rod.Page, selectors []string, cfg QRCaptureConfig) string {
	return intp.CaptureQR(page, selectors, cfg)
}

// DescribeLoginCheck 把每条 rule 命中情况字符串化(沙箱实时打印)。
func DescribeLoginCheck(page *rod.Page, r *Rule, cfg LoginCheckConfig, jsExpr string, sels []string) []string {
	return intp.DescribeLoginCheck(page, r, cfg, jsExpr, sels)
}

// CurrentURL 用 CDP RuntimeEvaluate 读 location.href,SPA pushState 后实时准确。
func CurrentURL(page *rod.Page) string {
	return intp.CurrentURL(page)
}

// CollectCookies 收集当前 page 全量 cookies,沙箱"登录成功后导出 cookie"用。
func CollectCookies(page *rod.Page) (CookieBundle, error) {
	return intp.CollectCookies(page)
}

// SetLoginDebugLogger 注入诊断 logger;沙箱可传一个 zap.Logger 把内部日志
// 跟主流程一起打,方便排查"为什么沙箱里 some rule 命中不准"。
func SetLoginDebugLogger(l *zap.Logger) {
	intp.SetLoginDebugLogger(l)
}
