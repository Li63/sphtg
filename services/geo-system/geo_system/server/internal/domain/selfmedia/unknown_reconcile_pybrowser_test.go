package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

type recordingUnknownPyBrowserClient struct {
	request    pybrowser.VerifyUnknownRequestDTO
	response   pybrowser.VerifyUnknownResultDTO
	err        error
	calls      int
	stats      json.RawMessage
	statsErr   error
	statsPath  string
	statsCalls int
}

func (c *recordingUnknownPyBrowserClient) GetJSON(_ context.Context, path string) (json.RawMessage, error) {
	c.statsCalls++
	c.statsPath = path
	return c.stats, c.statsErr
}

func TestPyBrowserUnknownReadOnlyVerifierReadyRequiresAvailablePool(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stats string
		err   error
		want  bool
	}{
		{name: "lazy empty pool", stats: `{"available":true,"slot_count":0,"context_count":0}`, want: true},
		{name: "driver unavailable", stats: `{"available":false,"slot_count":0}`, want: false},
		{name: "missing available", stats: `{"slot_count":1}`, want: false},
		{name: "invalid response", stats: `{`, want: false},
		{name: "transport failure", err: errors.New("not ready"), want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &recordingUnknownPyBrowserClient{stats: json.RawMessage(tc.stats), statsErr: tc.err}
			verifier := NewPyBrowserUnknownReadOnlyVerifier(client)
			if got := verifier.Ready(context.Background()); got != tc.want {
				t.Fatalf("Ready()=%v, want %v", got, tc.want)
			}
			if client.statsCalls != 1 || client.statsPath != "/v1/pool/stats" || client.calls != 0 {
				t.Fatalf("readiness probe used wrong endpoint or dispatched verification: %+v", client)
			}
		})
	}
}

func (c *recordingUnknownPyBrowserClient) VerifyUnknown(
	_ context.Context,
	request pybrowser.VerifyUnknownRequestDTO,
) (pybrowser.VerifyUnknownResultDTO, error) {
	c.calls++
	c.request = request
	return c.response, c.err
}

