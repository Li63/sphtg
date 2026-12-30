package douyinlife

import "testing"

func TestAccountOptionsRequireCompleteOfficialList(t *testing.T) {
	good := []byte(`{"status_code":0,"data":{"relations":[{"douyinUID":"123","douyinNickname":"账号甲"},{"douyinUID":"456","douyinNickname":"账号乙"}],"total":2}}`)
	options, err := parseAccountOptions(good)
	if err != nil || len(options) != 2 || options[0].ID != "123" || options[1].Name != "账号乙" {
		t.Fatalf("options=%+v err=%v", options, err)
	}
	for _, raw := range []string{
		`{"status_code":4000100,"data":{"relations":[],"total":0}}`,
		`{"status_code":0,"data":{"relations":[{"douyinUID":"123","douyinNickname":"账号甲"}],"total":2}}`,
		`{"status_code":0,"data":{"relations":[{"douyinUID":"123","douyinNickname":"相同"},{"douyinUID":"456","douyinNickname":"相同"}],"total":2}}`,
		`{"status_code":0,"data":{"relations":[{"douyinUID":"123","douyinNickname":"账号甲"}],"total":null}}`,
	} {
		if _, err := parseAccountOptions([]byte(raw)); err == nil {
			t.Fatalf("accepted unverified list %s", raw)
		}
	}
}

func TestAccountFilterMatchesExactlyOneUID(t *testing.T) {
	if !validAccountListRequest(`{"page":"1","size":"200","keyword":""}`) {
		t.Fatal("known list request rejected")
	}
	if !validAccountListRequest(`{"page":1,"size":200,"keyword":""}`) {
		t.Fatal("numeric list request rejected")
	}
	if validAccountListRequest(`{"page":"2","size":"200","keyword":""}`) {
		t.Fatal("partial page accepted")
	}
	if validAccountListRequest(`{"page":1,"size":201,"keyword":""}`) {
		t.Fatal("wrong page size accepted")
	}
	if !requestAccountMatch(`{"startTimeMs":"1","endTimeMs":"2"}`, "") {
		t.Fatal("all account request rejected")
	}
	if !requestAccountMatch(`{"douyinUIDs":["123"]}`, "123") {
		t.Fatal("selected account request rejected")
	}
	for _, raw := range []string{
		`{"douyinUIDs":["456"]}`,
		`{"douyinUIDs":["123","456"]}`,
		`{"douyinUIDs":"123"}`,
		`{"douyinUIDs":[]}`,
		`{}`,
	} {
		if requestAccountMatch(raw, "123") {
			t.Fatalf("wrong selected account accepted: %s", raw)
		}
	}
	if requestAccountMatch(`{"douyinUIDs":["123"]}`, "") {
		t.Fatal("selected request accepted as all accounts")
	}
}

func TestAccountListEndpointIsOfficial(t *testing.T) {
	good := "https://life.douyin.com/clue/bff/pc/analysis/common/account?root_life_account_id=root&life_biz_view_id=10"
	if !accountListEndpoint(good) {
		t.Fatal("official endpoint rejected")
	}
	for _, raw := range []string{
		"https://life.douyin.com.evil.test/clue/bff/pc/analysis/common/account?root_life_account_id=root&life_biz_view_id=10",
		"https://life.douyin.com/clue/bff/pc/analysis/common/account?life_biz_view_id=10",
	} {
		if accountListEndpoint(raw) {
			t.Fatalf("untrusted endpoint accepted: %s", raw)
		}
	}
}
