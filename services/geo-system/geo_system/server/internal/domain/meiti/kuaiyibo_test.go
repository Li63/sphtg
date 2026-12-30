package meiti

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func jsonResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestKuaiyiboResourceMapping(t *testing.T) {
	raw := map[string]any{
		"id":                 float64(33493),
		"name":               "衡阳新闻网",
		"price_hexin":        "16.00",
		"price_gaoji":        "18.00",
		"taxonomy":           "新闻资讯",
		"platform":           "官方网媒",
		"area":               "湖南",
		"case_url":           "https://example.com/case",
		"logo":               "https://example.com/logo.png",
		"url_type":           "不带",
		"include_type":       "网页收录",
		"publish_time":       "1小时内",
		"platform_recommend": []any{"DeepSeek", "豆包"},
		"is_zimeiti":         float64(2),
		"tabbar":             float64(3),
		"remark":             "可发排名",
	}
	if got := kuaiyiboModelID(raw); got != ModelNews {
		t.Fatalf("model=%d, want %d", got, ModelNews)
	}
	r := mapKuaiyiboResource(ModelNews, raw)
	if r.ResourceID != 33493 || r.Name != "衡阳新闻网" || r.Price != 18 {
		t.Fatalf("unexpected resource: %+v", r)
	}
	if r.Category != "新闻资讯" || r.Platform != "官方网媒" || r.AIInclude != "DeepSeek,豆包" {
		t.Fatalf("unexpected mapped fields: %+v", r)
	}
	if r.LinkType != "不带 / 网页收录" {
		t.Fatalf("link_type=%q", r.LinkType)
	}
}

func TestKuaiyiboPaginationAcceptsNumericStrings(t *testing.T) {
	var out kuaiyiboEnvelope
	err := json.Unmarshal([]byte(`{"success":true,"pagination":{"current_page":"1","last_page":"6","per_page":"100","total":"252"},"data":[]}`), &out)
	if err != nil {
		t.Fatal(err)
	}
	if out.Pagination.CurrentPage != 1 || out.Pagination.LastPage != 6 || out.Pagination.PerPage != 100 || out.Pagination.Total != 252 {
		t.Fatalf("unexpected pagination: %+v", out.Pagination)
	}
}

func TestKuaiyiboRequiresManualRefund(t *testing.T) {
	client := NewClient("https://api.kuaiyibo.cn", "secret-token")
	if err := client.ApplyRefund(context.Background(), ModelNews, 99, "测试退稿"); err != ErrManualRefundRequired {
		t.Fatalf("got error %v, want %v", err, ErrManualRefundRequired)
	}
	if supportsRefundAPI("https://api.kuaiyibo.cn") {
		t.Fatal("快易播平台不应标记为支持线上退稿")
	}
	if !supportsRefundAPI("https://media.example.com") {
		t.Fatal("标准媒体采购协议应标记为支持线上退稿")
	}
}

func TestKuaiyiboTransportErrorRedactsTokenURL(t *testing.T) {
	client := NewClient("https://api.kuaiyibo.cn", "secret-token")
	client.http = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return nil, errors.New("request failed for " + req.URL.String())
	})}

	_, err := client.kuaiyiboRequest(context.Background(), http.MethodGet, "/api/media/list", url.Values{"page": {"7"}})
	if err == nil {
		t.Fatal("expected transport error")
	}
	got := err.Error()
	if strings.Contains(got, "secret-token") {
		t.Fatalf("transport error leaked token: %s", got)
	}
	if strings.Contains(got, "page=7") || !strings.Contains(got, "page=REDACTED") || !strings.Contains(got, "token=REDACTED") {
		t.Fatalf("unexpected sanitized error: %s", got)
	}
}

func TestKuaiyiboReceiveAndStatus(t *testing.T) {
	client := NewClient("https://api.kuaiyibo.cn", "secret-token")
	tableHTML := `<table><thead><tr><th>列</th></tr></thead><tbody><tr><td>值</td></tr></tbody></table>`
	requests := 0
	client.http = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.URL.Query().Get("token") != "secret-token" {
			t.Fatalf("missing token")
		}
		switch req.URL.Path {
		case "/api/media/post_order":
			raw, _ := io.ReadAll(req.Body)
			form, _ := url.ParseQuery(string(raw))
			if form.Get("title") != "测试标题" || form.Get("resource_id") != "33493" {
				t.Fatalf("unexpected form: %s", raw)
			}
			if form.Get("content") != tableHTML {
				t.Fatalf("table HTML changed in kuaiyibo payload: %q", form.Get("content"))
			}
			return jsonResponse(`{"success":true,"message":"订单创建成功","response_data":[{"order_id":"260508112353572610","paid_at":1785287534,"resource_id":33493,"resource_name":"测试媒体"}],"status":200}`), nil
		case "/api/media/get_order_list":
			if req.URL.Query().Get("order_id") != "260508112353572610" {
				t.Fatalf("unexpected external order id")
			}
			return jsonResponse(`{"success":true,"pagination":{"current_page":1,"last_page":1,"per_page":50,"total":1},"data":[{"order_id":"260508112353572610","status":1,"response_message":"https://example.com/article"}],"status":200}`), nil
		case "/api/media/get_balance":
			return jsonResponse(`{"success":true,"message":"余额获取成功","balance":"914.00","status":200}`), nil
		default:
			t.Fatalf("unexpected path: %s", req.URL.Path)
			return nil, nil
		}
	})}

	received, err := client.Receive(context.Background(), ReceiveInput{
		ModelID: 1, ResourceID: 33493, CustomerOrderID: 99,
		Prop: map[string]string{"biaoti": "测试标题", "neirong": tableHTML},
	})
	if err != nil {
		t.Fatal(err)
	}
	if received.ResourceOrderID != "260508112353572610" {
		t.Fatalf("order id=%q", received.ResourceOrderID)
	}
	status, err := client.GetOrderStatusWithExternal(context.Background(), 1, 99, received.ResourceOrderID)
	if err != nil {
		t.Fatal(err)
	}
	if status.Status != ExtPublished || status.Detail != "https://example.com/article" {
		t.Fatalf("unexpected status: %+v", status)
	}
	wallet, err := client.WalletBalance(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if wallet.Remaining != 914 {
		t.Fatalf("unexpected wallet: %+v", wallet)
	}
	if requests != 3 {
		t.Fatalf("requests=%d", requests)
	}
}
