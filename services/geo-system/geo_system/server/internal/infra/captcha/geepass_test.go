package captcha

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestGeepassParse 用 geepass 文档给的真实示例响应体,验证统一封装解析 + 各 Kind 结果归一
// (httptest 本地打桩,不触真实网络/不花额度)。
func TestGeepassParse(t *testing.T) {
	cases := []struct {
		name  string
		kind  string
		resp  string
		check func(*testing.T, *SolveResult)
	}{
		{
			name: "rotate/angle",
			kind: KindRotate,
			resp: `{"code":10000,"msg":"ok","data":{"time":1.2,"mark":"m1","data":{"angle":210.9375}}}`,
			check: func(t *testing.T, r *SolveResult) {
				if r.Angle != 210.9375 {
					t.Fatalf("angle=%v want 210.9375", r.Angle)
				}
				if r.Mark != "m1" || r.Vendor != "geepass" {
					t.Fatalf("mark=%q vendor=%q", r.Mark, r.Vendor)
				}
			},
		},
		{
			name: "click/center-point",
			kind: KindClick,
			resp: `{"code":10000,"msg":"ok","data":{"mark":"m2","data":{"targets":[[243,29],[57,179],[72,67]]}}}`,
			check: func(t *testing.T, r *SolveResult) {
				if len(r.Points) != 3 || r.Points[0] != (Point{243, 29}) || r.Points[2] != (Point{72, 67}) {
					t.Fatalf("points=%v", r.Points)
				}
			},
		},
		{
			name: "click/diagonal→center",
			kind: KindClick,
			resp: `{"code":10000,"msg":"ok","data":{"data":{"targets":[[213,0,273,58]]}}}`,
			check: func(t *testing.T, r *SolveResult) {
				// (213+273)/2=243, (0+58)/2=29
				if len(r.Points) != 1 || r.Points[0] != (Point{243, 29}) {
					t.Fatalf("points=%v want [{243 29}]", r.Points)
				}
			},
		},
		{
			name: "slider/gap-x",
			kind: KindSlider,
			resp: `{"code":10000,"msg":"ok","data":{"data":{"target":[135,42]}}}`,
			check: func(t *testing.T, r *SolveResult) {
				if r.Distance != 135 {
					t.Fatalf("distance=%d want 135", r.Distance)
				}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(c.resp))
			}))
			defer srv.Close()
			v, err := New(Options{Vendor: "geepass", Endpoint: srv.URL, Token: "t"})
			if err != nil {
				t.Fatal(err)
			}
			got, err := v.Solve(context.Background(), SolveRequest{Kind: c.kind, Image: []byte("img")})
			if err != nil {
				t.Fatalf("Solve: %v", err)
			}
			c.check(t, got)
		})
	}
}

// TestGeepassErrorCode 非 10000 → *Error(带 vendor 原始状态码,供上层区分余额不足/识别不出)。
func TestGeepassErrorCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"code":10002,"msg":"insufficient balance","data":{"mark":"mm"}}`))
	}))
	defer srv.Close()
	v, _ := New(Options{Endpoint: srv.URL, Token: "t"})
	_, err := v.Solve(context.Background(), SolveRequest{Kind: KindRotate, Image: []byte("x")})
	var ce *Error
	if !errors.As(err, &ce) || ce.Code != 10002 {
		t.Fatalf("want *Error code=10002, got %v", err)
	}
}

// TestNewEmptyToken token 空 → New 报错(app 层据此保持 Captcha=nil,遇码回落人工)。
func TestNewEmptyToken(t *testing.T) {
	if _, err := New(Options{Vendor: "geepass", Token: "  "}); err == nil {
		t.Fatal("空 token 应返回 error")
	}
	if _, err := New(Options{Vendor: "nope", Token: "t"}); err == nil {
		t.Fatal("未知 vendor 应返回 error")
	}
}
