package douyinlife

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"

	"github.com/go-rod/rod"
)

// DOMSnapshot contains only visible page text and table cells. It never holds
// cookies, scripts, request headers, or raw HTML.
type DOMSnapshot struct {
	Text   string     `json:"text"`
	Tables []DOMTable `json:"tables"`
}

type DOMTable struct {
	Headers []string   `json:"headers"`
	Rows    [][]string `json:"rows"`
}

func SnapshotDOM(page *rod.Page) (DOMSnapshot, error) {
	var snap DOMSnapshot
	res, err := page.Eval(`() => {
		const visible = e => !!(e.offsetWidth || e.offsetHeight || e.getClientRects().length);
		const tables = [...document.querySelectorAll('table')].filter(visible).map(t => ({
			headers:[...t.querySelectorAll('thead th')].map(x => x.innerText.trim()),
			rows:[...t.querySelectorAll('tbody tr')].filter(visible).map(tr => [...tr.querySelectorAll('td')].map(x => x.innerText.trim()))
		}));
		return JSON.stringify({text:document.body.innerText || '',tables});
	}`)
	if err != nil {
		return snap, err
	}
	if err = json.Unmarshal([]byte(res.Value.Str()), &snap); err != nil {
		return snap, err
	}
	return snap, nil
}

var numericValue = regexp.MustCompile(`(?:¥|￥)?\s*-?\d[\d,]*(?:\.\d+)?(?:\s*\([^)]*\))?%?`)

type metricSpec struct{ Key, Label, Unit string }

var outcomeSpecs = []metricSpec{
	{"total_cost", "总消耗", "元"},
	{"transaction_cost", "交易", "元"},
	{"lead_cost", "线索", "元"},
	{"deal_amount", "成交金额", "元"},
	{"verification_amount", "核销", "元"},
	{"refund_amount", "退款", "元"},
	{"order_count", "订单数", ""},
	{"order_people", "人数", ""},
	{"price_zone_orders", "--元订单", ""},
	{"lead_count", "线索次数", ""},
	{"lead_people", "人数", ""},
	{"marketing_leads", "营销", ""},
	{"valid_leads", "有效", ""},
	{"natural_leads", "自然", ""},
}

var trafficSpecs = []metricSpec{
	{"live_exposure", "直播间曝光次数(人数)", ""},
	{"video_plays", "短视频播放次数(人数)", ""},
	{"search_exposure", "搜索曝光次数(人数)", ""},
	{"live_viewers", "直播间观看人数", ""},
	{"live_exposure_view_rate", "直播间曝光观看率", ""},
	{"video_complete_viewers", "短视频完播人数", ""},
	{"video_complete_rate", "短视频完播率", ""},
	{"video_5s_viewers", "短视频5秒完播人数", ""},
	{"poi_clickers", "POI点击人数", ""},
	{"video_5s_rate", "5秒完播率", ""},
	{"message_openers", "私信开口人数", ""},
	{"live_deal_amount", "直播间成交金额", "元"},
	{"live_order_count", "直播间订单数", ""},
	{"video_deal_amount", "短视频成交金额", "元"},
	{"video_order_count", "短视频订单数", ""},
	{"marketing_deal_amount", "营销成交金额", "元"},
	{"marketing_order_count", "营销订单数", ""},
	{"live_lead_people", "直播间线索人数", ""},
	{"video_lead_people", "短视频线索人数", ""},
	{"private_message_lead_people", "私信线索人数", ""},
	{"order_lead_people", "订单线索人数", ""},
	{"marketing_lead_people", "营销线索人数", ""},
	{"private_message_retention_rate", "私信留资率", ""},
}

