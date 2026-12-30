package migration

import (
	"bytes"
	"testing"
	"time"
)

// TestRowCodecRoundTrip 验证 gob 行编解码对迁移会遇到的全部值类型保真,
// 尤其是【map 内 nil 值】(NULL 列)—— 这是跨库迁移的高频值,必须能往返。
func TestRowCodecRoundTrip(t *testing.T) {
	now := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)
	in := []map[string]any{
		{
			"id":         int64(42),
			"name":       []byte("元序界"),          // 文本列(driver 给 []byte)
			"ratio":      float64(1.5),           // 浮点
			"created_at": now,                    // DATETIME(parseTime)
			"note":       "plain string",         // 偶发 string
			"flag":       true,                   // tinyint
			"deleted_at": nil,                    // NULL 列(关键)
			"cipher":     []byte("decrypted-pt"), // 解密后的密文明文
		},
		{
			"id":         int64(43),
			"name":       nil, // 又一个 NULL
			"created_at": nil,
		},
	}
	enc, err := encodeRows(in)
	if err != nil {
		t.Fatalf("encodeRows: %v", err)
	}
	out, err := decodeRows(enc)
	if err != nil {
		t.Fatalf("decodeRows: %v", err)
	}
	if len(out) != len(in) {
		t.Fatalf("row count: want %d got %d", len(in), len(out))
	}
	// nil 值必须保真(NULL 不能丢)
	if v, ok := out[0]["deleted_at"]; !ok || v != nil {
		t.Errorf("row0 deleted_at: want nil(present), got %#v ok=%v", v, ok)
	}
	if v, ok := out[1]["name"]; !ok || v != nil {
		t.Errorf("row1 name: want nil(present), got %#v ok=%v", v, ok)
	}
	if got, _ := out[0]["id"].(int64); got != 42 {
		t.Errorf("row0 id: want 42 got %v", out[0]["id"])
	}
	if got, _ := out[0]["name"].([]byte); !bytes.Equal(got, []byte("元序界")) {
		t.Errorf("row0 name: want 元序界 got %v", out[0]["name"])
	}
	if got, _ := out[0]["created_at"].(time.Time); !got.Equal(now) {
		t.Errorf("row0 created_at: want %v got %v", now, out[0]["created_at"])
	}
	if got, _ := out[0]["cipher"].([]byte); string(got) != "decrypted-pt" {
		t.Errorf("row0 cipher: want decrypted-pt got %v", out[0]["cipher"])
	}
}

// TestRemapID 验证外键重映射:0/未命中→0,命中→新 id。
func TestRemapID(t *testing.T) {
	idmap := map[string]map[int64]int64{
		"users": {10: 100, 11: 101},
	}
	cases := []struct {
		val  any
		want int64
	}{
		{int64(10), 100},    // 命中
		{int64(11), 101},    // 命中
		{int64(99), 0},      // 未命中(指向未迁/超管)→0
		{int64(0), 0},       // 本就 0
		{nil, 0},            // NULL→0
		{[]byte("10"), 100}, // 文本型 id 也能命中
	}
	for _, c := range cases {
		got := remapID(idmap, "users", c.val)
		if g, _ := toInt64(got); g != c.want {
			t.Errorf("remapID(%#v): want %d got %#v", c.val, c.want, got)
		}
	}
	// 引用一张 idmap 里不存在的表 → 0
	if g, _ := toInt64(remapID(idmap, "ghost", int64(10))); g != 0 {
		t.Errorf("remapID ghost table: want 0")
	}
}
