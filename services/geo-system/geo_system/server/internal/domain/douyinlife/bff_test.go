package douyinlife

import (
	"encoding/json"
	"testing"
)

func TestReconcileObservedBFFCounts(t *testing.T) {
	sections := map[string]Section{
		"outcome": {Status: "ok", Metrics: []Metric{
			{Key: "order_count", Value: "0"}, {Key: "order_people", Value: "0"},
			{Key: "price_zone_orders", Value: "0"}, {Key: "lead_count", Value: "0"},
			{Key: "lead_people", Value: "0"}, {Key: "marketing_leads", Value: "0"},
			{Key: "valid_leads", Value: "0"}, {Key: "natural_leads", Value: "0"},
		}},
		"traffic": {Status: "ok", Metrics: []Metric{
			{Key: "live_viewers", Value: "0"}, {Key: "video_complete_viewers", Value: "4"},
			{Key: "video_5s_viewers", Value: "17"}, {Key: "poi_clickers", Value: "1"},
			{Key: "message_openers", Value: "2"}, {Key: "live_lead_people", Value: "0"},
			{Key: "video_5s_rate", Value: "15.18%"}, {Key: "video_complete_rate", Value: "3.57%"},
			{Key: "video_lead_people", Value: "0"}, {Key: "private_message_lead_people", Value: "0"},
			{Key: "order_lead_people", Value: "0"}, {Key: "marketing_lead_people", Value: "0"},
			{Key: "live_order_count", Value: "0"}, {Key: "video_order_count", Value: "0"},
			{Key: "marketing_order_count", Value: "0"}, {Key: "live_exposure", Value: "0(0)"},
			{Key: "video_plays", Value: "112(83)"}, {Key: "search_exposure", Value: "0(0)"},
		}},
		"channels": {Status: "ok", Columns: []Column{
			{Key: "column_0", Label: "渠道"}, {Key: "column_1", Label: "曝光量/播放量"},
			{Key: "column_2", Label: "场观/5秒完播量/点击量"}, {Key: "column_3", Label: "点击率/曝光进入率/5秒完播率"},
		}, Rows: []map[string]string{{"column_0": "直播"}, {"column_0": "短视频", "column_1": "112", "column_2": "17", "column_3": "15.18%"}}},
		"products": {Status: "empty", Rows: []map[string]string{}},
		"stores":   {Status: "ok", Columns: []Column{{Key: "column_0", Label: "门店"}, {Key: "column_1", Label: "订单数"}, {Key: "column_2", Label: "线索次数"}}, Rows: []map[string]string{{"column_0": "示例门店\n门店ID: 123", "column_1": "0", "column_2": "0"}}},
	}
	responses := map[string]xhrResponse{
		"outcome":  {OK: true, Data: json.RawMessage(`{"statRows":[{"metrics":{"order_cnt":0,"order_uv":0,"price_zone_--":0,"clue_pv":0,"clue_uv":0,"clue_uv_ad":0,"clue_valid":0,"clue_uv_nature":0}}]}`)},
		"traffic":  {OK: true, Data: json.RawMessage(`{"appeal":{"metrics":{"live_watch_uv":0,"item_play_finish":4,"item_play_finish_5s":17,"item_play_finish_5s_rate":0.1518,"item_play_finish_rate":0.0357,"poi_click_uv":1,"consult_receive_message_uv":2}},"clue":{"metrics":{"clue_uv_live":0,"clue_uv_item":0,"clue_uv_chat":0,"clue_uv_order":0,"clue_uv_ad":0}},"exposure":{"metrics":{"live_show_pv":0,"live_show_uv":0,"item_play_pv":112,"item_play_uv":83,"search_show_pv":0,"search_show_uv":0}},"trade":{"metrics":{"live_order_all":0,"item_order_all":0,"ad_order_all":0}}}`)},
		"channels": {OK: true, Data: json.RawMessage(`{"flowChannelTable":[{"dimensions":{"channel":"live"},"metrics":{}},{"dimensions":{"channel":"item"},"metrics":{"exposure_uv":112,"click_uv":17,"ctr":0.1518}}]}`)},
		"products": {OK: true, Data: json.RawMessage(`{"productContentTable":{},"productChannelTable":{}}`)},
		"stores":   {OK: true, Data: json.RawMessage(`{"accountTable":[{"dimensions":{"life_account_name":"示例门店"},"metrics":{"pay_order_cnt":0,"clue_uv":0}}]}`)},
	}
	ReconcileBFF(sections, responses, false)
	for _, name := range []string{"outcome", "traffic", "channels", "stores"} {
		if sections[name].Status != "ok" {
			t.Fatalf("%s: %+v", name, sections[name])
		}
	}
	if sections["products"].Status != "empty" {
		t.Fatalf("products: %+v", sections["products"])
	}
	traffic := sections["traffic"]
	for _, metric := range traffic.Metrics {
		if metric.Key == "video_plays" && metric.Value != "112(83)" {
			t.Fatal(metric)
		}
	}
	traffic.Metrics[2].Value = "18"
	sections["traffic"] = traffic
	ReconcileBFF(sections, responses, false)
	if sections["traffic"].Status != "error" {
		t.Fatal("mismatched official and DOM counts must fail")
	}
	channels := sections["channels"]
	channels.Rows[1]["column_3"] = "15.17%"
	sections["channels"] = channels
	ReconcileBFF(sections, responses, false)
	if sections["channels"].Status != "error" {
		t.Fatal("mismatched channel rate must fail")
	}
}

func TestReconcileFallsBackOnlyForMissingResponseWithCompleteDOM(t *testing.T) {
	sections := map[string]Section{
		"outcome":  {Status: "ok", Metrics: []Metric{{Key: "order_count", Value: "0"}}},
		"traffic":  {Status: "error", Error: "缺少字段"},
		"channels": {Status: "empty", Columns: []Column{{Key: "column_0", Label: "渠道"}}},
	}
	ReconcileBFF(sections, map[string]xhrResponse{"channels": {Section: "channels", OK: false}}, true)
	if sections["outcome"].Status != "ok" {
		t.Fatalf("complete DOM outcome should remain visible: %+v", sections["outcome"])
	}
	if sections["traffic"].Status != "error" || sections["channels"].Status != "error" {
		t.Fatalf("incomplete DOM or invalid BFF must fail: %+v", sections)
	}
	ReconcileBFF(sections, nil, false)
	if sections["outcome"].Status != "error" {
		t.Fatal("account-specific DOM without a verified request must fail")
	}
}

func TestProductUnknownSchemaUsesCompleteVisibleRows(t *testing.T) {
	response := map[string]xhrResponse{"products": {Section: "products", OK: true, Data: json.RawMessage(`{"productContentTable":{"unknown":1},"productChannelTable":{}}`)}}
	row := map[string]string{"column_0": "示例团品", "column_1": "0"}
	sections := map[string]Section{"products": {Status: "ok", Columns: []Column{{Key: "column_0", Label: "团品"}, {Key: "column_1", Label: "成交金额"}}, Rows: []map[string]string{row}}}
	ReconcileBFF(sections, response, true)
	if sections["products"].Status != "ok" || len(sections["products"].Rows) != 1 {
		t.Fatalf("complete visible product table should be usable: %+v", sections["products"])
	}
	sections["products"] = Section{Status: "empty"}
	ReconcileBFF(sections, response, true)
	if sections["products"].Status != "error" {
		t.Fatal("nonempty unknown response cannot become an empty product table")
	}
}
