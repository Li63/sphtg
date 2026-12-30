package douyinlife

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

var errUnknownProductSchema = errors.New("unknown product schema")

// ReconcileBFF makes the five observed BFF responses authoritative for
// integer counts and table membership. Verified rates are cross-checked against
// the DOM; currency still comes from the DOM because its raw scale is unknown.
// Any disagreement fails the entire affected section instead of showing a
// plausible value from the wrong label or stale filter. When the official
// request has no captured response, a complete DOM section may be retained
// as the isolated-browser fallback. A captured but invalid response never
// falls back to the DOM.
func ReconcileBFF(sections map[string]Section, responses map[string]xhrResponse, allowDOMFallback bool) {
	for _, name := range []string{"outcome", "traffic", "channels", "products", "stores"} {
		response, captured := responses[name]
		if !captured && allowDOMFallback {
			current := sections[name]
			if current.Status == "ok" || current.Status == "empty" {
				continue
			}
		}
		if !response.OK || len(response.Data) == 0 {
			sections[name] = Section{Status: "error", Error: "未能验证该区块的官方统计响应"}
			continue
		}
		current := sections[name]
		var err error
		switch name {
		case "outcome":
			err = reconcileOutcome(&current, response.Data)
		case "traffic":
			err = reconcileTraffic(&current, response.Data)
		case "channels":
			err = reconcileChannelRows(&current, response.Data)
		case "products":
			err = reconcileProductRows(&current, response.Data)
		case "stores":
			err = reconcileStoreRows(&current, response.Data)
		}
		if err != nil {
			if name == "products" && allowDOMFallback && errors.Is(err, errUnknownProductSchema) && current.Status == "ok" && len(current.Rows) > 0 {
				sections[name] = current
				continue
			}
			sections[name] = Section{Status: "error", Error: "官方统计响应与页面显示不一致或字段缺失"}
		} else {
			sections[name] = current
		}
	}
}

func rawCount(raw json.RawMessage) (int64, error) {
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return 0, err
		}
		number = json.Number(text)
	}
	value, err := strconv.ParseFloat(number.String(), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || math.Trunc(value) != value || value > math.MaxInt64 {
		return 0, errors.New("invalid count")
	}
	return int64(value), nil
}

func domCount(value string) (int64, error) {
	return strconv.ParseInt(strings.ReplaceAll(strings.TrimSpace(value), ",", ""), 10, 64)
}

func metricObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var row struct {
		Metrics map[string]json.RawMessage `json:"metrics"`
	}
	if err := json.Unmarshal(raw, &row); err != nil || row.Metrics == nil {
		return nil, errors.New("missing metrics")
	}
	return row.Metrics, nil
}

func matchAndReplaceCounts(section *Section, metrics map[string]json.RawMessage, mapping map[string]string) error {
	if section.Status != "ok" {
		return errors.New("DOM section incomplete")
	}
	seen := map[string]bool{}
	for i := range section.Metrics {
		field, ok := mapping[section.Metrics[i].Key]
		if !ok {
			continue
		}
		actual, err := rawCount(metrics[field])
		if err != nil {
			return err
		}
		shown, err := domCount(section.Metrics[i].Value)
		if err != nil || shown != actual {
			return fmt.Errorf("count mismatch for %s", field)
		}
		section.Metrics[i].Value = strconv.FormatInt(actual, 10)
		seen[section.Metrics[i].Key] = true
	}
	for key := range mapping {
		if !seen[key] {
			return fmt.Errorf("missing DOM metric %s", key)
		}
	}
	return nil
}

func reconcileOutcome(section *Section, raw json.RawMessage) error {
	var data struct {
		StatRows []json.RawMessage `json:"statRows"`
	}
	if err := json.Unmarshal(raw, &data); err != nil || len(data.StatRows) != 1 {
		return errors.New("overview rows")
	}
	metrics, err := metricObject(data.StatRows[0])
	if err != nil {
		return err
	}
	return matchAndReplaceCounts(section, metrics, map[string]string{
		"order_count": "order_cnt", "order_people": "order_uv",
		"price_zone_orders": "price_zone_--", "lead_count": "clue_pv",
		"lead_people": "clue_uv", "marketing_leads": "clue_uv_ad",
		"valid_leads": "clue_valid", "natural_leads": "clue_uv_nature",
	})
}

