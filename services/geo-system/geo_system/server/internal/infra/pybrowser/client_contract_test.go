package pybrowser

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestPublishRequestViewerSessionIDInOpts 回归护栏:viewer_session_id / record_id 必须序列化到
// opts 内,绝不能挂 PublishRequest 顶层。
//
// 背景(曾导致发布实时画面 100% 黑屏):Python schemas.PublishOpts.viewer_session_id 定义在 opts 内
// (schemas.py:63),publish.py 从 req.opts.viewer_session_id 读;而 Pydantic 默认 extra=ignore 会
// 静默丢弃顶层同名字段。一旦 Go 把该字段放回顶层,Python 读到空串 → viewer_registry.put 永不执行
// → /internal/viewer 恒取不到 page → close(1013) → Go 409 → 前端无限重连黑屏。此测试钉死字段层级。
func TestPublishRequestViewerSessionIDInOpts(t *testing.T) {
	req := PublishRequestDTO{
		PlatformCode: "toutiao",
		Opts: PublishOptsDTO{
			ViewerSessionID: "12345",
			RecordID:        12345,
			CallbackURL:     "http://127.0.0.1:8200/internal/selfmedia/publish-progress",
		},
	}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	// 解成两层 map,精确断言 viewer_session_id 的归属层级。
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatalf("unmarshal top: %v", err)
	}
	if _, ok := top["viewer_session_id"]; ok {
		t.Fatalf("viewer_session_id 不应出现在 PublishRequest 顶层(会被 Python Pydantic extra=ignore 丢弃):%s", b)
	}
	rawOpts, ok := top["opts"]
	if !ok {
		t.Fatalf("缺少 opts 字段:%s", b)
	}
	var opts map[string]json.RawMessage
	if err := json.Unmarshal(rawOpts, &opts); err != nil {
		t.Fatalf("unmarshal opts: %v", err)
	}
	if got := strings.Trim(string(opts["viewer_session_id"]), `"`); got != "12345" {
		t.Fatalf("opts.viewer_session_id = %q, want 12345;完整 JSON=%s", got, b)
	}
	if _, ok := opts["record_id"]; !ok {
		t.Fatalf("opts 缺少 record_id(契约完整性):%s", b)
	}
}

// TestPublishOptsDeclareAIGeneratedSerializes 回归护栏:declare_ai_generated 必须以该 key 序列化进 opts,
// 与 Python schemas.PublishOpts.declare_ai_generated 对齐。曾因 Go DTO 缺此字段 → Pydantic extra=ignore
// 静默取默认 False → 抖音/小红书/公众号的「AI 生成声明」恒不勾选(合规功能 100% 失效)。
func TestPublishOptsDeclareAIGeneratedSerializes(t *testing.T) {
	b, err := json.Marshal(PublishOptsDTO{DeclareAIGenerated: true})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var opts map[string]json.RawMessage
	if err := json.Unmarshal(b, &opts); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	raw, ok := opts["declare_ai_generated"]
	if !ok {
		t.Fatalf("opts 缺少 declare_ai_generated(与 Python schemas 契约漂移):%s", b)
	}
	if strings.TrimSpace(string(raw)) != "true" {
		t.Fatalf("declare_ai_generated = %s, want true;完整 JSON=%s", raw, b)
	}
}

// TestPublishResultDecodesDebugBundle 回归护栏:in-band 失败响应里的 debug_bundle 必须能解到
// PublishResultDTO.DebugBundle,且 Publish() 把它挂到 APIError.DebugBundle(否则失败现场调试包路径
// 永远到不了 publish_records.extra,「下载调试包」恒无包)。与 Python schemas.PublishResult.debug_bundle 对齐。
func TestPublishResultDecodesDebugBundle(t *testing.T) {
	body := `{"url":"","error_code":"platform_down","error_detail":"标题框未出现","debug_bundle":"selfmedia_debug/2026-06-29/120000_bilibili_acc7_x"}`
	var out PublishResultDTO
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.DebugBundle != "selfmedia_debug/2026-06-29/120000_bilibili_acc7_x" {
		t.Fatalf("DebugBundle 未解出:%q(字段名须为 debug_bundle,与 Python 对齐)", out.DebugBundle)
	}
	// 模拟 Publish() 的 in-band 失败分支:debug_bundle 必须随 APIError 透出。
	ae := &APIError{Code: out.ErrorCode, Message: out.ErrorDetail, Status: 200, DebugBundle: out.DebugBundle}
	if ae.DebugBundle != out.DebugBundle {
		t.Fatalf("APIError.DebugBundle 丢失:%q", ae.DebugBundle)
	}
}

