package selfmedia

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-rod/rod"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

func expectInterventionDedup(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("SELECT .* FROM `articles`.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11))
	mock.ExpectQuery("SELECT .* FROM `publish_records`").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery("SELECT .* FROM `organizations`").WillReturnRows(sqlmock.NewRows([]string{"selfmedia_dedup_mode"}).AddRow(DedupModeNone))
	mock.ExpectQuery("SELECT .* FROM `publish_records`").WillReturnRows(sqlmock.NewRows([]string{"id"}))
}

func TestDispatchAndRetryInterventionBudget(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	svc.tenants = tenant.NewService(svc.db)
	svc.articles = article.NewService(svc.db)
	svc.accounts = platformaccount.NewService(svc.db, nil)
	svc.log = zap.NewNop()
	for range 2 {
		mock.ExpectQuery("SELECT .* FROM `organizations`").WillReturnRows(sqlmock.NewRows([]string{"id", "selfmedia_enabled", "cert_status"}).AddRow(7, 1, tenant.CertStatusVerified))
	}
	mock.ExpectQuery("FROM organizations AS enterprise").WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id", "proxy_pool_enabled"}).AddRow(0, 0))
	mock.ExpectQuery("SELECT .* FROM `articles`").WillReturnRows(sqlmock.NewRows([]string{"id", "title", "content"}).AddRow(11, "测试文章首次发布", strings.Repeat("这是一篇测试文章。", 100)))
	mock.ExpectQuery("SELECT .* FROM `organizations`").WillReturnRows(sqlmock.NewRows([]string{"selfmedia_dedup_mode"}).AddRow(DedupModeNone))
	for range 3 {
		mock.ExpectQuery("SELECT .* FROM `platform_accounts`").WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "platform_code"}).AddRow(12, 7, "toutiao"))
	}
	for range 2 {
		mock.ExpectQuery("SELECT .* FROM `publish_records`").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	}
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `publish_records`").WillReturnResult(sqlmock.NewResult(42, 1))
	mock.ExpectCommit()
	result, err := svc.Dispatch(DispatchInput{TenantID: 7, ArticleID: 11, AccountIDs: []int64{12}, SkipContentCheck: true})
	if err != nil || len(result.Created) != 1 {
		t.Fatalf("dispatch = %+v, %v", result, err)
	}
	rec := result.Created[0]
	if rec.ControlMode != "agent" || rec.ManualInterventionAt != nil || strings.Contains(string(rec.Extra), "allow_manual_intervention") || onlineInterventionBudget(rec) != 0 {
		t.Fatalf("first dispatch = %+v", rec)
	}
	rec.Extra = retryRecordUpdates(rec)["extra"].([]byte)
	if onlineInterventionBudget(rec) != 10*time.Minute {
		t.Fatal("missing retry budget")
	}
	rec.ExecutionChannel = publish.ExecutionDesktop
	if onlineInterventionBudget(rec) != 0 || strings.Contains(string(retryRecordUpdates(rec)["extra"].([]byte)), "allow_manual_intervention") {
		t.Fatal("desktop retained online intervention")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func interventionFixture(mode string) publish.Record {
	return publish.Record{ID: 42, TenantID: 7, AccountID: 12, ArticleID: 11, PlatformCode: "zhihu", AttemptID: "round-1",
		Status: publish.StatusRunning, ExecutionChannel: publish.ExecutionOnline, ControlMode: mode,
		Extra: json.RawMessage(`{"allow_manual_intervention":true}`)}
}

func interventionRows(rec publish.Record) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "tenant_id", "account_id", "article_id", "platform_code", "attempt_id", "status", "execution_channel", "control_mode", "extra", "final_submit_started_at"}).
		AddRow(rec.ID, rec.TenantID, rec.AccountID, rec.ArticleID, rec.PlatformCode, rec.AttemptID, rec.Status, rec.ExecutionChannel, rec.ControlMode, []byte(rec.Extra), rec.FinalSubmitStartedAt)
}

const interventionQuery = "SELECT .* FROM `publish_records` WHERE id = .* AND tenant_id = .* AND platform_code IN"

