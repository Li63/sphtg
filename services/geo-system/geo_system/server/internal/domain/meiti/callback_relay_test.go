package meiti

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
)

func TestClassifyCallbackOrderReference(t *testing.T) {
	tests := []struct {
		name string
		ref  any
		want callbackDestination
		ok   bool
	}{
		{name: "geo numeric", ref: "123456", want: callbackDestinationLocal, ok: true},
		{name: "geo integer", ref: int64(42), want: callbackDestinationLocal, ok: true},
		{name: "current MT", ref: "MT260928123456A1B2C3D4E5", want: callbackDestinationRelay, ok: true},
		{name: "legacy O", ref: "O260928123456A1B2C3D4E5", want: callbackDestinationRelay, ok: true},
		{name: "short legacy", ref: "O1", ok: false},
		{name: "unknown prefix", ref: "XX260928123456A1B2C3D4E5", ok: false},
		{name: "zero", ref: "0", ok: false},
		{name: "missing", ref: nil, ok: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := classifyCallbackOrderReference(tc.ref)
			if tc.ok && err != nil {
				t.Fatalf("classifyCallbackOrderReference(%v): %v", tc.ref, err)
			}
			if !tc.ok && err == nil {
				t.Fatalf("classifyCallbackOrderReference(%v) 应拒绝", tc.ref)
			}
			if tc.ok && got != tc.want {
				t.Fatalf("destination=%v, want %v", got, tc.want)
			}
		})
	}
}

func TestCallbackRelayPaths(t *testing.T) {
	want := map[string]string{
		callbackEventResource:      "/api/upstream/media-procurement/callbacks/resources",
		callbackEventOrderProgress: "/api/upstream/media-procurement/callbacks/order-progress",
		callbackEventReceipt:       "/api/upstream/media-procurement/callbacks/receipts",
		callbackEventRefund:        "/api/upstream/media-procurement/callbacks/refund-results",
		callbackEventRewrite:       "/api/upstream/media-procurement/callbacks/rewrite-messages",
		callbackEventRewriteResult: "/api/upstream/media-procurement/callbacks/rewrite-results",
	}
	for event, path := range want {
		if callbackRelayPaths[event] != path {
			t.Fatalf("%s path=%q, want %q", event, callbackRelayPaths[event], path)
		}
	}
}

func TestNormalizeCallbackRelayBaseURL(t *testing.T) {
	got, err := normalizeCallbackRelayBaseURL("https://mt.shanxiqilaike.com/")
	if err != nil || got != "https://mt.shanxiqilaike.com" {
		t.Fatalf("合法 origin 规整失败: got=%q err=%v", got, err)
	}
	for _, raw := range []string{
		"http://mt.shanxiqilaike.com",
		"https://mt.shanxiqilaike.com/callback",
		"https://user:pass@mt.shanxiqilaike.com",
		"https://mt.shanxiqilaike.com?token=x",
		"https://127.0.0.1",
		"https://10.0.0.1",
	} {
		if _, err := normalizeCallbackRelayBaseURL(raw); err == nil {
			t.Errorf("%q 应被拒绝", raw)
		}
	}
}

func TestHTTPCallbackRelayForwardsOriginalFormAndRequiresProtocolSuccess(t *testing.T) {
	var gotPath, gotContentType string
	var gotForm url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotContentType = r.Header.Get("Content-Type")
		_ = r.ParseForm()
		gotForm = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"errorCode":"","message":"","data":{}}`)
	}))
	defer server.Close()

	relay := &httpCallbackRelay{http: server.Client(), log: zap.NewNop()}
	form := url.Values{"response": {"encoded+/="}, "sign": {"abc"}, "app_key": {"secret"}}
	if err := relay.Forward(context.Background(), server.URL, callbackEventReceipt, form); err != nil {
		t.Fatal(err)
	}
	if gotPath != callbackRelayPaths[callbackEventReceipt] {
		t.Fatalf("path=%q", gotPath)
	}
	if !strings.HasPrefix(gotContentType, "application/x-www-form-urlencoded") {
		t.Fatalf("content-type=%q", gotContentType)
	}
	for key, values := range form {
		if gotForm.Get(key) != values[0] {
			t.Fatalf("form[%s]=%q, want %q", key, gotForm.Get(key), values[0])
		}
	}
}

func TestHTTPCallbackRelayRejectsFailures(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
	}{
		{name: "http", status: http.StatusBadGateway, body: `{"errorCode":""}`},
		{name: "business", status: http.StatusOK, body: `{"errorCode":"ERROR00015"}`},
		{name: "nonempty whitespace code", status: http.StatusOK, body: `{"errorCode":" "}`},
		{name: "malformed", status: http.StatusOK, body: `not-json`},
		{name: "missing errorCode", status: http.StatusOK, body: `{}`},
		{name: "redirect", status: http.StatusFound, body: `{"errorCode":""}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.status == http.StatusFound {
					w.Header().Set("Location", "/redirected")
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			client := server.Client()
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			relay := &httpCallbackRelay{http: client, log: zap.NewNop()}
			if err := relay.Forward(context.Background(), server.URL, callbackEventReceipt, url.Values{}); err == nil {
				t.Fatal("失败响应不应被视为成功")
			}
		})
	}
}

func TestHTTPCallbackRelayHonorsTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		_, _ = io.WriteString(w, `{"errorCode":""}`)
	}))
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Millisecond
	relay := &httpCallbackRelay{http: client, log: zap.NewNop()}
	if err := relay.Forward(context.Background(), server.URL, callbackEventReceipt, url.Values{}); err == nil {
		t.Fatal("超时不应被视为成功")
	}
}
