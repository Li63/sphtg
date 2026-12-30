package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestV2OnlinePageRulesVersionValidation(t *testing.T) {
	cases := []struct {
		version string
		valid   bool
	}{
		{version: "v2.20261209.1", valid: true},
		{version: "v2.20261215.2", valid: true},
		{version: "v2.20240229.10", valid: true},
		{version: "v2.20261399.1"},
		{version: "v2.20260229.1"},
		{version: "v2.20261209.0"},
		{version: "v2.20261209.01"},
		{version: "v2.bad"},
		{version: "V2.20261209.1"},
		{version: "v2.20261209.1-extra"},
	}
	for _, tc := range cases {
		t.Run(tc.version, func(t *testing.T) {
			if got := isV2OnlinePageRulesVersion(tc.version); got != tc.valid {
				t.Fatalf("isV2OnlinePageRulesVersion(%q)=%v, want %v", tc.version, got, tc.valid)
			}
		})
	}
}

func TestV2OnlinePageRulesRoutes(t *testing.T) {
	platforms := []string{"sohu", "baijiahao", "zhihu", "toutiao"}
	versions := []string{"v2.20261209.1", "v2.20261215.2"}
	selectors := []struct {
		name string
		json string
	}{
		{name: "account_ids", json: `"account_ids":[17]`},
		{name: "all_accounts", json: `"all_accounts":true`},
	}

	for _, platformCode := range platforms {
		for _, version := range versions {
			for _, selector := range selectors {
				name := fmt.Sprintf("%s/%s/%s", platformCode, version, selector.name)
				t.Run(name, func(t *testing.T) {
					raw := fmt.Sprintf(`{%q:{"version":%q,%s}}`, platformCode, version, selector.json)
					got, err := decodeOnlinePageRulesRoute(raw, platformCode, 17)
					if err != nil || got != version {
						t.Fatalf("version=%q err=%v; want %q", got, err, version)
					}
					if !onlinePageRulesExecutable(platformCode, version) {
						t.Fatalf("v2 route is not executable for %s", platformCode)
					}

					if selector.name == "account_ids" {
						got, err = decodeOnlinePageRulesRoute(raw, platformCode, 18)
						if err != nil || got != "" {
							t.Fatalf("unlisted account version=%q err=%v; want empty version", got, err)
						}
					}

					for _, otherPlatform := range platforms {
						if otherPlatform == platformCode {
							continue
						}
						got, err = decodeOnlinePageRulesRoute(raw, otherPlatform, 17)
						if err != nil || got != "" {
							t.Fatalf("unconfigured platform %s version=%q err=%v; want empty version", otherPlatform, got, err)
						}
					}
				})
			}
		}
	}
}

func TestV2OnlinePageRulesRoutesRejectInvalidVersionsAndPlatforms(t *testing.T) {
	for _, version := range []string{"v2.20261399.1", "v2.20261209.0", "v2.bad"} {
		t.Run(version, func(t *testing.T) {
			raw := fmt.Sprintf(`{"toutiao":{"version":%q,"account_ids":[17]}}`, version)
			if got, err := decodeOnlinePageRulesRoute(raw, "toutiao", 17); err == nil || got != "" {
				t.Fatalf("invalid version decoded as %q with err=%v", got, err)
			}
			if onlinePageRulesVersionAllowed("toutiao", version) || onlinePageRulesExecutable("toutiao", version) {
				t.Fatalf("invalid version %q was allowed", version)
			}
		})
	}

	const unsupportedRoute = `{"csdn":{"version":"v2.20261209.1","account_ids":[17]}}`
	if got, err := decodeOnlinePageRulesRoute(unsupportedRoute, "csdn", 17); err == nil || got != "" {
		t.Fatalf("unsupported platform decoded as %q with err=%v", got, err)
	}
	if onlinePageRulesVersionAllowed("csdn", "v2.20261209.1") || onlinePageRulesExecutable("csdn", "v2.20261209.1") {
		t.Fatal("unsupported platform accepted a v2 route")
	}
}