func TestOnlineInterventionGuards(t *testing.T) {
	now := time.Now()
	for _, test := range []struct {
		name   string
		mutate func(*Service, *publish.Record)
		want   error
	}{
		{"tenant", nil, ErrNotFound},
		{"status", func(_ *Service, rec *publish.Record) { rec.Status = publish.StatusPending; rec.Extra = nil }, ErrRecordNotRunning},
		{"first", func(_ *Service, rec *publish.Record) { rec.Extra = json.RawMessage(`{}`) }, ErrInterventionNotAllowed},
		{"desktop", func(_ *Service, rec *publish.Record) { rec.ExecutionChannel = publish.ExecutionDesktop }, ErrInterventionNotAllowed},
		{"checkpoint", func(_ *Service, rec *publish.Record) { rec.FinalSubmitStartedAt = &now }, ErrFinalSubmitLocked},
		{"legacy", func(_ *Service, rec *publish.Record) {
			rec.Extra = json.RawMessage(`{"allow_manual_intervention":true,"submit_state":" started "}`)
		}, ErrFinalSubmitLocked},
		{"nil client", func(*Service, *publish.Record) {}, ErrEngineUnsupported},
		{"rod", func(svc *Service, rec *publish.Record) {
			svc.pyClient = pybrowser.NewClient(nil)
			svc.recordPages = map[int64]*rod.Page{rec.ID: {}}
		}, ErrEngineUnsupported},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			for _, mode := range []string{"agent", "manual"} {
				rec := interventionFixture(mode)
				rows := sqlmock.NewRows([]string{"id"})
				if test.mutate != nil {
					test.mutate(svc, &rec)
					rows = interventionRows(rec)
				}
				mock.ExpectQuery(interventionQuery).WillReturnRows(rows)
				apply := svc.PauseOnlineIntervention
				if mode == "manual" {
					apply = svc.ResumeOnlineIntervention
				}
				if _, err := apply(t.Context(), 7, 42, 9); !errors.Is(err, test.want) {
					t.Fatalf("from %s: %v, want %v", mode, err, test.want)
				}
			}
		})
	}
}

type onlineInterventionTransport func(*http.Request) string

func (send onlineInterventionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(send(req)))}, nil
}

func mockInterventionClient(t *testing.T, send onlineInterventionTransport) *pybrowser.Client {
	t.Helper()
	previous := http.DefaultTransport
	http.DefaultTransport = send
	t.Cleanup(func() { http.DefaultTransport = previous })
	return pybrowser.NewClient(pybrowser.New(pybrowser.Options{ExternalURL: "http://executor.test"}))
}

