package selfmedia

import (
	"errors"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

// TestMapPlatformErrPreservesDebugBundle:in-band 失败带 debug_bundle 时,mapPlatformErr 必须
// ① 仍满足 errors.Is(平台哨兵)(classifyErr 据此归类);② 用 debugBundleOf 取得到调试包路径。
func TestMapPlatformErrPreservesDebugBundle(t *testing.T) {
	ae := &pybrowser.APIError{
		Code:        pybrowser.CodePlatformDown,
		Message:     "标题框未出现",
		Status:      200,
		DebugBundle: "selfmedia_debug/2026-06-29/120000_bilibili_acc7_x",
	}
	err := mapPlatformErr(ae)

	if !errors.Is(err, platform.ErrPlatformDown) {
		t.Fatalf("errors.Is(ErrPlatformDown) 应为真(否则 classifyErr 归类错):%v", err)
	}
	if code := classifyErr(err); code != "platform_down" {
		t.Fatalf("classifyErr = %q, want platform_down", code)
	}
	if got := debugBundleOf(err); got != ae.DebugBundle {
		t.Fatalf("debugBundleOf = %q, want %q", got, ae.DebugBundle)
	}
}

func TestMapPlatformErrPreservesFormatRepairCodeWithoutMarker(t *testing.T) {
	err := mapPlatformErr(&pybrowser.APIError{
		Code: pybrowser.CodeFormatRepairExhausted, Message: "正文格式修复失败", Status: 200,
	})
	if got := classifyErr(err); got != "format_repair_exhausted" {
		t.Fatalf("classifyErr = %q, want format_repair_exhausted", got)
	}
}

// TestMapPlatformErrNoBundle:无 debug_bundle 时不包装(行为不变,debugBundleOf 返回空)。
func TestMapPlatformErrNoBundle(t *testing.T) {
	ae := &pybrowser.APIError{Code: pybrowser.CodeCaptcha, Message: "验证码", Status: 200}
	err := mapPlatformErr(ae)
	if !errors.Is(err, platform.ErrCaptcha) {
		t.Fatalf("errors.Is(ErrCaptcha) 应为真:%v", err)
	}
	if got := debugBundleOf(err); got != "" {
		t.Fatalf("无调试包时 debugBundleOf 应为空,got %q", got)
	}
}

// TestDebugBundleOfNonPyError:非 pybrowser 链路的错误(如本地校验失败)debugBundleOf 安全返回空。
func TestDebugBundleOfNonPyError(t *testing.T) {
	if got := debugBundleOf(errors.New("普通错误")); got != "" {
		t.Fatalf("debugBundleOf(普通错误) 应为空,got %q", got)
	}
	if got := debugBundleOf(nil); got != "" {
		t.Fatalf("debugBundleOf(nil) 应为空,got %q", got)
	}
}
