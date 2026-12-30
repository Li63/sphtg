package browser

import (
	"encoding/json"
	"fmt"
	"testing"
)

// TestFingerprintGoldenExport 导出 deriveFingerprint 的真实输出,作为 Python 端
// geo-pybrowser 指纹移植的 golden 基准(逐账号逐字段比对,防指纹漂移)。
//
// 仅测试用、不进二进制、不改任何运行时行为(纯新增)。用法:
//
//	go test ./internal/infra/browser/ -run TestFingerprintGoldenExport -v
//
// 取 GOLDEN_BEGIN..GOLDEN_END 之间的 JSON 存到
// pybrowser/tests/fingerprint_golden.json,Python test_fingerprint_golden.py 据此断言一致。
func TestFingerprintGoldenExport(t *testing.T) {
	ids := []int64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 42, 100, 123456, 987654321, 1000000007}
	type gold struct {
		AccountID           int64  `json:"account_id"`
		UA                  string `json:"ua"`
		AcceptLanguage      string `json:"accept_language"`
		Platform            string `json:"platform"`
		Timezone            string `json:"timezone"`
		ViewportW           int    `json:"viewport_w"`
		ViewportH           int    `json:"viewport_h"`
		WebGLVendor         string `json:"webgl_vendor"`
		WebGLRenderer       string `json:"webgl_renderer"`
		DeviceMemory        int    `json:"device_memory"`
		HardwareConcurrency int    `json:"hardware_concurrency"`
		ConnectionRTT       int    `json:"connection_rtt"`
		ConnectionDownlink  int    `json:"connection_downlink"`
		Seed                uint32 `json:"seed"`
	}
	out := make([]gold, 0, len(ids))
	for _, id := range ids {
		f := deriveFingerprint(id)
		out = append(out, gold{
			AccountID:           id,
			UA:                  f.UA,
			AcceptLanguage:      f.AcceptLanguage,
			Platform:            f.Platform,
			Timezone:            f.Timezone,
			ViewportW:           f.ViewportW,
			ViewportH:           f.ViewportH,
			WebGLVendor:         f.WebGLVendor,
			WebGLRenderer:       f.WebGLRenderer,
			DeviceMemory:        f.DeviceMemory,
			HardwareConcurrency: f.HardwareConcurrency,
			ConnectionRTT:       f.ConnectionRTT,
			ConnectionDownlink:  f.ConnectionDownlink,
			Seed:                f.deviceFingerprintSeed(),
		})
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden: %v", err)
	}
	fmt.Println("GOLDEN_BEGIN")
	fmt.Println(string(b))
	fmt.Println("GOLDEN_END")
}