func TestV2OnlinePageRulesVersionTxRoutes(t *testing.T) {
	platforms := []string{"sohu", "baijiahao", "zhihu", "toutiao"}
	versions := []string{"v2.20261209.1", "v2.20261215.2"}
	selectors := []struct {
		name string
		json string
	}{
		{name: "account_ids", json: `"account_ids":[17]`},
		{name: "all_accounts", json: `"all_accounts":true`},
	}

	for _, platformCode := range platforms {
		for _, version := range versions {
			for _, selector := range selectors {
				t.Run(fmt.Sprintf("%s/%s/%s", platformCode, version, selector.name), func(t *testing.T) {
					raw := fmt.Sprintf(`{%q:{"version":%q,%s}}`, platformCode, version, selector.json)
					svc, mock := onlineRolloutMockService(t)
					mock.ExpectQuery("SELECT .* FROM `system_settings`").
						WithArgs(settingsCategory, keyOnlinePageRulesRoutes, 1).
						WillReturnRows(sqlmock.NewRows([]string{"setting_value"}).AddRow(raw))
					got, err := onlinePageRulesVersionTx(svc.db, platformCode, 17)
					if err != nil || got != version {
						t.Fatalf("version=%q err=%v; want %q", got, err, version)
					}
					if err := mock.ExpectationsWereMet(); err != nil {
						t.Fatal(err)
					}
				})
			}
		}
	}
}

func TestV2OnlinePageRulesEnableSubjectBindings(t *testing.T) {
	for _, version := range []string{"v2.20261209.1", "v2.20261215.2"} {
		t.Run(version, func(t *testing.T) {
			if !toutiaoUsesRuntimeSubjectBinding(version) {
				t.Fatal("Toutiao v2 route did not enable runtime subject binding")
			}
			if !sohuUsesChildBindingVersion(version) {
				t.Fatal("Sohu v2 route did not enable child binding")
			}
			if !baijiahaoUsesStableSubjectBinding(version) {
				t.Fatal("Baijiahao v2 route did not enable stable subject binding")
			}
		})
	}
}

