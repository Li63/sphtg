package node

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// TestFedClientLLMStream 校验中心代理 SSE 解析:data 行取 payload、": ping" 心跳跳过、license 头携带。
func TestFedClientLLMStream(t *testing.T) {
	var gotLicense string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotLicense = r.Header.Get(headerNodeLicense)
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		for _, line := range []string{
			`data: {"delta":"你好"}`,
			`: ping`, // 心跳:应被跳过
			`data: {"delta":"世界"}`,
			`data: {"finish":"stop"}`,
			`data: [DONE]`,
		} {
			_, _ = w.Write([]byte(line + "\n\n"))
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	defer srv.Close()

	c := &FedClient{base: srv.URL, license: "lic-123", aiHTTP: &http.Client{}}
	var got []string
	err := c.LLMStream(context.Background(), map[string]any{"messages": []any{}}, func(p string) {
		got = append(got, p)
	})
	if err != nil {
		t.Fatalf("LLMStream err: %v", err)
	}
	if gotLicense != "lic-123" {
		t.Errorf("license 头未携带:got %q", gotLicense)
	}
	want := []string{`{"delta":"你好"}`, `{"delta":"世界"}`, `{"finish":"stop"}`, `[DONE]`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("payloads 不符:\n got=%v\nwant=%v", got, want)
	}
}

// TestFedClientLLMStreamHTTPError 校验中心返回 4xx 时返回错误且不回调。
func TestFedClientLLMStreamHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("forbidden"))
	}))
	defer srv.Close()

	c := &FedClient{base: srv.URL, license: "x", aiHTTP: &http.Client{}}
	called := false
	err := c.LLMStream(context.Background(), map[string]any{}, func(string) { called = true })
	if err == nil {
		t.Error("期望返回错误")
	}
	if called {
		t.Error("4xx 不应回调 payload")
	}
}
