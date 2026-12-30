package douyinlife

import (
	"strconv"
	"testing"
	"time"
)

func TestConfirmedStatsEndpointMapping(t *testing.T) {
	cases := map[string]string{
		"overview":      "outcome",
		"flow-overview": "traffic",
		"flow-table":    "channels",
		"product-table": "products",
		"account-table": "stores",
	}
	for endpoint, section := range cases {
		got := endpointSection("https://life.douyin.com/clue/bff/pc/analysis/insight/" + endpoint + "?root_life_account_id=123&life_biz_view_id=10&life_account_biz_ids=")
		if got != section {
			t.Fatalf("%s mapped to %q, want %q", endpoint, got, section)
		}
	}
	for _, raw := range []string{
		"https://life.douyin.com.evil.test/clue/bff/pc/analysis/insight/overview?life_biz_view_id=10",
		"https://life.douyin.com/clue/bff/pc/analysis/insight/unknown?life_biz_view_id=10",
		"https://life.douyin.com/clue/bff/pc/analysis/insight/overview?life_biz_view_id=11",
	} {
		if got := endpointSection(raw); got != "" {
			t.Fatalf("unverified endpoint mapped: %s -> %s", raw, got)
		}
	}
}

func TestAccountDetailMustMatchBoundGroup(t *testing.T) {
	const target = "1862426664704395"
	good := "https://life.douyin.com/life/gate/v1/account/detail?cpa=true&life_biz_view_id=10&life_account_biz_ids=&accountId=" + target + "&groupId=" + target
	if !accountDetailForGroup(good, target) {
		t.Fatal("matching account detail rejected")
	}
	for _, raw := range []string{
		"https://life.douyin.com/life/gate/v1/account/detail?life_biz_view_id=10&life_account_biz_ids=&accountId=other&groupId=" + target,
		"https://life.douyin.com/life/gate/v1/account/detail?life_biz_view_id=10&life_account_biz_ids=&accountId=" + target + "&groupId=other",
		"https://life.douyin.com.evil.test/life/gate/v1/account/detail?life_biz_view_id=10&life_account_biz_ids=&accountId=" + target + "&groupId=" + target,
		"https://life.douyin.com/life/gate/v1/account/detail?accountId=" + target + "&groupId=" + target,
	} {
		if accountDetailForGroup(raw, target) {
			t.Fatalf("accepted wrong identity URL %q", raw)
		}
	}
}

func TestAccountDetailRejectsBusinessLevelAuthFailure(t *testing.T) {
	// The official endpoint returned HTTP 200 with this body while logged out.
	if valid, expired := accountDetailStatus([]byte(`{"data":{},"status_code":4000100,"status_msg":"用户鉴权失败"}`), "123"); valid || !expired {
		t.Fatalf("logged-out detail was accepted: valid=%v expired=%v", valid, expired)
	}
	for _, body := range []string{
		`{"data":{},"status_code":0}`,
		`{"data":null,"status_code":0}`,
		`{"data":{"account_id":"123","group_id":"123"},"status_code":1}`,
		`{"data":{"account_id":"other","group_id":"123"},"status_code":0}`,
		`{"data":{"account_id":"123","group_id":"other"},"status_code":0}`,
	} {
		if valid, _ := accountDetailStatus([]byte(body), "123"); valid {
			t.Fatalf("incomplete or failed detail was accepted: %s", body)
		}
	}
	if valid, expired := accountDetailStatus([]byte(`{"data":{"account_id":"123","group_id":"123","role":0,"status":1},"status_code":0}`), "123"); !valid || expired {
		t.Fatalf("successful detail rejected: valid=%v expired=%v", valid, expired)
	}
}

func TestOverviewResponseRequiresObservedFields(t *testing.T) {
	good := []byte(`{"status_code":0,"data":{"statRows":[{"dimensions":{},"fields":{},"metrics":{"clue_pv":0,"clue_total_cost":0,"clue_uv":0,"clue_uv_ad":0,"clue_uv_nature":0,"clue_valid":0,"gmv_all":0,"gmv_refund":0,"gmv_verified":0,"order_cnt":0,"order_uv":0,"price_zone_--":0,"stat_cost":0,"trade_total_cost":0}}]}}`)
	if !validStatsResponse("outcome", good) {
		t.Fatal("observed overview shape should pass")
	}
	for _, raw := range [][]byte{
		[]byte(`{"status_code":1,"data":{"statRows":[]}}`),
		[]byte(`{"status_code":0,"data":{"statRows":[{"metrics":{"clue_pv":0}}]}}`),
		[]byte(`{"status_code":0,"data":{"statRows":[]}}`),
	} {
		if validStatsResponse("outcome", raw) {
			t.Fatalf("partial/failed response accepted: %s", raw)
		}
	}
}

func TestRequestDateMatchRejectsStaleFilter(t *testing.T) {
	loc := time.FixedZone("Asia/Shanghai", 8*3600)
	start := time.Date(2026, 10, 24, 0, 0, 0, 0, loc).UnixMilli()
	end := time.Date(2026, 11, 2, 0, 0, 0, 0, loc).UnixMilli()
	postData := "{\"startTimeMs\":" + strconv.FormatInt(start, 10) + ",\"endTimeMs\":" + strconv.FormatInt(end, 10) + "}"
	if requestDateMatch(postData, "2026-10-24", "2026-11-01") {
		t.Fatal("exclusive end midnight differs from observed inclusive end")
	}
	if requestDateMatch(postData, "2026-10-26", "2026-11-01") {
		t.Fatal("stale start date accepted")
	}
	if requestDateMatch(postData, "2026-10-24", "2026-10-31") {
		t.Fatal("stale end date accepted")
	}
	official := `{"startTimeMs":"1793462400000","endTimeMs":"1793548799999"}`
	if !requestDateMatch(official, "2026-11-01", "2026-11-01") {
		t.Fatal("observed quoted millisecond payload should match")
	}
}

func TestConfirmedProductAndStoreResponseShapes(t *testing.T) {
	emptyProducts := []byte(`{"status_code":0,"data":{"productContentTable":{},"productChannelTable":{}}}`)
	if !validStatsResponse("products", emptyProducts) {
		t.Fatal("observed empty product response rejected")
	}
	if validStatsResponse("products", []byte(`{"status_code":0,"data":{"productContentTable":{}}}`)) {
		t.Fatal("partial product response accepted")
	}
	stores := []byte(`{"status_code":0,"data":{"accountTable":[{"dimensions":{"life_account_id":"123","life_account_name":"示例门店"},"metrics":{"ad_pay_gmv_all":0,"clue_uv":0,"pay_gmv_all":0,"pay_order_cnt":0,"stat_cost":0}}]}}`)
	if !validStatsResponse("stores", stores) {
		t.Fatal("observed store response rejected")
	}
	if validStatsResponse("stores", []byte(`{"status_code":0,"data":{"accountTable":[{"dimensions":{"life_account_id":"123"},"metrics":{"stat_cost":0}}]}}`)) {
		t.Fatal("partial store response accepted")
	}
}
