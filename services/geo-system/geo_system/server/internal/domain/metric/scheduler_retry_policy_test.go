package metric

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	metricrule "github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	infraPyBrowser "github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

type fixedMetricEngineRouter struct {
	wantsPython bool
	healthy     bool
	healthCalls int
}

func (r *fixedMetricEngineRouter) WantsPython(browserengine.Action, int64, string) bool {
	return r.wantsPython
}
func (r *fixedMetricEngineRouter) UsePython(browserengine.Action, int64, string) bool {
	return r.wantsPython && r.healthy
}
func (r *fixedMetricEngineRouter) PythonHealthy() bool {
	r.healthCalls++
	return r.healthy
}
func (r *fixedMetricEngineRouter) ShadowEnabled() bool { return false }

func TestMetricConfiguredPythonDoesNotFallBackOnTransientHealthFailure(t *testing.T) {
	router := &fixedMetricEngineRouter{wantsPython: true, healthy: false}
	s := &Scheduler{
		engineRouter: router,
		pyClient:     &infraPyBrowser.Client{},
		log:          zap.NewNop(),
	}
	task := &Task{ID: 1, TenantID: 7, EvalKind: EvalKindUnbranded}
	query := &Query{ID: 2, TenantID: 7, PlatformCode: "deepseek"}
	p := prober.NewRuleProber(&metricrule.Rule{PlatformCode: "deepseek", PlatformName: "DeepSeek"})

	eng, name, reason, err := s.engineFor(task, query, p)
	if err != nil || eng == nil {
		t.Fatalf("engineFor error=%v engine=%v", err, eng)
	}
	if name != browserengine.EnginePython || reason != "configured_python" {
		t.Fatalf("selection name=%q reason=%q", name, reason)
	}
	if router.healthCalls != 0 {
		t.Fatalf("primary metric selection consulted transient health: calls=%d", router.healthCalls)
	}
}

func TestMetricConfiguredPythonWithoutClientFailsClosed(t *testing.T) {
	router := &fixedMetricEngineRouter{wantsPython: true, healthy: false}
	s := &Scheduler{engineRouter: router, log: zap.NewNop()}
	task := &Task{ID: 1, TenantID: 7, EvalKind: EvalKindUnbranded}
	query := &Query{ID: 2, TenantID: 7, PlatformCode: "deepseek"}
	p := prober.NewRuleProber(&metricrule.Rule{PlatformCode: "deepseek", PlatformName: "DeepSeek"})

	eng, name, _, err := s.engineFor(task, query, p)
	if eng != nil || name != browserengine.EnginePython || !errors.Is(err, prober.ErrUnknown) {
		t.Fatalf("engine=%v name=%q err=%v, want nil/python/ErrUnknown", eng, name, err)
	}
	if router.healthCalls != 0 {
		t.Fatalf("missing-client failure consulted health: calls=%d", router.healthCalls)
	}
}

func TestMetricCaptchaAutomationSelectsPythonBeforeSend(t *testing.T) {
	task := &Task{ID: 1, TenantID: 7, EvalKind: EvalKindBranded}
	query := &Query{ID: 2, TenantID: 7, PlatformCode: "doubao"}
	p := prober.NewRuleProber(&metricrule.Rule{
		PlatformCode: "doubao", PlatformName: "豆包",
		CaptchaConfig: []byte(`{"selectors":["iframe[src*=captcha]"]}`),
	})
	s := &Scheduler{
		pyClient: &infraPyBrowser.Client{}, log: zap.NewNop(),
		captchaAutoAvailable: func() bool { return true },
	}
	eng, name, reason, err := s.engineFor(task, query, p)
	if err != nil || eng == nil || name != browserengine.EnginePython || reason != "captcha_required" {
		t.Fatalf("selection engine=%v name=%q reason=%q err=%v", eng, name, reason, err)
	}
	router := &fixedMetricEngineRouter{healthy: false}
	s.engineRouter = router
	eng, name, _, err = s.engineFor(task, query, p)
	if eng != nil || name != browserengine.EnginePython || !errors.Is(err, prober.ErrPlatformDown) || router.healthCalls != 1 {
		t.Fatalf("unhealthy Python engine=%v name=%q err=%v healthCalls=%d", eng, name, err, router.healthCalls)
	}
	s.pyClient = nil
	eng, name, _, err = s.engineFor(task, query, p)
	if eng != nil || name != browserengine.EnginePython || !errors.Is(err, prober.ErrPlatformDown) {
		t.Fatalf("missing Python engine=%v name=%q err=%v", eng, name, err)
	}
	stage, failureReason, dispatch := metricFailureDiagnostic(err)
	if stage != "browser_start" || failureReason != "python_unavailable" || dispatch != "not_started" {
		t.Fatalf("unavailable diagnostic=%q/%q/%q", stage, failureReason, dispatch)
	}
}

