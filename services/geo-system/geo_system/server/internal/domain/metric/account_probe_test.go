package metric

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/robfig/cron/v3"
	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestProbeDateUsesBeijingTimezone(t *testing.T) {
	tests := []struct {
		at   string
		date string
	}{
		{"2026-11-12T01:59:00Z", "2026-11-12"},
		{"2026-11-12T02:00:00Z", "2026-11-12"},
		{"2026-11-13T02:00:00Z", "2026-11-13"},
		{"2026-11-14T02:00:00Z", "2026-11-14"},
		{"2026-11-15T18:00:00Z", "2026-11-16"},
	}
	for _, tc := range tests {
		at, err := time.Parse(time.RFC3339, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if got := probeBeijingDate(at).Format("2006-01-02"); got != tc.date {
			t.Errorf("%s date=%s, want %s", tc.at, got, tc.date)
		}
	}
}

func TestProbeCronSkipsWeekend(t *testing.T) {
	schedule, err := cron.ParseStandard(OperatorAccountProbeCron)
	if err != nil {
		t.Fatal(err)
	}
	loc := probeBeijingDate(time.Now()).Location()
	friday := time.Date(2026, 11, 13, 10, 0, 0, 0, loc)
	if got := schedule.Next(friday); !got.Equal(time.Date(2026, 11, 16, 10, 0, 0, 0, loc)) {
		t.Fatalf("next run = %s, want Monday 10:00 Beijing", got)
	}
}

func TestProbeAnswerAndFailureClasses(t *testing.T) {
	for _, tc := range []struct {
		answer string
		ok     bool
	}{
		{"43", true}, {"答案是 43。", true}, {"17+26=43", true},
		{"", false}, {"42", false}, {"抱歉，无法回答 43", false},
		{"当前模型使用人数较多，请稍后再试 43", false},
	} {
		if got := answerMatchesProbe(tc.answer, "43"); got != tc.ok {
			t.Errorf("answer %q: got %v, want %v", tc.answer, got, tc.ok)
		}
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{ErrAccountBusy, "账号正在执行监测或被手动占用"},
		{prober.ErrLoginRequired, "账号登录已失效"},
		{prober.ErrCaptcha, "平台要求验证码"},
		{context.DeadlineExceeded, "询问超时"},
		{errProbeInvalidAnswer, "回答为空、不正确或无法验证"},
		{errors.New("secret-cookie-token"), "平台询问执行异常"},
	} {
		if got := probeFailureReason(tc.err); got != tc.want {
			t.Errorf("error %v: got %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestProbeWebhookValidationAndDelivery(t *testing.T) {
	valid := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc-123"
	if err := ValidateAccountProbeWebhookURL(valid); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		"http://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc",
		"https://127.0.0.1/cgi-bin/webhook/send?key=abc",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc&other=1",
	} {
		if err := ValidateAccountProbeWebhookURL(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	run := accountProbe{AccountID: 17, PlatformCode: "doubao", AccountName: "运营一号", LoginName: "login-1",
		Question: "secret-question", ExpectedAnswer: "secret-answer", FailureReason: "账号登录已失效", CreatedAt: time.Now()}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request method/header: %s %s", r.Method, r.Header.Get("Content-Type"))
		}
		var payload struct {
			MsgType string `json:"msgtype"`
			Text    struct {
				Content string `json:"content"`
			} `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if payload.MsgType != "text" || !strings.Contains(payload.Text.Content, "doubao") || !strings.Contains(payload.Text.Content, "运营一号") || !strings.Contains(payload.Text.Content, "账号登录已失效") {
			t.Errorf("message = %+v", payload)
		}
		if strings.Contains(payload.Text.Content, "secret-question") || strings.Contains(payload.Text.Content, "secret-answer") {
			t.Error("probe question or answer leaked")
		}
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer server.Close()
	if err := sendAccountProbeWebhookRequest(context.Background(), server.Client(), server.URL, run); err != nil {
		t.Fatal(err)
	}
	errorServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"errcode":45009,"errmsg":"rate limit"}`))
	}))
	defer errorServer.Close()
	if err := sendAccountProbeWebhookRequest(context.Background(), errorServer.Client(), errorServer.URL, run); err == nil {
		t.Fatal("WeCom error code treated as success")
	}
}

func TestProbeDailyClaimPreventsSecondQuestion(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{SkipDefaultTransaction: true})
	if err != nil {
		t.Fatal(err)
	}
	called := 0
	s := &Scheduler{repo: NewRepository(db), log: zap.NewNop(), probeAskOverride: func(_ context.Context, _, _ int64, _ probeQuestion) error {
		called++
		return nil
	}}
	acc := &platformaccount.Account{ID: 7, TenantID: 1, PlatformCode: "doubao", AccountName: "巡检账号"}
	day := probeBeijingDate(time.Now())
	mock.ExpectExec("INSERT INTO `metric_account_probes`").WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectExec("UPDATE `metric_account_probes`").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO `metric_account_probes`").WillReturnResult(sqlmock.NewResult(0, 0))
	s.runOperatorAccountProbe(context.Background(), 1, day, "豆包", acc)
	s.runOperatorAccountProbe(context.Background(), 1, day, "豆包", acc)
	if called != 1 {
		t.Fatalf("external question sent %d times, want once", called)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestProbeRecoveryFinalizesWithoutQuestion(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{SkipDefaultTransaction: true})
	if err != nil {
		t.Fatal(err)
	}
	s := &Scheduler{repo: NewRepository(db), log: zap.NewNop(), probeAskOverride: func(context.Context, int64, int64, probeQuestion) error {
		t.Fatal("recovery must not resend question")
		return nil
	}}
	mock.ExpectExec("UPDATE `metric_account_probes`").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE `metric_login_sessions`").WillReturnResult(sqlmock.NewResult(0, 1))
	if err := s.RecoverOperatorAccountProbes(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
