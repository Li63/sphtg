package douyinlife

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

const statsPathPrefix = "/clue/bff/pc/analysis/insight/"

var statsEndpoints = map[string]string{
	"overview":      "outcome",
	"flow-overview": "traffic",
	"flow-table":    "channels",
	"product-table": "products",
	"account-table": "stores",
}

type xhrResponse struct {
	Section    string
	HTTPStatus int
	OK         bool
	Data       json.RawMessage
}

type pendingXHR struct {
	Section    string
	HTTPStatus int
}

// Capture observes only five confirmed, read-only statistics responses from
// the official page. It retains only validated statistics data in memory
// until this read ends. It never retains headers, cookies, or URL query values.
type Capture struct {
	mu                     sync.Mutex
	groupID                string
	accountID              string
	listRequests           map[proto.NetworkRequestID]bool
	listPending            map[proto.NetworkRequestID]bool
	accountOptions         []Account
	accountOptionsVerified bool
	accountRequests        map[proto.NetworkRequestID]bool
	accountPending         map[proto.NetworkRequestID]bool
	accountVerified        bool
	authStatus             int
	requests               map[proto.NetworkRequestID]bool
	pending                map[proto.NetworkRequestID]pendingXHR
	responses              map[string]xhrResponse
}

func endpointSection(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Hostname() != "life.douyin.com" ||
		u.Port() != "" || !strings.HasPrefix(u.Path, statsPathPrefix) ||
		u.Query().Get("life_biz_view_id") != "10" ||
		u.Query().Get("root_life_account_id") == "" ||
		len(u.Query()["life_account_biz_ids"]) != 1 {
		return ""
	}
	suffix := strings.TrimPrefix(u.Path, statsPathPrefix)
	return statsEndpoints[suffix]
}

func accountDetailForGroup(rawURL, groupID string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	query := u.Query()
	return u.Scheme == "https" && u.Hostname() == "life.douyin.com" &&
		u.Port() == "" && u.Path == "/life/gate/v1/account/detail" &&
		len(query["accountId"]) == 1 && query.Get("accountId") == groupID &&
		len(query["groupId"]) == 1 && query.Get("groupId") == groupID &&
		query.Get("life_biz_view_id") == "10" && len(query["life_account_biz_ids"]) == 1
}

func accountListEndpoint(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && u.Scheme == "https" && u.Hostname() == "life.douyin.com" && u.Port() == "" &&
		u.Path == "/clue/bff/pc/analysis/common/account" && u.Query().Get("life_biz_view_id") == "10" &&
		u.Query().Get("root_life_account_id") != ""
}

