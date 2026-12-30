package douyinlife

import "testing"

func TestParseGroupID(t *testing.T) {
	const official = "https://life.douyin.com/p/liteapp/leads_analysis/home?groupid=1862426664704395&life_biz_view_id=10"
	id, err := ParseGroupID(official, "")
	if err != nil || id != "1862426664704395" {
		t.Fatalf("official URL: id=%q err=%v", id, err)
	}
	cases := []struct {
		name, link, id string
	}{
		{"host suffix", "https://life.douyin.com.evil.test/p/liteapp/leads_analysis/home?groupid=1", ""},
		{"wrong path", "https://life.douyin.com/other?groupid=1", ""},
		{"userinfo", "https://user@life.douyin.com/p/liteapp/leads_analysis/home?groupid=1", ""},
		{"duplicate group", official + "&groupid=2", ""},
		{"conflict", official, "2"},
		{"non numeric", "", "1%26other"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseGroupID(tc.link, tc.id); err == nil {
				t.Fatal("expected rejection")
			}
		})
	}
}

func TestGroupIDFromOfficialURL(t *testing.T) {
	const selected = "https://life.douyin.com/p/liteapp/leads_life_assistant/operation-assistant?groupid=1862426664704395&life_biz_view_id=10"
	id, err := GroupIDFromOfficialURL(selected)
	if err != nil || id != "1862426664704395" {
		t.Fatalf("selected official company: id=%q err=%v", id, err)
	}
	if id, err := GroupIDFromOfficialURL("https://life.douyin.com/p/settle-v2?show_aside=0&groupid=123"); err != nil || id != "123" {
		t.Fatalf("official company switch: id=%q err=%v", id, err)
	}
	for _, raw := range []string{
		"https://life.douyin.com/",
		"https://life.douyin.com/p/liteapp/leads_life_assistant/operation-assistant",
		selected + "&groupid=2",
		"https://life.douyin.com.evil.test/p/liteapp/x?groupid=1",
		"https://user@life.douyin.com/p/liteapp/x?groupid=1",
		"https://life.douyin.com/other?groupid=1",
		"https://life.douyin.com/p/liteapp/x?groupid=abc",
	} {
		if id, err := GroupIDFromOfficialURL(raw); err == nil {
			t.Fatalf("untrusted selection %q accepted as %q", raw, id)
		}
	}
}

func TestExtractSectionsDoesNotInventMissingValues(t *testing.T) {
	snap := DOMSnapshot{Text: "投入产出\n总消耗\n¥0\n成交金额\n¥0\n订单数\n0\n线索次数\n0\n流量概况\n短视频播放次数(人数)\n112(83)\n短视频5秒完播人数\n17\n5秒完播率\n15.18%\n渠道透视\n团品透视\n门店透视"}
	got := ExtractSections(snap)
	if got["outcome"].Status != "error" || got["traffic"].Status != "error" {
		t.Fatalf("partial metrics must not claim success, got outcome=%+v traffic=%+v", got["outcome"], got["traffic"])
	}
	for _, key := range []string{"channels", "products", "stores"} {
		if got[key].Status != "error" {
			t.Fatalf("%s: missing table should be error, got %+v", key, got[key])
		}
	}
	snap.Text = "投入产出\n总消耗\n¥0\n流量概况\n渠道透视"
	got = ExtractSections(snap)
	if got["outcome"].Status != "error" {
		t.Fatalf("partial section should be error, got %+v", got["outcome"])
	}
}

