package meiti

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func chaoTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		if err := req.ParseForm(); err != nil {
			t.Error(err)
		}
		if req.Form.Get("appid") != "demo" || req.Form.Get("algorithm") != "sha256" || len(req.Form.Get("timestamp")) != 10 {
			t.Error("missing common parameters")
		}
		var segments []string
		for key, values := range req.Form {
			if key != "signature" {
				segments = append(segments, strings.TrimSuffix(key, "[]")+"="+strings.Join(values, ""))
			}
		}
		slices.Sort(segments)
		mac := hmac.New(sha256.New, []byte("test-secret"))
		io.WriteString(mac, strings.Join(segments, ""))
		if req.Form.Get("signature") != hex.EncodeToString(mac.Sum(nil)) {
			t.Errorf("signature mismatch on %s", req.URL.Path)
		}
		handler(writer, req)
	}))
	t.Cleanup(server.Close)
	client := NewClient(server.URL+"/api", "demo")
	client.protocol, client.appSecret = ProtocolChaojimeijieV2, "test-secret"
	return client
}

func TestChaoSignature(t *testing.T) {
	items := []any{map[string]any{"id": 10}, map[string]any{"id": 2}}
	if got := chaoFlatten(items); got != "id=2id=10" {
		t.Fatal(got)
	}
	params := map[string]any{
		"appid": "demo", "algorithm": "sha256", "timestamp": 1797830400, "signature": "ignore",
		"id": []any{10, nil, "2"}, "other": "标题 + &", "absent": nil,
		"payload": map[string]any{"type": 2, "sn": "5000000042", "signature": "ignore"},
	}
	if got := chaoFlatten(params); got != "algorithm=sha256appid=demoid=210other=标题 + &payload=sn=5000000042type=2timestamp=1797830400" {
		t.Fatal(got)
	}
	if got := chaoSignature(params, "test-secret"); got != "707e45f9d2eaaa8c448e999782bf0c6641660a36088451b94fc58f710f9a1078" {
		t.Fatal(got)
	}
}

func TestChaoVerifyEvent(t *testing.T) {
	client := &Client{protocol: ProtocolChaojimeijieV2, appKey: "demo", appSecret: "test-secret"}
	now := time.Unix(1797830400, 0)
	for _, offset := range []int64{-301, -300, 0, 300, 301} {
		params := map[string]any{"appid": "demo", "event": 1, "timestamp": now.Unix() + offset, "algorithm": "sha256", "payload": map[string]any{"type": 1, "id": 8}}
		params["signature"] = chaoSignature(params, client.appSecret)
		if err := client.verifyChaoEvent(params, now); (err == nil) != (offset >= -300 && offset <= 300) {
			t.Fatalf("offset %d: %v", offset, err)
		}
		if offset != 0 {
			continue
		}
		params["payload"].(map[string]any)["id"] = 9
		if client.verifyChaoEvent(params, now) == nil {
			t.Fatal("tampered payload accepted")
		}
		for key, value := range map[string]any{"appid": "other", "algorithm": "sha1", "timestamp": "bad"} {
			old := params[key]
			params[key] = value
			params["signature"] = chaoSignature(params, client.appSecret)
			if client.verifyChaoEvent(params, now) == nil {
				t.Fatalf("invalid %s accepted", key)
			}
			params[key] = old
		}
	}
}

func TestChaoBalanceAndRejection(t *testing.T) {
	for _, tc := range []struct {
		status   int
		body     string
		definite bool
	}{
		{200, `{"code":200,"data":{"balance":"51.92"}}`, false},
		{200, `{"code":403,"message":"private details"}`, true},
		{503, `{"code":403,"message":"private details"}`, false},
		{200, `{"message":"missing code"}`, false},
		{200, `bad JSON`, false},
	} {
		client := chaoTestClient(t, func(writer http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodGet || req.URL.Path != "/api/profile" {
				t.Errorf("unexpected %s %s", req.Method, req.URL.Path)
			}
			writer.WriteHeader(tc.status)
			io.WriteString(writer, tc.body)
		})
		balance, err := client.WalletBalance(context.Background())
		if strings.Contains(tc.body, "balance") {
			if err != nil || balance.Remaining != 51.92 {
				t.Fatalf("balance=%v err=%v", balance, err)
			}
		} else if err == nil || isDefiniteRejection(err) != tc.definite || strings.Contains(err.Error(), "private details") {
			t.Fatalf("%+v: %v", tc, err)
		}
		var apiErr *APIError
		if tc.definite && (!errors.As(err, &apiErr) || apiErr.Code != "403" || apiErr.Message != "private details") {
			t.Fatalf("lost upstream error %v", err)
		}
	}
}

