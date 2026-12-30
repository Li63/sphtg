package metric

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestManualBrowserPhase(t *testing.T) {
	for _, phase := range []string{LoginPhaseManualBrowse, LoginPhaseManualSaving} {
		if !isManualBrowserPhase(phase) {
			t.Errorf("isManualBrowserPhase(%q) = false, want true", phase)
		}
	}
	for _, phase := range []string{"", LoginPhaseInteractiveLogin, LoginPhaseFinalizing} {
		if isManualBrowserPhase(phase) {
			t.Errorf("isManualBrowserPhase(%q) = true, want false", phase)
		}
	}
}

func TestMetricManualCookieRestoreFailureNoteRedactsCredential(t *testing.T) {
	const secret = "cookie-secret-value"
	note := metricManualCookieRestoreFailureNote(errors.New("CDP rejected sid=" + secret))
	if note != "还原账号 Cookie 失败" || strings.Contains(note, secret) {
		t.Fatalf("manual login note leaked cookie value: %q", note)
	}
}

func TestMetricManualCredentialScopesAreSessionSpecific(t *testing.T) {
	if metricManualSessionCredentialScope(7) == metricManualCandidateCredentialScope(7) {
		t.Fatal("interactive and candidate credential scopes must differ")
	}
	if metricManualSessionCredentialScope(7) == metricManualSessionCredentialScope(8) {
		t.Fatal("manual sessions must not share an interactive credential scope")
	}
}

func TestQueryAccountIDsDeduplicatesAndSorts(t *testing.T) {
	queries := []*Query{
		{AccountID: 9},
		nil,
		{AccountID: 3},
		{AccountID: 9},
		{AccountID: 0},
		{AccountID: 5},
	}
	want := []int64{3, 5, 9}
	if got := queryAccountIDs(queries); !reflect.DeepEqual(got, want) {
		t.Fatalf("queryAccountIDs() = %v, want %v", got, want)
	}
}

func TestMetricRuleHomeURL(t *testing.T) {
	cases := []struct {
		name string
		rule *rule.Rule
		want string
	}{
		{name: "home", rule: &rule.Rule{HomeURL: " https://example.com/home ", LoginURL: "https://example.com/login"}, want: "https://example.com/home"},
		{name: "login fallback", rule: &rule.Rule{LoginURL: " https://example.com/login "}, want: "https://example.com/login"},
		{name: "blank", rule: &rule.Rule{}, want: "about:blank"},
		{name: "nil", want: "about:blank"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := metricRuleHomeURL(tc.rule); got != tc.want {
				t.Fatalf("metricRuleHomeURL() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMetricUniqueConstraintError(t *testing.T) {
	for _, err := range []error{
		errors.New("Error 1062: Duplicate entry '7' for key 'uk_metric_active_target_account'"),
		errors.New("UNIQUE constraint failed"),
		errors.New("duplicate key value violates unique constraint"),
	} {
		if !isMetricUniqueConstraintError(err) {
			t.Errorf("isMetricUniqueConstraintError(%q) = false, want true", err)
		}
	}
	if isMetricUniqueConstraintError(errors.New("connection refused")) {
		t.Fatal("non-unique database error was classified as a unique constraint error")
	}
}

func TestMetricManualAccountQueryOccupancyUsesQueryLease(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query string
		count int64
	}{
		{"terminal task without lease", "status = \\? OR dispatch_owner <> ''", 0},
		{"running query", "status = \\? OR dispatch_owner <> ''", 1},
		{"unreleased terminal lease", "status = \\? OR dispatch_owner <> ''", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sqlDB, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer sqlDB.Close()
			db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}),
				&gorm.Config{SkipDefaultTransaction: true})
			if err != nil {
				t.Fatal(err)
			}
			mock.ExpectQuery("SELECT count\\(\\*\\).*metric_queries.*"+tc.query).
				WithArgs(int64(42), QueryStatusRunning).
				WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(tc.count))
			got, err := metricManualAccountQueryOccupancy(db, 42)
			if err != nil || got != tc.count {
				t.Fatalf("occupancy=%d, err=%v; want %d", got, err, tc.count)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