func TestPyBrowserUnknownReadOnlyVerifierMapsRequestAndResult(t *testing.T) {
	windowStart := time.Date(2026, 10, 11, 9, 0, 0, 123000000, time.FixedZone("CST", 8*60*60))
	checkpointAt := windowStart.Add(7 * time.Minute)
	windowEnd := windowStart.Add(2 * time.Hour)
	publishedAt := checkpointAt.Add(31 * time.Second)
	client := &recordingUnknownPyBrowserClient{response: pybrowser.VerifyUnknownResultDTO{
		Supported: true, Complete: true, CoveredStart: windowStart, CoveredEnd: windowEnd, PagesScanned: 4,
		Candidates: []pybrowser.VerifyUnknownCandidateDTO{{
			PlatformCode: "toutiao", AccountID: 77, AccountSubjectHash: "observed-subject-hash",
			Title: "测试标题", PlatformPostID: "post-77", PublishedURL: "https://www.toutiao.com/item/post-77",
			PlatformPublishedAt: publishedAt, ListingState: "reviewing",
		}},
	}}
	verifier := newPyBrowserUnknownReadOnlyVerifier(client, []string{"toutiao"})
	request := UnknownReadOnlyVerificationRequest{
		TenantID: 9, RecordID: 101, PlatformCode: " TOUTIAO ",
		Account: platform.Account{
			ID: 77, TenantID: 9, PlatformCode: "toutiao",
			AccountName: "request-account-label-must-not-cross", LoginName: "request-login-label-must-not-cross",
			Cookies: platform.CookieBundle{Cookies: []platform.Cookie{{Name: "session", Value: "cookie-secret"}}},
			ExtraConfig: map[string]string{
				"safe_setting": "must-not-cross-either", "platform_uid": "uid-must-not-cross",
				"author_id": "author-must-not-cross", "expected_account_subject_hash": "must-not-cross",
				"article_body": "body-must-not-cross", "markdown": "markdown-must-not-cross",
			},
			SensitiveConfig: map[string]string{"password": "secret-must-not-cross"},
		},
		ExpectedAccountSubjectHash: "expected-hash-must-stay-local",
		Title:                      "测试标题", WindowStart: windowStart, WindowEnd: windowEnd,
		CheckpointAt: checkpointAt, ProxyURL: "http://fixed-exit.example:8080",
	}

	result, err := verifier.VerifyUnknown(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if client.calls != 1 || client.request.PlatformCode != "toutiao" || client.request.ProxyURL != request.ProxyURL || client.request.Title != request.Title {
		t.Fatalf("request mapping mismatch: calls=%d request=%+v", client.calls, client.request)
	}
	if client.request.Account.ID != request.Account.ID || client.request.Account.TenantID != request.Account.TenantID || client.request.Account.PlatformCode != request.Account.PlatformCode {
		t.Fatalf("account identity mapping mismatch: %+v", client.request.Account)
	}
	if client.request.Account.AccountName != "" || client.request.Account.LoginName != "" {
		t.Fatalf("request-provided identity labels crossed read-only boundary: %+v", client.request.Account)
	}
	if !client.request.WindowStart.Equal(windowStart) || !client.request.WindowEnd.Equal(windowEnd) || !client.request.CheckpointAt.Equal(checkpointAt) {
		t.Fatalf("timestamp mapping mismatch: %+v", client.request)
	}
	if client.request.Account.SensitiveConfig != nil {
		t.Fatalf("sensitive config crossed boundary: %+v", client.request.Account.SensitiveConfig)
	}
	if got := client.request.Account.ExtraConfig; got != nil {
		t.Fatalf("extra config crossed read-only identity boundary: %+v", got)
	}
	wire, err := json.Marshal(client.request)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		"expected-hash-must-stay-local", "must-not-cross", "body-must-not-cross",
		"markdown-must-not-cross", "secret-must-not-cross", "sensitive_config",
		"request-account-label-must-not-cross", "request-login-label-must-not-cross",
		"must-not-cross-either", "uid-must-not-cross", "author-must-not-cross",
	} {
		if strings.Contains(string(wire), forbidden) {
			t.Fatalf("forbidden value %q crossed domain boundary: %s", forbidden, wire)
		}
	}
	if !result.Complete || result.PagesScanned != 4 || !result.CoveredStart.Equal(windowStart) || !result.CoveredEnd.Equal(windowEnd) || len(result.Candidates) != 1 {
		t.Fatalf("result mapping mismatch: %+v", result)
	}
	candidate := result.Candidates[0]
	if candidate.PlatformCode != "toutiao" || candidate.AccountID != 77 || candidate.AccountSubjectHash != "observed-subject-hash" ||
		candidate.Title != "测试标题" || candidate.PlatformPostID != "post-77" ||
		candidate.PublishedURL != "https://www.toutiao.com/item/post-77" || !candidate.PlatformPublishedAt.Equal(publishedAt) ||
		candidate.ListingState != "reviewing" {
		t.Fatalf("candidate mapping mismatch: %+v", candidate)
	}
	// Scrubbing must not mutate the account owned by the caller.
	if request.Account.SensitiveConfig["password"] == "" || request.Account.ExtraConfig["article_body"] == "" {
		t.Fatal("adapter mutated caller-owned account")
	}
}

