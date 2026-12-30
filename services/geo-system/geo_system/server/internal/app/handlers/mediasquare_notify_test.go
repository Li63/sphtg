package handlers

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/meiti"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func init() { gin.SetMode(gin.TestMode) }

// TestNotifyValues_AllEncodings 回放回调的三种提交编码,确认 handler 都能取出 response/sign/app_key。
//
// multipart/form-data 是供应商实际用的提交方式(curl -F / PHP 数组 CURLOPT_POSTFIELDS),
// 曾因 handler 用 c.Request.ParseForm()(只解析 urlencoded、不解析 multipart)把三字段读成空,
// 导致 app_key 不匹配、回调恒返回 processing failed。本测试锁死该回归。
func TestNotifyValues_AllEncodings(t *testing.T) {
	const wantResp = "RESP-abc/123+def==" // 故意含 / + = 等 base64 字符
	const wantSign = "192c8e458f81646f68519f60c4f8a26a"
	const wantKey = "33f36c499a0ef4be68b41cb1142fd952"
	h := &MediaSquareHandler{}

	check := func(name string, c *gin.Context) {
		vals, err := h.notifyValues(c)
		if err != nil {
			t.Fatalf("[%s] notifyValues 报错: %v", name, err)
		}
		if vals.Get("response") != wantResp || vals.Get("sign") != wantSign || vals.Get("app_key") != wantKey {
			t.Fatalf("[%s] 字段解析不符: %#v", name, vals)
		}
	}

	// ① multipart/form-data(供应商实际用法)
	{
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		_ = w.WriteField("response", wantResp)
		_ = w.WriteField("sign", wantSign)
		_ = w.WriteField("app_key", wantKey)
		_ = w.Close()
		req := httptest.NewRequest("POST", "/notify", &buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = req
		check("multipart", c)
	}

	// ② application/x-www-form-urlencoded
	{
		form := url.Values{"response": {wantResp}, "sign": {wantSign}, "app_key": {wantKey}}
		req := httptest.NewRequest("POST", "/notify", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = req
		check("urlencoded", c)
	}

	// ③ application/json
	{
		body, _ := json.Marshal(map[string]string{"response": wantResp, "sign": wantSign, "app_key": wantKey})
		req := httptest.NewRequest("POST", "/notify", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = req
		check("json", c)
	}
}

func TestNotifyEndpoints_AreProviderScoped(t *testing.T) {
	h := &MediaSquareHandler{SiteURL: "https://geo.example.com/"}
	got := h.notifyEndpoints(42)
	wantBase := "https://geo.example.com/api/v1/public/media-square/providers/42/notify"
	for event, suffix := range map[string]string{
		"event": "/event", "order": "/order",
		"resource": "/resource", "order_progress": "/order-progress", "receipt": "/receipt",
		"refund": "/refund", "rewrite": "/rewrite", "rewrite_result": "/rewrite-result",
	} {
		if got[event] != wantBase+suffix {
			t.Fatalf("%s endpoint=%q, want %q", event, got[event], wantBase+suffix)
		}
	}
}

func TestMediaSquareEventParams(t *testing.T) {
	const sn = "9007199254740993"
	for _, test := range []struct{ contentType, body string }{
		{"application/json; charset=utf-8", `{"event":2,"payload":{"type":1,"sn":9007199254740993}}`},
		{"application/x-www-form-urlencoded", "event=2&payload%5Btype%5D=1&payload%5Bsn%5D=" + sn},
		{"application/x-www-form-urlencoded", "event=2&payload=" + url.QueryEscape(`{"type":1,"sn":"9007199254740993"}`)},
	} {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest("POST", "/notify/event?event=1", strings.NewReader(test.body))
		ctx.Request.Header.Set("Content-Type", test.contentType)
		params, err := eventParams(ctx)
		payload, ok := params["payload"].(map[string]any)
		if err != nil || !ok || fmt.Sprint(payload["sn"]) != sn || fmt.Sprint(payload["type"]) != "1" || fmt.Sprint(params["event"]) != "2" {
			t.Fatalf("%s: params=%+v err=%v", test.body, params, err)
		}
	}
}

func TestMediaSquareSignedEventAck(t *testing.T) {
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.New(strings.Repeat("01", 32))
	if err != nil {
		t.Fatal(err)
	}
	key, err := cipher.Encrypt([]byte("demo"))
	if err != nil {
		t.Fatal(err)
	}
	secret, err := cipher.Encrypt([]byte("test-secret"))
	if err != nil {
		t.Fatal(err)
	}
	creds := meiti.NewCredentialsService(db, cipher)
	handler := MediaSquareHandler{Svc: meiti.NewService(db, creds, nil, nil, nil, nil, nil, nil)}
	router := gin.New()
	router.POST("/api/v1/public/media-square/providers/:provider_id/notify/event", handler.NotifyChaojimeijieEvent)
	stamp := time.Now().Unix()
	mac := hmac.New(sha256.New, []byte("test-secret"))
	fmt.Fprintf(mac, "algorithm=sha256appid=demoevent=1payload=id=42type=2timestamp=%d", stamp)
	signature := hex.EncodeToString(mac.Sum(nil))
	body := fmt.Sprintf(`{"event":1,"payload":{"type":2,"id":42},"appid":"demo","algorithm":"sha256","timestamp":%d,"signature":"%s"}`, stamp, signature)
	form := url.Values{"event": {"1"}, "payload[type]": {"2"}, "payload[id]": {"42"}, "appid": {"demo"}, "algorithm": {"sha256"}, "timestamp": {fmt.Sprint(stamp)}, "signature": {signature}}
	for _, test := range []struct{ contentType, body, want string }{
		{"application/json", body, `{"code":200,"message":"ok"}`},
		{"application/x-www-form-urlencoded", form.Encode(), `{"code":200,"message":"ok"}`},
		{"application/json", strings.Replace(body, `"id":42`, `"id":43`, 1), `{"code":400,"message":"processing failed"}`},
		{"application/json", strings.Replace(body, `"payload":{`, `"payload":{"signature":{"nested":[1]},`, 1), `{"code":400,"message":"processing failed"}`},
	} {
		mock.ExpectQuery("SELECT .* FROM `meiti_providers`").WithArgs(9, 1).WillReturnRows(sqlmock.NewRows([]string{"id", "enabled", "protocol", "app_key_cipher", "app_secret_cipher", "base_url"}).AddRow(9, 0, meiti.ProtocolChaojimeijieV2, key, secret, "https://media.invalid/api"))
		req := httptest.NewRequest("POST", "/api/v1/public/media-square/providers/9/notify/event", strings.NewReader(test.body))
		req.Header.Set("Content-Type", test.contentType)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, req)
		if recorder.Code != 200 || recorder.Body.String() != test.want {
			t.Fatalf("unexpected ack: %d %s", recorder.Code, recorder.Body.String())
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMediaSquareInvalidEventIsOpaque(t *testing.T) {
	handler := &MediaSquareHandler{}
	for _, test := range []struct{ contentType, body string }{
		{"application/json", `{"event":2} {}`},
		{"application/json", `{"event":"` + strings.Repeat("x", 1<<20) + `"}`},
		{"application/x-www-form-urlencoded", "event=1&event=2"},
		{"application/x-www-form-urlencoded", "payload=%7B%7D&payload[id]=1"},
	} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Params = gin.Params{{Key: "provider_id", Value: "9"}}
		ctx.Request = httptest.NewRequest("POST", "/notify/event", strings.NewReader(test.body))
		ctx.Request.Header.Set("Content-Type", test.contentType)
		handler.NotifyChaojimeijieEvent(ctx)
		if recorder.Code != 200 || recorder.Body.String() != `{"code":400,"message":"processing failed"}` {
			t.Fatalf("unexpected ack: %d %s", recorder.Code, recorder.Body.String())
		}
	}
}

func TestMediaSquareCredentialInput(t *testing.T) {
	for _, test := range []struct {
		body, protocol, secret string
		set                    bool
	}{
		{`{}`, "", "", false},
		{`{"protocol":""}`, "", "", true},
		{`{"protocol":"chaojimeijie_v2","app_secret":"demo"}`, "chaojimeijie_v2", "demo", true},
	} {
		var req AdminSaveCredentialsReq
		if err := json.Unmarshal([]byte(test.body), &req); err != nil {
			t.Fatal(err)
		}
		in := req.input()
		if in.ProtocolSet != test.set || in.Protocol != test.protocol || in.AppSecret != test.secret {
			t.Fatalf("incorrect credential mapping: %s", test.body)
		}
	}
}

func TestNotifyWrapKeepsHTTP200AndReportsProcessingFailure(t *testing.T) {
	form := url.Values{"response": {"r"}, "sign": {"s"}, "app_key": {"k"}}
	req := httptest.NewRequest("POST", "/notify", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = req
	c.Params = gin.Params{{Key: "provider_id", Value: "7"}}

	called := false
	h := &MediaSquareHandler{}
	h.notifyWrap(c, func(ctx context.Context, providerID int64, values url.Values) error {
		called = true
		if providerID != 7 || values.Get("response") != "r" {
			t.Fatalf("转发参数错误: provider=%d form=%v", providerID, values)
		}
		return errors.New("relay failed")
	})

	if !called {
		t.Fatal("处理函数未调用")
	}
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), `"errorCode":"ERROR"`) {
		t.Fatalf("响应=%d %s", recorder.Code, recorder.Body.String())
	}
}