func TestShadowUsesOppositeOfFrozenPrimaryEngine(t *testing.T) {
	if got := oppositeMetricEngine(browserengine.EnginePython); got != browserengine.EngineGo {
		t.Fatalf("Python primary shadow=%q, want Go", got)
	}
	if got := oppositeMetricEngine(browserengine.EngineGo); got != browserengine.EnginePython {
		t.Fatalf("Go primary shadow=%q, want Python", got)
	}
}

func TestMetricErrorClassDoesNotExposeMessage(t *testing.T) {
	secret := "credential-token-must-not-leak"
	err := prober.WrapErr(prober.ErrUnknown, errors.New(secret))
	if got := metricErrorClass(err); got != "unknown" || got == secret {
		t.Fatalf("metricErrorClass=%q, want sanitized unknown", got)
	}
}

func TestShouldFailoverAccountUsesExplicitPreDispatchWhitelist(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "login required", err: prober.ErrLoginRequired, want: true},
		{name: "wrapped login required", err: prober.WrapErr(prober.ErrLoginRequired, errors.New("redirected")), want: true},
		{name: "account banned", err: prober.ErrAccountBanned, want: true},
		{name: "login after dispatch", err: fmt.Errorf("%w: %w", prober.ErrLoginRequired, &infraPyBrowser.APIError{Code: infraPyBrowser.CodeLoginRequired, Status: http.StatusOK, DispatchState: "started"}), want: false},
		{name: "ban with unknown dispatch", err: fmt.Errorf("%w: %w", prober.ErrAccountBanned, &infraPyBrowser.APIError{Code: infraPyBrowser.CodeAccountBanned, Status: http.StatusOK, DispatchState: "unknown"}), want: false},
		{name: "unknown after dispatch", err: prober.ErrUnknown, want: false},
		{name: "platform down", err: prober.ErrPlatformDown, want: false},
		{name: "captcha", err: prober.ErrCaptcha, want: false},
		{name: "rate limit", err: prober.ErrRateLimit, want: false},
		{name: "generic", err: errors.New("composer missing"), want: false},
		{name: "nil", err: nil, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldFailoverAccount(tt.err); got != tt.want {
				t.Fatalf("shouldFailoverAccount(%v)=%v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestManagedAccountSwitchBudgetIsOneReplacement(t *testing.T) {
	for _, configured := range []int{2, 3, 5} {
		if got := managedAccountTryLimit(configured, 17); got != 2 {
			t.Fatalf("managed try limit for configured=%d is %d, want 2 including initial account", configured, got)
		}
		if got := managedAccountTryLimit(configured, 0); got != configured {
			t.Fatalf("private account try limit changed from %d to %d", configured, got)
		}
	}
	if got := managedAccountTryLimit(1, 17); got != 1 {
		t.Fatalf("disabled managed failover changed to %d tries", got)
	}
}

func TestManagedAccountSwitchNeedsConfirmedProxyHealth(t *testing.T) {
	for _, tt := range []struct {
		status string
		err    error
		ready  bool
		reason string
	}{
		{status: proxy.StatusHealthy, ready: true},
		{status: proxy.StatusFailed, reason: "proxy_unavailable"},
		{status: proxy.StatusExpired, reason: "proxy_unavailable"},
		{status: proxy.StatusUnknown, reason: "proxy_check_unknown"},
		{status: proxy.StatusHealthy, err: errors.New("check failed"), reason: "proxy_check_unknown"},
	} {
		ready, reason := managedProxySwitchDecision(tt.status, tt.err)
		if ready != tt.ready || reason != tt.reason {
			t.Fatalf("proxy status=%q err=%v gave ready=%t reason=%q", tt.status, tt.err, ready, reason)
		}
	}
	s := &Scheduler{}
	if ready, err := s.managedProxyReadyForAccountSwitch(context.Background(), &Query{}); !ready || err != nil {
		t.Fatalf("direct route requires no proxy check: ready=%t err=%v", ready, err)
	}
	if ready, err := s.managedProxyReadyForAccountSwitch(context.Background(), &Query{ProxyID: 7}); ready || !errors.Is(err, prober.ErrUnknown) {
		t.Fatalf("missing proxy checker permitted account switch: ready=%t err=%v", ready, err)
	}
}

func TestInputUnavailableFailoverRequiresExplicitUnsentInBandEvidence(t *testing.T) {
	safe := func() *infraPyBrowser.APIError {
		return &infraPyBrowser.APIError{Code: infraPyBrowser.CodePlatformDown, Status: http.StatusOK,
			FailureStage: "input_wait", FailureReason: "input_not_found", DispatchState: "not_started"}
	}
	wrap := func(ae *infraPyBrowser.APIError) error { return fmt.Errorf("%w: %w", prober.ErrPlatformDown, ae) }
	if !isConfirmedUnsentInputFailure(wrap(safe())) || !shouldFailoverAccount(wrap(safe())) {
		t.Fatal("confirmed unsent input failure did not enter account failover")
	}
	if countsTowardAccountFailure(wrap(safe())) {
		t.Fatal("input failure incorrectly invalidated the account")
	}
	stage, reason, dispatch := metricFailureDiagnostic(wrap(safe()))
	if stage != "input_wait" || reason != "input_not_found" || dispatch != "not_started" {
		t.Fatalf("diagnostic=%q/%q/%q", stage, reason, dispatch)
	}
	variants := []func(*infraPyBrowser.APIError){
		func(ae *infraPyBrowser.APIError) { ae.Status = 0 },
		func(ae *infraPyBrowser.APIError) { ae.DispatchState = "started" },
		func(ae *infraPyBrowser.APIError) { ae.DispatchState = "unknown" },
		func(ae *infraPyBrowser.APIError) { ae.FailureReason = "pool_unavailable" },
		func(ae *infraPyBrowser.APIError) { ae.FailureStage = "after_send" },
	}
	for _, change := range variants {
		ae := safe()
		change(ae)
		if isConfirmedUnsentInputFailure(wrap(ae)) || shouldFailoverAccount(wrap(ae)) {
			t.Fatalf("unsafe evidence allowed replay: %+v", ae)
		}
	}
}

func TestPostSendCaptchaReasonRemainsUnknownAndBlocksReplay(t *testing.T) {
	err := fmt.Errorf("%w: %w", prober.ErrUnknown, &infraPyBrowser.APIError{
		Code: infraPyBrowser.CodeUnknown, Status: http.StatusOK,
		FailureStage: "after_send", FailureReason: "captcha_not_cleared", DispatchState: "started",
	})
	stage, reason, dispatch := metricFailureDiagnostic(err)
	if stage != "after_send" || reason != "captcha_not_cleared" || dispatch != "started" {
		t.Fatalf("diagnostic=%q/%q/%q", stage, reason, dispatch)
	}
	if shouldFailoverAccount(err) || isConfirmedUnsentInputFailure(err) {
		t.Fatal("post-send challenge allowed another platform dispatch")
	}
}

func TestGuidedCredentialFailureRequiresUnsentInBandEvidenceAndNoResult(t *testing.T) {
	credentialError := func(code string, dispatch string) error {
		sentinel := prober.ErrLoginRequired
		if code == infraPyBrowser.CodeAccountBanned {
			sentinel = prober.ErrAccountBanned
		}
		return fmt.Errorf("%w: %w", sentinel, &infraPyBrowser.APIError{
			Code: code, Status: http.StatusOK, FailureStage: "browser_execution",
			FailureReason: "unclassified", DispatchState: dispatch,
		})
	}
	for _, code := range []string{infraPyBrowser.CodeLoginRequired, infraPyBrowser.CodeAccountBanned} {
		err := credentialError(code, "not_started")
		if !isConfirmedUnsentGuidedFailure(err, prober.AskResult{ResultMode: ResultModeNatural}) {
			t.Fatalf("pre-send %s was not eligible for guided account switch", code)
		}
		_, reason, dispatch := metricFailureDiagnostic(err)
		if reason != code || dispatch != "not_started" {
			t.Fatalf("pre-send %s diagnostic=%q/%q", code, reason, dispatch)
		}
		for _, state := range []string{"started", "unknown"} {
			if isConfirmedUnsentGuidedFailure(credentialError(code, state), prober.AskResult{}) {
				t.Fatalf("%s with dispatch=%s allowed a second send", code, state)
			}
		}
	}
	login := credentialError(infraPyBrowser.CodeLoginRequired, "not_started")
	inputFailure := fmt.Errorf("%w: %w", prober.ErrPlatformDown, &infraPyBrowser.APIError{
		Code: infraPyBrowser.CodePlatformDown, Status: http.StatusOK,
		FailureStage: "input_wait", FailureReason: "input_not_found", DispatchState: "not_started",
	})
	if !isConfirmedUnsentGuidedFailure(inputFailure, prober.AskResult{}) {
		t.Fatal("existing safe input failure lost guided failover")
	}
	for name, result := range map[string]prober.AskResult{
		"first round":     {FirstRound: &prober.AskRound{ResponseText: "answer"}},
		"guided round":    {GuidedRound: &prober.AskRound{ResponseText: "answer"}},
		"top-level reply": {ResponseText: "answer"},
		"share URL":       {ShareURL: "https://example.invalid/share"},
		"citation":        {Citations: []prober.Citation{{Link: "https://example.invalid"}}},
		"guided snapshot": {ResultMode: ResultModeGuidedSnapshot},
		"guided status":   {GuidedStatus: "failed"},
		"guided error":    {GuidedErrorDetail: "second round failed"},
	} {
		if isConfirmedUnsentGuidedFailure(login, result) {
			t.Fatalf("%s was incorrectly treated as an unsent empty result", name)
		}
	}
	if isConfirmedUnsentGuidedFailure(prober.ErrLoginRequired, prober.AskResult{}) {
		t.Fatal("unstructured login error allowed guided replay")
	}
	transport := fmt.Errorf("%w: %w", prober.ErrLoginRequired, &infraPyBrowser.APIError{
		Code: infraPyBrowser.CodeLoginRequired, Status: 0, DispatchState: "not_started",
	})
	if isConfirmedUnsentGuidedFailure(transport, prober.AskResult{}) {
		t.Fatal("transport failure allowed guided replay")
	}
}

func TestUncertainProxyCheckBlocksInputFailureAccountSwitch(t *testing.T) {
	ae := &infraPyBrowser.APIError{Code: infraPyBrowser.CodePlatformDown, Status: http.StatusOK,
		FailureStage: "input_wait", FailureReason: "input_not_found", DispatchState: "not_started"}
	err := fmt.Errorf("%w: %w", prober.ErrPlatformDown, ae)
	s := &Scheduler{cfgCache: SchedulerConfig{MaxAccountTries: 3}, log: zap.NewNop()}
	query := &Query{ID: 2, TenantID: 7, AccountID: 11, PlatformCode: "doubao"}
	runs, checks := 0, 0
	got := s.runQueryWithRetryPolicy(context.Background(), &Task{ID: 1, TenantID: 7}, query,
		func(context.Context, *Task, *Query) error { runs++; return err },
		func(context.Context, *Task, *Query, error, bool) (bool, bool) { checks++; return false, true },
	)
	if !errors.Is(got, prober.ErrPlatformDown) || runs != 1 || checks != 1 || query.AccountID != 11 {
		t.Fatalf("uncertain proxy caused replay: err=%v runs=%d checks=%d account=%d", got, runs, checks, query.AccountID)
	}
}

func TestAccountFailureCounterOnlyCountsExplicitAccountInvalidation(t *testing.T) {
	for _, err := range []error{prober.ErrUnknown, prober.ErrPlatformDown, prober.ErrCaptcha, prober.ErrRateLimit, errors.New("page changed")} {
		if countsTowardAccountFailure(err) {
			t.Fatalf("non-account error %v must not count toward account ban", err)
		}
	}
	for _, err := range []error{prober.ErrLoginRequired, prober.ErrAccountBanned} {
		if !countsTowardAccountFailure(err) {
			t.Fatalf("account risk error %v should count toward account ban", err)
		}
	}
}

func TestUnknownIsTerminalWithoutAnyRetry(t *testing.T) {
	s := &Scheduler{cfgCache: SchedulerConfig{MaxAccountTries: 3}, log: zap.NewNop()}
	task := &Task{ID: 1, TenantID: 7}
	query := &Query{ID: 2, TenantID: 7, AccountID: 11, PlatformCode: "doubao"}
	runCalls, proxyCalls := 0, 0
	err := s.runQueryWithRetryPolicy(context.Background(), task, query,
		func(context.Context, *Task, *Query) error {
			runCalls++
			return prober.ErrUnknown
		},
		func(context.Context, *Task, *Query, error, bool) (bool, bool) {
			proxyCalls++
			return true, false
		},
	)
	if !errors.Is(err, prober.ErrUnknown) {
		t.Fatalf("error=%v, want ErrUnknown", err)
	}
	if runCalls != 1 || proxyCalls != 0 {
		t.Fatalf("unknown was retried: runs=%d proxy_checks=%d", runCalls, proxyCalls)
	}
}

func TestManualAccountLeaseContentionStopsWithoutFailover(t *testing.T) {
	s := &Scheduler{cfgCache: SchedulerConfig{MaxAccountTries: 3}, log: zap.NewNop()}
	task := &Task{ID: 1, TenantID: 7}
	query := &Query{ID: 2, TenantID: 7, AccountID: 11, PlatformCode: "doubao"}
	runCalls, proxyCalls := 0, 0
	err := s.runQueryWithRetryPolicy(context.Background(), task, query,
		func(context.Context, *Task, *Query) error {
			runCalls++
			return ErrAccountManualBrowsing
		},
		func(context.Context, *Task, *Query, error, bool) (bool, bool) {
			proxyCalls++
			return true, false
		},
	)
	if !errors.Is(err, ErrAccountManualBrowsing) {
		t.Fatalf("error=%v, want ErrAccountManualBrowsing", err)
	}
	if runCalls != 1 || proxyCalls != 0 {
		t.Fatalf("manual lease contention was retried: runs=%d proxy_checks=%d", runCalls, proxyCalls)
	}
	if !isAccountLeaseContention(ErrAccountBusy) || !isAccountLeaseContention(ErrAccountManualBrowsing) || isAccountLeaseContention(prober.ErrLoginRequired) {
		t.Fatal("account lease contention classification changed")
	}
}

func TestUnknownSkipsSameAccountTransientRetry(t *testing.T) {
	s := &Scheduler{log: zap.NewNop()}
	runCalls, waits := 0, 0
	err := s.runQueryOnAccountWithRunner(context.Background(), &Task{}, &Query{ID: 2},
		func(context.Context, *Task, *Query) error {
			runCalls++
			return prober.ErrUnknown
		},
		func(context.Context, time.Duration) error {
			waits++
			return nil
		},
	)
	if !errors.Is(err, prober.ErrUnknown) || runCalls != 1 || waits != 0 {
		t.Fatalf("ErrUnknown entered same-account retry: err=%v runs=%d waits=%d", err, runCalls, waits)
	}
}

func TestPreDispatchRateLimitRetainsBoundedSameAccountRetry(t *testing.T) {
	s := &Scheduler{log: zap.NewNop()}
	runCalls, waits := 0, 0
	err := s.runQueryOnAccountWithRunner(context.Background(), &Task{}, &Query{ID: 2},
		func(context.Context, *Task, *Query) error {
			runCalls++
			if runCalls == 1 {
				return prober.ErrRateLimit
			}
			return nil
		},
		func(context.Context, time.Duration) error {
			waits++
			return nil
		},
	)
	if err != nil || runCalls != 2 || waits != 1 {
		t.Fatalf("pre-dispatch rate limit retry changed: err=%v runs=%d waits=%d", err, runCalls, waits)
	}
}

func TestPostDispatchRateLimitNeverRetriesSameAccount(t *testing.T) {
	s := &Scheduler{log: zap.NewNop()}
	runs, waits := 0, 0
	unsafe := fmt.Errorf("%w: %w", prober.ErrRateLimit, &infraPyBrowser.APIError{
		Code: infraPyBrowser.CodeRateLimit, Status: http.StatusOK, DispatchState: "started",
	})
	err := s.runQueryOnAccountWithRunner(context.Background(), &Task{}, &Query{ID: 2},
		func(context.Context, *Task, *Query) error { runs++; return unsafe },
		func(context.Context, time.Duration) error { waits++; return nil },
	)
	if !errors.Is(err, prober.ErrRateLimit) || runs != 1 || waits != 0 {
		t.Fatalf("post-dispatch rate limit was replayed: err=%v runs=%d waits=%d", err, runs, waits)
	}
}

func TestVerifiedUnsentTransientRetryRequiresExecutorProof(t *testing.T) {
	if !verifiedUnsentTransientRetry(prober.ErrCaptcha, "go") {
		t.Fatal("Go pre-send captcha should yield to a later manual window")
	}
	if verifiedUnsentTransientRetry(fmt.Errorf("wrapped: %w", prober.ErrCaptcha), "go") ||
		verifiedUnsentTransientRetry(prober.ErrRateLimit, "go") {
		t.Fatal("Go retry accepted an error without exact pre-send evidence")
	}
	unsent := fmt.Errorf("%w: %w", prober.ErrRateLimit, &infraPyBrowser.APIError{
		Code: infraPyBrowser.CodeRateLimit, Status: http.StatusOK, DispatchState: "not_started",
	})
	if !verifiedUnsentTransientRetry(unsent, "python") {
		t.Fatal("Python in-band pre-send proof should yield to manual window")
	}
	unknown := fmt.Errorf("%w: %w", prober.ErrRateLimit, &infraPyBrowser.APIError{
		Code: infraPyBrowser.CodeRateLimit, Status: http.StatusOK, DispatchState: "unknown",
	})
	if verifiedUnsentTransientRetry(unknown, "python") {
		t.Fatal("unknown send state must not reset dispatch identity")
	}
}

func TestAmbiguousPlatformErrorNeverRetriesProxyOrAccount(t *testing.T) {
	s := &Scheduler{cfgCache: SchedulerConfig{MaxAccountTries: 3}, log: zap.NewNop()}
	task := &Task{ID: 1, TenantID: 7}
	query := &Query{ID: 2, TenantID: 7, AccountID: 11, PlatformCode: "doubao", ProxyID: 5}
	runCalls, proxyChecks := 0, 0
	err := s.runQueryWithRetryPolicy(context.Background(), task, query,
		func(context.Context, *Task, *Query) error {
			runCalls++
			return prober.ErrPlatformDown
		},
		func(context.Context, *Task, *Query, error, bool) (bool, bool) {
			proxyChecks++
			return false, false // independent check says the assigned proxy is healthy
		},
	)
	if !errors.Is(err, prober.ErrPlatformDown) {
		t.Fatalf("error=%v, want ErrPlatformDown", err)
	}
	if runCalls != 1 || proxyChecks != 0 {
		t.Fatalf("ambiguous platform error was replayed: runs=%d checks=%d", runCalls, proxyChecks)
	}
}

func TestConfirmedFailedProxySwitchesAtMostOnce(t *testing.T) {
	s := &Scheduler{cfgCache: SchedulerConfig{MaxAccountTries: 3}, log: zap.NewNop()}
	task := &Task{ID: 1, TenantID: 7}
	query := &Query{ID: 2, TenantID: 7, AccountID: 11, PlatformCode: "doubao", ProxyID: 5}
	runCalls, proxySwitches := 0, 0
	unsent := fmt.Errorf("%w: %w", prober.ErrPlatformDown, &infraPyBrowser.APIError{
		Code: infraPyBrowser.CodePlatformDown, Status: http.StatusOK,
		FailureStage: "input_wait", FailureReason: "input_not_found", DispatchState: "not_started",
	})
	err := s.runQueryWithRetryPolicy(context.Background(), task, query,
		func(context.Context, *Task, *Query) error {
			runCalls++
			if runCalls == 1 {
				return unsent
			}
			return prober.ErrPlatformDown // second attempt has no proof of non-dispatch
		},
		func(_ context.Context, _ *Task, q *Query, _ error, _ bool) (bool, bool) {
			proxySwitches++
			q.ProxyID++
			return true, false
		},
	)
	if !errors.Is(err, prober.ErrPlatformDown) {
		t.Fatalf("error=%v, want ErrPlatformDown", err)
	}
	if runCalls != 2 || proxySwitches != 1 {
		t.Fatalf("proxy retry was not bounded: runs=%d switches=%d", runCalls, proxySwitches)
	}
}

func TestReplacementProxyCheckedBeforeAccountFailover(t *testing.T) {
	s := &Scheduler{cfgCache: SchedulerConfig{MaxAccountTries: 3}, log: zap.NewNop()}
	task := &Task{ID: 1, TenantID: 7}
	query := &Query{ID: 2, TenantID: 7, AccountID: 11, PlatformCode: "doubao", ProxyID: 5}
	unsent := fmt.Errorf("%w: %w", prober.ErrPlatformDown, &infraPyBrowser.APIError{
		Code: infraPyBrowser.CodePlatformDown, Status: http.StatusOK,
		FailureStage: "input_wait", FailureReason: "input_not_found", DispatchState: "not_started",
	})
	runs, checks, switches := 0, 0, 0
	err := s.runQueryWithRetryPolicy(context.Background(), task, query,
		func(context.Context, *Task, *Query) error { runs++; return unsent },
		func(_ context.Context, _ *Task, q *Query, _ error, allowSwitch bool) (bool, bool) {
			checks++
			if allowSwitch {
				switches++
				q.ProxyID++
				return true, false
			}
			return false, true // replacement proxy remains unhealthy; no account switch
		},
	)
	if !errors.Is(err, prober.ErrPlatformDown) || runs != 2 || checks != 2 || switches != 1 || query.AccountID != 11 {
		t.Fatalf("replacement proxy was not checked before account failover: err=%v runs=%d checks=%d switches=%d account=%d",
			err, runs, checks, switches, query.AccountID)
	}
}