func TestPyBrowserUnknownReadOnlyVerifierRejectsUnsupported(t *testing.T) {
	client := &recordingUnknownPyBrowserClient{}
	verifier := NewPyBrowserUnknownReadOnlyVerifier(client)
	if verifier.Supports("not-a-selfmedia-platform") {
		t.Fatal("unknown platform reported supported")
	}
	if _, err := verifier.VerifyUnknown(context.Background(), UnknownReadOnlyVerificationRequest{PlatformCode: "not-a-selfmedia-platform"}); !errors.Is(err, ErrUnknownVerificationUnsupported) {
		t.Fatalf("unknown platform error=%v", err)
	}
	if client.calls != 0 {
		t.Fatal("unknown platform reached transport")
	}

	client.response = pybrowser.VerifyUnknownResultDTO{Supported: false, Complete: true, PagesScanned: 3}
	advertised := newPyBrowserUnknownReadOnlyVerifier(client, []string{"toutiao"})
	if _, err := advertised.VerifyUnknown(context.Background(), UnknownReadOnlyVerificationRequest{PlatformCode: "toutiao"}); !errors.Is(err, ErrUnknownVerificationUnsupported) {
		t.Fatalf("supported=false error=%v", err)
	}

	client.err = &pybrowser.APIError{Code: pybrowser.CodeUnsupported, Message: "not installed"}
	if _, err := advertised.VerifyUnknown(context.Background(), UnknownReadOnlyVerificationRequest{PlatformCode: "toutiao"}); !errors.Is(err, ErrUnknownVerificationUnsupported) {
		t.Fatalf("API unsupported error=%v", err)
	}

	if NewPyBrowserUnknownReadOnlyVerifier(nil).Supports("toutiao") {
		t.Fatal("nil transport reported supported")
	}
}

func TestPyBrowserUnknownReadOnlyVerifierPreservesNonUnsupportedError(t *testing.T) {
	want := &pybrowser.APIError{Code: pybrowser.CodeLoginRequired, Message: "expired"}
	client := &recordingUnknownPyBrowserClient{err: want}
	_, err := newPyBrowserUnknownReadOnlyVerifier(client, []string{"toutiao"}).VerifyUnknown(
		context.Background(), UnknownReadOnlyVerificationRequest{PlatformCode: "toutiao"},
	)
	if !errors.Is(err, want) {
		t.Fatalf("error=%v want original transport error", err)
	}
}

func TestPyBrowserUnknownReadOnlyVerifierMarksTransportUncertainty(t *testing.T) {
	client := &recordingUnknownPyBrowserClient{err: &pybrowser.APIError{
		Code: pybrowser.CodePlatformDown, Message: "lost response", TransportAmbiguous: true,
	}}
	_, err := newPyBrowserUnknownReadOnlyVerifier(client, []string{"toutiao"}).VerifyUnknown(
		context.Background(), UnknownReadOnlyVerificationRequest{PlatformCode: "toutiao"},
	)
	if !errors.Is(err, ErrUnknownVerificationSessionUncertain) {
		t.Fatalf("transport uncertainty was not preserved: %v", err)
	}
}

func TestPyBrowserUnknownReadOnlyVerifierAdvertisesOnlyAcceptedToutiaoAdapter(t *testing.T) {
	client := &recordingUnknownPyBrowserClient{}
	verifier := NewPyBrowserUnknownReadOnlyVerifier(client)
	for _, code := range AllCodes() {
		if code == "toutiao" {
			if !verifier.Supports(code) {
				t.Fatal("accepted Toutiao adapter was not advertised")
			}
			continue
		}
		if verifier.Supports(code) {
			t.Fatalf("platform %q reported supported without an accepted read-only adapter", code)
		}
		if _, err := verifier.VerifyUnknown(context.Background(), UnknownReadOnlyVerificationRequest{PlatformCode: code}); !errors.Is(err, ErrUnknownVerificationUnsupported) {
			t.Fatalf("platform %q error=%v, want unsupported", code, err)
		}
	}
	if client.calls != 0 {
		t.Fatalf("unsupported platforms reached transport %d times", client.calls)
	}
}

func TestPyBrowserUnknownReadOnlyVerifierSupportAllowlistIsExact(t *testing.T) {
	client := &recordingUnknownPyBrowserClient{}
	verifier := newPyBrowserUnknownReadOnlyVerifier(client, []string{
		" TOUTIAO ", "toutiao", "not-a-selfmedia-platform",
	})
	if !verifier.Supports("toutiao") || !verifier.Supports(" TOUTIAO ") {
		t.Fatal("explicitly accepted adapter was not advertised")
	}
	for _, code := range AllCodes() {
		if code != "toutiao" && verifier.Supports(code) {
			t.Fatalf("unlisted platform %q reported supported", code)
		}
	}
}