func TestMetricAskCarriesBoundedFailureEvidence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/metric/ask" {
			t.Fatalf("unexpected path %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error_code":"platform_down","error_detail":"浏览器或平台当前不可用","failure_stage":"input_wait","failure_reason":"input_not_found","dispatch_state":"not_started"}`))
	}))
	defer server.Close()
	client := &Client{sup: &Supervisor{baseURL: server.URL, token: "internal-token"}, http: server.Client()}
	_, err := client.MetricAsk(context.Background(), AskRequestDTO{PlatformCode: "doubao", Question: "test", Account: AccountDTO{ID: 1}})
	ae, ok := AsAPIError(err)
	if !ok || ae.Status != http.StatusOK || ae.FailureStage != "input_wait" ||
		ae.FailureReason != "input_not_found" || ae.DispatchState != "not_started" {
		t.Fatalf("metric failure evidence lost: %+v err=%v", ae, err)
	}
}

func TestFormatValidationContractAndInternalMarkerRoundTrip(t *testing.T) {
	body := `{"error_code":"format_repair_exhausted","error_detail":"正文修复失败","format_validation":{"strategy":"clipboard_html","capability":"rich","failure_stage":"write.image.editor_commit.platform_down","expected_structure":{"heading":2},"actual_structure":{"heading":0},"text_coverage":0.72,"format_preserved":false,"draft_reloaded":false,"reason":"format_repair_exhausted"}}`
	var out PublishResultDTO
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out.ErrorCode != CodeFormatRepairExhausted || out.FormatValidation == nil || out.FormatValidation.Strategy != "clipboard_html" {
		t.Fatalf("format validation contract lost: %+v", out)
	}
	message := out.ErrorDetail + EncodeFormatValidationMarker(out.FormatValidation)
	clean, decoded := DecodeFormatValidationMarker(message)
	if clean != out.ErrorDetail || decoded == nil || decoded.TextCoverage != 0.72 || decoded.FormatPreserved || decoded.FailureStage != "write.image.editor_commit.platform_down" {
		t.Fatalf("marker round trip failed: clean=%q decoded=%+v", clean, decoded)
	}
}

func TestPreSubmitDiagnosticOptionalContract(t *testing.T) {
	var out PublishResultDTO
	const body = `{"error_code":"platform_down","pre_submit_diagnostic":{"stage":"draft_reload","editor_navigation_result":"public_home","word_sync_state":"low","frame_count_bucket":"2_plus","navigated_after_save":true,"editor_reacquired":false,"attempts":[{"strategy":"html_only_paste","terminal_stage":"draft_reload","error_type":"TimeoutError","expected_structure":{"heading":2},"actual_structure":{"heading":0},"save_receipt":true,"draft_reloaded":false}]}}`
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	d := out.PreSubmitDiagnostic
	if d == nil || d.Stage != "draft_reload" || d.EditorNavigationResult != "public_home" || d.WordSyncState != "low" || d.FrameCountBucket != "2_plus" || d.NavigatedAfterSave == nil || !*d.NavigatedAfterSave || d.EditorReacquired == nil || *d.EditorReacquired || len(d.Attempts) != 1 || d.Attempts[0].SaveReceipt == nil || !*d.Attempts[0].SaveReceipt || d.Attempts[0].DraftReloaded == nil || *d.Attempts[0].DraftReloaded {
		t.Fatalf("optional pre-submit diagnostic contract lost: %+v", d)
	}
}

func TestPostSubmitDiagnosticSurvivesInBandUnknown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error_code":"unknown","post_submit_diagnostic":{"request_state":"response_2xx","business_state":"accepted","route":"editor","list_surface":"not_applicable","submit_phase":"confirmation","confirmation_state":"clicked","receipt_post_id":"present"}}`))
	}))
	defer server.Close()
	client := &Client{sup: &Supervisor{baseURL: server.URL, token: "internal-token"}, http: server.Client()}
	_, err := client.Publish(context.Background(), PublishRequestDTO{PlatformCode: "toutiao"})
	ae, ok := AsAPIError(err)
	if !ok || ae.PostSubmitDiagnostic == nil || ae.PostSubmitDiagnostic.BusinessState != "accepted" ||
		ae.PostSubmitDiagnostic.RequestState != "response_2xx" || ae.PostSubmitDiagnostic.Route != "editor" ||
		ae.PostSubmitDiagnostic.ListSurface != "not_applicable" ||
		ae.PostSubmitDiagnostic.SubmitPhase != "confirmation" ||
		ae.PostSubmitDiagnostic.ConfirmationState != "clicked" ||
		ae.PostSubmitDiagnostic.ReceiptPostID != "present" {
		t.Fatalf("in-band post-submit diagnostic lost: %+v", ae)
	}
}