func TestOnlineInterventionTransitions(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	const paused = "人工介入中（自动执行已暂停）"
	const resumed = "人工介入已结束，继续自动发布"
	const update = "UPDATE `publish_records` SET .*`extra`=JSON_SET.*WHERE .*tenant_id = .*status = .*attempt_id = .*control_mode = .*final_submit_started_at IS NULL.*submit_state"
	for _, action := range []string{"pause", "resume"} {
		apply, mode, next := svc.PauseOnlineIntervention, "agent", "manual"
		if action == "resume" {
			apply, mode, next = svc.ResumeOnlineIntervention, "manual", "agent"
		}
		svc.pyClient = mockInterventionClient(t, func(req *http.Request) string {
			var body map[string]string
			if json.NewDecoder(req.Body).Decode(&body) != nil || req.URL.Path != "/v1/publish/42/intervention" || body["attempt_id"] != "round-1" || body["action"] != action {
				t.Fatalf("wrong intervention request: %v %v", req.URL, body)
			}
			if action == "pause" {
				return `{"ok":true,"control_mode":"manual","readonly":false,"remaining_intervention_seconds":600}`
			}
			return `{"ok":true,"control_mode":"agent","readonly":true,"remaining_intervention_seconds":590}`
		})
		mock.ExpectQuery(interventionQuery).WillReturnRows(interventionRows(interventionFixture(mode)))
		mock.ExpectBegin()
		pattern := update
		if action == "resume" {
			pattern = "UPDATE `publish_records` SET .*`extra`=JSON_SET.*WHERE .*tenant_id = .*status = .*attempt_id = .*control_mode = .*allow_manual_intervention"
		}
		write := mock.ExpectExec(pattern)
		if action == "pause" {
			write.WithArgs(next, paused, paused, sqlmock.AnyArg(), sqlmock.AnyArg(), 42, 7, "running", "round-1", "online", mode)
		} else {
			write.WithArgs(next, resumed, resumed, sqlmock.AnyArg(), 42, 7, "running", "round-1", "online", mode)
		}
		write.WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		result, err := apply(t.Context(), 7, 42, 9)
		if err != nil || result.ControlMode != next || result.Readonly != (action == "resume") || svc.IsRecordViewerInteractive(42) != (action == "pause") {
			t.Fatalf("%s: %+v %v", action, result, err)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestOnlineInterventionLatePauseCannotUnlockViewer(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	rec := interventionFixture("agent")
	svc.pyClient = mockInterventionClient(t, func(req *http.Request) string {
		return `{"ok":true,"control_mode":"manual","readonly":false}`
	})
	svc.registerStepSink(rec.ID, rec.AttemptID, func(string, string) error { return nil })
	if err := svc.db.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("test:checkpoint", func(*gorm.DB) {
		svc.OnRecordStep(rec.ID, rec.AttemptID, "提交", submitStateFinalStarted)
	}); err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery(interventionQuery).WillReturnRows(interventionRows(rec))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `publish_records` SET .*final_submit_started_at IS NULL").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	_, err := svc.PauseOnlineIntervention(t.Context(), 7, 42, 9)
	if !errors.Is(err, ErrFinalSubmitLocked) || svc.IsRecordViewerInteractive(42) {
		t.Fatalf("pause after final checkpoint: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestOnlineInterventionErrorMapping(t *testing.T) {
	for code, want := range map[string]error{
		pybrowser.CodePublishSessionNotFound: ErrPublishSessionNotFound,
		pybrowser.CodeInterventionNotAllowed: ErrInterventionNotAllowed,
		pybrowser.CodeFinalSubmitLocked:      ErrFinalSubmitLocked,
		pybrowser.CodeAttemptMismatch:        ErrAttemptMismatch,
		pybrowser.CodeInterventionTimeout:    ErrInterventionTimeout,
	} {
		if err := interventionError(&pybrowser.APIError{Code: code}); !errors.Is(err, want) {
			t.Errorf("%s: got %v, want %v", code, err, want)
		}
	}
}

func TestOnlineInterventionCheckpoint(t *testing.T) {
	for _, code := range []string{"zhihu", taojianghuCode} {
		t.Run(code, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			rec := interventionFixture("manual")
			rec.PlatformCode = code
			account := platformaccount.Account{ID: 12, TenantID: 7, PlatformCode: code}
			art := article.Article{ID: 11, TenantID: 7}
			spec, _ := Get(code)
			public, sensitive, err := svc.accountPublishConfig(&account)
			if err != nil {
				t.Fatal(err)
			}
			digest, err := publishEvidenceDigest(spec, &account, &art, "", public, sensitive, false)
			if err != nil {
				t.Fatal(err)
			}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT .* FROM `publish_records`").WillReturnRows(interventionRows(rec))
			mock.ExpectQuery("FROM `organizations`.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id"}).AddRow(0))
			mock.ExpectQuery("SELECT .* FROM `system_settings`").WillReturnRows(sqlmock.NewRows([]string{"setting_key", "setting_value"}).
				AddRow(keyOnlineRolloutOpenAll, "true").AddRow(keySafeProbeTargets, "{}").AddRow(keySafeProbeState, "{}"))
			expectAccount := func() {
				mock.ExpectQuery("SELECT .* FROM `platform_accounts`").WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "platform_code"}).AddRow(12, 7, code))
			}
			expectAccount()
			mock.ExpectQuery("SELECT .* FROM `articles`").WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id"}).AddRow(11, 7))
			if code == taojianghuCode {
				expectAccount()
			}
			mock.ExpectQuery("SELECT .* FROM `publish_records`.*FOR UPDATE").WillReturnRows(interventionRows(rec))
			expectInterventionDedup(mock)
			mock.ExpectQuery("SELECT .* FROM `system_settings`").WillReturnRows(sqlmock.NewRows([]string{"setting_value"}).AddRow("{}"))
			write := mock.ExpectExec("UPDATE `publish_records` SET `control_mode`=.*`final_submit_started_at`=")
			if code == taojianghuCode {
				write.WithArgs("agent", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), 42, "round-1", "running")
				mock.ExpectExec("UPDATE `platform_accounts`").WillReturnResult(sqlmock.NewResult(0, 1))
			} else {
				write.WithArgs("agent", "提交", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), 42, "running", "round-1")
			}
			write.WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			svc.setRecordViewerInteractive(42, true)
			svc.registerStepSink(42, rec.AttemptID, func(step, state string) error {
				if svc.IsRecordViewerInteractive(42) {
					t.Fatal("viewer still interactive before checkpoint")
				}
				extra := recordExtra{CurrentStep: step, SubmitState: state, OnlineGlobalGrant: true, CheckpointSnapshotDigest: digest, AllowManualIntervention: true}
				if code == taojianghuCode {
					return svc.persistTaojianghuFinalCheckpoint(&rec, extra)
				}
				return svc.writeExtraWithCheckpoint(42, extra, rec.AttemptID)
			})
			if found, _ := svc.OnRecordStep(42, "stale", "提交", submitStateFinalStarted); found || !svc.IsRecordViewerInteractive(42) {
				t.Fatal("stale callback affected current attempt")
			}
			if found, err := svc.OnRecordStep(42, rec.AttemptID, "提交", submitStateFinalStarted); !found || err != nil || svc.IsRecordViewerInteractive(42) {
				t.Fatalf("checkpoint found=%v err=%v", found, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestInterventionPyPublisherAndCleanup(t *testing.T) {
	client := mockInterventionClient(t, func(req *http.Request) string {
		var payload pybrowser.PublishRequestDTO
		if json.NewDecoder(req.Body).Decode(&payload) != nil || !payload.Opts.AllowManualIntervention {
			t.Fatal("missing intervention opt")
		}
		return `{}`
	})
	pub := pyPublisher{cli: client, recordID: 42}
	if _, err := pub.Publish(t.Context(), &platform.Account{}, &platform.Article{}, platform.PublishOpts{AllowManualIntervention: true}); err != nil {
		t.Fatal(err)
	}
	svc := &Service{}
	svc.setRecordViewerInteractive(42, true)
	rec := interventionFixture("manual")
	rec.PageRulesVersion = "mismatch"
	if err := svc.runPublishWithPolicyAndGrant(t.Context(), &rec, false, false); err == nil || svc.IsRecordViewerInteractive(42) {
		t.Fatal("early return left viewer enabled")
	}
}