func TestChaoReceive(t *testing.T) {
	for modelID, prefix := range map[int]string{ModelNews: "/api/media", ModelWeMedia: "/api/we-media"} {
		in := ReceiveInput{CustomerOrderID: 5000000042, ModelID: modelID, ResourceID: 88,
			Prop:       map[string]string{"biaoti": "中文 & 100% +", "neirong": "private html"},
			ContentURL: "https://geo.example.com/稿件?a=a%2Bb&b=2", Owner: "A+B", Remark: "甲 乙 & 丙"}
		client := chaoTestClient(t, func(writer http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodPost || req.URL.Path != prefix+"/order" || req.URL.RawQuery != "" {
				t.Errorf("unexpected receive: %s %s", req.Method, req.URL.Path)
			}
			want := url.Values{"sn": {"5000000042"}, "resource_id": {"88"}, "content": {in.ContentURL}, "title": {in.Prop["biaoti"]}, "owner": {in.Owner}, "remark": {in.Remark}}
			if modelID == ModelWeMedia {
				want.Set("publish_form", "2")
				want.Set("publish_type", "1")
				want.Set("account_rule", "3")
			}
			for key := range want {
				if req.PostForm.Get(key) != want.Get(key) {
					t.Errorf("wrong %s: %s", key, req.PostForm.Get(key))
				}
			}
			if len(req.PostForm) != len(want)+4 {
				t.Error("unexpected order fields")
			}
			io.WriteString(writer, `{"code":200,"data":{"partner_sn":"01234567890123456789012345"}}`)
		})
		result, err := client.Receive(context.Background(), in)
		if err != nil || result.ResourceOrderID != "01234567890123456789012345" || result.ResourceOrderNum != result.ResourceOrderID {
			t.Fatalf("receipt=%v err=%v", result, err)
		}
		for _, invalid := range []string{"", "<p>body</p>", "http://localhost/page", "https://192.168.1.1/doc"} {
			bad := in
			bad.ContentURL = invalid
			if _, err := client.Receive(context.Background(), bad); !isDefiniteRejection(err) {
				t.Fatalf("invalid URL: %q, err=%v", invalid, err)
			}
		}
	}
}

func TestChaoStatusAndRefund(t *testing.T) {
	want := []int{0, ExtPending, ExtRejected, ExtArranged, ExtPublished, ExtRejected, ExtRefunding, ExtRejected, ExtArranged, ExtRejected, ExtArranged, ExtPublished, ExtPublished}
	for modelID, prefix := range map[int]string{ModelNews: "/api/media/order", ModelWeMedia: "/api/we-media/order"} {
		for code, status := range want {
			var calls []string
			client := chaoTestClient(t, func(writer http.ResponseWriter, req *http.Request) {
				calls = append(calls, req.Method+" "+req.URL.Path)
				if req.Method == http.MethodGet {
					if req.URL.Query().Get("sn[]") != "5000000042" {
						t.Error("query must use local namespaced sn[]")
					}
					fmt.Fprintf(writer, `{"code":200,"data":[{"sn":"other","status":2},{"sn":"5000000042","status":%d,"url":"https://result.example.com","feedback":{"reason":"原因"}}]}`, code)
					return
				}
				if req.PostForm.Get("sn") != "5000000042" || req.PostForm.Get("reason") != "退稿 & 取消" {
					t.Error("invalid refund parameters")
				}
				io.WriteString(writer, `{"code":200}`)
			})
			result, err := client.GetOrderStatusWithExternal(context.Background(), modelID, 5000000042, "partner")
			detail := ""
			if status == ExtPublished {
				detail = "https://result.example.com"
			} else if status == ExtRejected || code == 8 {
				detail = "原因"
			}
			if code == 0 && err == nil || code != 0 && (err != nil || result.Status != status || result.Detail != detail) {
				t.Fatalf("status %d: %+v, err=%v", code, result, err)
			}
			err = client.ApplyRefund(context.Background(), modelID, 5000000042, "退稿 & 取消")
			expected := []string{"GET " + prefix + "/query", "GET " + prefix + "/query"}
			if action := map[int]string{1: "/cancel", 3: "/apply-refund"}[code]; action != "" {
				expected = append(expected, "POST "+prefix+action)
			}
			if (err == nil) != (len(expected) == 3) || !slices.Equal(calls, expected) {
				t.Fatalf("status %d: calls=%v, err=%v", code, calls, err)
			}
		}
	}
}

