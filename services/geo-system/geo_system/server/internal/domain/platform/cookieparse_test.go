package platform

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// 截短的真实 Cookie-Editor 导出(toutiao),用户实际粘贴的格式。
// 字段含 httpOnly/expirationDate(驼峰),sameSite 可能为 null,
// secure/session/storeId 字段直接忽略不要求。
const toutiaoCookieEditorJSON = `[
  {"domain":".toutiao.com","expirationDate":1783585128.77,"httpOnly":true,
   "name":"sessionid","path":"/","secure":false,"value":"abc123"},
  {"domain":".toutiao.com","expirationDate":1783585128.78,"httpOnly":true,
   "name":"sid_tt","path":"/","secure":false,"value":"abc123"},
  {"domain":".toutiao.com","expirationDate":1811309777.63,"httpOnly":true,
   "name":"ttwid","path":"/","sameSite":"no_restriction","secure":true,
   "value":"1%7C...%7C..."},
  {"domain":"www.toutiao.com","expirationDate":1806398472.51,
   "name":"csrftoken","path":"/","value":"9013c74b"},
  {"domain":"www.toutiao.com","expirationDate":1811309778,
   "name":"tt_scid","path":"/","value":"JzxfvRQ.FYI"}
]`

func TestParseCookieInput_CookieEditorArray(t *testing.T) {
	cb, err := ParseCookieInput([]byte(toutiaoCookieEditorJSON))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(cb.Cookies) != 5 {
		t.Fatalf("want 5 cookies, got %d", len(cb.Cookies))
	}
	// .toutiao.com 出现 3 次,www.toutiao.com 出现 2 次 → bundle.Domain 取 .toutiao.com
	if cb.Domain != ".toutiao.com" {
		t.Errorf("want bundle.Domain=.toutiao.com, got %q", cb.Domain)
	}
	// expires_at 取最大 expirationDate 对应时刻(1811309778 ≈ 2027-...)
	wantExp := time.Unix(1811309778, 0)
	if !cb.ExpiresAt.Equal(wantExp) {
		t.Errorf("want ExpiresAt=%v, got %v", wantExp, cb.ExpiresAt)
	}
	// 字段映射:httpOnly → HttpOnly,secure → Secure
	byName := indexByName(cb.Cookies)
	if c := byName["sessionid"]; !c.HttpOnly || c.Secure {
		t.Errorf("sessionid: want HttpOnly=true Secure=false, got %+v", c)
	}
	if c := byName["ttwid"]; !c.HttpOnly || !c.Secure {
		t.Errorf("ttwid: want HttpOnly=true Secure=true, got %+v", c)
	}
	if c := byName["sessionid"]; c.Value != "abc123" {
		t.Errorf("sessionid value lost: %q", c.Value)
	}
	if c := byName["sessionid"]; c.Path != "/" {
		t.Errorf("sessionid path: %q", c.Path)
	}
}

func TestParseCookieInput_CookieBundleObject(t *testing.T) {
	raw := `{
		"domain": ".example.com",
		"cookies": [
			{"name":"sid","value":"v1","domain":".example.com","path":"/","http_only":true},
			{"name":"track","value":"v2","domain":".example.com","path":"/","secure":true}
		],
		"local_storage": {"theme":"dark"}
	}`
	cb, err := ParseCookieInput([]byte(raw))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if cb.Domain != ".example.com" || len(cb.Cookies) != 2 {
		t.Fatalf("unexpected bundle: %+v", cb)
	}
	if cb.LocalStorage["theme"] != "dark" {
		t.Errorf("local_storage lost: %+v", cb.LocalStorage)
	}
}

func TestParseCookieInput_CookieBundleV2(t *testing.T) {
	raw := `{
		"schema_version": 2,
		"domain": ".example.com",
		"primary_origin": "https://app.example.com",
		"cookies": [{
			"name":"sid","value":"v1","domain":".example.com","path":"/",
			"http_only":true,"same_site":"Lax","expires":1811309778,
			"partition_key":"https://example.com"
		}],
		"origins": [{
			"origin":"https://app.example.com",
			"local_storage":{"access_token":"secret"},
			"session_storage":{"csrf":"token"}
		}]
	}`
	cb, err := ParseCookieInput([]byte(raw))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if cb.SchemaVersion != 2 || cb.PrimaryOrigin != "https://app.example.com" || len(cb.Origins) != 1 {
		t.Fatalf("unexpected v2 bundle: %+v", cb)
	}
	if got := cb.Cookies[0]; got.SameSite != "Lax" || got.Expires != 1811309778 || got.PartitionKey == "" {
		t.Fatalf("cookie attributes lost: %+v", got)
	}
	local, session := cb.StorageForOrigin("https://app.example.com/")
	if local["access_token"] != "secret" || session["csrf"] != "token" {
		t.Fatalf("origin storage lost: local=%v session=%v", local, session)
	}
}