func TestReviewedOnlinePageRuleVersionsMatchPackagedJSON(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate page rule contract test")
	}
	base := filepath.Join(filepath.Dir(source), "..", "..", "..", "..", "pybrowser", "app", "publishers", "platform_rules")
	for _, code := range []string{"toutiao", "zhihu", "sohu", "baijiahao"} {
		t.Run(code, func(t *testing.T) {
			content, err := os.ReadFile(filepath.Join(base, code+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var rule struct {
				Platform     string `json:"platform"`
				RulesVersion string `json:"rules_version"`
			}
			if err := json.Unmarshal(content, &rule); err != nil {
				t.Fatal(err)
			}
			if rule.Platform != code || rule.RulesVersion != reviewedOnlinePageRulesVersion(code) {
				t.Fatalf("Go/JSON page rule contract mismatch for %s", code)
			}
		})
	}
}

func TestOnlinePageRulesRouteDecoding(t *testing.T) {
	cases := []struct {
		name, raw, code, want string
		invalid               bool
	}{
		{"legacy", "{}", "toutiao", "", false},
		{"missing setting", "", "toutiao", "", false},
		{"toutiao current", `{"toutiao":{"version":"2026-12-06.1","account_ids":[17]}}`, "toutiao", toutiaoOnlinePageRulesVersion, false},
		{"toutiao stable cover candidate", `{"toutiao":{"version":"2026-12-06.2","account_ids":[17]}}`, "toutiao", toutiaoStableCoverRulesVersion, false},
		{"toutiao five", `{"toutiao":{"version":"2026-12-05.5","account_ids":[17]}}`, "toutiao", toutiaoFiveRulesVersion, false},
		{"toutiao four", `{"toutiao":{"version":"2026-12-05.4","account_ids":[17]}}`, "toutiao", toutiaoFourRulesVersion, false},
		{"toutiao prior", `{"toutiao":{"version":"2026-12-05.3","account_ids":[17]}}`, "toutiao", toutiaoPriorRulesVersion, false},
		{"toutiao earlier", `{"toutiao":{"version":"2026-12-05.2","account_ids":[17]}}`, "toutiao", toutiaoEarlierRulesVersion, false},
		{"toutiao intermediate", `{"toutiao":{"version":"2026-12-05.1","account_ids":[17]}}`, "toutiao", toutiaoIntermediateRulesVersion, false},
		{"toutiao pinned previous", `{"toutiao":{"version":"2026-11-27.2","account_ids":[17]}}`, "toutiao", toutiaoPreviousRulesVersion, false},
		{"other platform stays legacy", `{"toutiao":{"version":"2026-11-27.2","account_ids":[17]}}`, "sohu", "", false},
		{"zhihu", `{"zhihu":{"version":"2026-11-26.3","account_ids":[17]}}`, "zhihu", zhihuOnlinePageRulesVersion, false},
		{"sohu current", `{"sohu":{"version":"2026-12-06.2","account_ids":[17]}}`, "sohu", sohuOnlinePageRulesVersion, false},
		{"sohu previous current", `{"sohu":{"version":"2026-12-06.1","account_ids":[17]}}`, "sohu", sohuPreviousCurrentRulesVersion, false},
		{"sohu last", `{"sohu":{"version":"2026-12-05.3","account_ids":[17]}}`, "sohu", sohuLastPageRulesVersion, false},
		{"sohu intermediate", `{"sohu":{"version":"2026-12-05.2","account_ids":[17]}}`, "sohu", sohuIntermediatePageRulesVersion, false},
		{"sohu prior", `{"sohu":{"version":"2026-12-05.1","account_ids":[17]}}`, "sohu", sohuPriorPageRulesVersion, false},
		{"sohu pinned previous", `{"sohu":{"version":"2026-12-02.2","account_ids":[17]}}`, "sohu", sohuPreviousPageRulesVersion, false},
		{"baijiahao reviewed route", `{"baijiahao":{"version":"2026-12-05.4","account_ids":[17]}}`, "baijiahao", baijiahaoOnlinePageRulesVersion, false},
		{"baijiahao next stable route", `{"baijiahao":{"version":"2026-12-06.2","account_ids":[17]}}`, "baijiahao", baijiahaoNextStableRulesVersion, false},
		{"baijiahao delayed model route", `{"baijiahao":{"version":"2026-12-06.3","account_ids":[17]}}`, "baijiahao", baijiahaoDelayedModelRulesVersion, false},
		{"baijiahao all-unready model route", `{"baijiahao":{"version":"2026-12-06.4","account_ids":[17]}}`, "baijiahao", baijiahaoAllUnreadyRulesVersion, false},
		{"baijiahao focus reprobe route", `{"baijiahao":{"version":"2026-12-06.5","account_ids":[17]}}`, "baijiahao", baijiahaoFocusReprobeRulesVersion, false},
		{"baijiahao window probe route", `{"baijiahao":{"version":"2026-12-06.6","account_ids":[17]}}`, "baijiahao", baijiahaoWindowProbeRulesVersion, false},
		{"baijiahao lifecycle route", `{"baijiahao":{"version":"2026-12-06.7","account_ids":[17]}}`, "baijiahao", baijiahaoLifecycleRulesVersion, false},
		{"baijiahao editor shape route", `{"baijiahao":{"version":"2026-12-06.8","account_ids":[17]}}`, "baijiahao", baijiahaoEditorShapeRulesVersion, false},
		{"baijiahao native paste route", `{"baijiahao":{"version":"2026-12-06.9","account_ids":[17]}}`, "baijiahao", baijiahaoNativePasteRulesVersion, false},
		{"baijiahao stable rollback route", `{"baijiahao":{"version":"2026-12-06.1","account_ids":[17]}}`, "baijiahao", baijiahaoStableRulesVersion, false},
		{"baijiahao intermediate route", `{"baijiahao":{"version":"2026-12-05.3","account_ids":[17]}}`, "baijiahao", baijiahaoIntermediateRulesVersion, false},
		{"baijiahao earlier route", `{"baijiahao":{"version":"2026-12-05.2","account_ids":[17]}}`, "baijiahao", baijiahaoEarlierRulesVersion, false},
		{"baijiahao older route", `{"baijiahao":{"version":"2026-12-05.1","account_ids":[17]}}`, "baijiahao", baijiahaoOlderRulesVersion, false},
		{"baijiahao pinned previous", `{"baijiahao":{"version":"2026-12-02.3","account_ids":[17]}}`, "baijiahao", baijiahaoPreviousRulesVersion, false},
		{"baijiahao unlisted", `{"baijiahao":{"version":"2026-12-02.3","account_ids":[18]}}`, "baijiahao", "", false},
		{"baijiahao wrong version", `{"baijiahao":{"version":"2026-12-01.1","account_ids":[17]}}`, "baijiahao", "", true},
		{"all four selected", `{"toutiao":{"version":"2026-11-27.2","account_ids":[18]},"zhihu":{"version":"2026-11-26.3","account_ids":[18]},"sohu":{"version":"2026-12-02.2","account_ids":[18]},"baijiahao":{"version":"2026-12-05.4","account_ids":[17]}}`, "baijiahao", baijiahaoOnlinePageRulesVersion, false},
		{"sohu unlisted", `{"sohu":{"version":"2026-12-02.2","account_ids":[18]}}`, "sohu", "", false},
		{"sohu wrong version", `{"sohu":{"version":"2026-11-27.4","account_ids":[17]}}`, "sohu", "", true},
		{"zhihu unlisted", `{"zhihu":{"version":"2026-11-26.3","account_ids":[18]}}`, "zhihu", "", false},
		{"both platforms", `{"toutiao":{"version":"2026-11-27.2","account_ids":[18]},"zhihu":{"version":"2026-11-26.3","account_ids":[17]}}`, "zhihu", zhihuOnlinePageRulesVersion, false},
		{"invalid second platform", `{"toutiao":{"version":"2026-11-27.2","account_ids":[17]},"zhihu":{"version":"2026-11-26.4","account_ids":[17]}}`, "toutiao", "", true},
		{"unknown platform", `{"bilibili":{"version":"2026-11-27.3","account_ids":[17]}}`, "toutiao", "", true},
		{"unreviewed version", `{"toutiao":{"version":"2026-11-27.3","account_ids":[17]}}`, "toutiao", "", true},
		{"unlisted account", `{"toutiao":{"version":"2026-11-27.2","account_ids":[18]}}`, "toutiao", "", false},
		{"all toutiao accounts", `{"toutiao":{"version":"2026-12-06.1","all_accounts":true}}`, "toutiao", toutiaoOnlinePageRulesVersion, false},
		{"all zhihu accounts", `{"zhihu":{"version":"2026-11-26.3","all_accounts":true}}`, "zhihu", zhihuOnlinePageRulesVersion, false},
		{"all sohu accounts", `{"sohu":{"version":"2026-12-06.2","all_accounts":true}}`, "sohu", sohuOnlinePageRulesVersion, false},
		{"all baijiahao accounts", `{"baijiahao":{"version":"2026-12-05.4","all_accounts":true}}`, "baijiahao", baijiahaoOnlinePageRulesVersion, false},
		{"all accounts false rejected", `{"toutiao":{"version":"2026-11-27.2","all_accounts":false}}`, "toutiao", "", true},
		{"both selectors rejected", `{"toutiao":{"version":"2026-11-27.2","all_accounts":true,"account_ids":[17]}}`, "toutiao", "", true},
		{"global route rejected", `{"toutiao":"2026-11-27.2"}`, "toutiao", "", true},
		{"duplicate account rejected", `{"toutiao":{"version":"2026-11-27.2","account_ids":[17,17]}}`, "toutiao", "", true},
		{"bad JSON", "{", "toutiao", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodeOnlinePageRulesRoute(tc.raw, tc.code, 17)
			if (err != nil) != tc.invalid || got != tc.want {
				t.Fatalf("version=%q err=%v; want %q invalid=%v", got, err, tc.want, tc.invalid)
			}
		})
	}
}