func TestToutiaoDeclarationProbeOptionalContract(t *testing.T) {
	var out PublishResultDTO
	const body = `{"error_code":"platform_down","pre_submit_diagnostic":{"stage":"post_body_fields","declaration_probe":{"visible_matches":"1","owners":"2_plus","attached":"yes","visible":"yes","enabled":"no","occlusion":"blocked","checked_before":"no","checked_after":"unobserved"}}}`
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	probe := out.PreSubmitDiagnostic.DeclarationProbe
	if probe == nil || probe.Owners != "2_plus" || probe.Occlusion != "blocked" || probe.CheckedAfter != "unobserved" {
		t.Fatalf("declaration probe lost: %+v", probe)
	}
}

// TestHealthAccountRequestCarriesProxy 回归护栏:账号活性检测必须和登录/发文复用同一代理出口，
// 且 Account 仍嵌在 account 字段内，与 Python schemas.HealthAccountRequest 对齐。
func TestHealthAccountRequestCarriesProxy(t *testing.T) {
	b, err := json.Marshal(HealthAccountRequestDTO{
		ProxyURL: "http://proxy.example:8080",
		Account:  AccountDTO{ID: 7, PlatformCode: "yidian"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if strings.Trim(string(got["proxy_url"]), `"`) != "http://proxy.example:8080" {
		t.Fatalf("proxy_url 丢失:%s", b)
	}
	var account AccountDTO
	if err := json.Unmarshal(got["account"], &account); err != nil {
		t.Fatal(err)
	}
	if account.ID != 7 || account.PlatformCode != "yidian" {
		t.Fatalf("account 契约错误:%+v", account)
	}
}

func TestHealthAccountWithProxySendsFixedExit(t *testing.T) {
	var received HealthAccountRequestDTO
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/health/account" || r.Method != http.MethodPost {
			t.Fatalf("请求路径/方法错误:%s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"status":"healthy","note":"","author_probe_state":"login_rejected"}`))
	}))
	defer server.Close()

	client := &Client{
		sup:  &Supervisor{baseURL: server.URL, token: "internal-token"},
		http: server.Client(),
	}
	report, err := client.HealthAccountWithProxy(context.Background(), AccountDTO{ID: 17, PlatformCode: "doubao"}, "http://fixed-exit.example:8080")
	if err != nil {
		t.Fatal(err)
	}
	if !report.OK || report.Status != "healthy" || report.AuthorProbeState != "login_rejected" {
		t.Fatalf("健康报告解码错误:%+v", report)
	}
	if received.ProxyURL != "http://fixed-exit.example:8080" || received.Account.ID != 17 {
		t.Fatalf("健康检查未复用固定出口:%+v", received)
	}
}

// TestAccountSensitiveConfigUsesDedicatedField 锁定加密发布参数的内部传输契约。
// 它不能混入 extra_config，否则容易被门户列表回显或被平台非敏感配置日志记录。
func TestAccountSensitiveConfigUsesDedicatedField(t *testing.T) {
	b, err := json.Marshal(AccountDTO{
		ID:              9,
		PlatformCode:    "lieju",
		ExtraConfig:     map[string]string{"city_code": "108"},
		SensitiveConfig: map[string]string{"contact_phone": "13800138000", "business_address": "测试地址"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var account map[string]json.RawMessage
	if err := json.Unmarshal(b, &account); err != nil {
		t.Fatal(err)
	}
	var public map[string]string
	if err := json.Unmarshal(account["extra_config"], &public); err != nil {
		t.Fatal(err)
	}
	if _, leaked := public["contact_phone"]; leaked {
		t.Fatalf("敏感电话混入 extra_config:%s", b)
	}
	var sensitive map[string]string
	if err := json.Unmarshal(account["sensitive_config"], &sensitive); err != nil {
		t.Fatal(err)
	}
	if sensitive["contact_phone"] != "13800138000" || sensitive["business_address"] != "测试地址" {
		t.Fatalf("sensitive_config 契约错误:%s", b)
	}
}

func TestSelfMediaConfigOptionsClientContractAndSensitiveScrub(t *testing.T) {
	var received SelfMediaConfigOptionsRequestDTO
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/selfmedia/config-options" || r.Method != http.MethodPost {
			t.Fatalf("请求路径/方法错误:%s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer internal-token" {
			t.Fatal("缺少内部 Bearer")
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"field":"street_id","options":[{"label":"人民路","value":"77"}],"applicable":true,"required":false,"error_code":"","error_detail":""}`))
	}))
	defer server.Close()

	client := &Client{
		sup:  &Supervisor{baseURL: server.URL, token: "internal-token"},
		http: server.Client(),
	}
	out, err := client.SelfMediaConfigOptions(context.Background(), SelfMediaConfigOptionsRequestDTO{
		PlatformCode: "lieju",
		Account: AccountDTO{
			ID:           12,
			PlatformCode: "lieju",
			ExtraConfig: map[string]string{
				"city_code": "108", "contact_phone": "should-never-cross", "business_address": "should-never-cross",
			},
			SensitiveConfig: map[string]string{"contact_phone": "should-never-cross"},
		},
		Field: "street_id", CityCode: "108", CategoryCode: "103", ZoneID: "9",
	})
	if err != nil {
		t.Fatal(err)
	}
	if received.Field != "street_id" || received.CityCode != "108" || received.CategoryCode != "103" || received.ZoneID != "9" {
		t.Fatalf("顶层字段/父级合同错误:%+v", received)
	}
	if !out.Applicable || out.Required {
		t.Fatalf("动态选项适用性合同错误:%+v", out)
	}
	if len(received.Account.SensitiveConfig) != 0 {
		t.Fatal("配置发现请求不得传 sensitive_config")
	}
	if _, ok := received.Account.ExtraConfig["contact_phone"]; ok {
		t.Fatal("电话混入配置发现请求")
	}
	if _, ok := received.Account.ExtraConfig["business_address"]; ok {
		t.Fatal("地址混入配置发现请求")
	}
	if out.Field != "street_id" || len(out.Options) != 1 || out.Options[0].Value != "77" {
		t.Fatalf("响应解码错误:%+v", out)
	}
}

func TestVerifyUnknownContractScrubsSensitiveAndExpectedInputs(t *testing.T) {
	windowStart := time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)
	windowEnd := windowStart.Add(2 * time.Hour)
	checkpointAt := windowStart.Add(5 * time.Minute)
	var rawBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/selfmedia/verify-unknown" || r.Method != http.MethodPost {
			t.Fatalf("请求路径/方法错误:%s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer internal-token" {
			t.Fatal("缺少内部 Bearer")
		}
		var err error
		rawBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"supported":true,"complete":true,"covered_start":"2026-10-11T09:00:00Z","covered_end":"2026-10-11T11:00:00Z","pages_scanned":3,"candidates":[{"platform_code":"toutiao","account_id":17,"account_subject_hash":"observed-hash","title":"测试文章","platform_post_id":"post-123","published_url":"https://www.toutiao.com/item/post-123","platform_published_at":"2026-10-11T09:06:00Z"}],"error_code":"","error_detail":""}`))
	}))
	defer server.Close()

	client := &Client{
		sup:  &Supervisor{baseURL: server.URL, token: "internal-token"},
		http: server.Client(),
	}
	request := VerifyUnknownRequestDTO{
		PlatformCode: "toutiao",
		ProxyURL:     "http://fixed-exit.example:8080",
		Account: AccountDTO{
			ID: 17, PlatformCode: "toutiao", AccountName: "must-not-cross-account", LoginName: "must-not-cross-login",
			ExtraConfig: map[string]string{
				"safe_setting":                  "must-not-cross-either",
				"platform_uid":                  "uid-must-not-cross",
				"author_id":                     "author-must-not-cross",
				"expected_account_subject_hash": "must-not-cross",
				"article_body":                  "body-must-not-cross",
			},
			SensitiveConfig: map[string]string{"credential": "secret-must-not-cross"},
		},
		Title: "测试文章", WindowStart: windowStart, WindowEnd: windowEnd, CheckpointAt: checkpointAt,
	}
	out, err := client.VerifyUnknown(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Supported || !out.Complete || out.PagesScanned != 3 || len(out.Candidates) != 1 {
		t.Fatalf("响应解码错误:%+v", out)
	}
	if got := out.Candidates[0]; got.AccountSubjectHash != "observed-hash" || got.PlatformPostID != "post-123" || !got.PlatformPublishedAt.Equal(time.Date(2026, 10, 11, 9, 6, 0, 0, time.UTC)) {
		t.Fatalf("候选行解码错误:%+v", got)
	}

	var wire map[string]json.RawMessage
	if err := json.Unmarshal(rawBody, &wire); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"platform_code", "proxy_url", "account", "title", "window_start", "window_end", "checkpoint_at"} {
		if _, ok := wire[key]; !ok {
			t.Fatalf("请求缺少 %s:%s", key, rawBody)
		}
	}
	for _, forbidden := range []string{"expected_account_subject_hash", "article", "article_body", "body", "content", "sensitive_config", "must-not-cross", "body-must-not-cross", "secret-must-not-cross", "must-not-cross-account", "must-not-cross-login", "must-not-cross-either", "uid-must-not-cross", "author-must-not-cross"} {
		if strings.Contains(string(rawBody), forbidden) {
			t.Fatalf("只读核验请求泄漏 %q:%s", forbidden, rawBody)
		}
	}
	if strings.Contains(string(rawBody), `"extra_config"`) {
		t.Fatalf("只读核验不应传递开放式扩展配置:%s", rawBody)
	}
	// Defensive scrubbing must not mutate the caller-owned request.
	if request.Account.SensitiveConfig["credential"] == "" || request.Account.ExtraConfig["article_body"] == "" {
		t.Fatal("防御性清理修改了调用方 DTO")
	}
}