func TestCookieBundleStorageForOriginFallsBackToV1(t *testing.T) {
	cb := CookieBundle{
		LocalStorage:   map[string]string{"legacy": "local"},
		SessionStorage: map[string]string{"legacy": "session"},
	}
	local, session := cb.StorageForOrigin("https://unknown.example.com")
	if local["legacy"] != "local" || session["legacy"] != "session" {
		t.Fatalf("v1 storage fallback lost: local=%v session=%v", local, session)
	}
}

func TestCookieBundleStorageForOriginRestrictsV2RootMirrorToPrimaryOrigin(t *testing.T) {
	cb := CookieBundle{
		SchemaVersion:  2,
		PrimaryOrigin:  "HTTPS://AUTH.EXAMPLE.COM:443/login",
		LocalStorage:   map[string]string{"access_token": "primary-only"},
		SessionStorage: map[string]string{"csrf": "primary-only"},
	}
	local, session := cb.StorageForOrigin("https://auth.example.com/")
	if local["access_token"] != "primary-only" || session["csrf"] != "primary-only" {
		t.Fatalf("canonical primary origin did not receive root mirror: local=%v session=%v", local, session)
	}

	local, session = cb.StorageForOrigin("https://chat.example.com")
	if len(local) != 0 || len(session) != 0 {
		t.Fatalf("v2 root mirror leaked across origins: local=%v session=%v", local, session)
	}
}

func TestCookieBundleStorageForOriginPrefersExactV2OriginOverPrimaryMirror(t *testing.T) {
	cb := CookieBundle{
		SchemaVersion: 2,
		PrimaryOrigin: "https://auth.example.com",
		LocalStorage:  map[string]string{"token": "auth"},
		Origins: []StorageOrigin{{
			Origin:       "HTTPS://CHAT.EXAMPLE.COM:443/path",
			LocalStorage: map[string]string{"token": "chat"},
		}},
	}
	local, _ := cb.StorageForOrigin("https://chat.example.com/")
	if local["token"] != "chat" {
		t.Fatalf("exact origin-scoped storage was not selected: %v", local)
	}
}

func TestParseCookieInput_SnakeCaseArray(t *testing.T) {
	raw := `[
		{"name":"a","value":"1","domain":".x.com","path":"/","http_only":true,"secure":false},
		{"name":"b","value":"2","domain":".x.com","path":"/","http_only":false,"secure":true}
	]`
	cb, err := ParseCookieInput([]byte(raw))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(cb.Cookies) != 2 {
		t.Fatalf("want 2 cookies, got %d", len(cb.Cookies))
	}
	byName := indexByName(cb.Cookies)
	if !byName["a"].HttpOnly || byName["a"].Secure {
		t.Errorf("snake http_only mapping failed: %+v", byName["a"])
	}
	if byName["b"].HttpOnly || !byName["b"].Secure {
		t.Errorf("snake secure mapping failed: %+v", byName["b"])
	}
}

func TestParseCookieInput_Errors(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		wantSnip string
	}{
		{"empty", "", "为空"},
		{"whitespace_only", "   \n\t  ", "为空"},
		// 纯文本无 '=' → 走 KV 文本分支但解析不出任何 cookie(扩展后不再报"无法识别格式")
		{"not_json", "hello world", "识别出任何 cookie"},
		{"bad_object", `{"cookies": "not-an-array"}`, "解析 CookieBundle"},
		{"bad_array", `[{"name": ]`, "解析 cookie 数组"},
		{"empty_array", `[]`, "识别出任何 cookie"},
		{"array_no_name", `[{"value":"x"},{"domain":".x.com"}]`, "识别出任何 cookie"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseCookieInput([]byte(c.input))
			if err == nil {
				t.Fatalf("want error containing %q, got nil", c.wantSnip)
			}
			if !strings.Contains(err.Error(), c.wantSnip) {
				t.Errorf("err = %v, want contain %q", err, c.wantSnip)
			}
		})
	}
}

func TestParseCookieInput_SkipsIncompleteEntries(t *testing.T) {
	// 杂质数组:有些条目缺 name → 跳过而不是整段 fail。
	raw := `[
		{"name":"keep","value":"v","domain":".x.com"},
		{"value":"no_name_skip","domain":".x.com"},
		{"name":"","value":"empty_name_skip"},
		{"name":"keep2","value":"v2","domain":".x.com"}
	]`
	cb, err := ParseCookieInput([]byte(raw))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(cb.Cookies) != 2 {
		t.Fatalf("want 2 cookies after skipping junk, got %d (%+v)", len(cb.Cookies), cb.Cookies)
	}
}

func TestParseCookieInput_RoundTripMarshalable(t *testing.T) {
	// 解析完的 bundle 必须能 marshal → unmarshal 回 CookieBundle 不丢字段。
	// 这是 service.go 把"解析后重新 marshal 入库"的依赖前提。
	cb, err := ParseCookieInput([]byte(toutiaoCookieEditorJSON))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	raw, err := json.Marshal(cb)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back CookieBundle
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("round-trip unmarshal: %v (raw=%s)", err, raw)
	}
	if len(back.Cookies) != len(cb.Cookies) || back.Domain != cb.Domain {
		t.Errorf("round-trip lost data: before=%+v after=%+v", cb, back)
	}
}