func TestExtractScreenshotOverview(t *testing.T) {
	snap := DOMSnapshot{Text: `投入产出
总消耗
¥0
交易
¥0
线索
¥0
成交金额
¥0
核销
¥0
退款
¥0
订单数
0
人数
0
--元订单
0
线索次数
0
人数
0
营销
0
有效
0
自然
0
流量概况
直播间曝光次数(人数)
0(0)
短视频播放次数(人数)
112(83)
搜索曝光次数(人数)
0(0)
直播间观看人数
0
直播间曝光观看率
0.00%
短视频完播人数
4
短视频完播率
3.57%
短视频5秒完播人数
17
POI点击人数
1
5秒完播率
15.18%
私信开口人数
2
直播间成交金额
0
直播间订单数
0
短视频成交金额
0
短视频订单数
0
营销成交金额
0
营销订单数
0
直播间线索人数
0
短视频线索人数
0
私信线索人数
0
订单线索人数
0
营销线索人数
0
私信留资率
0.00%
渠道透视
团品透视
门店透视`,
		Tables: []DOMTable{
			{Headers: []string{"渠道", "总消耗", "成交金额", "订单数", "曝光量/播放量"}, Rows: [][]string{{"直播", "0", "0", "0", "0"}, {"短视频", "0", "0", "0", "112"}}},
			{Headers: []string{"团品", "成交金额"}, Rows: [][]string{}},
			{Headers: []string{"门店", "总消耗", "成交金额"}, Rows: [][]string{{"示例门店", "0", "0"}}},
		}}
	sections := ExtractSections(snap)
	if sections["outcome"].Status != "ok" || sections["traffic"].Status != "ok" {
		t.Fatalf("screenshot metrics must be complete: outcome=%+v traffic=%+v", sections["outcome"], sections["traffic"])
	}
	want := map[string]string{"video_plays": "112(83)", "video_5s_rate": "15.18%", "poi_clickers": "1"}
	for key, expected := range want {
		found := false
		for _, m := range sections["traffic"].Metrics {
			if m.Key == key {
				found = true
				if m.Value != expected {
					t.Fatalf("%s got %q want %q", key, m.Value, expected)
				}
			}
		}
		if !found {
			t.Fatalf("metric %s absent", key)
		}
	}
	if sections["channels"].Status != "ok" || len(sections["channels"].Rows) != 2 ||
		sections["channels"].Rows[1]["column_4"] != "112" {
		t.Fatalf("channel rows: %+v", sections["channels"])
	}
	if sections["products"].Status != "empty" {
		t.Fatalf("empty products: %+v", sections["products"])
	}
	if sections["stores"].Status != "ok" || sections["stores"].Rows[0]["column_0"] != "示例门店" {
		t.Fatalf("store rows: %+v", sections["stores"])
	}
}

func TestMatchesDateValue(t *testing.T) {
	if !matchesDateValue("2026-10-24 ～ 2026-11-01", "2026-10-24", "2026-11-01") {
		t.Fatal("visible selected range should match")
	}
	for _, value := range []string{"", "2026-10-26 ～ 2026-11-01", "2026-10-24", "2026-10-24 ～ 2026-11-01 ～ 2026-11-02"} {
		if matchesDateValue(value, "2026-10-24", "2026-11-01") {
			t.Fatalf("incorrectly accepted %q", value)
		}
	}
}

func TestExtractSplitOfficialTables(t *testing.T) {
	snap := DOMSnapshot{Tables: []DOMTable{
		{Headers: []string{"渠道", "曝光量/播放量", "场观/5秒完播量/点击量"}},
		{Rows: [][]string{{"直播", "0", "0"}, {"短视频", "112", "17"}}},
		{Headers: []string{"团品", "成交金额"}},
		{Headers: []string{"门店", "订单数"}},
		{Rows: [][]string{{"示例门店", "0"}}},
	}}
	sections := ExtractSections(snap)
	if sections["channels"].Status != "ok" || len(sections["channels"].Rows) != 2 || sections["channels"].Rows[1]["column_1"] != "112" {
		t.Fatalf("split channel table: %+v", sections["channels"])
	}
	if sections["products"].Status != "empty" {
		t.Fatalf("empty product table: %+v", sections["products"])
	}
	if sections["stores"].Status != "ok" || len(sections["stores"].Rows) != 1 {
		t.Fatalf("split store table: %+v", sections["stores"])
	}
	snap.Tables[1].Rows = [][]string{{"短视频", "112"}}
	if got := ExtractSections(snap)["channels"]; got.Status != "error" {
		t.Fatalf("truncated table must fail: %+v", got)
	}
}
