package meiti

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
)

// 真实测试 app_key(媒体采购网测试环境),恰为 32 字节,用于 AES-256。
const testAppKey = "004f1e1051c4985c9412dd5cb31d7481"

func TestPHPSerializeStringMap(t *testing.T) {
	got := phpSerializeStringMap(map[string]string{"a": "1", "b": "测试"})
	// 键按字典序;中文按 UTF-8 字节计长(测试=6 字节)。
	want := `a:2:{s:1:"a";s:1:"1";s:1:"b";s:6:"测试";}`
	if got != want {
		t.Fatalf("serialize mismatch\n got=%s\nwant=%s", got, want)
	}
}

func TestPHPUnserializeFlat(t *testing.T) {
	in := `a:2:{s:8:"model_id";s:1:"1";s:8:"order_id";s:7:"3000343";}`
	v, _, err := phpUnserialize(in, 0)
	if err != nil {
		t.Fatalf("unserialize err: %v", err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("want map, got %T", v)
	}
	if m["model_id"] != "1" || m["order_id"] != "3000343" {
		t.Fatalf("unexpected map: %#v", m)
	}
}

func TestPHPUnserializeNestedAndTypes(t *testing.T) {
	// 含中文字符串、整数、嵌套数组、布尔。注意:PHP 嵌套数组值以 '}' 结束,后面没有 ';'。
	in := `a:4:{s:4:"name";s:6:"测试";s:2:"id";i:24065;s:4:"meta";a:1:{s:1:"k";s:1:"v";}s:2:"ok";b:1;}`
	v, _, err := phpUnserialize(in, 0)
	if err != nil {
		t.Fatalf("unserialize err: %v", err)
	}
	m := v.(map[string]any)
	if m["name"] != "测试" {
		t.Fatalf("name=%v", m["name"])
	}
	if m["id"].(int64) != 24065 {
		t.Fatalf("id=%v", m["id"])
	}
	if m["ok"].(bool) != true {
		t.Fatalf("ok=%v", m["ok"])
	}
	meta := m["meta"].(map[string]any)
	if meta["k"] != "v" {
		t.Fatalf("meta=%v", meta)
	}
}

func TestAESCBCRoundTrip(t *testing.T) {
	key := normalizeAESKey(testAppKey)
	iv := make([]byte, 16)
	plain := []byte("hello 媒体采购网 — 中文内容 with padding test 0123456789")
	ct, err := aesCBCEncrypt(plain, key, iv)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if len(ct)%16 != 0 {
		t.Fatalf("ciphertext not block-aligned: %d", len(ct))
	}
	got, err := aesCBCDecrypt(ct, key, iv)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if string(got) != string(plain) {
		t.Fatalf("round trip mismatch: %q", got)
	}
}

// TestEncryptDecryptRoundTrip 模拟"出站加密 → 上游(同 app_key)解密"的完整链路:
// encryptRequest 产出的 response 用同一 app_key 解回,应还原出原始字段。
func TestEncryptDecryptRoundTrip(t *testing.T) {
	data := map[string]string{
		"model_id":          "1",
		"resource_id":       "12786",
		"customer_order_id": "1001",
		"prop":              `{"biaoti":"测试标题","neirong":"<p>正文 content</p>"}`,
	}
	payload, err := encryptRequest(testAppKey, data)
	if err != nil {
		t.Fatalf("encryptRequest: %v", err)
	}
	if payload.Sign != md5Hex(payload.Response) {
		t.Fatalf("sign mismatch")
	}
	got, err := decryptCallback(testAppKey, payload.Response, payload.Sign)
	if err != nil {
		t.Fatalf("decryptCallback: %v", err)
	}
	for k, want := range data {
		if got[k] != want {
			t.Fatalf("field %s mismatch: got=%v want=%v", k, got[k], want)
		}
	}
}

func TestLegacyReceivePreservesTableHTML(t *testing.T) {
	tableHTML := `<table><thead><tr><th>列</th></tr></thead><tbody><tr><td>值</td></tr></tbody></table>`
	client := NewClient("https://media.example.com", testAppKey)
	client.http = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != pathReceive {
			t.Fatalf("path=%q", req.URL.Path)
		}
		raw, _ := io.ReadAll(req.Body)
		form, _ := url.ParseQuery(string(raw))
		decoded, err := decryptCallback(testAppKey, form.Get("response"), form.Get("sign"))
		if err != nil {
			t.Fatalf("decrypt request: %v", err)
		}
		var prop map[string]string
		if err := json.Unmarshal([]byte(decoded["prop"].(string)), &prop); err != nil {
			t.Fatalf("decode prop: %v", err)
		}
		if prop["neirong"] != tableHTML {
			t.Fatalf("table HTML changed in legacy payload: %q", prop["neirong"])
		}
		return jsonResponse(`{"data":[{"resource_order_id":"order-table-1"}]}`), nil
	})}

	result, err := client.Receive(context.Background(), ReceiveInput{
		ModelID: 1, ResourceID: 2, CustomerOrderID: 3,
		Prop: map[string]string{"biaoti": "表格文章", "neirong": tableHTML},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ResourceOrderID != "order-table-1" {
		t.Fatalf("order id=%q", result.ResourceOrderID)
	}
}

func TestDecryptCallbackBadSign(t *testing.T) {
	payload, _ := encryptRequest(testAppKey, map[string]string{"a": "b"})
	if _, err := decryptCallback(testAppKey, payload.Response, "deadbeef"); err == nil {
		t.Fatalf("want sign error, got nil")
	}
	// 空 sign 必须被拒绝(不留免验签后门)。
	if _, err := decryptCallback(testAppKey, payload.Response, ""); err == nil {
		t.Fatalf("want error on empty sign, got nil")
	}
}

func TestPKCS7Unpad(t *testing.T) {
	if _, err := pkcs7Unpad([]byte{1, 2, 3}, 16); err == nil {
		t.Fatalf("want error on non-aligned input")
	}
	full := append([]byte("0123456789ab"), 4, 4, 4, 4)
	out, err := pkcs7Unpad(full, 16)
	if err != nil || string(out) != "0123456789ab" {
		t.Fatalf("unpad failed: out=%q err=%v", out, err)
	}
}
