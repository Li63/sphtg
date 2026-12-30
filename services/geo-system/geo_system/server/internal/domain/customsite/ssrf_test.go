package customsite

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestValidateOutboundURL SSRF 静态校验:内网/环回/协议/字面量 IP 全部拒,公网域名放行。
func TestValidateOutboundURL(t *testing.T) {
	bad := []string{
		"ftp://example.com/x",                   // 非 http(s)
		"https://user:pass@example.com/hook",    // userinfo
		"https://example.com/hook?token=secret", // query
		"https://example.com/hook#fragment",     // fragment
		"http://localhost/hook",                 // localhost
		"http://127.0.0.1:8200/hook",            // loopback
		"http://10.1.2.3/hook",                  // RFC1918
		"http://172.16.0.9/hook",                // RFC1918
		"http://192.168.1.1/hook",               // RFC1918
		"http://169.254.169.254/meta",           // 云元数据
		"http://100.64.0.1/hook",                // CGNAT
		"http://[::1]/hook",                     // IPv6 loopback
		"http://[fe80::1]/hook",                 // IPv6 link-local
		"http://0.0.0.0/hook",                   // unspecified
		"://bad",                                // 畸形
		"http:///path-without-host",             // 无 host
	}
	for _, u := range bad {
		if err := ValidateOutboundURL(u); err == nil {
			t.Errorf("ValidateOutboundURL(%q) 应拒绝,却放行", u)
		}
	}
	good := []string{
		"https://blog.example.com",
		"http://example.com/webhook/receive",
		"https://8.8.8.8/hook", // 公网字面量 IP 允许
	}
	for _, u := range good {
		if err := ValidateOutboundURL(u); err != nil {
			t.Errorf("ValidateOutboundURL(%q) 应放行,却拒绝: %v", u, err)
		}
	}
}

// TestSafeDialContextBlocksLoopback 拨号层防线:即便静态校验被绕过(域名解析到环回),连接也被拒。
func TestSafeDialContextBlocksLoopback(t *testing.T) {
	// localhost 解析结果全是环回地址 → safeDialContext 必须拒连。
	_, err := safeDialContext(context.Background(), "tcp", "localhost:80")
	if err == nil {
		t.Fatal("safeDialContext 对 localhost 应拒连")
	}
}

// TestWebhookSignature 客户端按协议(§4)验签:hex(HMAC-SHA256(secret, ts+"."+body))。
func TestWebhookSignature(t *testing.T) {
	const secret = "test-secret"
	var gotTS, gotSig string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTS = r.Header.Get("X-Geo-Timestamp")
		gotSig = r.Header.Get("X-Geo-Signature")
		gotBody, _ = io.ReadAll(r.Body)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": "https://x/1", "id": "1"})
	}))
	defer srv.Close()

	// httptest 监听 127.0.0.1,会被 SSRF 防线拒 —— 测试里换普通 client 只验签名协议本身。
	wh := &webhookClient{url: srv.URL, secret: secret, headers: map[string]string{"X-Custom": "v"}, http: srv.Client()}
	resp, err := wh.Publish(context.Background(), whArticle{Title: "t", ContentHTML: "<p>x</p>", PublishStatus: "draft", SourceID: "test-1", Cover: whCover{Mode: "none"}})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if !resp.OK || resp.URL != "https://x/1" {
		t.Fatalf("响应解析异常: %+v", resp)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(gotTS))
	mac.Write([]byte("."))
	mac.Write(gotBody)
	want := hex.EncodeToString(mac.Sum(nil))
	if gotSig != want {
		t.Fatalf("签名不符: got %s want %s", gotSig, want)
	}
	if !strings.Contains(string(gotBody), `"article.publish"`) {
		t.Fatalf("载荷缺 type: %s", string(gotBody))
	}
}

// TestWebhookRejectedIsPermanent 客户端明确 ok=false → 永久失败(不重试);5xx → 可重试。
func TestWebhookRejectedIsPermanent(t *testing.T) {
	reject := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"ok":false,"msg":"bad sign"}`))
	}))
	defer reject.Close()
	wh := &webhookClient{url: reject.URL, secret: "s", http: reject.Client()}
	if _, err := wh.Ping(context.Background()); err == nil || !isPermanent(err) {
		t.Fatalf("403 应为永久失败,got %v", err)
	}

	flaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer flaky.Close()
	wh2 := &webhookClient{url: flaky.URL, secret: "s", http: flaky.Client()}
	if _, err := wh2.Ping(context.Background()); err == nil || isPermanent(err) {
		t.Fatalf("502 应为可重试失败,got %v", err)
	}
}

// TestStripInlinePlaceholders 配图等待超时兜底:html/markdown 两种 inline:// 占位符都剥净,正常图不动。
func TestStripInlinePlaceholders(t *testing.T) {
	in := `<p>a</p><img src="inline://1" alt="x"><p>b</p>![desc](inline://2)<img src="/uploads/t1/x.jpg">`
	out := stripInlinePlaceholders(in)
	if strings.Contains(out, "inline://") {
		t.Fatalf("占位符未剥净: %s", out)
	}
	if !strings.Contains(out, `/uploads/t1/x.jpg`) {
		t.Fatalf("正常图被误删: %s", out)
	}
}

// TestRetryBackoffSchedule 退避表与上限:跑满 1min→10min→1h 三次重试后,第 4 次仍败才终态。
// maxAttempts 必须 = len(retryBackoff)+1,否则最后一段退避取不到(旧值 3 让 1h 成死代码)。
func TestRetryBackoffSchedule(t *testing.T) {
	if len(retryBackoff) != 3 {
		t.Fatalf("退避表应为 3 段,got %v", retryBackoff)
	}
	if maxAttempts != len(retryBackoff)+1 {
		t.Fatalf("maxAttempts 应 = 退避段数+1(=%d),否则末段退避永不生效,got %d", len(retryBackoff)+1, maxAttempts)
	}
	if retryBackoff[0] != time.Minute || retryBackoff[1] != 10*time.Minute || retryBackoff[2] != time.Hour {
		t.Fatalf("退避间隔应为 1min/10min/1h,got %v", retryBackoff)
	}
}