func TestOnlineRuleRequiresBoundSubjectHash(t *testing.T) {
	for _, value := range []string{"", "not-a-sha256", strings.Repeat("g", 64), strings.Repeat("A", 64)} {
		if onlineRuleSubjectHashValid(value) {
			t.Fatalf("invalid subject hash accepted: %q", value)
		}
	}
	if !onlineRuleSubjectHashValid(strings.Repeat("a", 64)) {
		t.Fatal("valid platform subject hash rejected")
	}
}

func TestOnlinePageRulesVersionTxReadsRoute(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	mock.ExpectQuery("SELECT .* FROM `system_settings`").
		WithArgs(settingsCategory, keyOnlinePageRulesRoutes, 1).
		WillReturnRows(sqlmock.NewRows([]string{"setting_value"}).AddRow(`{"toutiao":{"version":"2026-11-27.2","account_ids":[17]}}`))
	got, err := onlinePageRulesVersionTx(svc.db, "toutiao", 17)
	if err != nil || got != toutiaoPreviousRulesVersion {
		t.Fatalf("pinned version=%q err=%v", got, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestZhihuOnlinePageRulesVersionTxReadsRoute(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	mock.ExpectQuery("SELECT .* FROM `system_settings`").
		WithArgs(settingsCategory, keyOnlinePageRulesRoutes, 1).
		WillReturnRows(sqlmock.NewRows([]string{"setting_value"}).AddRow(`{"zhihu":{"version":"2026-11-26.3","account_ids":[17]}}`))
	got, err := onlinePageRulesVersionTx(svc.db, "zhihu", 17)
	if err != nil || got != zhihuOnlinePageRulesVersion {
		t.Fatalf("pinned Zhihu version=%q err=%v", got, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestOnlineAccountSubjectHashReachesExecutor(t *testing.T) {
	hash := strings.Repeat("b", 64)
	account := &platformaccount.Account{
		ID: 17, TenantID: 23, PlatformCode: "toutiao",
		PlatformSubjectHash: hash,
	}
	platformAccount := toPlatformAccount(account, nil)
	if platformAccount.PlatformSubjectHash != hash {
		t.Fatal("platform account lost subject binding")
	}
	dto := toAccountDTO(platformAccount)
	if dto.PlatformSubjectHash != hash {
		t.Fatal("executor DTO lost subject binding")
	}
}

// The Sohu candidate must not silently choose a matrix subaccount from a
// mutable account note or a localStorage display name.
func TestVersionedSohuRequiresEncryptedMatrixTarget(t *testing.T) {
	cases := []struct {
		name   string
		bundle *platform.CookieBundle
		public map[string]string
		want   bool
	}{
		{"missing bundle", nil, nil, false},
		{"missing target", &platform.CookieBundle{}, nil, false},
		{"encrypted target", &platform.CookieBundle{Extra: map[string]string{"sohu_target_account_name": "one"}}, nil, true},
		{"matrix parent differs from child", &platform.CookieBundle{
			PrimaryOrigin: "https://mp.sohu.com", Extra: map[string]string{"sohu_target_account_name": "child"},
			SessionStorage: map[string]string{"currentAccount": `{"id":1234,"name":"parent"}`},
		}, nil, true},
		{"existing encrypted local storage", &platform.CookieBundle{LocalStorage: map[string]string{"currentAccount": `{"id":1234,"name":"one"}`}}, nil, false},
		{"existing scoped local storage", &platform.CookieBundle{PrimaryOrigin: "https://mp.sohu.com", LocalStorage: map[string]string{"currentAccount": `{"id":1234,"name":"one"}`}}, nil, false},
		{"wrong storage origin", &platform.CookieBundle{PrimaryOrigin: "https://other.example", LocalStorage: map[string]string{"currentAccount": `{"id":1234,"name":"one"}`}}, nil, false},
		{"local storage missing id", &platform.CookieBundle{LocalStorage: map[string]string{"currentAccount": `{"name":"one"}`}}, nil, false},
		{"local storage conflicting note", &platform.CookieBundle{LocalStorage: map[string]string{"currentAccount": `{"id":1234,"name":"one"}`}}, map[string]string{"sohu_target_account_name": "other"}, false},
		{"matching public note", &platform.CookieBundle{Extra: map[string]string{"sohu_target_account_name": "one"}}, map[string]string{"sohu_target_account_name": "one"}, true},
		{"conflicting public note", &platform.CookieBundle{Extra: map[string]string{"sohu_target_account_name": "one"}}, map[string]string{"sohu_target_account_name": "other"}, false},
		{"invalid target", &platform.CookieBundle{Extra: map[string]string{"sohu_target_account_name": "one\nother"}}, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := versionedSohuMatrixTargetBound(tc.bundle, tc.public); got != tc.want {
				t.Fatalf("matrix target bound=%v, want %v", got, tc.want)
			}
		})
	}
}

func TestSohuOnlinePageRulesVersionTxReadsRoute(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	mock.ExpectQuery("SELECT .* FROM `system_settings`").
		WithArgs(settingsCategory, keyOnlinePageRulesRoutes, 1).
		WillReturnRows(sqlmock.NewRows([]string{"setting_value"}).AddRow(`{"sohu":{"version":"2026-12-02.2","account_ids":[17]}}`))
	got, err := onlinePageRulesVersionTx(svc.db, "sohu", 17)
	if err != nil || got != sohuPreviousPageRulesVersion {
		t.Fatalf("pinned Sohu version=%q err=%v", got, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSohuReviewedRouteRequiresExactVersion(t *testing.T) {
	if !onlinePageRulesExecutable("sohu", "") {
		t.Fatal("legacy Sohu flow must remain available")
	}
	if !onlinePageRulesExecutable("sohu", sohuOnlinePageRulesVersion) {
		t.Fatal("reviewed Sohu route must be executable when selected")
	}
	if !onlinePageRulesExecutable("sohu", sohuPreviousPageRulesVersion) {
		t.Fatal("in-flight Sohu attempts must keep their previous reviewed rule")
	}
	if onlinePageRulesExecutable("sohu", "2026-12-02.1") {
		t.Fatal("previous Sohu version must not be executed")
	}
}

func TestBaijiahaoReviewedRouteRequiresExactVersion(t *testing.T) {
	if !onlinePageRulesExecutable("baijiahao", "") {
		t.Fatal("legacy Baijiahao flow must remain available")
	}
	if !onlinePageRulesExecutable("baijiahao", baijiahaoOnlinePageRulesVersion) {
		t.Fatal("reviewed Baijiahao route must be executable when selected")
	}
	if onlinePageRulesExecutable("baijiahao", "2026-12-02.1") {
		t.Fatal("unknown Baijiahao version must not be executed")
	}
}

func TestBaijiahaoOnlinePageRulesVersionTxReadsAccountRoute(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	mock.ExpectQuery("SELECT .* FROM `system_settings`").
		WithArgs(settingsCategory, keyOnlinePageRulesRoutes, 1).
		WillReturnRows(sqlmock.NewRows([]string{"setting_value"}).AddRow(`{"baijiahao":{"version":"2026-12-05.4","account_ids":[17]}}`))
	got, err := onlinePageRulesVersionTx(svc.db, "baijiahao", 17)
	if err != nil || got != baijiahaoOnlinePageRulesVersion {
		t.Fatalf("pinned Baijiahao candidate=%q err=%v", got, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestVersionedOnlineClaimWaitsForRunningExecutorRevision(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	expectPoolPolicy(mock, 0, 0)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `system_settings`").
		WithArgs(settingsCategory, keyOnlinePageRulesRoutes, 1).
		WillReturnRows(sqlmock.NewRows([]string{"setting_value"}).AddRow(`{"toutiao":{"version":"2026-11-27.2","account_ids":[17]}}`))
	mock.ExpectExec("UPDATE `publish_records`").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	rec := publish.Record{ID: 42, TenantID: 23, AccountID: 17,
		PlatformCode: "toutiao", Status: publish.StatusPending, ExecutionChannel: publish.ExecutionOnline}
	if svc.claimPublishRecordWithGrantAndVersion(&rec, false) {
		t.Fatal("versioned record was claimed without a running executor revision")
	}
	if rec.PageRulesVersion != "" {
		t.Fatal("unclaimed record acquired a page rule version")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestVersionedOnlineExecutionRejectsChangedExecutorBeforeBrowser(t *testing.T) {
	svc := &Service{}
	rec := &publish.Record{PageRulesVersion: toutiaoOnlinePageRulesVersion,
		ExecutorRevision: "g0000000000000000p0000000000000000"}
	err := svc.runPublishWithPolicyAndGrant(context.Background(), rec, false, false)
	if !errors.Is(err, platform.ErrPlatformDown) {
		t.Fatalf("versioned execution must stop before browser use: %v", err)
	}
}

func TestSohuInFlightChildBindingVersionsRemainValid(t *testing.T) {
	for _, version := range []string{sohuPreviousCurrentRulesVersion, sohuOnlinePageRulesVersion} {
		if !sohuUsesChildBindingVersion(version) || !onlinePageRulesExecutable("sohu", version) {
			t.Fatalf("Sohu child binding version rejected: %s", version)
		}
	}
	if sohuUsesChildBindingVersion(sohuPriorPageRulesVersion) {
		t.Fatal("legacy Sohu route unexpectedly gained runtime binding")
	}
}

func TestBaijiaServerSaveRulesArePlatformScoped(t *testing.T) {
	if !onlinePageRulesVersionAllowed("baijiahao", baijiahaoServerSaveRulesVersion) {
		t.Fatal("reviewed Baijia server save rules unavailable")
	}
	if onlinePageRulesVersionAllowed("toutiao", baijiahaoServerSaveRulesVersion) || onlinePageRulesVersionAllowed("sohu", baijiahaoServerSaveRulesVersion) {
		t.Fatal("Baijia server save rules accepted for another platform")
	}
}