func TestPyBrowserUnknownReadOnlyVerifierCarriesOnlyBoundedListFailure(t *testing.T) {
	for _, tc := range []struct {
		substage         string
		pages            int
		rowsObserved     int
		rowsExpected     int
		want             string
		wantPages        int
		wantRowsObserved int
		wantRowsExpected int
	}{
		{"pagination_rows_initial_incomplete", 3, 6, 10, "pagination_rows_initial_incomplete", 3, 6, 10},
		{"pagination_rows_recheck_changed", 3, 11, 10, "pagination_rows_recheck_changed", 3, 11, 10},
		{"micro_row_unverified", 2, 6, 10, "micro_row_unverified", 2, 6, 10},
		{"row_kind_missing_empty", 1, 10, 10, "row_kind_missing_empty", 1, 10, 10},
		{"row_kind_missing_loading", 1, 10, 10, "row_kind_missing_loading", 1, 10, 10},
		{"row_kind_missing_item_link", 1, 10, 10, "row_kind_missing_item_link", 1, 10, 10},
		{"row_kind_missing_video", 1, 10, 10, "row_kind_missing_video", 1, 10, 10},
		{"row_kind_missing_other", 1, 10, 10, "row_kind_missing_other", 1, 10, 10},
		{"micro_props_id_format", 4, 10, 10, "micro_props_id_format", 4, 10, 10},
		{"micro_props_title_long", 4, 10, 10, "micro_props_title_long", 4, 10, 10},
		{"article_state_missing", 1, 10, 10, "article_state_missing", 1, 10, 10},
		{"article_state_multiple", 1, 10, 10, "article_state_multiple", 1, 10, 10},
		{"article_state_unknown", 1, 10, 10, "article_state_unknown", 1, 10, 10},
		{"article_link_unverified", 2, 6, 10, "article_link_unverified", 2, 6, 10},
		{"pagination_rows_incomplete", 51, 12, 11, "pagination_rows_incomplete", 0, 0, 0},
		{"pagination_incomplete: private title", 11, 6, 10, "", 0, 0, 0},
	} {
		client := &recordingUnknownPyBrowserClient{
			response: pybrowser.VerifyUnknownResultDTO{
				Supported: true, ErrorCode: pybrowser.CodePlatformDown,
				ErrorDetail: "头条只读列表证据不完整", FailureSubstage: tc.substage, PagesScanned: tc.pages, RowCountObserved: tc.rowsObserved, RowCountExpected: tc.rowsExpected,
			},
			err: &pybrowser.APIError{
				Code: pybrowser.CodePlatformDown, Message: "头条只读列表证据不完整",
			},
		}
		_, err := newPyBrowserUnknownReadOnlyVerifier(client, []string{"toutiao"}).VerifyUnknown(
			context.Background(), UnknownReadOnlyVerificationRequest{PlatformCode: "toutiao"},
		)
		var diagnosed *unknownVerificationSubstageError
		if tc.want == "" {
			if errors.As(err, &diagnosed) {
				t.Fatalf("unbounded substage crossed boundary: %q", diagnosed.substage)
			}
		} else if !errors.As(err, &diagnosed) || diagnosed.substage != tc.want || diagnosed.pagesScanned != tc.wantPages || diagnosed.rowCountObserved != tc.wantRowsObserved || diagnosed.rowCountExpected != tc.wantRowsExpected {
			t.Fatalf("substage=%q pages=%d observed=%d expected=%d error=%v", tc.want, tc.wantPages, tc.wantRowsObserved, tc.wantRowsExpected, err)
		}
		var apiErr *pybrowser.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != pybrowser.CodePlatformDown {
			t.Fatalf("original API error was lost: %v", err)
		}
	}
}