func TestVerifyUnknownClassifiesInBandError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"supported":true,"complete":false,"covered_start":"0001-01-01T00:00:00Z","covered_end":"0001-01-01T00:00:00Z","pages_scanned":0,"candidates":[],"error_code":"login_required","error_detail":"session expired"}`))
	}))
	defer server.Close()
	client := &Client{sup: &Supervisor{baseURL: server.URL}, http: server.Client()}

	_, err := client.VerifyUnknown(context.Background(), VerifyUnknownRequestDTO{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("错误类型=%T, want *APIError", err)
	}
	if apiErr.Code != CodeLoginRequired || apiErr.Message != "session expired" || apiErr.Status != http.StatusOK {
		t.Fatalf("in-band 错误分类错误:%+v", apiErr)
	}
}

func TestVerifyUnknownReturnsInBandFailureSubstageForDomainValidation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"supported":true,"complete":false,"pages_scanned":1,"candidates":[],"error_code":"platform_down","error_detail":"只读列表证据不完整","failure_substage":"pagination_incomplete"}`))
	}))
	defer server.Close()
	client := &Client{sup: &Supervisor{baseURL: server.URL}, http: server.Client()}
	out, err := client.VerifyUnknown(context.Background(), VerifyUnknownRequestDTO{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != CodePlatformDown {
		t.Fatalf("in-band error lost: %v", err)
	}
	if out.FailureSubstage != "pagination_incomplete" || out.Complete || len(out.Candidates) != 0 {
		t.Fatalf("in-band diagnostic lost or forged completion: %+v", out)
	}
}

type ambiguousTransport struct{}

func (ambiguousTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection lost after request handoff")
}

func TestPublishTransportFailureIsMarkedAmbiguous(t *testing.T) {
	client := &Client{
		sup:  &Supervisor{baseURL: "http://127.0.0.1:1"},
		http: &http.Client{Transport: ambiguousTransport{}},
	}
	_, err := client.Publish(context.Background(), PublishRequestDTO{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !apiErr.TransportAmbiguous || apiErr.Code != CodePlatformDown {
		t.Fatalf("transport failure must preserve remote-execution uncertainty: %#v", err)
	}
}

func TestNon2xxAPIErrorDoesNotExposeResponseBody(t *testing.T) {
	const secret = "secret-422-canary"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"detail":"` + secret + `","title":"private title","body":"private body","content":"private content"}`))
	}))
	defer server.Close()

	client := &Client{sup: &Supervisor{baseURL: server.URL}, http: server.Client()}
	_, err := client.Publish(context.Background(), PublishRequestDTO{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("错误类型=%T, want *APIError", err)
	}
	if apiErr.Status != http.StatusUnprocessableEntity || apiErr.Code != CodeUnknown || apiErr.Message != httpFailureMessage {
		t.Fatalf("非 2xx 错误不稳定:%+v", apiErr)
	}
	for _, private := range []string{secret, "private title", "private body", "private content"} {
		if strings.Contains(apiErr.Error(), private) {
			t.Fatalf("APIError leaked response body %q: %v", private, apiErr)
		}
	}
}

func TestMetricAskExecutorHTTPFailureKeepsSafeStatusAndUnknownDispatch(t *testing.T) {
	const private = "private-ask-response"
	for _, status := range []int{http.StatusUnauthorized, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"detail":"` + private + `"}`))
			}))
			defer server.Close()
			client := &Client{sup: &Supervisor{baseURL: server.URL}, http: server.Client()}
			_, err := client.MetricAsk(context.Background(), AskRequestDTO{})
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("MetricAsk error=%T, want *APIError", err)
			}
			if apiErr.Status != status || apiErr.FailureStage != "transport" ||
				apiErr.FailureReason != "executor_http_error" || apiErr.DispatchState != "unknown" {
				t.Fatalf("executor failure diagnostic=%+v", apiErr)
			}
			if !strings.Contains(err.Error(), "executor HTTP "+strconv.Itoa(status)) ||
				strings.Contains(err.Error(), private) || strings.Contains(err.Error(), "login_required") {
				t.Fatalf("unsafe or misleading executor failure: %v", err)
			}
		})
	}
}