func StartCapture(page *rod.Page, groupID, startDate, endDate, accountID string) (*Capture, error) {
	if err := (proto.NetworkEnable{}).Call(page); err != nil {
		return nil, err
	}
	c := &Capture{groupID: groupID, accountID: accountID, listRequests: map[proto.NetworkRequestID]bool{}, listPending: map[proto.NetworkRequestID]bool{}, accountRequests: map[proto.NetworkRequestID]bool{}, accountPending: map[proto.NetworkRequestID]bool{}, requests: map[proto.NetworkRequestID]bool{}, pending: map[proto.NetworkRequestID]pendingXHR{}, responses: map[string]xhrResponse{}}
	wait := page.EachEvent(
		func(e *proto.NetworkRequestWillBeSent) {
			if e.Request == nil {
				return
			}
			if accountDetailForGroup(e.Request.URL, c.groupID) && e.Request.Method == "GET" {
				c.mu.Lock()
				c.accountRequests[e.RequestID] = true
				c.mu.Unlock()
			}
			if accountListEndpoint(e.Request.URL) && e.Request.Method == "POST" {
				postData := e.Request.PostData
				if postData == "" {
					if body, err := (proto.NetworkGetRequestPostData{RequestID: e.RequestID}).Call(page.Timeout(3 * time.Second)); err == nil && body != nil {
						postData = body.PostData
					}
				}
				if validAccountListRequest(postData) {
					c.mu.Lock()
					c.listRequests[e.RequestID] = true
					c.mu.Unlock()
				}
			}
			if endpointSection(e.Request.URL) == "" {
				return
			}
			postData := e.Request.PostData
			if postData == "" {
				if body, err := (proto.NetworkGetRequestPostData{RequestID: e.RequestID}).Call(page.Timeout(3 * time.Second)); err == nil && body != nil {
					postData = body.PostData
				}
			}
			valid := e.Request.Method == "POST" && (startDate == "" || requestDateMatch(postData, startDate, endDate)) && requestAccountMatch(postData, accountID)
			c.mu.Lock()
			c.requests[e.RequestID] = valid
			c.mu.Unlock()
		},
		func(e *proto.NetworkResponseReceived) {
			if e.Response == nil || (e.Type != proto.NetworkResourceTypeXHR && e.Type != proto.NetworkResourceTypeFetch) {
				return
			}
			c.mu.Lock()
			if c.accountRequests[e.RequestID] && accountDetailForGroup(e.Response.URL, c.groupID) && (e.Response.Status == 401 || e.Response.Status == 403) {
				c.authStatus = e.Response.Status
			}
			if c.accountRequests[e.RequestID] && accountDetailForGroup(e.Response.URL, c.groupID) && e.Response.Status >= 200 && e.Response.Status < 300 {
				c.accountPending[e.RequestID] = true
			}
			if c.listRequests[e.RequestID] && accountListEndpoint(e.Response.URL) && e.Response.Status >= 200 && e.Response.Status < 300 {
				c.listPending[e.RequestID] = true
			}
			c.mu.Unlock()
			section := endpointSection(e.Response.URL)
			if section == "" {
				return
			}
			c.mu.Lock()
			if c.requests[e.RequestID] {
				if e.Response.Status == 401 || e.Response.Status == 403 {
					c.authStatus = e.Response.Status
				}
				c.pending[e.RequestID] = pendingXHR{Section: section, HTTPStatus: e.Response.Status}
			}
			c.mu.Unlock()
		},
		func(e *proto.NetworkLoadingFinished) {
			c.mu.Lock()
			accountPending := c.accountPending[e.RequestID]
			delete(c.accountPending, e.RequestID)
			delete(c.accountRequests, e.RequestID)
			listPending := c.listPending[e.RequestID]
			delete(c.listPending, e.RequestID)
			delete(c.listRequests, e.RequestID)
			pending, ok := c.pending[e.RequestID]
			delete(c.pending, e.RequestID)
			delete(c.requests, e.RequestID)
			c.mu.Unlock()
			if accountPending {
				body, err := (proto.NetworkGetResponseBody{RequestID: e.RequestID}).Call(page)
				if err == nil && body != nil && !body.Base64Encoded && len(body.Body) <= 1<<20 {
					valid, expired := accountDetailStatus([]byte(body.Body), c.groupID)
					c.mu.Lock()
					if valid {
						c.accountVerified = true
					}
					if expired {
						c.authStatus = 401
					}
					c.mu.Unlock()
				}
			}
			if listPending {
				body, err := (proto.NetworkGetResponseBody{RequestID: e.RequestID}).Call(page)
				if err == nil && body != nil && !body.Base64Encoded && len(body.Body) <= 1<<20 {
					if options, parseErr := parseAccountOptions([]byte(body.Body)); parseErr == nil {
						c.mu.Lock()
						c.accountOptions = options
						c.accountOptionsVerified = true
						c.mu.Unlock()
					}
				}
			}
			if !ok {
				return
			}
			result := xhrResponse{Section: pending.Section, HTTPStatus: pending.HTTPStatus}
			if pending.HTTPStatus >= 200 && pending.HTTPStatus < 300 {
				body, err := (proto.NetworkGetResponseBody{RequestID: e.RequestID}).Call(page)
				if err == nil && body != nil && !body.Base64Encoded && len(body.Body) <= 4<<20 {
					result.OK = validStatsResponse(pending.Section, []byte(body.Body))
					if result.OK {
						var envelope struct {
							Data json.RawMessage `json:"data"`
						}
						if json.Unmarshal([]byte(body.Body), &envelope) == nil {
							result.Data = envelope.Data
						}
					}
				}
			}
			c.mu.Lock()
			c.responses[pending.Section] = result
			c.mu.Unlock()
		},
		func(e *proto.NetworkLoadingFailed) {
			c.mu.Lock()
			delete(c.accountPending, e.RequestID)
			delete(c.accountRequests, e.RequestID)
			delete(c.listPending, e.RequestID)
			delete(c.listRequests, e.RequestID)
			delete(c.requests, e.RequestID)
			if pending, ok := c.pending[e.RequestID]; ok {
				c.responses[pending.Section] = xhrResponse{Section: pending.Section}
				delete(c.pending, e.RequestID)
			}
			c.mu.Unlock()
		},
	)
	go wait()
	return c, nil
}

