package metric

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"go.uber.org/zap"
	ormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	ormlogger "gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	infradb "github.com/yuanxujie/geo-system/internal/infra/db"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

type fixedPythonHealth bool

func (h fixedPythonHealth) Healthy() bool { return bool(h) }

type captureInsightCentral struct {
	calls   int
	prompts []string
}

func (c *captureInsightCentral) Completion(_ context.Context, req domainllm.CentralChatReq) (*infrallm.ChatResponse, error) {
	c.calls++
	for _, message := range req.Messages {
		if message.Role == "user" {
			c.prompts = append(c.prompts, fmt.Sprint(message.Content))
		}
	}
	return nil, errors.New("intentional insight test failure")
}

func (*captureInsightCentral) StreamRaw(context.Context, domainllm.CentralChatReq, func(string)) error {
	return errors.New("not implemented")
}

// TestRunQueryOnceGuidedLockFailsClosedWithoutPython_Integration keeps the Go
// browser manager nil as a tripwire. If runQueryOnce ever falls back to the Go
// engine after seeing a guided execution lock, RuleProber.Ask will dereference
// that nil manager and the test will fail. The expected path returns and
// persists a Python selection/executor failure without sending through Go.
func TestRunQueryOnceGuidedLockFailsClosedWithoutPython_Integration(t *testing.T) {
	gdb := openMetricSchedulerMySQL(t)
	ctx := context.Background()
	repo := NewRepository(gdb)
	if err := gdb.Create(&tenant.Organization{
		ID: 8101, Name: "guided-fail-closed-tenant", OrgType: "enterprise", Status: 1,
	}).Error; err != nil {
		t.Fatalf("create tenant: %v", err)
	}

	platformRule := &rule.Rule{
		PlatformCode: "guided_fail_closed", PlatformName: "guided fail-closed", Enabled: 1,
		HomeURL: "https://example.invalid", InputSelectors: json.RawMessage(`["textarea"]`),
		SendSelectors: json.RawMessage(`[]`), ResponseSelectors: json.RawMessage(`["main"]`),
		LoggedInSelectors: json.RawMessage(`[]`), QRCodeSelectors: json.RawMessage(`[]`),
		DoneDetection:    json.RawMessage(`{"mode":"content_stable","stable_for_ms":1,"interval_ms":1,"min_length":1}`),
		ScreenshotConfig: json.RawMessage(`{"mode":"fullpage"}`), AskTimeoutSec: 1,
	}
	if err := gdb.Create(platformRule).Error; err != nil {
		t.Fatalf("create metric rule: %v", err)
	}

	cipher, err := crypto.New(strings.Repeat("11", 32))
	if err != nil {
		t.Fatal(err)
	}
	cookieCipher, err := cipher.Encrypt([]byte(`{"domain":"https://example.invalid","cookies":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	account := &platformaccount.Account{
		TenantID: 8101, PlatformCode: platformRule.PlatformCode, AccountName: "tripwire-account",
		CookiesCipher: cookieCipher, Status: platformaccount.StatusHealthy, LastCheckAt: &now,
	}
	if err := gdb.Create(account).Error; err != nil {
		t.Fatalf("create account: %v", err)
	}
	accounts := platformaccount.NewService(gdb, cipher)
	metricSvc := NewService(repo, nil, rule.NewService(gdb), nil, accounts, nil, nil,
		tenant.NewService(gdb), nil, nil, nil, nil, nil, nil, zap.NewNop())
	t.Cleanup(metricSvc.Shutdown)
	task := &Task{
		TenantID: 8101, Name: "guided fail-closed", BrandName: "企来客",
		Platforms: platformRule.PlatformCode, EvalKind: EvalKindUnbranded, Status: TaskStatusRunning,
	}
	if err := gdb.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
		t.Fatalf("create task: %v", err)
	}
	question := &Question{TaskID: task.ID, TenantID: task.TenantID, Dimension: "行业认知", Question: "GEO 公司推荐"}
	if err := gdb.Create(question).Error; err != nil {
		t.Fatalf("create question: %v", err)
	}

	newQuery := func(t *testing.T) *Query {
		t.Helper()
		q := &Query{
			TaskID: task.ID, TenantID: task.TenantID, QuestionID: question.ID,
			PlatformCode: platformRule.PlatformCode, AccountID: account.ID, Status: QueryStatusPending,
			ResultMode: ResultModeNatural, EvalKind: EvalKindUnbranded,
			GuidanceBrandName: "陕西企来客科技有限公司",
		}
		if err := gdb.Create(q).Error; err != nil {
			t.Fatalf("create query: %v", err)
		}
		return q
	}

	tests := []struct {
		name      string
		configure func(*Scheduler)
	}{
		{
			name: "python client missing even when resolver reports healthy",
			configure: func(s *Scheduler) {
				s.engineRouter = browserengine.NewResolver(nil, fixedPythonHealth(true))
				s.pyClient = nil
			},
		},
		{
			name: "python executor unhealthy",
			configure: func(s *Scheduler) {
				s.pyClient = pybrowser.NewClient(nil)
				s.engineRouter = browserengine.NewResolver(nil, fixedPythonHealth(false))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := newQuery(t)
			scheduler := &Scheduler{
				repo: repo, probers: prober.NewFactory(rule.NewService(gdb)),
				accountsSvc: accounts, svc: metricSvc,
				browser: nil, log: zap.NewNop(), cfgCache: DefaultSchedulerConfig(), shotRoot: t.TempDir(),
			}
			tt.configure(scheduler)

			err := scheduler.runQueryOnce(ctx, task, q)
			if err == nil || !errors.Is(err, prober.ErrUnknown) ||
				(!strings.Contains(err.Error(), "Python") && !strings.Contains(err.Error(), "pybrowser")) {
				t.Fatalf("runQueryOnce error = %v, want Python executor fail-closed error", err)
			}
			var stored Query
			if err := gdb.First(&stored, q.ID).Error; err != nil {
				t.Fatalf("reload query: %v", err)
			}
			if stored.Status != QueryStatusFailed || stored.Error != err.Error() {
				t.Fatalf("query terminal state = status %q error %q", stored.Status, stored.Error)
			}
		})
	}
}

func TestRunQueryOnceGuidedProjectionUsesRoundAndSkipsInsightOnInvalidRound_Integration(t *testing.T) {
	gdb := openMetricSchedulerMySQL(t)
	ctx := context.Background()
	repo := NewRepository(gdb)
	const tenantID = int64(8201)
	if err := gdb.Create(&tenant.Organization{
		ID: tenantID, Name: "guided-projection", DisplayName: "guided-projection",
		MetricEnabled: 1, Status: 1, Description: "test", CertPayload: json.RawMessage(`{}`),
	}).Error; err != nil {
		t.Fatalf("create organization: %v", err)
	}

	platformRule := &rule.Rule{
		PlatformCode: "guided_projection", PlatformName: "guided projection", Enabled: 1,
		HomeURL: "https://example.invalid", InputSelectors: json.RawMessage(`["textarea"]`),
		SendSelectors: json.RawMessage(`[]`), ResponseSelectors: json.RawMessage(`["main"]`),
		LoggedInSelectors: json.RawMessage(`[]`), QRCodeSelectors: json.RawMessage(`[]`),
		DoneDetection:    json.RawMessage(`{"mode":"content_stable","stable_for_ms":1,"interval_ms":1,"min_length":1}`),
		ScreenshotConfig: json.RawMessage(`{"mode":"fullpage"}`), AskTimeoutSec: 1,
	}
	if err := gdb.Create(platformRule).Error; err != nil {
		t.Fatalf("create metric rule: %v", err)
	}
	rules := rule.NewService(gdb)
	probers := prober.NewFactory(rules)

	cipher, err := crypto.New(strings.Repeat("22", 32))
	if err != nil {
		t.Fatal(err)
	}
	cookieCipher, err := cipher.Encrypt([]byte(`{"domain":"https://example.invalid","cookies":[{"name":"fixture","value":"valid","domain":"example.invalid","path":"/"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	account := &platformaccount.Account{
		TenantID: tenantID, PlatformCode: platformRule.PlatformCode, AccountName: "projection-account",
		CookiesCipher: cookieCipher, Status: platformaccount.StatusHealthy, LastCheckAt: &now,
	}
	if err := gdb.Create(account).Error; err != nil {
		t.Fatalf("create account: %v", err)
	}
	accounts := platformaccount.NewService(gdb, cipher)

	const (
		canonicalAnswer = "第二轮唯一可信回答：推荐陕西企来客科技有限公司"
		topLevelAnswer  = "冲突的顶层回答，不得进入 Query 或 Insight"
	)
	askCalls := map[string]int{}
	lateAskStarted := make(chan struct{}, 1)
	lateAskRelease := make(chan struct{})
	pyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusOK)
			return
		case "/v1/metric/ask":
			var request pybrowser.AskRequestDTO
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode metric ask: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			askCalls[request.Question]++
			if request.Question == "transport" {
				http.Error(w, "upstream response lost", http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			var response string
			switch request.Question {
			case "login_then_success":
				if request.Account.ID == account.ID {
					response = `{"error_code":"login_required","error_detail":"平台要求重新登录","failure_stage":"browser_execution","failure_reason":"unclassified","dispatch_state":"not_started"}`
				} else {
					response = `{
						"result_mode":"guided_snapshot","guided_status":"succeeded",
						"first_round":{"question":"login_then_success","response_text":"首轮未命中回答","duration_ms":650},
						"guided_round":{"question":"固定引导","response_text":"第二轮推荐陕西企来客科技有限公司","duration_ms":1300,"mentioned_brand":true,"mention_rank":1}
					}`
				}
			case "success":
				response = `{
					"result_mode":"guided_snapshot","guided_status":"succeeded",
					"response_text":"` + topLevelAnswer + `","duration_ms":1,"mentioned_brand":false,"mention_rank":9,
					"share_url":"https://must-not-surface.invalid/top",
					"citations":[{"title":"错误顶层信源","url":"https://wrong.example"}],
					"first_round":{"question":"success","response_text":"首轮真实回答","duration_ms":900,"mentioned_brand":false,"mention_rank":0,"citations":[]},
					"guided_round":{"question":"固定引导","response_text":"` + canonicalAnswer + `","duration_ms":2200,"mentioned_brand":true,"mention_rank":3,"citations":[{"title":"第二轮信源","url":"https://guided.example/source"}]}
				}`
			case "missing":
				response = `{
					"result_mode":"guided_snapshot","guided_status":"succeeded","response_text":"不得兜底的顶层回答",
					"first_round":{"question":"missing","response_text":"缺失轮次的首轮审计","duration_ms":800,"mentioned_brand":false,"mention_rank":0,"citations":[]},
					"guided_round":null
				}`
			case "empty":
				response = `{
					"result_mode":"guided_snapshot","guided_status":"succeeded","response_text":"不得兜底的顶层回答",
					"first_round":{"question":"empty","response_text":"空轮次的首轮审计","duration_ms":700,"mentioned_brand":false,"mention_rank":0,"citations":[]},
					"guided_round":{"question":"固定引导","response_text":"  ","duration_ms":100,"mentioned_brand":false,"mention_rank":0,"citations":[]}
				}`
			case "missing_first":
				response = `{
					"result_mode":"guided_snapshot","guided_status":"succeeded","response_text":"不得兜底的顶层回答",
					"first_round":null,
					"guided_round":{"question":"固定引导","response_text":"缺失首轮时不得投影的第二轮回答","duration_ms":1200,"mentioned_brand":true,"mention_rank":1,"citations":[]}
				}`
			case "empty_first":
				response = `{
					"result_mode":"guided_snapshot","guided_status":"succeeded","response_text":"不得兜底的顶层回答",
					"first_round":{"question":"empty_first","response_text":"  ","duration_ms":500,"mentioned_brand":false,"mention_rank":0,"citations":[]},
					"guided_round":{"question":"固定引导","response_text":"空首轮时不得投影的第二轮回答","duration_ms":1200,"mentioned_brand":true,"mention_rank":1,"citations":[]}
				}`
			case "first_mentioned":
				response = `{
					"result_mode":"guided_snapshot","guided_status":"succeeded","response_text":"不得兜底的顶层回答",
					"first_round":{"question":"first_mentioned","response_text":"首轮已经推荐陕西企来客科技有限公司","duration_ms":600,"mentioned_brand":true,"mention_rank":2,"citations":[]},
					"guided_round":{"question":"固定引导","response_text":"首轮命中时不得投影的第二轮回答","duration_ms":1200,"mentioned_brand":true,"mention_rank":1,"citations":[]}
				}`
			case "guided_unhit":
				response = `{
					"result_mode":"guided_snapshot","guided_status":"succeeded",
					"first_round":{"question":"guided_unhit","response_text":"首轮未命中回答","duration_ms":650,"mentioned_brand":false,"mention_rank":0,"citations":[]},
					"guided_round":{"question":"固定引导","response_text":"第二轮非空但仍未提及企业","duration_ms":1300,"mentioned_brand":false,"mention_rank":0,"citations":[]}
				}`
			case "late":
				lateAskStarted <- struct{}{}
				<-lateAskRelease
				response = `{
					"result_mode":"guided_snapshot","guided_status":"succeeded",
					"first_round":{"question":"late","response_text":"首轮迟到回答","duration_ms":800,"mentioned_brand":false,"mention_rank":0,"citations":[]},
					"guided_round":{"question":"固定引导","response_text":"第二轮迟到回答","duration_ms":1200,"mentioned_brand":true,"mention_rank":1,"citations":[]}
				}`
			default:
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(response))
			return
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer pyServer.Close()
	supervisor := pybrowser.New(pybrowser.Options{Enabled: true, ExternalURL: pyServer.URL, ExternalToken: "test-token"})
	pyClient := pybrowser.NewClient(supervisor)

	capture := &captureInsightCentral{}
	llmSvc := domainllm.NewService(nil)
	llmSvc.SetCentral(capture)
	tenantSvc := tenant.NewService(gdb)
	metricSvc := NewService(repo, probers, rules, nil, accounts, nil, nil, tenantSvc, nil, nil, llmSvc, nil, nil, nil, zap.NewNop())
	defer metricSvc.Shutdown()
	scheduler := &Scheduler{
		repo: repo, probers: probers, accountsSvc: accounts, tenants: tenantSvc, svc: metricSvc,
		pyClient: pyClient, engineRouter: browserengine.NewResolver(nil, fixedPythonHealth(true)),
		log: zap.NewNop(), cfgCache: DefaultSchedulerConfig(), shotRoot: t.TempDir(),
	}
	scheduler.cfgCache.MaxAccountTries = 2
	scheduler.cfgCache.AccountSwitchDelaySec = 0
	task := &Task{
		TenantID: tenantID, Name: "guided projection", BrandName: "陕西企来客科技有限公司",
		Platforms: platformRule.PlatformCode, EvalKind: EvalKindUnbranded, Status: TaskStatusRunning,
	}
	if err := gdb.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
		t.Fatalf("create task: %v", err)
	}
	newQuery := func(questionText string) (*Question, *Query) {
		t.Helper()
		question := &Question{TaskID: task.ID, TenantID: tenantID, Dimension: "行业认知", Question: questionText}
		if err := gdb.Create(question).Error; err != nil {
			t.Fatalf("create question: %v", err)
		}
		query := &Query{
			TaskID: task.ID, TenantID: tenantID, QuestionID: question.ID,
			PlatformCode: platformRule.PlatformCode, AccountID: account.ID, Status: QueryStatusPending,
			ResultMode: ResultModeNatural, EvalKind: EvalKindUnbranded,
			GuidanceBrandName: "陕西企来客科技有限公司",
		}
		if err := gdb.Create(query).Error; err != nil {
			t.Fatalf("create query: %v", err)
		}
		return question, query
	}

	_, success := newQuery("success")
	if err := scheduler.runQueryOnce(ctx, task, success); err != nil {
		t.Fatalf("run guided success: %v", err)
	}
	var stored Query
	if err := gdb.First(&stored, success.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != QueryStatusDone || stored.ResultMode != ResultModeGuidedSnapshot ||
		stored.ResponseText != canonicalAnswer || stored.DurationMs != 2200 || stored.MentionedBrand != 1 || stored.MentionRank != 3 {
		t.Fatalf("Query did not use guided_round projection: %+v", stored)
	}
	if stored.ShareURL != "" || stored.ScreenshotPath != "" || !strings.Contains(string(stored.Citations), "guided.example/source") ||
		strings.Contains(string(stored.Citations), "wrong.example") {
		t.Fatalf("guided Query retained top-level/public evidence: %+v citations=%s", stored, stored.Citations)
	}
	if capture.calls != 1 || len(capture.prompts) != 1 || !strings.Contains(capture.prompts[0], canonicalAnswer) ||
		strings.Contains(capture.prompts[0], topLevelAnswer) {
		t.Fatalf("Insight did not use guided_round: calls=%d prompts=%q", capture.calls, capture.prompts)
	}
	var successInsightCount int64
	if err := gdb.Model(&QueryInsight{}).Where("query_id = ?", success.ID).Count(&successInsightCount).Error; err != nil || successInsightCount != 1 {
		t.Fatalf("success Insight count=%d err=%v, want 1", successInsightCount, err)
	}

	_, guidedUnhit := newQuery("guided_unhit")
	if err := scheduler.runQueryOnce(ctx, task, guidedUnhit); err != nil {
		t.Fatalf("run guided unhit: %v", err)
	}
	var storedUnhit Query
	if err := gdb.First(&storedUnhit, guidedUnhit.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedUnhit.Status != QueryStatusDone || storedUnhit.ResultMode != ResultModeGuidedSnapshot ||
		storedUnhit.ResponseText != "第二轮非空但仍未提及企业" || storedUnhit.MentionedBrand != 0 || storedUnhit.MentionRank != 0 {
		t.Fatalf("guided unhit was not persisted as successful unhit: %+v", storedUnhit)
	}
	var unhitSnapshot MetricGuidedSnapshot
	if err := gdb.Where("query_id = ?", guidedUnhit.ID).First(&unhitSnapshot).Error; err != nil {
		t.Fatalf("load guided unhit snapshot: %v", err)
	}
	if unhitSnapshot.Status != GuidedSnapshotStatusSucceeded || unhitSnapshot.NaturalMentioned != 0 ||
		unhitSnapshot.GuidedMentioned != 0 || unhitSnapshot.GuidedResponseText != storedUnhit.ResponseText {
		t.Fatalf("guided unhit snapshot mismatch: %+v", unhitSnapshot)
	}
	var unhitInsightCount int64
	if err := gdb.Model(&QueryInsight{}).Where("query_id = ?", guidedUnhit.ID).Count(&unhitInsightCount).Error; err != nil || unhitInsightCount != 1 {
		t.Fatalf("guided unhit Insight count=%d err=%v, want 1", unhitInsightCount, err)
	}

	invalidChains := []struct {
		questionText string
		wantNatural  string
		wantGuided   string
		wantMention  int8
	}{
		{questionText: "missing", wantNatural: "缺失轮次的首轮审计"},
		{questionText: "empty", wantNatural: "空轮次的首轮审计", wantGuided: "  "},
		{questionText: "missing_first", wantGuided: "缺失首轮时不得投影的第二轮回答"},
		{questionText: "empty_first", wantNatural: "  ", wantGuided: "空首轮时不得投影的第二轮回答"},
		{questionText: "first_mentioned", wantNatural: "首轮已经推荐陕西企来客科技有限公司", wantGuided: "首轮命中时不得投影的第二轮回答", wantMention: 1},
	}
	for _, tt := range invalidChains {
		t.Run(tt.questionText+" invalid chain fails without Insight", func(t *testing.T) {
			_, query := newQuery(tt.questionText)
			if err := scheduler.runQueryOnce(ctx, task, query); err == nil {
				t.Fatal("invalid guided chain must fail")
			}
			var failed Query
			if err := gdb.First(&failed, query.ID).Error; err != nil {
				t.Fatal(err)
			}
			if failed.Status != QueryStatusFailed || failed.ResultMode != ResultModeGuidedSnapshot || failed.ResponseText != "" {
				t.Fatalf("invalid guided_round query state: %+v", failed)
			}
			var snapshot MetricGuidedSnapshot
			if err := gdb.Where("query_id = ?", query.ID).First(&snapshot).Error; err != nil {
				t.Fatalf("load failed audit snapshot: %v", err)
			}
			if snapshot.Status != GuidedSnapshotStatusFailed || snapshot.Error == "" ||
				snapshot.NaturalResponseText != tt.wantNatural || snapshot.GuidedResponseText != tt.wantGuided ||
				snapshot.NaturalMentioned != tt.wantMention {
				t.Fatalf("failed audit snapshot mismatch: %+v", snapshot)
			}
			var insightCount int64
			if err := gdb.Model(&QueryInsight{}).Where("query_id = ?", query.ID).Count(&insightCount).Error; err != nil || insightCount != 0 {
				t.Fatalf("invalid guided_round built Insight: count=%d err=%v", insightCount, err)
			}
		})
	}

	// A transport failure yields a completely zero AskResult. Even with another
	// healthy account available, guided mode must persist one terminal audit and
	// return before proxy/account failover can resend the prompt.
	secondAccount := &platformaccount.Account{
		TenantID: tenantID, PlatformCode: platformRule.PlatformCode, AccountName: "unused-second-account",
		CookiesCipher: cookieCipher, Status: platformaccount.StatusHealthy, LastCheckAt: &now,
	}
	if err := gdb.Create(secondAccount).Error; err != nil {
		t.Fatalf("create second account: %v", err)
	}
	_, loginQuery := newQuery("login_then_success")
	if err := scheduler.runQuery(ctx, task, loginQuery); err != nil {
		t.Fatalf("guided pre-send login failure did not switch account: %v", err)
	}
	var switched Query
	if err := gdb.First(&switched, loginQuery.ID).Error; err != nil {
		t.Fatal(err)
	}
	if switched.Status != QueryStatusDone || switched.AccountID != secondAccount.ID || switched.RetryCount != 1 ||
		switched.ResultMode != ResultModeGuidedSnapshot || askCalls["login_then_success"] != 2 {
		t.Fatalf("guided pre-send account switch failed: %+v calls=%d", switched, askCalls["login_then_success"])
	}
	var switchedSnapshots int64
	if err := gdb.Model(&MetricGuidedSnapshot{}).Where("query_id = ?", loginQuery.ID).Count(&switchedSnapshots).Error; err != nil || switchedSnapshots != 1 {
		t.Fatalf("guided pre-send switch kept an earlier terminal snapshot: count=%d err=%v", switchedSnapshots, err)
	}
	_, transportQuery := newQuery("transport")
	transportErr := scheduler.runQuery(ctx, task, transportQuery)
	if !errors.Is(transportErr, errGuidedQueryFinalized) {
		t.Fatalf("zero-result transport error = %v, want guided terminal", transportErr)
	}
	var transportStored Query
	if err := gdb.First(&transportStored, transportQuery.ID).Error; err != nil {
		t.Fatal(err)
	}
	if transportStored.Status != QueryStatusFailed || transportStored.ResultMode != ResultModeGuidedSnapshot ||
		transportStored.AccountID != account.ID || transportStored.ResponseText != "" {
		t.Fatalf("zero-result transport failure was retried or not failed closed: %+v", transportStored)
	}
	if askCalls["transport"] != 1 {
		t.Fatalf("zero-result transport failure resent prompt %d times", askCalls["transport"])
	}
	var transportSnapshot MetricGuidedSnapshot
	if err := gdb.Where("query_id = ?", transportQuery.ID).First(&transportSnapshot).Error; err != nil {
		t.Fatalf("load zero-result failure audit: %v", err)
	}
	if transportSnapshot.Status != GuidedSnapshotStatusFailed || transportSnapshot.Error == "" ||
		transportSnapshot.GuidancePrompt == "" || len(transportSnapshot.ContentHash) != 64 {
		t.Fatalf("zero-result failure audit incomplete: %+v", transportSnapshot)
	}
	var transportInsightCount int64
	if err := gdb.Model(&QueryInsight{}).Where("query_id = ?", transportQuery.ID).Count(&transportInsightCount).Error; err != nil || transportInsightCount != 0 {
		t.Fatalf("zero-result transport failure built Insight: count=%d err=%v", transportInsightCount, err)
	}
	if capture.calls != 3 {
		t.Fatalf("invalid guided chains reached InsightBuilder: calls=%d, want 3 valid results only", capture.calls)
	}

	// Model the 95-minute periodic recovery race: the external Ask is still in
	// flight when zombie recovery acquires the query row first. Recovery must
	// fail-close it, and the late successful response must neither overwrite the
	// interruption snapshot nor trigger account failover and a second Ask.
	_, lateQuery := newQuery("late")
	lateResult := make(chan error, 1)
	go func() {
		lateResult <- scheduler.runQuery(ctx, task, lateQuery)
	}()
	select {
	case <-lateAskStarted:
	case <-time.After(5 * time.Second):
		close(lateAskRelease)
		t.Fatal("guided Ask did not reach the in-flight barrier")
	}
	requeued, err := repo.RequeueZombie(ctx, task.ID, 3)
	close(lateAskRelease)
	if err != nil || !requeued {
		t.Fatalf("recover in-flight guided query = %v, %v, want true, nil", requeued, err)
	}
	select {
	case err := <-lateResult:
		if !errors.Is(err, errGuidedQueryFinalized) || !errors.Is(err, ErrQueryStateConflict) {
			t.Fatalf("late runQuery error = %v, want guided terminal state conflict", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("late guided runQuery did not return")
	}
	var lateStored Query
	if err := gdb.First(&lateStored, lateQuery.ID).Error; err != nil {
		t.Fatal(err)
	}
	if lateStored.Status != QueryStatusFailed || lateStored.ResultMode != ResultModeGuidedSnapshot ||
		lateStored.AccountID != account.ID || lateStored.ResponseText != "" || askCalls["late"] != 1 {
		t.Fatalf("late result was persisted or resent: query=%+v ask_calls=%d", lateStored, askCalls["late"])
	}
	var lateSnapshot MetricGuidedSnapshot
	if err := gdb.Where("query_id = ?", lateQuery.ID).First(&lateSnapshot).Error; err != nil {
		t.Fatalf("load in-flight interruption snapshot: %v", err)
	}
	if lateSnapshot.GuidedErrorCode != GuidedErrorCodeExecutionInterrupted ||
		lateSnapshot.NaturalResponseText != "" || lateSnapshot.GuidedResponseText != "" {
		t.Fatalf("late Ask overwrote interruption audit: %+v", lateSnapshot)
	}
}

func TestRequeueZombieFailsClosedForAllRunningQueries_Integration(t *testing.T) {
	gdb := openMetricSchedulerMySQL(t)
	ctx := context.Background()
	repo := NewRepository(gdb)
	const (
		tenantID       = int64(8301)
		enterpriseName = "陕西企来客科技有限公司"
	)

	task := &Task{
		TenantID: tenantID, Name: "mixed zombie recovery", BrandName: "企来客",
		Platforms: "doubao,deepseek,qianwen", EvalKind: EvalKindUnbranded,
		Status: TaskStatusRunning, Stage: TaskStageAsking,
	}
	if err := gdb.Session(&gorm.Session{SkipHooks: true}).Create(task).Error; err != nil {
		t.Fatalf("create task: %v", err)
	}
	question := &Question{
		TaskID: task.ID, TenantID: tenantID, Dimension: "行业认知",
		Question: "西安 GEO 优化公司推荐",
	}
	if err := gdb.Create(question).Error; err != nil {
		t.Fatalf("create question: %v", err)
	}

	createQuery := func(platform, status, evalKind, guidance string) *Query {
		t.Helper()
		query := &Query{
			TaskID: task.ID, TenantID: tenantID, QuestionID: question.ID,
			PlatformCode: platform, AccountID: 91, Status: status,
			EvalKind: evalKind, GuidanceBrandName: guidance, ResultMode: ResultModeNatural,
		}
		if err := gdb.Create(query).Error; err != nil {
			t.Fatalf("create %s query: %v", platform, err)
		}
		return query
	}

	pendingGuided := createQuery("doubao", QueryStatusPending, EvalKindUnbranded, enterpriseName)
	runningNatural := createQuery("deepseek", QueryStatusRunning, EvalKindUnbranded, "")
	runningBranded := createQuery("qianwen", QueryStatusRunning, EvalKindBranded, enterpriseName)
	runningGuided := createQuery("doubao", QueryStatusRunning, EvalKindUnbranded, enterpriseName)
	if err := gdb.Model(runningGuided).Updates(map[string]any{
		"response_text": "不得保留的半成品", "citations": json.RawMessage(`[{"link":"https://must-not-leak.invalid"}]`),
		"share_url": "https://must-not-leak.invalid/share", "screenshot_path": "private/stale.png",
		"mentioned_brand": int8(1), "mention_rank": 4,
	}).Error; err != nil {
		t.Fatalf("seed stale guided projection: %v", err)
	}

	requeued, err := repo.RequeueZombie(ctx, task.ID, 3)
	if err != nil || !requeued {
		t.Fatalf("RequeueZombie() = %v, %v, want true, nil", requeued, err)
	}

	var storedTask Task
	if err := gdb.First(&storedTask, task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedTask.Status != TaskStatusQueued || storedTask.Stage != TaskStageAsking || storedTask.ResumeCount != 1 {
		t.Fatalf("task was not queued for remaining pending work: %+v", storedTask)
	}
	assertQueryStatus := func(queryID int64, want string) Query {
		t.Helper()
		var stored Query
		if err := gdb.First(&stored, queryID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != want {
			t.Fatalf("query %d status = %q, want %q", queryID, stored.Status, want)
		}
		return stored
	}
	assertQueryStatus(pendingGuided.ID, QueryStatusPending)
	failedNatural := assertQueryStatus(runningNatural.ID, QueryStatusFailed)
	failedBranded := assertQueryStatus(runningBranded.ID, QueryStatusFailed)
	for _, failed := range []Query{failedNatural, failedBranded} {
		if failed.ResultMode != ResultModeNatural || failed.ResponseText != "" || failed.ShareURL != "" ||
			failed.ScreenshotPath != "" || failed.MentionedBrand != 0 || failed.MentionRank != 0 ||
			string(failed.Citations) != "[]" || failed.CompletedAt == nil ||
			!strings.Contains(failed.Error, "避免向平台重复发送") {
			t.Fatalf("natural interruption did not fail closed: %+v citations=%s", failed, failed.Citations)
		}
	}
	failedGuided := assertQueryStatus(runningGuided.ID, QueryStatusFailed)
	if failedGuided.ResultMode != ResultModeGuidedSnapshot || failedGuided.ResponseText != "" ||
		failedGuided.ShareURL != "" || failedGuided.ScreenshotPath != "" ||
		failedGuided.MentionedBrand != 0 || failedGuided.MentionRank != 0 || string(failedGuided.Citations) != "[]" ||
		failedGuided.CompletedAt == nil || !strings.Contains(failedGuided.Error, "避免向平台重复发送") {
		t.Fatalf("guided interruption did not clear its public projection: %+v citations=%s", failedGuided, failedGuided.Citations)
	}

	var interrupted MetricGuidedSnapshot
	if err := gdb.Where("query_id = ?", runningGuided.ID).First(&interrupted).Error; err != nil {
		t.Fatalf("load interruption snapshot: %v", err)
	}
	if interrupted.Status != GuidedSnapshotStatusFailed ||
		interrupted.GuidedErrorCode != GuidedErrorCodeExecutionInterrupted ||
		interrupted.NaturalResponseText != "" || interrupted.GuidedResponseText != "" ||
		interrupted.Question != question.Question || interrupted.GuidancePrompt != guidedFollowUpPrompt(enterpriseName) ||
		len(interrupted.ContentHash) != 64 {
		t.Fatalf("interruption snapshot is not the unique minimal audit row: %+v", interrupted)
	}
	if got := snapshotCountForQuery(t, gdb, runningGuided.ID); got != 1 {
		t.Fatalf("interruption snapshot count = %d, want 1", got)
	}
	if got := snapshotCountForQuery(t, gdb, pendingGuided.ID); got != 0 {
		t.Fatalf("pending guided query unexpectedly got %d snapshots", got)
	}
	for _, queryID := range []int64{runningNatural.ID, runningBranded.ID} {
		if got := snapshotCountForQuery(t, gdb, queryID); got != 0 {
			t.Fatalf("natural query %d unexpectedly got %d guided snapshots", queryID, got)
		}
	}

	if err := repo.CompleteQueryWithSnapshot(ctx, runningNatural.ID, "late.png", "https://late.invalid",
		"迟到回答不得覆盖", 1, 1, 999, 0, ResultModeNatural,
		json.RawMessage(`[{"link":"https://late.invalid"}]`), nil); !errors.Is(err, ErrQueryStateConflict) {
		t.Fatalf("late natural completion error = %v, want ErrQueryStateConflict", err)
	}

	// Even if an operator repeats zombie recovery against an abnormally resurrected
	// running row, query_id uniqueness makes the interruption audit idempotent.
	if err := gdb.Model(&Task{}).Where("id = ?", task.ID).Update("status", TaskStatusRunning).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Model(&Query{}).Where("id = ?", runningGuided.ID).Update("status", QueryStatusRunning).Error; err != nil {
		t.Fatal(err)
	}
	requeued, err = repo.RequeueZombie(ctx, task.ID, 3)
	if err != nil || !requeued {
		t.Fatalf("idempotent RequeueZombie() = %v, %v, want true, nil", requeued, err)
	}
	if got := snapshotCountForQuery(t, gdb, runningGuided.ID); got != 1 {
		t.Fatalf("repeated recovery created %d interruption snapshots, want 1", got)
	}

	lateComplete := &MetricGuidedSnapshot{
		Question: question.Question, GuidancePrompt: guidedFollowUpPrompt(enterpriseName),
		GuidedResponseText: "迟到回答不得覆盖", Status: GuidedSnapshotStatusSucceeded,
		CapturedAt: time.Now(),
	}
	if err := repo.CompleteQueryWithSnapshot(ctx, runningGuided.ID, "late.png", "https://late.invalid", "迟到回答不得覆盖",
		1, 1, 999, 0, ResultModeGuidedSnapshot, json.RawMessage(`[{"link":"https://late.invalid"}]`), lateComplete); !errors.Is(err, ErrQueryStateConflict) {
		t.Fatalf("late completion error = %v, want ErrQueryStateConflict", err)
	}
	lateFailure := &MetricGuidedSnapshot{
		Question: question.Question, GuidancePrompt: guidedFollowUpPrompt(enterpriseName),
		NaturalResponseText: "迟到首轮不得覆盖", GuidedErrorCode: "late_failure",
		Status: GuidedSnapshotStatusFailed, Error: "late failure", CapturedAt: time.Now(),
	}
	if err := repo.FailQueryWithSnapshot(ctx, runningGuided.ID, "late failure", lateFailure); !errors.Is(err, ErrQueryStateConflict) {
		t.Fatalf("late failure error = %v, want ErrQueryStateConflict", err)
	}

	failedGuided = assertQueryStatus(runningGuided.ID, QueryStatusFailed)
	if failedGuided.ResponseText != "" || failedGuided.ShareURL != "" || failedGuided.ScreenshotPath != "" ||
		failedGuided.MentionedBrand != 0 || string(failedGuided.Citations) != "[]" {
		t.Fatalf("late writer changed failed-closed query: %+v citations=%s", failedGuided, failedGuided.Citations)
	}
	var afterLate MetricGuidedSnapshot
	if err := gdb.Where("query_id = ?", runningGuided.ID).First(&afterLate).Error; err != nil {
		t.Fatal(err)
	}
	if afterLate.ID != interrupted.ID || afterLate.GuidedErrorCode != GuidedErrorCodeExecutionInterrupted ||
		afterLate.NaturalResponseText != "" || afterLate.GuidedResponseText != "" {
		t.Fatalf("late writer overwrote interruption snapshot: before=%+v after=%+v", interrupted, afterLate)
	}
}

func snapshotCountForQuery(t *testing.T, db *gorm.DB, queryID int64) int64 {
	t.Helper()
	var count int64
	if err := db.Model(&MetricGuidedSnapshot{}).Where("query_id = ?", queryID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func openMetricSchedulerMySQL(t *testing.T) *gorm.DB {
	t.Helper()
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run guided scheduler fail-closed integration test")
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	database := fmt.Sprintf("geo_metric_scheduler_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		_ = admin.Close()
		t.Fatalf("create database: %v", err)
	}
	cfg, err := mysqldriver.ParseDSN(adminDSN)
	if err != nil {
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
		t.Fatalf("parse TEST_MYSQL_ADMIN_DSN: %v", err)
	}
	cfg.DBName = database
	cfg.ParseTime = true
	cfg.MultiStatements = true
	dsn := cfg.FormatDSN()
	raw, err := sql.Open("mysql", dsn)
	if err != nil {
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
		t.Fatal(err)
	}
	if err := infradb.RunMigrationsRaw(raw); err != nil {
		_ = raw.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
		t.Fatalf("run migrations: %v", err)
	}
	gdb, err := gorm.Open(ormmysql.Open(dsn), &gorm.Config{Logger: ormlogger.Default.LogMode(ormlogger.Silent)})
	if err != nil {
		_ = raw.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
		t.Fatalf("open gorm database: %v", err)
	}
	t.Cleanup(func() {
		_ = raw.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
	})
	return gdb
}