func reconcileTraffic(section *Section, raw json.RawMessage) error {
	if section.Status != "ok" {
		return errors.New("DOM section incomplete")
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(raw, &data); err != nil {
		return err
	}
	groups := map[string]map[string]string{
		"appeal": {
			"live_viewers": "live_watch_uv", "video_complete_viewers": "item_play_finish",
			"video_5s_viewers": "item_play_finish_5s", "poi_clickers": "poi_click_uv",
			"message_openers": "consult_receive_message_uv",
		},
		"clue": {
			"live_lead_people": "clue_uv_live", "video_lead_people": "clue_uv_item",
			"private_message_lead_people": "clue_uv_chat", "order_lead_people": "clue_uv_order",
			"marketing_lead_people": "clue_uv_ad",
		},
		"exposure": {},
		"trade":    {"live_order_count": "live_order_all", "video_order_count": "item_order_all", "marketing_order_count": "ad_order_all"},
	}
	for group, mapping := range groups {
		metrics, err := metricObject(data[group])
		if err != nil {
			return err
		}
		if len(mapping) != 0 {
			if err := matchAndReplaceCounts(section, metrics, mapping); err != nil {
				return err
			}
		}
	}
	exposure, _ := metricObject(data["exposure"])
	appeal, _ := metricObject(data["appeal"])
	for _, pair := range []struct{ key, field string }{
		{"video_5s_rate", "item_play_finish_5s_rate"},
		{"video_complete_rate", "item_play_finish_rate"},
	} {
		var number json.Number
		if err := json.Unmarshal(appeal[pair.field], &number); err != nil {
			return err
		}
		ratio, err := strconv.ParseFloat(number.String(), 64)
		if err != nil || math.IsNaN(ratio) || ratio < 0 || ratio > 1 {
			return errors.New("invalid rate")
		}
		want := strconv.FormatFloat(ratio*100, 'f', 2, 64) + "%"
		found := false
		for i := range section.Metrics {
			if section.Metrics[i].Key != pair.key {
				continue
			}
			if strings.ReplaceAll(section.Metrics[i].Value, " ", "") != want {
				return fmt.Errorf("rate mismatch for %s", pair.key)
			}
			section.Metrics[i].Value = want
			found = true
		}
		if !found {
			return fmt.Errorf("missing %s", pair.key)
		}
	}
	for _, pair := range []struct{ key, pv, uv string }{
		{"live_exposure", "live_show_pv", "live_show_uv"},
		{"video_plays", "item_play_pv", "item_play_uv"},
		{"search_exposure", "search_show_pv", "search_show_uv"},
	} {
		pv, err := rawCount(exposure[pair.pv])
		if err != nil {
			return err
		}
		uv, err := rawCount(exposure[pair.uv])
		if err != nil {
			return err
		}
		want := fmt.Sprintf("%d(%d)", pv, uv)
		found := false
		for i := range section.Metrics {
			if section.Metrics[i].Key != pair.key {
				continue
			}
			shown := strings.ReplaceAll(section.Metrics[i].Value, " ", "")
			shown = strings.ReplaceAll(shown, ",", "")
			if shown != want {
				return fmt.Errorf("exposure mismatch for %s", pair.key)
			}
			section.Metrics[i].Value = want
			found = true
		}
		if !found {
			return fmt.Errorf("missing %s", pair.key)
		}
	}
	return nil
}

func reconcileChannelRows(section *Section, raw json.RawMessage) error {
	var data struct {
		FlowChannelTable []struct {
			Dimensions map[string]json.RawMessage `json:"dimensions"`
			Metrics    map[string]json.RawMessage `json:"metrics"`
		} `json:"flowChannelTable"`
	}
	if err := json.Unmarshal(raw, &data); err != nil || data.FlowChannelTable == nil {
		return errors.New("channel rows")
	}
	if (section.Status != "ok" && section.Status != "empty") || len(section.Rows) != len(data.FlowChannelTable) {
		return errors.New("channel row count")
	}
	for i, row := range data.FlowChannelTable {
		var channel string
		if err := json.Unmarshal(row.Dimensions["channel"], &channel); err != nil {
			return errors.New("channel dimension")
		}
		if channel != "item" {
			continue
		}
		if !strings.Contains(section.Rows[i]["column_0"], "短视频") {
			return errors.New("video channel mismatch")
		}
		for _, spec := range []struct{ label, field string }{
			{"曝光量/播放量", "exposure_uv"},
			{"场观/5秒完播量/点击量", "click_uv"},
		} {
			value, err := rawCount(row.Metrics[spec.field])
			if err != nil {
				return err
			}
			if err := matchChannelCell(section, i, spec.label, strconv.FormatInt(value, 10)); err != nil {
				return err
			}
		}
		var ratio json.Number
		if err := json.Unmarshal(row.Metrics["ctr"], &ratio); err != nil {
			return err
		}
		value, err := strconv.ParseFloat(ratio.String(), 64)
		if err != nil || math.IsNaN(value) || value < 0 || value > 1 {
			return errors.New("invalid channel rate")
		}
		if err := matchChannelCell(section, i, "点击率/曝光进入率/5秒完播率", strconv.FormatFloat(value*100, 'f', 2, 64)+"%"); err != nil {
			return err
		}
	}
	return nil
}

func matchChannelCell(section *Section, row int, label, want string) error {
	for _, column := range section.Columns {
		if strings.TrimSpace(column.Label) != label {
			continue
		}
		got := strings.ReplaceAll(section.Rows[row][column.Key], " ", "")
		got = strings.ReplaceAll(got, ",", "")
		if got != want {
			return fmt.Errorf("channel %s mismatch", label)
		}
		section.Rows[row][column.Key] = want
		return nil
	}
	return fmt.Errorf("missing channel column %s", label)
}

func reconcileProductRows(section *Section, raw json.RawMessage) error {
	var data struct {
		ProductContentTable json.RawMessage `json:"productContentTable"`
		ProductChannelTable json.RawMessage `json:"productChannelTable"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return err
	}
	// The only verified product response is two empty objects. A nonempty
	// schema must be observed before it can be mapped to visible rows.
	if string(data.ProductContentTable) != "{}" || string(data.ProductChannelTable) != "{}" {
		return errUnknownProductSchema
	}
	if section.Status == "error" {
		*section = Section{Status: "empty", Columns: []Column{{Key: "column_0", Label: "团品"}}, Rows: []map[string]string{}}
	}
	if section.Status != "empty" || len(section.Rows) != 0 {
		return errors.New("product rows mismatch")
	}
	return nil
}

func reconcileStoreRows(section *Section, raw json.RawMessage) error {
	var data struct {
		AccountTable []struct {
			Dimensions map[string]json.RawMessage `json:"dimensions"`
			Metrics    map[string]json.RawMessage `json:"metrics"`
		} `json:"accountTable"`
	}
	if err := json.Unmarshal(raw, &data); err != nil || data.AccountTable == nil {
		return errors.New("account rows")
	}
	if (section.Status != "ok" && section.Status != "empty") || len(section.Rows) != len(data.AccountTable) {
		return errors.New("account row count")
	}
	for i, row := range data.AccountTable {
		var name string
		if err := json.Unmarshal(row.Dimensions["life_account_name"], &name); err != nil || name == "" {
			return errors.New("account name")
		}
		if !strings.Contains(section.Rows[i]["column_0"], name) {
			return errors.New("account name mismatch")
		}
		for key, column := range map[string]string{"clue_uv": "线索次数", "pay_order_cnt": "订单数"} {
			value, err := rawCount(row.Metrics[key])
			if err != nil {
				return err
			}
			for _, col := range section.Columns {
				if col.Label == column {
					shown, err := domCount(section.Rows[i][col.Key])
					if err != nil || shown != value {
						return errors.New("account count mismatch")
					}
					section.Rows[i][col.Key] = strconv.FormatInt(value, 10)
				}
			}
		}
	}
	return nil
}