func (c *Capture) AccountOptions() ([]Account, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.accountOptionsVerified {
		return nil, false
	}
	return append([]Account(nil), c.accountOptions...), true
}

func (c *Capture) WaitForAccountOptions(timeout time.Duration) ([]Account, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if options, ok := c.AccountOptions(); ok {
			return options, true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return c.AccountOptions()
}

func (c *Capture) AccountVerified() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.accountVerified
}

// A successful transport and business status must still identify the merchant
// in both identity fields returned by the official account detail endpoint.
func accountDetailStatus(raw []byte, groupID string) (valid, expired bool) {
	var envelope struct {
		StatusCode *int `json:"status_code"`
		Data       struct {
			AccountID json.RawMessage `json:"account_id"`
			GroupID   json.RawMessage `json:"group_id"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.StatusCode == nil {
		return false, false
	}
	if *envelope.StatusCode == 4000100 {
		return false, true
	}
	if *envelope.StatusCode != 0 {
		return false, false
	}
	accountID, accountErr := accountIDValue(envelope.Data.AccountID)
	responseGroupID, groupErr := accountIDValue(envelope.Data.GroupID)
	return accountErr == nil && groupErr == nil && accountID == groupID && responseGroupID == groupID, false
}

func (c *Capture) AuthStatus() int { c.mu.Lock(); defer c.mu.Unlock(); return c.authStatus }

func (c *Capture) WaitForAccount(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if c.AccountVerified() {
			return true
		}
		if c.AuthStatus() != 0 {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
	return c.AccountVerified()
}

func requestDateMatch(postData, startDate, endDate string) bool {
	var body struct {
		StartTimeMs json.RawMessage `json:"startTimeMs"`
		EndTimeMs   json.RawMessage `json:"endTimeMs"`
	}
	if json.Unmarshal([]byte(postData), &body) != nil {
		return false
	}
	startMs, startErr := parseMillis(body.StartTimeMs)
	endMs, endErr := parseMillis(body.EndTimeMs)
	if startErr != nil || endErr != nil || startMs <= 0 || endMs < startMs {
		return false
	}
	loc := time.FixedZone("Asia/Shanghai", 8*3600)
	selectedStart, firstErr := time.ParseInLocation("2006-01-02", startDate, loc)
	selectedEnd, lastErr := time.ParseInLocation("2006-01-02", endDate, loc)
	if firstErr != nil || lastErr != nil {
		return false
	}
	return startMs == selectedStart.UnixMilli() && endMs == selectedEnd.AddDate(0, 0, 1).UnixMilli()-1
}

func parseMillis(raw json.RawMessage) (int64, error) {
	var text string
	if len(raw) > 0 && raw[0] == '"' {
		if err := json.Unmarshal(raw, &text); err != nil {
			return 0, err
		}
	} else {
		text = string(raw)
	}
	return strconv.ParseInt(text, 10, 64)
}

func validStatsResponse(section string, raw []byte) bool {
	var envelope struct {
		StatusCode *int            `json:"status_code"`
		Data       json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.StatusCode == nil || *envelope.StatusCode != 0 || len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return false
	}
	if section == "outcome" {
		var data struct {
			StatRows []struct {
				Metrics map[string]json.RawMessage `json:"metrics"`
			} `json:"statRows"`
		}
		if json.Unmarshal(envelope.Data, &data) != nil || len(data.StatRows) == 0 {
			return false
		}
		for _, key := range []string{
			"clue_pv", "clue_total_cost", "clue_uv", "clue_uv_ad", "clue_uv_nature", "clue_valid",
			"gmv_all", "gmv_refund", "gmv_verified", "order_cnt", "order_uv", "price_zone_--",
			"stat_cost", "trade_total_cost",
		} {
			if value, ok := data.StatRows[0].Metrics[key]; !ok || len(value) == 0 || string(value) == "null" {
				return false
			}
		}
	}
	if section == "traffic" {
		var data map[string]struct {
			Metrics map[string]json.RawMessage `json:"metrics"`
		}
		if json.Unmarshal(envelope.Data, &data) != nil {
			return false
		}
		required := map[string][]string{
			"appeal":   {"consult_receive_message_uv", "item_play_finish", "item_play_finish_5s", "item_play_finish_5s_rate", "item_play_finish_rate", "live_watch_enter_rate", "live_watch_uv", "poi_click_pv", "poi_click_uv"},
			"clue":     {"clue_uv_ad", "clue_uv_chat", "clue_uv_item", "clue_uv_live", "clue_uv_order", "consult_receive_message_clue_rate"},
			"exposure": {"item_play_pv", "item_play_uv", "live_show_pv", "live_show_uv", "search_show_pv", "search_show_uv"},
			"trade":    {"ad_gmv_all", "ad_gmv_rate", "ad_order_all", "ad_order_rate", "item_gmv_all", "item_gmv_rate", "item_order_all", "item_order_rate", "live_gmv_all", "live_gmv_rate", "live_order_all", "live_order_rate"},
		}
		for group, keys := range required {
			row, ok := data[group]
			if !ok {
				return false
			}
			for _, key := range keys {
				if value, ok := row.Metrics[key]; !ok || len(value) == 0 || string(value) == "null" {
					return false
				}
			}
		}
	}
	if section == "channels" {
		var data struct {
			FlowChannelTable []struct {
				Dimensions map[string]json.RawMessage `json:"dimensions"`
				Metrics    map[string]json.RawMessage `json:"metrics"`
			} `json:"flowChannelTable"`
		}
		if json.Unmarshal(envelope.Data, &data) != nil || data.FlowChannelTable == nil {
			return false
		}
		for _, row := range data.FlowChannelTable {
			if len(row.Dimensions["channel"]) == 0 {
				return false
			}
			for _, key := range []string{
				"ad_clue_uv", "ad_clue_uv_rate", "ad_pay_gmv_all", "ad_pay_gmv_all_rate",
				"ad_pay_order_cnt", "ad_pay_order_cnt_rate", "click_uv", "clue_uv", "clue_uv_rate",
				"ctr", "cvr", "exposure_uv", "pay_gmv_all", "pay_gmv_all_rate",
				"pay_order_cnt", "pay_order_cnt_rate", "stat_cost", "stat_cost_rate",
			} {
				if value, ok := row.Metrics[key]; !ok || len(value) == 0 || string(value) == "null" {
					return false
				}
			}
		}
	}
	if section == "products" {
		var data map[string]json.RawMessage
		if json.Unmarshal(envelope.Data, &data) != nil {
			return false
		}
		for _, key := range []string{"productContentTable", "productChannelTable"} {
			value, ok := data[key]
			if !ok || len(value) == 0 || string(value) == "null" {
				return false
			}
			// The observed empty merchant uses {} for both tables. Nonempty
			// shapes are not inferred; their visible DOM remains authoritative.
			if value[0] != '{' && value[0] != '[' {
				return false
			}
		}
	}
	if section == "stores" {
		var data struct {
			AccountTable []struct {
				Dimensions map[string]json.RawMessage `json:"dimensions"`
				Metrics    map[string]json.RawMessage `json:"metrics"`
			} `json:"accountTable"`
		}
		if json.Unmarshal(envelope.Data, &data) != nil || data.AccountTable == nil {
			return false
		}
		for _, row := range data.AccountTable {
			for _, key := range []string{"life_account_id", "life_account_name"} {
				if value, ok := row.Dimensions[key]; !ok || len(value) == 0 || string(value) == "null" {
					return false
				}
			}
			for _, key := range []string{"ad_pay_gmv_all", "clue_uv", "pay_gmv_all", "pay_order_cnt", "stat_cost"} {
				if value, ok := row.Metrics[key]; !ok || len(value) == 0 || string(value) == "null" {
					return false
				}
			}
		}
	}
	return true
}

func (c *Capture) Reset() {
	c.mu.Lock()
	c.requests = map[proto.NetworkRequestID]bool{}
	c.pending = map[proto.NetworkRequestID]pendingXHR{}
	c.responses = map[string]xhrResponse{}
	c.mu.Unlock()
}

func (c *Capture) Results() map[string]xhrResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]xhrResponse, len(c.responses))
	for k, v := range c.responses {
		out[k] = v
	}
	return out
}

func (c *Capture) WaitForAll(timeout time.Duration) map[string]xhrResponse {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		results := c.Results()
		if len(results) == len(statsEndpoints) {
			return results
		}
		time.Sleep(100 * time.Millisecond)
	}
	return c.Results()
}
