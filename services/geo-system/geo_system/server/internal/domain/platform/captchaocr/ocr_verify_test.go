//go:build cgo

package captchaocr

import (
	"os"
	"path/filepath"
	"testing"
)

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// TestOCRVerify 去风险关口:核验 Go-ONNX OCR 输出与 Python ddddocr 完全一致。
// 默认指向本机 Anaconda 的 ddddocr common.onnx + onnxruntime.dll;样本=探针存下的真实验证码图。
//
//	CGO_ENABLED=1 CC="zig cc" CXX="zig c++" go test -C E:\yxj_geo\geo_system\server \
//	  -run TestOCRVerify ./internal/domain/platform/captchaocr/ -v
func TestOCRVerify(t *testing.T) {
	// 模型已 go:embed(common_old.onnx);只需 onnxruntime 共享库路径(默认指向本机 Anaconda 的)。
	lib := envOr("ONNXRUNTIME_LIB", `E:\Program Files\anaconda3\Lib\site-packages\onnxruntime\capi\onnxruntime.dll`)
	if _, err := os.Stat(lib); err != nil {
		t.Skipf("无 onnxruntime 库(%s):%v", lib, err)
	}
	eng, err := New(lib)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer eng.Close()

	// Python ddddocr 在这些图上的基准答案(由 _tmp_ddddocr_dump.py 记录)。
	cases := []struct{ file, want string }{
		{"bili_cap_try1.png", "su4mt"},
		{"bili_captcha_img.png", "b4qyn"},
	}
	ran := 0
	for _, c := range cases {
		path := filepath.Join(os.TempDir(), c.file)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Logf("跳过(无样本 %s):%v", c.file, err)
			continue
		}
		got, err := eng.Recognize(b)
		if err != nil {
			t.Fatalf("Recognize %s: %v", c.file, err)
		}
		ran++
		if got != c.want {
			t.Errorf("❌ %s: Go=%q  Python=%q  不一致", c.file, got, c.want)
		} else {
			t.Logf("✅ %s: Go=%q == Python(%q) 一致", c.file, got, c.want)
		}
	}
	if ran == 0 {
		t.Skip("无可用样本图(先跑 BILIBILI_PROBE_CAPTCHA/SOLVE 生成验证码图到 TEMP)")
	}
}
