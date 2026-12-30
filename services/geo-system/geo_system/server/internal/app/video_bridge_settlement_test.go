package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestVideoAccountStateDistinguishesMissingUserFromDatabaseFailure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		dbErr error
		want  int
	}{
		{name: "missing user", want: http.StatusNotFound},
		{name: "database failure", dbErr: errors.New("database unavailable"), want: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sqlDB, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer sqlDB.Close()
			db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			if err != nil {
				t.Fatal(err)
			}
			query := mock.ExpectQuery("(?s)SELECT u.id.*o.parent_agent_id = 0").WithArgs(int64(8))
			if tc.dbErr != nil {
				query.WillReturnError(tc.dbErr)
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"id"}))
			}
			a := &App{db: db, log: zap.NewNop()}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Params = gin.Params{{Key: "id", Value: "8"}}
			c.Request = httptest.NewRequest(http.MethodGet, "/accounts/8/state", nil)
			a.videoBridgeAccountState(c)
			if recorder.Code != tc.want {
				t.Fatalf("status=%d body=%s, want %d", recorder.Code, recorder.Body.String(), tc.want)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestVideoSettlementChargesOnceAndReplaysSameResult(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	a := &App{db: db, log: zap.NewNop()}
	created := time.Now()
	quoteColumns := []string{"id", "external_key", "tenant_id", "user_id", "video_job_id", "credits_per_second", "duration_ms", "charged_seconds", "charged_credits", "status", "created_at", "settled_at"}
	newQuote := func(jobID any, duration, seconds, credits int64, status string) *sqlmock.Rows {
		return sqlmock.NewRows(quoteColumns).AddRow(7, "video_test_key", 3, 8, jobID, 5, duration, seconds, credits, status, created, nil)
	}

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .*video_workbench_quotes").WillReturnRows(newQuote(nil, 0, 0, 0, "quoted"))
	mock.ExpectExec("UPDATE .*credit_balances").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT .*credit_balances").WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "credits", "version", "created_at", "updated_at"}).AddRow(2, 3, -6, 2, created, created))
	mock.ExpectExec("INSERT INTO .*credit_transactions").WithArgs(
		int64(3), int64(-10), int64(-6), "consume_video", "video_workbench", int64(42), sqlmock.AnyArg(), int64(8), sqlmock.AnyArg(),
	).WillReturnResult(sqlmock.NewResult(10, 1))
	mock.ExpectExec("UPDATE .*video_workbench_quotes").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .*video_workbench_quotes").WillReturnRows(newQuote(42, 1001, 2, 10, "settled"))
	mock.ExpectCommit()

	for attempt := 0; attempt < 2; attempt++ {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/settlements", bytes.NewBufferString(`{"external_key":"video_test_key","video_job_id":42,"duration_ms":1001}`))
		a.videoBridgeSettle(c)
		if recorder.Code != http.StatusOK {
			t.Fatalf("attempt %d: status=%d body=%s", attempt, recorder.Code, recorder.Body.String())
		}
		var response struct {
			Seconds int64 `json:"charged_seconds"`
			Credits int64 `json:"charged_credits"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.Seconds != 2 || response.Credits != 10 {
			t.Fatalf("attempt %d: wrong charge %+v", attempt, response)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestVideoQuoteReplayKeepsOriginalPriceWhenCurrentPriceIsDisabled(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("(?s)SELECT u.id.*o.parent_agent_id = 0").WithArgs(int64(8)).WillReturnRows(
		sqlmock.NewRows([]string{"id", "tenant_id", "email", "username", "display_name", "password_hash", "status", "session_version", "deleted_at", "org_status", "migration_status", "org_deleted_at"}).
			AddRow(8, 3, "geo@example.com", "geo", "GEO", "$2a$10$hash", 1, 2, nil, 1, "", nil),
	)
	mock.ExpectQuery("SELECT .*video_workbench_quotes").WillReturnRows(
		sqlmock.NewRows([]string{"id", "external_key", "tenant_id", "user_id", "video_job_id", "credits_per_second", "duration_ms", "charged_seconds", "charged_credits", "status", "created_at", "settled_at"}).
			AddRow(7, "video_test_key", 3, 8, nil, 5, 0, 0, 0, "quoted", time.Now(), nil),
	)
	a := &App{db: db, log: zap.NewNop()}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/quotes", bytes.NewBufferString(`{"external_key":"video_test_key","tenant_id":3,"user_id":8}`))
	a.videoBridgeQuote(c)
	if recorder.Code != http.StatusOK || !bytes.Contains(recorder.Body.Bytes(), []byte(`"credits_per_second":5`)) {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestVideoAccountSyncExcludesNonDirectUsers(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("(?s)SELECT u.id.*o.parent_agent_id = 0").WithArgs(int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/api/internal/geo/accounts/8" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("unexpected account sync: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	t.Setenv("GEO_VIDEO_BRIDGE_SECRET", "secret")
	t.Setenv("GEO_VIDEO_WORKBENCH_URL", server.URL)
	a := &App{db: db, log: zap.NewNop()}
	if err := a.deliverVideoAccount(context.Background(), 8); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestVideoAccountOutboxRetriesWithoutBlockingLaterEvents(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("unexpected account sync: %s %s", r.Method, r.URL.Path)
		}
		if r.URL.Path == "/api/internal/geo/accounts/8" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	t.Setenv("GEO_VIDEO_BRIDGE_SECRET", "secret")
	t.Setenv("GEO_VIDEO_WORKBENCH_URL", server.URL)
	a := &App{db: db, log: zap.NewNop()}

	mock.ExpectQuery("(?s)SELECT id,user_id,attempts FROM .*next_attempt_at <= .*ORDER BY next_attempt_at,id").
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "attempts"}).AddRow(1, 8, 0))
	mock.ExpectQuery("(?s)SELECT u.id.*o.parent_agent_id = 0").WithArgs(int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE .*video_workbench_account_events").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	a.drainVideoAccountEvents(context.Background())

	mock.ExpectQuery("(?s)SELECT id,user_id,attempts FROM .*next_attempt_at <= .*ORDER BY next_attempt_at,id").
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "attempts"}).AddRow(2, 9, 0))
	mock.ExpectQuery("(?s)SELECT u.id.*o.parent_agent_id = 0").WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE .*video_workbench_account_events").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	a.drainVideoAccountEvents(context.Background())

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	if videoAccountRetryDelay(0) != 30*time.Second || videoAccountRetryDelay(5) != 15*time.Minute || videoAccountRetryDelay(50) != 15*time.Minute {
		t.Fatal("account retry delay should back off and cap at 15 minutes")
	}
}

func TestVideoAccountDeliveryKeepsDeleteAfterOlderSnapshot(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("(?s)SELECT u.id.*o.parent_agent_id = 0").WithArgs(int64(8)).WillReturnRows(
		sqlmock.NewRows([]string{"id", "tenant_id", "email", "username", "display_name", "password_hash", "status", "session_version", "deleted_at", "org_status", "migration_status", "org_deleted_at"}).
			AddRow(8, 3, "geo@example.com", "geo", "GEO", "$2a$10$hash", 1, 1, nil, 1, "", nil),
	)
	mock.ExpectQuery("(?s)SELECT u.id.*o.parent_agent_id = 0").WithArgs(int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	firstArrived := make(chan struct{})
	releaseFirst := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/geo/accounts/8" {
			t.Errorf("unexpected account path: %s", r.URL.Path)
		}
		if r.Method == http.MethodPut {
			close(firstArrived)
			<-releaseFirst
		} else if r.Method != http.MethodDelete {
			t.Errorf("unexpected account method: %s", r.Method)
		}
	}))
	defer server.Close()
	t.Setenv("GEO_VIDEO_BRIDGE_SECRET", "secret")
	t.Setenv("GEO_VIDEO_WORKBENCH_URL", server.URL)
	a := &App{db: db, log: zap.NewNop()}
	firstDone := make(chan error, 1)
	secondDone := make(chan error, 1)
	go func() { firstDone <- a.deliverVideoAccount(context.Background(), 8) }()
	select {
	case <-firstArrived:
	case err := <-firstDone:
		t.Fatalf("first account delivery ended before reaching workbench: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("first account delivery did not reach workbench")
	}
	go func() { secondDone <- a.deliverVideoAccount(context.Background(), 8) }()
	select {
	case err := <-secondDone:
		close(releaseFirst)
		t.Fatalf("newer delete overtook older account snapshot: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseFirst)
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	if err := <-secondDone; err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