// ── 需求2 扩展:纯文本/平台主域兜底 ───────────────────────────────

func TestParseCookieInputForPlatform_DocumentCookieString(t *testing.T) {
	// 浏览器控制台 document.cookie 复制(无 per-cookie 域名),用平台主域兜底。
	raw := "BDUSS=abc123; BAIDUID=ZZZ; H_PS_PSSID=999"
	cb, err := ParseCookieInputForPlatform([]byte(raw), "https://baijiahao.baidu.com/builder/rc/home")
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(cb.Cookies) != 3 {
		t.Fatalf("want 3 cookies, got %d (%+v)", len(cb.Cookies), cb.Cookies)
	}
	if cb.Domain != ".baidu.com" {
		t.Errorf("want bundle.Domain=.baidu.com (registrable), got %q", cb.Domain)
	}
	byName := indexByName(cb.Cookies)
	if c := byName["BDUSS"]; c.Value != "abc123" || c.Domain != ".baidu.com" || c.Path != "/" || !c.Secure {
		t.Errorf("BDUSS backfill wrong: %+v", c)
	}
}

func TestParseCookieInputForPlatform_SingleToken(t *testing.T) {
	cb, err := ParseCookieInputForPlatform([]byte("z_c0=2|1:0|10:xxx"), "https://www.zhihu.com")
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(cb.Cookies) != 1 {
		t.Fatalf("want 1 cookie, got %d", len(cb.Cookies))
	}
	c := cb.Cookies[0]
	// value 里含 '=' 之外的 '|' 不应被截断;只按第一个 '=' 切名/值
	if c.Name != "z_c0" || c.Value != "2|1:0|10:xxx" || c.Domain != ".zhihu.com" {
		t.Errorf("single token wrong: %+v", c)
	}
}

func TestParseCookieInputForPlatform_Netscape(t *testing.T) {
	// 标准 Netscape cookies.txt;含 #HttpOnly_ 前缀有效行。
	raw := "# Netscape HTTP Cookie File\n" +
		".toutiao.com\tTRUE\t/\tFALSE\t1811309778\tsessionid\tsess123\n" +
		"#HttpOnly_.toutiao.com\tTRUE\t/\tTRUE\t1811309778\tsid_tt\tsid456\n"
	cb, err := ParseCookieInputForPlatform([]byte(raw), "https://mp.toutiao.com")
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(cb.Cookies) != 2 {
		t.Fatalf("want 2 cookies, got %d (%+v)", len(cb.Cookies), cb.Cookies)
	}
	byName := indexByName(cb.Cookies)
	if c := byName["sessionid"]; c.Value != "sess123" || c.HttpOnly {
		t.Errorf("sessionid wrong: %+v", c)
	}
	if c := byName["sid_tt"]; c.Value != "sid456" || !c.HttpOnly || !c.Secure {
		t.Errorf("sid_tt (#HttpOnly_) wrong: %+v", c)
	}
	if !cb.ExpiresAt.Equal(time.Unix(1811309778, 0)) {
		t.Errorf("expires_at wrong: %v", cb.ExpiresAt)
	}
}

func TestParseCookieInputForPlatform_FlatJSONMap(t *testing.T) {
	// document.cookie 被复制成 JSON 形态 {name:value}(无 cookies 键)→ 当扁平 map。
	cb, err := ParseCookieInputForPlatform([]byte(`{"a":"1","b":"2"}`), "https://example.com")
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(cb.Cookies) != 2 {
		t.Fatalf("want 2 cookies, got %d", len(cb.Cookies))
	}
	if cb.Domain != ".example.com" {
		t.Errorf("want .example.com, got %q", cb.Domain)
	}
}

func TestParseCookieInputForPlatform_JSONKeepsOwnDomain(t *testing.T) {
	// 带 per-cookie 域名的 JSON 不应被 defaultDomain 覆盖。
	cb, err := ParseCookieInputForPlatform([]byte(toutiaoCookieEditorJSON), "https://other.example.org")
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if cb.Domain != ".toutiao.com" {
		t.Errorf("JSON 自带域名被覆盖: got %q", cb.Domain)
	}
	if c := indexByName(cb.Cookies)["sessionid"]; c.Domain != ".toutiao.com" {
		t.Errorf("cookie 自带域名被覆盖: %+v", c)
	}
}

func TestRegistrableCookieDomain(t *testing.T) {
	cases := map[string]string{
		"https://baijiahao.baidu.com/x":   ".baidu.com",
		"https://www.zhihu.com":           ".zhihu.com",
		"mp.weixin.qq.com":                ".qq.com",
		"https://creator.xiaohongshu.com": ".xiaohongshu.com",
		"":                                "",
	}
	for in, want := range cases {
		if got := RegistrableCookieDomain(in); got != want {
			t.Errorf("RegistrableCookieDomain(%q)=%q want %q", in, got, want)
		}
	}
}

func indexByName(cs []Cookie) map[string]Cookie {
	m := make(map[string]Cookie, len(cs))
	for _, c := range cs {
		m[c.Name] = c
	}
	return m
}