func TestChaoRefundRequiresMatchingOrder(t *testing.T) {
	for _, data := range []string{`[]`, `[{"sn":"43","status":1}]`, `null`} {
		client := chaoTestClient(t, func(writer http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodGet || req.URL.Path != "/api/media/order/query" {
				t.Error("unexpected refund request")
			}
			fmt.Fprintf(writer, `{"code":200,"data":%s}`, data)
		})
		if err := client.ApplyRefund(context.Background(), ModelNews, 42, "退稿"); err == nil {
			t.Fatal("accepted mismatched order")
		}
	}
}

func TestChaoResourceMapping(t *testing.T) {
	raw := json.RawMessage(`{"id":71,"name":"媒体","status":2,"price":"29.91","area":100,"channel_type":12,"comprehensive_portal":27,"pc_weight":4,"mobile_weight":6,"publish_speed":49,"link_type":3,"geo_platforms":[{"label":"豆包"},{"label":null},{"label":" "},{"label":"DeepSeek"}],"case_link":"https://example.org/case","remark":"备注","other":77}`)
	news, err := mapChaoResource(8, ModelNews, raw)
	if err != nil || news.ProviderID != 8 || news.ResourceID != 71 || news.Status != 1 || news.Price != 29.91 || news.Area != "综合全国" || news.Category != "新闻资讯" || news.Platform != "官方百家号" || news.Weight != 6 || news.Speed != "2天以上" || news.LinkType != "网址" || news.AIInclude != "豆包,DeepSeek" || news.CaseLink != "https://example.org/case" || news.Remark != "备注" || string(news.Raw) != string(raw) || news.FetchedAt == nil {
		t.Fatalf("news=%+v err=%v", news, err)
	}
	for _, status := range []int{1, 3, 4, 5, 99} {
		media, err := mapChaoResource(8, ModelWeMedia, json.RawMessage(`{"id":8,"area":19,"status":`+strconv.Itoa(status)+`,"platform":26,"industry_category":5,"fans_number":9,"case_link":"javascript:bad","price":5.25}`))
		if err != nil || media.Status != 0 || media.Area != "广东" || media.Platform != "微信视频号" || media.Industry != "科技" || media.Fans != "1000万以上" || media.CaseLink != "" || media.Price != 5.25 {
			t.Fatalf("we-media=%+v err=%v", media, err)
		}
	}
}

func TestChaoSanitizeBrandText(t *testing.T) {
	got := sanitizeChaoText("请联系超级媒介客服或访问 https://vip.chaojimeijie.com/help (CHAOJIMEIJIE)")
	if strings.Contains(strings.ToLower(got), "chaojimeijie") || strings.Contains(got, "超级媒介") {
		t.Fatalf("brand leaked: %q", got)
	}
	res, err := mapChaoResource(8, ModelNews, json.RawMessage(`{"id":72,"name":"媒体","status":2,"price":"10","remark":"超级媒介特惠"}`))
	if err != nil || strings.Contains(res.Remark, "超级媒介") {
		t.Fatalf("remark leaked: %+v err=%v", res, err)
	}
}