func ExtractSections(s DOMSnapshot) map[string]Section {
	sections := map[string]Section{}
	for _, name := range []string{"outcome", "traffic", "channels", "products", "stores"} {
		sections[name] = Section{Status: "error", Error: "无法从抖音来客页面可靠读取该区块"}
	}
	text := normalizeText(s.Text)
	if region, ok := regionBetween(text, "投入产出", "流量概况"); ok {
		sections["outcome"] = extractMetrics(region, outcomeSpecs)
	}
	if region, ok := regionBetween(text, "流量概况", "渠道透视"); ok {
		sections["traffic"] = extractMetrics(region, trafficSpecs)
	}
	for _, item := range []struct{ key, firstHeader string }{{"channels", "渠道"}, {"products", "团品"}, {"stores", "门店"}} {
		for tableIndex, table := range s.Tables {
			if len(table.Headers) == 0 || !strings.Contains(table.Headers[0], item.firstHeader) {
				continue
			}
			// The official overview renders a header table and a separate
			// body table for channels and stores. Join only the immediately
			// following table when it has no own header.
			rows := table.Rows
			if len(rows) == 0 && tableIndex+1 < len(s.Tables) && len(s.Tables[tableIndex+1].Headers) == 0 {
				rows = s.Tables[tableIndex+1].Rows
			}
			section := Section{Status: "ok", Columns: make([]Column, 0, len(table.Headers)), Rows: make([]map[string]string, 0, len(rows))}
			for i, h := range table.Headers {
				if strings.TrimSpace(h) == "" {
					h = "列"
				}
				section.Columns = append(section.Columns, Column{Key: columnKey(i), Label: h})
			}
			for _, row := range rows {
				if len(row) != len(table.Headers) {
					section = Section{Status: "error", Error: "抖音来客透视表列数与表头不一致"}
					break
				}
				out := map[string]string{}
				for i, v := range row {
					out[columnKey(i)] = v
				}
				section.Rows = append(section.Rows, out)
			}
			if section.Status == "ok" && len(section.Rows) == 0 {
				section.Status = "empty"
			}
			sections[item.key] = section
			break
		}
	}
	return sections
}

func columnKey(i int) string { return "column_" + string(rune('0'+i)) }

func extractMetrics(region string, specs []metricSpec) Section {
	m := make([]Metric, 0, len(specs))
	seen := map[string]bool{}
	for _, spec := range specs {
		searchRegion := region
		switch spec.Key {
		case "order_people", "price_zone_orders":
			if scoped, ok := regionBetween(region, "订单数", "线索次数"); ok {
				searchRegion = scoped
			}
		case "lead_people":
			if pos := strings.Index(region, "线索次数"); pos >= 0 {
				searchRegion = region[pos+len("线索次数"):]
			}
		}
		if value, ok := valueAfterLabel(searchRegion, spec.Label); ok {
			m = append(m, Metric{Key: spec.Key, Label: spec.Label, Value: value, Unit: spec.Unit})
			seen[spec.Key] = true
		}
	}
	// A section cannot claim success while any of its screenshot metrics are
	// unverified. Missing is different from a measured zero.
	for _, spec := range specs {
		if !seen[spec.Key] {
			return Section{Status: "error", Error: "抖音来客页面区块尚未完整加载或结构已变更"}
		}
	}
	return Section{Status: "ok", Metrics: m}
}

func valueAfterLabel(region, label string) (string, bool) {
	pos := strings.Index(region, label)
	if pos < 0 {
		return "", false
	}
	tail := region[pos+len(label):]
	// Do not cross into a different label or row. It would silently attach a
	// neighboring metric's zero to the requested metric.
	if n := strings.IndexAny(tail, "\n\r"); n >= 0 && n < 80 {
		first := strings.TrimSpace(tail[:n])
		if v := numericValue.FindString(first); v != "" {
			return strings.TrimSpace(v), true
		}
		tail = tail[n+1:]
		if n2 := strings.IndexAny(tail, "\n\r"); n2 >= 0 {
			tail = tail[:n2]
		}
	}
	if len(tail) > 32 {
		tail = tail[:32]
	}
	v := numericValue.FindString(tail)
	if v == "" {
		return "", false
	}
	return strings.TrimSpace(v), true
}

func normalizeText(raw string) string {
	raw = strings.ReplaceAll(raw, "：", ":")
	lines := strings.Split(raw, "\n")
	var out []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func regionBetween(s, start, end string) (string, bool) {
	a := strings.Index(s, start)
	if a < 0 {
		return "", false
	}
	b := strings.Index(s[a+len(start):], end)
	if b < 0 {
		return "", false
	}
	return s[a+len(start) : a+len(start)+b], true
}

func ValidPage(s DOMSnapshot) error {
	text := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s.Text)
	if !strings.Contains(text, "投入产出") || !strings.Contains(text, "流量概况") || !strings.Contains(text, "渠道透视") {
		return ErrLoginRequired
	}
	return nil
}