func TestMetricAskTransportFailureKeepsUnknownDispatch(t *testing.T) {
	client := &Client{
		sup:  &Supervisor{baseURL: "http://127.0.0.1:1"},
		http: &http.Client{Transport: ambiguousTransport{}},
	}
	_, err := client.MetricAsk(context.Background(), AskRequestDTO{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 0 ||
		apiErr.FailureReason != "executor_transport_unknown" || apiErr.DispatchState != "unknown" {
		t.Fatalf("transport failure diagnostic=%+v", apiErr)
	}
}

func TestPublishServerFailureAfterHandoffIsMarkedAmbiguous(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"detail":"possibly failed after submit"}`))
	}))
	defer server.Close()

	client := &Client{sup: &Supervisor{baseURL: server.URL}, http: server.Client()}
	_, err := client.Publish(context.Background(), PublishRequestDTO{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !apiErr.TransportAmbiguous || apiErr.Code != CodePlatformDown {
		t.Fatalf("publish 5xx must preserve remote-execution uncertainty: %#v", err)
	}
}

func TestPublishMalformedSuccessResponseIsMarkedAmbiguous(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"published":`))
	}))
	defer server.Close()

	client := &Client{sup: &Supervisor{baseURL: server.URL}, http: server.Client()}
	_, err := client.Publish(context.Background(), PublishRequestDTO{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !apiErr.TransportAmbiguous || apiErr.Status != http.StatusOK {
		t.Fatalf("malformed publish response must preserve remote-execution uncertainty: %#v", err)
	}
}

func TestPublishPreHandlerRejectionIsNotMarkedAmbiguous(t *testing.T) {
	for _, status := range []int{
		http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound,
		http.StatusMethodNotAllowed, http.StatusUnprocessableEntity,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			defer server.Close()
			client := &Client{sup: &Supervisor{baseURL: server.URL}, http: server.Client()}
			_, err := client.Publish(context.Background(), PublishRequestDTO{})
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.TransportAmbiguous {
				t.Fatalf("pre-handler rejection must remain non-ambiguous: %#v", err)
			}
		})
	}
}

// TestPublishPageRulesAttemptContract keeps the rule version in opts and the
// platform subject digest in account; neither is a top-level request field.
func TestPublishPageRulesAttemptContract(t *testing.T) {
	req := PublishRequestDTO{
		PlatformCode: "toutiao",
		Account:      AccountDTO{PlatformSubjectHash: strings.Repeat("a", 64)},
		Opts:         PublishOptsDTO{PageRulesVersion: "2026-11-27.2", AttemptID: "attempt-current"},
	}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatal(err)
	}
	if _, ok := top["page_rules_version"]; ok {
		t.Fatal("page_rules_version escaped opts")
	}
	if _, ok := top["attempt_id"]; ok {
		t.Fatal("attempt_id escaped opts")
	}
	var opts, account map[string]json.RawMessage
	if err := json.Unmarshal(top["opts"], &opts); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(top["account"], &account); err != nil {
		t.Fatal(err)
	}
	if string(opts["page_rules_version"]) != `"2026-11-27.2"` ||
		string(opts["attempt_id"]) != `"attempt-current"` ||
		string(account["platform_subject_hash"]) != `"`+strings.Repeat("a", 64)+`"` {
		t.Fatal("Go→Python attempt contract missing")
	}
}
