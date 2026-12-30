package prober

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

func TestPostDispatchErrorsCollapseToUnknown(t *testing.T) {
	for _, cause := range []error{ErrCaptcha, ErrRateLimit, ErrPlatformDown, context.DeadlineExceeded} {
		err := postDispatchError(cause)
		if !errors.Is(err, ErrUnknown) {
			t.Fatalf("postDispatchError(%v)=%v, want ErrUnknown", cause, err)
		}
		if errors.Is(err, cause) {
			t.Fatalf("post-dispatch error retained retryable category %v: %v", cause, err)
		}
	}
}

func TestPythonTransportFailureIsUnknownButInBandPreDispatchErrorKeepsCategory(t *testing.T) {
	transportLost := &pybrowser.APIError{Code: pybrowser.CodePlatformDown, Message: "connection reset"}
	if err := mapProberErr(transportLost); !errors.Is(err, ErrUnknown) || errors.Is(err, ErrPlatformDown) {
		t.Fatalf("ambiguous transport failure must be ErrUnknown, got %v", err)
	}
	httpFailure := &pybrowser.APIError{Status: http.StatusBadGateway, Code: pybrowser.CodePlatformDown, Message: "worker crashed"}
	if err := mapProberErr(httpFailure); !errors.Is(err, ErrUnknown) || errors.Is(err, ErrPlatformDown) {
		t.Fatalf("ambiguous HTTP failure must be ErrUnknown, got %v", err)
	}
	inBandPreDispatch := &pybrowser.APIError{Status: http.StatusOK, Code: pybrowser.CodePlatformDown, Message: "navigation failed"}
	if err := mapProberErr(inBandPreDispatch); !errors.Is(err, ErrPlatformDown) || errors.Is(err, ErrUnknown) {
		t.Fatalf("explicit in-band pre-dispatch failure must remain ErrPlatformDown, got %v", err)
	}
	inBandLogin := &pybrowser.APIError{Status: http.StatusOK, Code: pybrowser.CodeLoginRequired, Message: "sign in"}
	if err := mapProberErr(inBandLogin); !errors.Is(err, ErrLoginRequired) {
		t.Fatalf("explicit in-band login failure lost category: %v", err)
	}
}

func TestHealthDSLFailureNeedsExplicitExpiryEvidence(t *testing.T) {
	desc := []string{"dsl/all_of[0]:no_text(登录)=true", "dsl/all_of[1]:has_visible(composer)=false"}
	report := classifyHealthLoginCheck(false, "", desc)
	if report.Status != "unknown" || report.OK {
		t.Fatalf("missing composer must be unknown, got %+v", report)
	}
	if !strings.Contains(report.Note, "has_visible(composer)=false") {
		t.Fatalf("unknown report lost diagnostics: %q", report.Note)
	}

	report = classifyHealthLoginCheck(false, "no_text(登录)", desc)
	if report.Status != "expired" || report.OK {
		t.Fatalf("explicit visible login evidence must be expired, got %+v", report)
	}

	report = classifyHealthLoginCheck(true, "", desc)
	if report.Status != "healthy" || !report.OK {
		t.Fatalf("matched login DSL must be healthy, got %+v", report)
	}
}

func TestLoginCheckCombinesAllOfAndAnyOf(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	pg := pageWith(t, br, `<!doctype html><html><body>
<div id="all-ok">all</div><div id="any-ok">any</div><button>登录</button>
</body></html>`)
	defer func() { _ = pg.Close() }()

	allOK := rule.LoginCheckRule{Kind: "has_visible", Selectors: []string{"#all-ok"}}
	allMissing := rule.LoginCheckRule{Kind: "has_visible", Selectors: []string{"#all-missing"}}
	anyOK := rule.LoginCheckRule{Kind: "has_visible", Selectors: []string{"#any-ok"}}
	anyMissing := rule.LoginCheckRule{Kind: "has_visible", Selectors: []string{"#any-missing"}}

	if !evalLoginCheck(pg, rule.LoginCheckConfig{AllOf: []rule.LoginCheckRule{allOK}, AnyOf: []rule.LoginCheckRule{anyMissing, anyOK}}) {
		t.Fatal("all_of true + one any_of true must pass")
	}
	if evalLoginCheck(pg, rule.LoginCheckConfig{AllOf: []rule.LoginCheckRule{allOK}, AnyOf: []rule.LoginCheckRule{anyMissing}}) {
		t.Fatal("all_of true + all any_of false must fail")
	}
	if evalLoginCheck(pg, rule.LoginCheckConfig{AllOf: []rule.LoginCheckRule{allMissing}, AnyOf: []rule.LoginCheckRule{anyOK}}) {
		t.Fatal("all_of false must fail even when any_of passes")
	}

	// A failed no_text branch inside AnyOf is not conclusive logout evidence:
	// another AnyOf branch may satisfy the configured OR group.
	cfg := rule.LoginCheckConfig{
		AllOf: []rule.LoginCheckRule{allOK},
		AnyOf: []rule.LoginCheckRule{
			{Kind: "no_text", Texts: []string{"登录"}},
			anyOK,
		},
	}
	if !evalLoginCheck(pg, cfg) {
		t.Fatal("passing AnyOf alternative was ignored after no_text branch failed")
	}
	if explicit := firstExplicitExpiryRule(cfg.AllOf, func(r rule.LoginCheckRule) bool { return evalLoginRule(pg, r) }); explicit != "" {
		t.Fatalf("single failed AnyOf branch was treated as explicit expiry: %q", explicit)
	}
}

func TestHealthCookieApplyFailureRedactsCredentialValues(t *testing.T) {
	const secret = "session_cookie=super-secret-token"
	report := healthCookieApplyFailureReport(errors.New("CDP rejected cookie: " + secret))
	if report.Status != "unknown" || report.OK {
		t.Fatalf("cookie injection failure must remain unknown, got %+v", report)
	}
	if report.Note != "设置 Cookie 失败" || strings.Contains(report.Note, secret) || strings.Contains(report.Note, "super-secret-token") {
		t.Fatalf("health note leaked cookie error content: %q", report.Note)
	}
}

func TestPersistedCredentialRestoreErrorsRedactCookieAndStorageValues(t *testing.T) {
	const cookieSecret = "cookie-super-secret"
	const storageSecret = "storage-super-secret"

	askCookieErr := askCookieApplyFailureError(errors.New("CDP params sid=" + cookieSecret))
	if !errors.Is(askCookieErr, ErrPlatformDown) || strings.Contains(askCookieErr.Error(), cookieSecret) {
		t.Fatalf("ask cookie error leaked credential or lost category: %v", askCookieErr)
	}

	healthStorage := healthStorageRestoreFailureReport(errors.New("Runtime.evaluate script token=" + storageSecret))
	if healthStorage.Status != "unknown" || healthStorage.OK || strings.Contains(healthStorage.Note, storageSecret) {
		t.Fatalf("health storage note leaked credential content: %+v", healthStorage)
	}

	askStorageErr := askStorageRestoreFailureError(errors.New("Page.addScriptToEvaluateOnNewDocument token=" + storageSecret))
	if !errors.Is(askStorageErr, ErrPlatformDown) || strings.Contains(askStorageErr.Error(), storageSecret) {
		t.Fatalf("ask storage error leaked credential or lost category: %v", askStorageErr)
	}
}

func TestFirstExplicitExpiryRuleIgnoresMissingPositiveEvidence(t *testing.T) {
	rules := []rule.LoginCheckRule{
		{Kind: "has_visible", Selectors: []string{`div[contenteditable="true"]`}},
		{Kind: "has_text", Texts: []string{"新对话"}},
		{Kind: "no_text", Texts: []string{"登录"}},
		{Kind: "not_on_url", URLPrefix: "/sign_in"},
	}
	result := map[string]bool{
		"has_visible": false,
		"has_text":    false,
		"no_text":     true,
		"not_on_url":  true,
	}
	if got := firstExplicitExpiryRule(rules, func(r rule.LoginCheckRule) bool { return result[r.Kind] }); got != "" {
		t.Fatalf("missing positive evidence was treated as expiry: %q", got)
	}

	result["no_text"] = false
	if got := firstExplicitExpiryRule(rules, func(r rule.LoginCheckRule) bool { return result[r.Kind] }); !strings.Contains(got, "no_text") {
		t.Fatalf("visible login text did not produce explicit expiry evidence: %q", got)
	}
}

func TestStableLoginEvidenceRequiresConsecutiveMatches(t *testing.T) {
	streak := 0
	for i := 1; i < stableLoginEvidenceChecks; i++ {
		var stable bool
		streak, stable = advanceStableLoginEvidence(streak, true)
		if stable {
			t.Fatalf("became stable after only %d matches", i)
		}
	}

	streak, stable := advanceStableLoginEvidence(streak, false)
	if stable || streak != 0 {
		t.Fatalf("negative observation must reset streak, got streak=%d stable=%v", streak, stable)
	}

	for i := 1; i <= stableLoginEvidenceChecks; i++ {
		streak, stable = advanceStableLoginEvidence(streak, true)
		if stable != (i == stableLoginEvidenceChecks) {
			t.Fatalf("match %d stable=%v, want %v", i, stable, i == stableLoginEvidenceChecks)
		}
	}

	streak, stable = advanceStableLoginEvidence(streak, true)
	if !stable || streak != stableLoginEvidenceChecks {
		t.Fatalf("stable streak should saturate, got streak=%d stable=%v", streak, stable)
	}
}

func TestLoginCompletionAlwaysRequiresInteractableComposer(t *testing.T) {
	tests := []struct {
		name            string
		loginStateReady bool
		manualConfirmed bool
		composerReady   bool
		want            bool
	}{
		{name: "automatic evidence and composer", loginStateReady: true, composerReady: true, want: true},
		{name: "automatic evidence without composer", loginStateReady: true, composerReady: false, want: false},
		{name: "manual confirmation and composer still lacks login evidence", manualConfirmed: true, composerReady: true, want: false},
		{name: "composer alone", composerReady: true, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := loginCompletionEvidenceReady(tt.loginStateReady, tt.manualConfirmed, tt.composerReady); got != tt.want {
				t.Fatalf("loginCompletionEvidenceReady()=%v, want %v", got, tt.want)
			}
		})
	}
}

func TestHasInteractableInputRejectsNonComposerControls(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	pg := pageWith(t, br, `<!doctype html><html><body>
<textarea id="textarea-ok"></textarea>
<div id="editable-ok" contenteditable="true" role="textbox" style="width:200px;height:40px"></div>
<textarea id="disabled" disabled></textarea>
<textarea id="readonly" readonly></textarea>
<input id="search" type="search">
<div id="aria-disabled" contenteditable="true" aria-disabled="true" style="width:200px;height:40px"></div>
<div hidden><div id="hidden-ancestor" contenteditable="true" style="width:200px;height:40px"></div></div>
<div inert><div id="inert-ancestor" contenteditable="true" style="width:200px;height:40px"></div></div>
<div style="opacity:0"><div id="transparent-ancestor" contenteditable="true" style="width:200px;height:40px"></div></div>
<textarea id="offscreen-input" style="position:absolute;left:-10000px;width:200px;height:40px"></textarea>
<div style="position:relative;width:20px;height:20px;overflow:hidden">
  <textarea id="clipped-input" style="position:absolute;left:80px;width:200px;height:40px"></textarea>
</div>
<div style="position:relative;width:220px;height:50px">
  <textarea id="covered-input" style="position:absolute;inset:0;width:200px;height:40px"></textarea>
  <div id="input-mask" style="position:absolute;inset:0;z-index:5;background:rgba(0,0,0,.1)"></div>
</div>
<div aria-disabled="true"><textarea id="disabled-ancestor-input" style="width:200px;height:40px"></textarea></div>
<button id="visible-login">登录</button>
<div style="opacity:0"><button id="hidden-guest">游客态</button></div>
<button id="offscreen-login" style="position:absolute;left:-10000px">离屏登录</button>
<div style="position:relative;width:20px;height:20px;overflow:hidden">
  <button id="clipped-login" style="position:absolute;left:80px">裁剪登录</button>
</div>
<div style="position:relative;width:160px;height:36px">
  <button id="covered-login" style="position:absolute;inset:0">遮挡登录</button>
  <div style="position:absolute;inset:0;z-index:5;background:rgba(0,0,0,.1)"></div>
</div>
<button id="disabled-login" disabled>禁用登录</button>
<div aria-disabled="true"><button id="ancestor-disabled-login">祖先禁用登录</button></div>
<div style="position:relative;width:180px;height:40px">
  <div id="covered-answer" style="position:absolute;inset:0">已有回答</div>
  <div style="position:absolute;inset:0;z-index:5;background:rgba(0,0,0,.1)"></div>
</div>
</body></html>`)
	defer func() { _ = pg.Close() }()

	for _, selector := range []string{"#textarea-ok", "#editable-ok"} {
		if !hasInteractableInput(pg, []string{selector}) {
			t.Errorf("expected interactable composer %s", selector)
		}
	}
	for _, selector := range []string{"#disabled", "#readonly", "#search", "#aria-disabled", "#hidden-ancestor", "#inert-ancestor", "#transparent-ancestor", "#offscreen-input", "#clipped-input", "#covered-input", "#disabled-ancestor-input"} {
		if hasInteractableInput(pg, []string{selector}) {
			t.Errorf("non-composer control %s was accepted", selector)
		}
	}
	if !hasVisibleSelector(pg, []string{"#textarea-ok"}, 1, 1) {
		t.Error("visible selector was not detected")
	}
	for _, selector := range []string{"#hidden-ancestor", "#inert-ancestor", "#transparent-ancestor", "#offscreen-input", "#clipped-input", "#covered-input", "#disabled-ancestor-input", "#offscreen-login", "#clipped-login"} {
		if hasVisibleSelector(pg, []string{selector}, 1, 1) {
			t.Errorf("effectively hidden selector %s was accepted as visible", selector)
		}
	}
	if !hasVisibleText(pg, []string{"登录"}, "equal", 1, 1) {
		t.Error("visible login evidence was not detected")
	}
	if hasVisibleText(pg, []string{"游客态"}, "equal", 1, 1) {
		t.Error("hidden guest evidence was accepted as visible")
	}
	if !hasVisibleSelector(pg, []string{"#covered-answer"}, 1, 1) {
		t.Error("non-interactive answer container incorrectly required an unobscured hit-test")
	}
	for _, text := range []string{"离屏登录", "裁剪登录", "遮挡登录", "禁用登录", "祖先禁用登录"} {
		if hasVisibleActionText(pg, []string{text}, "equal", 1, 1) {
			t.Errorf("non-visible login action %q was accepted as expiry evidence", text)
		}
	}
	if !hasActionableSelector(pg, []string{"#visible-login"}, 1, 1) {
		t.Fatal("visible enabled login selector was not actionable")
	}
	for _, selector := range []string{"#covered-login", "#disabled-login", "#ancestor-disabled-login"} {
		if hasActionableSelector(pg, []string{selector}, 1, 1) {
			t.Errorf("disabled/covered login selector %s was accepted as actionable", selector)
		}
	}
	locked, err := waitFirstSelector(context.Background(), pg, []string{"#covered-input", "#textarea-ok"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got := pg.MustElement(locked).MustAttribute("id"); got == nil || *got != "textarea-ok" {
		t.Fatalf("covered composer was locked instead of active composer: id=%v selector=%q", got, locked)
	}
}

func TestLoginCompletionVetoBlocksVisibleModalAndQRCodeWithoutMarkingExpiry(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	pg := pageWith(t, br, `<!doctype html><html><body>
<textarea id="composer" style="width:240px;height:60px"></textarea>
<div id="auth-modal" role="dialog" aria-modal="true" style="position:fixed;inset:0;pointer-events:none">
  <img id="qr" src="data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==" style="width:120px;height:120px">
</div>
</body></html>`)
	defer func() { _ = pg.Close() }()
	p := NewRuleProber(&rule.Rule{QRCodeSelectors: rawJSON(t, []string{"#qr"})})
	cfg := rule.LoginCheckConfig{AllOf: []rule.LoginCheckRule{{Kind: "no_text", Texts: []string{"登录"}}}}
	if !hasInteractableInput(pg, []string{"#composer"}) {
		t.Fatal("pointer-events:none modal should exercise veto beyond composer hit-test")
	}
	if !p.hasLoginCompletionVeto(pg, cfg, []string{"#qr"}) {
		t.Fatal("visible auth modal/QR did not veto login completion")
	}
	hc := rule.HealthCheck{AllOf: []rule.LoginCheckRule{
		{Kind: "no_text", Texts: []string{"登录"}},
		{Kind: "has_visible", Selectors: []string{"#composer"}},
	}}
	if report, terminal := p.classifyHealthEvidenceOnce(pg, hc); terminal || report.Status != "unknown" {
		t.Fatalf("visible auth modal/QR should veto healthy without expiring account: report=%+v terminal=%v", report, terminal)
	}
	pg.MustElement("#auth-modal").MustRemove()
	if p.hasLoginCompletionVeto(pg, cfg, []string{"#qr"}) {
		t.Fatal("removed auth modal/QR continued vetoing login completion")
	}
	if report, terminal := p.classifyHealthEvidenceOnce(pg, hc); !terminal || !report.OK || report.Status != "healthy" {
		t.Fatalf("health did not recover after auth modal removal: report=%+v terminal=%v", report, terminal)
	}
}

func TestHealthRequiresStableHealthyEvidence(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	hc := rule.HealthCheck{AllOf: []rule.LoginCheckRule{
		{Kind: "no_text", Texts: []string{"登录"}},
		{Kind: "has_visible", Selectors: []string{"#composer"}},
	}}
	p := NewRuleProber(&rule.Rule{})

	t.Run("transient guest composer is never healthy", func(t *testing.T) {
		pg := pageWith(t, br, `<!doctype html><html><body>
<div id="composer" contenteditable="true" role="textbox" style="width:240px;height:60px"></div>
<script>setTimeout(function(){
  var b=document.createElement('button'); b.textContent='登录'; document.body.appendChild(b);
}, 180);</script>
</body></html>`)
		defer func() { _ = pg.Close() }()
		report := p.waitForHealthEvidence(context.Background(), pg, hc, 2*time.Second, 100*time.Millisecond)
		if report.OK || report.Status != "expired" {
			t.Fatalf("transient guest shell was accepted as healthy: %+v", report)
		}
	})

	t.Run("stable contenteditable becomes healthy", func(t *testing.T) {
		pg := pageWith(t, br, `<!doctype html><html><body>
<div id="composer" contenteditable="true" role="textbox" style="width:240px;height:60px"></div>
</body></html>`)
		defer func() { _ = pg.Close() }()
		started := time.Now()
		report := p.waitForHealthEvidence(context.Background(), pg, hc, 2*time.Second, 100*time.Millisecond)
		if !report.OK || report.Status != "healthy" {
			t.Fatalf("stable contenteditable did not become healthy: %+v", report)
		}
		if elapsed := time.Since(started); elapsed < healthHealthySettle {
			t.Fatalf("healthy returned before stability window: %s < %s", elapsed, healthHealthySettle)
		}
	})
}

func TestAskGuestComposerWithVisibleLoginButtonDoesNotTypeOrDispatch(t *testing.T) {
	var typed atomic.Int64
	var clicked atomic.Int64
	var entered atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/typed", func(w http.ResponseWriter, _ *http.Request) { typed.Add(1); w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("/clicked", func(w http.ResponseWriter, _ *http.Request) { clicked.Add(1); w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("/entered", func(w http.ResponseWriter, _ *http.Request) { entered.Add(1); w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("/chat", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><html><body>
<textarea id="composer" style="width:240px;height:60px"></textarea>
<button id="login">登录</button><button id="send">发送</button><div id="answer"></div>
<script>
document.querySelector('#composer').addEventListener('input',function(){fetch('/typed',{method:'POST'});});
document.querySelector('#composer').addEventListener('keydown',function(e){if(e.key==='Enter')fetch('/entered',{method:'POST'});});
document.querySelector('#send').addEventListener('click',function(){fetch('/clicked',{method:'POST'});});
</script></body></html>`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mgr := browser.New(browser.Options{Headless: true, ChromiumPath: testBrowserBinary(t)})
	defer func() { _ = mgr.Close() }()

	loginCfg := rule.LoginCheckConfig{AllOf: []rule.LoginCheckRule{
		{Kind: "no_text", Texts: []string{"登录"}},
		{Kind: "has_visible", Selectors: []string{"#composer"}},
	}}
	clears := true
	p := NewRuleProber(&rule.Rule{
		PlatformCode:      "guest-zero-dispatch",
		HomeURL:           srv.URL + "/chat",
		LoginURL:          srv.URL + "/chat",
		LoginCheck:        rawJSON(t, loginCfg),
		InputSelectors:    rawJSON(t, []string{"#composer"}),
		SendSelectors:     rawJSON(t, []string{"#send"}),
		ResponseSelectors: rawJSON(t, []string{"#answer"}),
		DoneDetection: rawJSON(t, rule.DoneDetection{
			Mode: "content_stable", StableForMs: 50, IntervalMs: 20, MinLength: 1, InputClearsOnSend: &clears,
		}),
	})
	const accountID int64 = 94001
	_, err := p.Ask(context.Background(), mgr, AskInput{
		Question: "绝不应输入或发送", Account: &platform.Account{ID: accountID}, Timeout: 4 * time.Second,
	})
	_ = mgr.DiscardAllAccountContexts(accountID)
	if !errors.Is(err, ErrLoginRequired) {
		t.Fatalf("guest composer error=%v, want ErrLoginRequired", err)
	}
	time.Sleep(150 * time.Millisecond)
	if typed.Load() != 0 || clicked.Load() != 0 || entered.Load() != 0 {
		t.Fatalf("guest session had side effects: typed=%d clicked=%d entered=%d", typed.Load(), clicked.Load(), entered.Load())
	}
}

func TestAskLateLoginEvidenceDoesNotCrossDispatchBoundary(t *testing.T) {
	var clicked atomic.Int64
	var entered atomic.Int64
	var sentSnapshots atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/clicked", func(w http.ResponseWriter, _ *http.Request) { clicked.Add(1); w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("/entered", func(w http.ResponseWriter, _ *http.Request) { entered.Add(1); w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("/chat", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><html><body>
<textarea id="composer" style="width:240px;height:60px"></textarea>
<button id="send" disabled>发送</button><div id="answer"></div>
<script>
var scheduled=false, composer=document.querySelector('#composer'), send=document.querySelector('#send');
composer.addEventListener('input',function(){
  if(scheduled) return; scheduled=true;
  setTimeout(function(){
    var login=document.createElement('button'); login.id='login'; login.textContent='登录';
    document.body.appendChild(login);
  },800);
  setTimeout(function(){ send.disabled=false; },1100);
});
composer.addEventListener('keydown',function(e){if(e.key==='Enter')fetch('/entered',{method:'POST'});});
send.addEventListener('click',function(){fetch('/clicked',{method:'POST'});});
</script></body></html>`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mgr := browser.New(browser.Options{Headless: true, ChromiumPath: testBrowserBinary(t)})
	defer func() { _ = mgr.Close() }()

	loginCfg := rule.LoginCheckConfig{AllOf: []rule.LoginCheckRule{
		{Kind: "no_text", Texts: []string{"登录"}},
		{Kind: "has_visible", Selectors: []string{"#composer"}},
	}}
	clears := true
	p := NewRuleProber(&rule.Rule{
		PlatformCode:      "late-login-zero-dispatch",
		HomeURL:           srv.URL + "/chat",
		LoginURL:          srv.URL + "/chat",
		LoginCheck:        rawJSON(t, loginCfg),
		InputSelectors:    rawJSON(t, []string{"#composer"}),
		SendSelectors:     rawJSON(t, []string{"#send"}),
		ResponseSelectors: rawJSON(t, []string{"#answer"}),
		DoneDetection: rawJSON(t, rule.DoneDetection{
			Mode: "content_stable", StableForMs: 50, IntervalMs: 20, MinLength: 1, InputClearsOnSend: &clears,
		}),
	})
	const accountID int64 = 94002
	_, err := p.Ask(context.Background(), mgr, AskInput{
		Question: "late",
		Account:  &platform.Account{ID: accountID},
		Timeout:  5 * time.Second,
		Debug:    true,
		OnSnapshot: func(stage, _, _, _ string) {
			if stage == "sent" {
				sentSnapshots.Add(1)
			}
		},
	})
	_ = mgr.DiscardAllAccountContexts(accountID)
	if !errors.Is(err, ErrLoginRequired) {
		t.Fatalf("late login evidence error=%v, want ErrLoginRequired", err)
	}
	time.Sleep(150 * time.Millisecond)
	if clicked.Load() != 0 || entered.Load() != 0 || sentSnapshots.Load() != 0 {
		t.Fatalf("late login evidence crossed dispatch boundary: clicked=%d entered=%d sent_snapshots=%d",
			clicked.Load(), entered.Load(), sentSnapshots.Load())
	}
}

func TestCaptchaKeywordsRequireEffectivelyVisibleText(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	pg := pageWith(t, br, `<!doctype html><html><body>
<div hidden>隐藏验证码</div>
<div style="opacity:0">透明验证码</div>
<div style="position:absolute;left:-10000px">离屏验证码</div>
<div style="position:relative;width:20px;height:20px;overflow:hidden">
  <span style="position:absolute;left:80px">裁剪验证码</span>
</div>
<div id="visible"></div>
<div style="width:220px;height:20px;overflow:hidden">
  <div style="height:80px"></div>父级内裁剪验证码
</div>
<div style="width:220px">
  <div style="height:1200px"></div>父级内离屏验证码
</div>
</body></html>`)
	defer func() { _ = pg.Close() }()
	p := NewRuleProber(&rule.Rule{CaptchaConfig: rawJSON(t, rule.CaptchaConfig{Keywords: []string{
		"隐藏验证码", "透明验证码", "离屏验证码", "裁剪验证码",
		"父级内裁剪验证码", "父级内离屏验证码", "请完成验证",
	}})})
	if p.detectCaptcha(pg) {
		t.Fatal("hidden/off-screen/clipped captcha text produced a false positive")
	}
	if _, err := evalIIFE(pg, `(function(){
		var n=document.querySelector('#visible'); n.textContent='请完成验证';
		n.style.width='180px'; n.style.height='30px'; return true;
	})()`); err != nil {
		t.Fatal(err)
	}
	if !p.detectCaptcha(pg) {
		t.Fatal("visible captcha keyword was not detected")
	}
}

func TestTrySendUsesSingleIrreversibleDispatch(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()

	t.Run("button click is never followed by enter", func(t *testing.T) {
		pg := pageWith(t, br, `<!doctype html><html><body>
<textarea id="input"></textarea><button id="send">发送</button>
<script>
window.clicks=0; window.enters=0;
document.querySelector('#send').addEventListener('click', function(){
  window.clicks++; setTimeout(function(){ document.querySelector('#input').value=''; }, 3000);
});
document.querySelector('#input').addEventListener('keydown', function(e){ if(e.key==='Enter') window.enters++; });
</script></body></html>`)
		defer func() { _ = pg.Close() }()

		note, err := trySendWithFallback(pg, "#input", []string{"#send"}, "只发送一次", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(note, "sent_unconfirmed via dispatch_click") {
			t.Fatalf("unexpected send note: %q", note)
		}
		res, err := evalIIFE(pg, `(function(){return String(window.clicks)+','+String(window.enters)})()`)
		if err != nil || res == nil || res.Value.Str() != "1,0" {
			t.Fatalf("dispatch count=%v err=%v, want clicks=1 enters=0", res, err)
		}
	})

	t.Run("enter fallback fires once", func(t *testing.T) {
		pg := pageWith(t, br, `<!doctype html><html><body>
<textarea id="input"></textarea>
<script>
window.enters=0;
document.querySelector('#input').addEventListener('keydown', function(e){
  if(e.key==='Enter'){ window.enters++; e.preventDefault(); this.value=''; }
});
</script></body></html>`)
		defer func() { _ = pg.Close() }()

		note, err := trySendWithFallback(pg, "#input", nil, "只发送一次", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(note, "ok via cdp_enter") {
			t.Fatalf("unexpected send note: %q", note)
		}
		res, err := evalIIFE(pg, `(function(){return String(window.enters)})()`)
		if err != nil || res == nil || res.Value.Str() != "1" {
			t.Fatalf("enter count=%v err=%v, want 1", res, err)
		}
	})

	t.Run("cdp_enter strategy never clicks", func(t *testing.T) {
		pg := pageWith(t, br, `<!doctype html><html><body>
<textarea id="input"></textarea><button id="send">发送</button>
<script>
window.clicks=0; window.enters=0;
document.querySelector('#send').addEventListener('click', function(){ window.clicks++; });
document.querySelector('#input').addEventListener('keydown', function(e){
  if(e.key==='Enter'){ window.enters++; e.preventDefault(); this.value=''; }
});
</script></body></html>`)
		defer func() { _ = pg.Close() }()

		note, err := trySendWithFallback(pg, "#input", []string{"#send"}, "只按回车", "cdp_enter", nil)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(note, "ok via cdp_enter") {
			t.Fatalf("unexpected send note: %q", note)
		}
		res, err := evalIIFE(pg, `(function(){return String(window.clicks)+','+String(window.enters)})()`)
		if err != nil || res == nil || res.Value.Str() != "0,1" {
			t.Fatalf("strategy dispatch count=%v err=%v, want clicks=0 enters=1", res, err)
		}
	})
}

func TestTrySendRechecksLoginImmediatelyBeforeActualDispatch(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	p := NewRuleProber(&rule.Rule{LoginCheck: rawJSON(t, rule.LoginCheckConfig{
		AllOf: []rule.LoginCheckRule{{Kind: "no_text", Texts: []string{"登录"}}},
	})})
	guard := func(page *rod.Page) func() error {
		return func() error {
			if p.explicitPreDispatchLoginEvidence(page) != "" {
				return ErrLoginRequired
			}
			return nil
		}
	}

	t.Run("login hydrates while waiting for send button", func(t *testing.T) {
		pg := pageWith(t, br, `<!doctype html><html><body>
<textarea id="input" style="width:240px;height:60px"></textarea>
<button id="send" disabled>发送</button>
<script>
window.clicks=0; window.enters=0; window.scheduled=false;
var input=document.querySelector('#input'), send=document.querySelector('#send');
input.addEventListener('input', function(){
  if(window.scheduled) return; window.scheduled=true;
  setTimeout(function(){
    var login=document.createElement('button'); login.id='login'; login.textContent='登录';
    document.body.appendChild(login);
  }, 100);
  setTimeout(function(){ send.disabled=false; }, 550);
});
send.addEventListener('click', function(){ window.clicks++; });
input.addEventListener('keydown', function(e){ if(e.key==='Enter') window.enters++; });
</script></body></html>`)
		defer func() { _ = pg.Close() }()
		if err := HumanType(pg, "#input", "游客态不得发送"); err != nil {
			t.Fatal(err)
		}
		note, err := trySendWithFallback(
			pg, "#input", []string{"#send"}, "游客态不得发送", "", guard(pg),
		)
		if !errors.Is(err, ErrLoginRequired) || !strings.HasPrefix(note, "unsent:") {
			t.Fatalf("late login evidence did not abort as unsent/LoginRequired: note=%q err=%v", note, err)
		}
		res, evalErr := evalIIFE(pg, `(function(){
			return [window.clicks,window.enters,document.querySelector('#input').value].join('|');
		})()`)
		if evalErr != nil || res == nil || res.Value.Str() != "0|0|游客态不得发送" {
			t.Fatalf("dispatch crossed late login guard: result=%v err=%v", res, evalErr)
		}
	})

	t.Run("login hydrates before cdp enter", func(t *testing.T) {
		pg := pageWith(t, br, `<!doctype html><html><body>
<textarea id="input" style="width:240px;height:60px"></textarea>
<script>
window.enters=0; window.scheduled=false;
var input=document.querySelector('#input');
input.addEventListener('input', function(){
  if(window.scheduled) return; window.scheduled=true;
  setTimeout(function(){
    var login=document.createElement('button'); login.id='login'; login.textContent='登录';
    document.body.appendChild(login);
  }, 50);
});
input.addEventListener('keydown', function(e){ if(e.key==='Enter') window.enters++; });
</script></body></html>`)
		defer func() { _ = pg.Close() }()
		if err := HumanType(pg, "#input", "Enter 前也不得发送"); err != nil {
			t.Fatal(err)
		}
		note, err := trySendWithFallback(
			pg, "#input", nil, "Enter 前也不得发送", "cdp_enter", guard(pg),
		)
		if !errors.Is(err, ErrLoginRequired) || !strings.HasPrefix(note, "unsent:") {
			t.Fatalf("late login evidence did not abort cdp_enter: note=%q err=%v", note, err)
		}
		res, evalErr := evalIIFE(pg, `(function(){return String(window.enters)})()`)
		if evalErr != nil || res == nil || res.Value.Str() != "0" {
			t.Fatalf("enter crossed late login guard: result=%v err=%v", res, evalErr)
		}
	})
}

func TestComposerAndSendStayLockedToActiveNodes(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	pg := pageWith(t, br, `<!doctype html><html><body>
<textarea class="editor" id="history" style="position:absolute;left:-10000px;width:240px;height:60px">历史内容</textarea>
<div style="position:relative;width:20px;height:20px;overflow:hidden">
  <textarea class="editor" id="clipped-history" style="position:absolute;left:80px;width:240px;height:60px">裁剪历史</textarea>
</div>
<textarea class="editor" id="active" style="width:240px;height:60px"></textarea>
<button class="send" id="hidden-send" style="position:absolute;left:-10000px">发送</button>
<div style="position:relative;width:20px;height:20px;overflow:hidden">
  <button class="send" id="clipped-send" style="position:absolute;left:80px">发送</button>
</div>
<div style="position:relative;width:100px;height:32px">
  <button class="send" id="covered-send" style="position:absolute;inset:0">发送</button>
  <div style="position:absolute;inset:0;z-index:5;background:rgba(0,0,0,.1)"></div>
</div>
<button class="send" id="active-send">发送</button>
<script>
window.hiddenClicks=0; window.clippedClicks=0; window.coveredClicks=0; window.activeClicks=0; window.enters=0; window.sentValue='';
document.querySelector('#hidden-send').addEventListener('click', function(){ window.hiddenClicks++; });
document.querySelector('#clipped-send').addEventListener('click', function(){ window.clippedClicks++; });
document.querySelector('#covered-send').addEventListener('click', function(){ window.coveredClicks++; });
document.querySelector('#active-send').addEventListener('click', function(){
  window.activeClicks++; window.sentValue=document.querySelector('#active').value;
  document.querySelector('#active').value='';
});
document.querySelector('#history').addEventListener('keydown', function(e){ if(e.key==='Enter') window.enters++; });
document.querySelector('#active').addEventListener('keydown', function(e){ if(e.key==='Enter') window.enters++; });
</script></body></html>`)
	defer func() { _ = pg.Close() }()

	lockedInput, err := waitFirstSelector(context.Background(), pg, []string{".editor"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if lockedInput == ".editor" || !strings.Contains(lockedInput, composerLockAttribute) {
		t.Fatalf("composer was not locked to an exact node: %q", lockedInput)
	}
	if err := HumanType(pg, lockedInput, "唯一问题"); err != nil {
		t.Fatal(err)
	}
	note, err := trySendWithFallback(pg, lockedInput, []string{".send"}, "唯一问题", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(note, "ok via dispatch_click") {
		t.Fatalf("unexpected send result: %q", note)
	}
	res, err := evalIIFE(pg, `(function(){
		return [document.querySelector('#history').value, document.querySelector('#clipped-history').value,
			window.sentValue, window.hiddenClicks, window.clippedClicks, window.coveredClicks, window.activeClicks, window.enters].join('|');
	})()`)
	if err != nil || res == nil || res.Value.Str() != "历史内容|裁剪历史|唯一问题|0|0|0|1|0" {
		t.Fatalf("wrong DOM node touched: result=%v err=%v", res, err)
	}
}

func TestComposerReplacementFailsClosedBeforeDispatch(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	pg := pageWith(t, br, `<!doctype html><html><body>
<textarea class="editor" style="width:240px;height:60px"></textarea>
<button class="send">发送</button>
<script>
window.clicks=0; window.enters=0;
document.querySelector('.send').addEventListener('click', function(){ window.clicks++; });
document.addEventListener('keydown', function(e){ if(e.key==='Enter') window.enters++; }, true);
</script></body></html>`)
	defer func() { _ = pg.Close() }()
	lockedInput, err := waitFirstSelector(context.Background(), pg, []string{".editor"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := HumanType(pg, lockedInput, "不得误发"); err != nil {
		t.Fatal(err)
	}
	if _, err := evalIIFE(pg, `(function(){
		var old=document.querySelector('.editor'); var replacement=old.cloneNode(false);
		replacement.removeAttribute('data-geo-metric-composer-lock');
		replacement.value='旧问题'; old.replaceWith(replacement); return true;
	})()`); err != nil {
		t.Fatal(err)
	}
	note, err := trySendWithFallback(pg, lockedInput, []string{".send"}, "不得误发", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(note, "FAILED_INPUT_MISMATCH") {
		t.Fatalf("replacement did not fail closed: %q", note)
	}
	res, err := evalIIFE(pg, `(function(){return String(window.clicks)+'|'+String(window.enters)})()`)
	if err != nil || res == nil || res.Value.Str() != "0|0" {
		t.Fatalf("dispatch occurred after composer replacement: result=%v err=%v", res, err)
	}
}

func TestComposerCoveredBeforeDispatchFailsClosed(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	pg := pageWith(t, br, `<!doctype html><html><body>
<div id="wrap" style="position:relative;width:260px;height:70px">
  <textarea class="editor" style="position:absolute;inset:0;width:240px;height:60px"></textarea>
</div>
<button class="send">发送</button>
<script>
window.clicks=0; window.enters=0;
document.querySelector('.send').addEventListener('click', function(){ window.clicks++; });
document.querySelector('.editor').addEventListener('keydown', function(e){ if(e.key==='Enter') window.enters++; });
</script></body></html>`)
	defer func() { _ = pg.Close() }()
	lockedInput, err := waitFirstSelector(context.Background(), pg, []string{".editor"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := HumanType(pg, lockedInput, "不得穿透遮罩发送"); err != nil {
		t.Fatal(err)
	}
	if _, err := evalIIFE(pg, `(function(){
		var mask=document.createElement('div'); mask.id='mask';
		mask.style.cssText='position:absolute;inset:0;z-index:10;background:rgba(0,0,0,.1)';
		document.querySelector('#wrap').appendChild(mask); return true;
	})()`); err != nil {
		t.Fatal(err)
	}
	note, err := trySendWithFallback(pg, lockedInput, []string{".send"}, "不得穿透遮罩发送", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(note, "FAILED_COMPOSER_NOT_ACTIONABLE") {
		t.Fatalf("covered composer did not fail closed: %q", note)
	}
	res, err := evalIIFE(pg, `(function(){return String(window.clicks)+'|'+String(window.enters)})()`)
	if err != nil || res == nil || res.Value.Str() != "0|0" {
		t.Fatalf("dispatch occurred through composer mask: result=%v err=%v", res, err)
	}
}

func TestContenteditableExactMatchIsNeverDOMRewritten(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	pg := pageWith(t, br, `<!doctype html><html><body>
<div class="editor" contenteditable="true" role="textbox" style="width:240px;height:60px">受控问题</div>
<button class="send">发送</button>
<script>
window.mutations=0; window.inputEvents=0; window.mutationsBeforeClick=-1; window.clicks=0;
var editor=document.querySelector('.editor');
editor.addEventListener('input', function(){ window.inputEvents++; });
document.querySelector('.send').addEventListener('click', function(){
  window.mutationsBeforeClick=window.mutations; window.clicks++; editor.textContent='';
});
</script></body></html>`)
	defer func() { _ = pg.Close() }()
	lockedInput, err := waitFirstSelector(context.Background(), pg, []string{".editor"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := evalIIFE(pg, `(function(){
		var editor=document.querySelector('.editor');
		new MutationObserver(function(list){ window.mutations += list.length; })
			.observe(editor,{childList:true,characterData:true,subtree:true});
		return true;
	})()`); err != nil {
		t.Fatal(err)
	}
	note, err := trySendWithFallback(pg, lockedInput, []string{".send"}, "受控问题", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(note, "ok via dispatch_click") {
		t.Fatalf("unexpected send result: %q", note)
	}
	res, err := evalIIFE(pg, `(function(){
		return [window.mutationsBeforeClick,window.inputEvents,window.clicks].join('|');
	})()`)
	if err != nil || res == nil || res.Value.Str() != "0|0|1" {
		t.Fatalf("contenteditable was rewritten before click: result=%v err=%v", res, err)
	}
}

func TestLoginNegativeTextRequiresActionableControl(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	pg := pageWith(t, br, `<!doctype html><html><body>
<span id="history-login" style="display:inline-block">登录</span>
</body></html>`)
	defer func() { _ = pg.Close() }()

	loginCfg := rule.LoginCheckConfig{AllOf: []rule.LoginCheckRule{{Kind: "no_text", Texts: []string{"登录"}}}}
	raw, err := json.Marshal(loginCfg)
	if err != nil {
		t.Fatal(err)
	}
	p := NewRuleProber(&rule.Rule{HomeURL: "https://example.test/chat", LoginURL: "https://example.test/chat", LoginCheck: raw})
	if evidence := p.explicitPreDispatchLoginEvidence(pg); evidence != "" {
		t.Fatalf("ordinary history text was treated as login evidence: %q", evidence)
	}
	if _, err := evalIIFE(pg, `(function(){
		var b=document.createElement('button'); b.id='login-action'; b.textContent='登录';
		document.body.appendChild(b); return true;
	})()`); err != nil {
		t.Fatal(err)
	}
	if evidence := p.explicitPreDispatchLoginEvidence(pg); !strings.Contains(evidence, "no_text") {
		t.Fatalf("visible login button was not explicit pre-dispatch evidence: %q", evidence)
	}
}

func TestLoginURLChecksUsePathNotQueryOrFragment(t *testing.T) {
	sanitized := sanitizeDebugURL("https://oauth.example.com/callback/path?code=secret&state=private#access_token=hidden")
	if sanitized != "https://oauth.example.com/callback/path" || strings.Contains(sanitized, "secret") || strings.Contains(sanitized, "token") {
		t.Fatalf("debug URL was not sanitized: %q", sanitized)
	}
	for _, raw := range []string{
		"https://chat.example.com/chat?redirect=/login",
		"https://chat.example.com/chat#/sign_in",
		"https://chat.example.com/chat?next=https://id.example.com/passport",
	} {
		if isExplicitLoginURL(raw) {
			t.Errorf("query/fragment was treated as login path: %s", raw)
		}
		if urlPathMatches(raw, "/sign_in") || urlPathMatches(raw, "/login") {
			t.Errorf("not_on_url matched query/fragment: %s", raw)
		}
	}
	for _, raw := range []string{
		"https://chat.example.com/login",
		"https://chat.example.com/sign_in?redirect=/chat",
		"https://chat.example.com/passport/web/login",
	} {
		if !isExplicitLoginURL(raw) {
			t.Errorf("real login path was missed: %s", raw)
		}
	}
	if !urlPathMatches("https://id.example.com/sign_in/callback?next=/chat", "https://id.example.com/sign_in") {
		t.Error("absolute not_on_url path/host should match")
	}
	if urlPathMatches("https://chat.example.com/sign_in", "https://id.example.com/sign_in") {
		t.Error("absolute not_on_url rule ignored host")
	}
}

func TestHealthEvidencePollingAcceptsLateComposerButNotHistoryText(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	pg := pageWith(t, br, `<!doctype html><html><body>
<span style="display:inline-block">登录</span>
<script>setTimeout(function(){
  var t=document.createElement('textarea'); t.id='composer';
  t.style.width='220px'; t.style.height='50px'; document.body.appendChild(t);
}, 180);</script></body></html>`)
	defer func() { _ = pg.Close() }()
	p := NewRuleProber(&rule.Rule{LoginURL: "https://example.test/sign_in"})
	hc := rule.HealthCheck{AllOf: []rule.LoginCheckRule{
		{Kind: "no_text", Texts: []string{"登录"}},
		{Kind: "has_visible", Selectors: []string{"#composer"}},
	}}
	report := p.waitForHealthEvidence(context.Background(), pg, hc, 2*time.Second, 40*time.Millisecond)
	if !report.OK || report.Status != "healthy" {
		t.Fatalf("late composer should become healthy, got %+v", report)
	}

	blank := pageWith(t, br, `<!doctype html><html><body></body></html>`)
	defer func() { _ = blank.Close() }()
	report = p.waitForHealthEvidence(context.Background(), blank, hc, 180*time.Millisecond, 30*time.Millisecond)
	if report.OK || report.Status != "unknown" {
		t.Fatalf("missing evidence must stay unknown, got %+v", report)
	}

	transient := pageWith(t, br, `<!doctype html><html><body>
<button id="login">登录</button>
<script>
setTimeout(function(){
  document.querySelector('#login').remove();
}, 180);
setTimeout(function(){
  var t=document.createElement('textarea'); t.id='composer';
  t.style.width='220px'; t.style.height='50px'; document.body.appendChild(t);
}, 320);
</script></body></html>`)
	defer func() { _ = transient.Close() }()
	report = p.waitForHealthEvidence(context.Background(), transient, hc, 2*time.Second, 40*time.Millisecond)
	if !report.OK || report.Status != "healthy" {
		t.Fatalf("transient login evidence should settle into healthy, got %+v", report)
	}
}

func TestHealthAndAskRestoreStorageThenReenterTarget(t *testing.T) {
	var signInVisits atomic.Int64
	var homeVisits atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/sign_in", func(w http.ResponseWriter, _ *http.Request) {
		signInVisits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body><button>登录</button></body></html>`))
	})
	mux.HandleFunc("/home", func(w http.ResponseWriter, r *http.Request) {
		homeVisits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Query().Get("mode") == "health_no_storage" {
			_, _ = w.Write([]byte(`<!doctype html><html><body>
<textarea class="editor" style="width:220px;height:50px"></textarea>
</body></html>`))
			return
		}
		if r.URL.Query().Get("mode") == "health" {
			_, _ = w.Write([]byte(`<!doctype html><html><body><script>
if (localStorage.getItem('auth') !== 'yes') {
  location.replace('/sign_in');
} else {
  setTimeout(function(){
    var t=document.createElement('textarea'); t.className='editor';
    t.style.width='220px'; t.style.height='50px'; document.body.appendChild(t);
  }, 260);
}
</script></body></html>`))
			return
		}
		_, _ = w.Write([]byte(`<!doctype html><html><body>
<script>if (localStorage.getItem('auth') !== 'yes') location.replace('/sign_in');</script>
<button id="new-chat">新对话</button>
<textarea class="editor" id="old-editor" style="width:240px;height:60px"></textarea>
<button id="send">发送</button><div id="answer"></div>
<script>
window.prepareClicks=0;
document.querySelector('#new-chat').addEventListener('click', function(){
  window.prepareClicks++;
  var old=document.querySelector('.editor');
  var fresh=document.createElement('textarea'); fresh.className='editor'; fresh.id='new-editor';
  fresh.style.width='240px'; fresh.style.height='60px'; old.replaceWith(fresh);
});
document.querySelector('#send').addEventListener('click', function(){
  var editor=document.querySelector('.editor');
  document.querySelector('#answer').textContent='sent:'+editor.id+':'+editor.value+':prepare='+window.prepareClicks;
  editor.value='';
});
</script></body></html>`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	mgr := browser.New(browser.Options{Headless: true, ChromiumPath: testBrowserBinary(t)})
	defer func() { _ = mgr.Close() }()
	bundle := platform.CookieBundle{LocalStorage: map[string]string{"auth": "yes"}}

	t.Run("health restores storage before its only navigation", func(t *testing.T) {
		beforeSignIn := signInVisits.Load()
		beforeHome := homeVisits.Load()
		hc := rule.HealthCheck{URL: srv.URL + "/home?mode=health", AllOf: []rule.LoginCheckRule{
			{Kind: "no_text", Texts: []string{"登录"}},
			{Kind: "has_visible", Selectors: []string{".editor"}},
		}}
		p := NewRuleProber(&rule.Rule{
			PlatformCode: "local-health",
			HomeURL:      hc.URL,
			LoginURL:     srv.URL + "/sign_in",
			HealthCheck:  rawJSON(t, hc),
		})
		report, err := p.CheckHealth(context.Background(), mgr, &platform.Account{ID: 91001, Cookies: bundle}, "")
		if err != nil {
			t.Fatal(err)
		}
		if !report.OK || report.Status != "healthy" {
			t.Fatalf("restored health session should be healthy, got %+v", report)
		}
		if signInVisits.Load() != beforeSignIn || homeVisits.Load() != beforeHome+1 {
			t.Fatalf("health did not use exactly one authenticated target navigation: sign_in=%d home=%d",
				signInVisits.Load()-beforeSignIn, homeVisits.Load()-beforeHome)
		}
	})

	t.Run("health without storage still navigates exactly once", func(t *testing.T) {
		beforeSignIn := signInVisits.Load()
		beforeHome := homeVisits.Load()
		hc := rule.HealthCheck{URL: srv.URL + "/home?mode=health_no_storage", AllOf: []rule.LoginCheckRule{
			{Kind: "no_text", Texts: []string{"登录"}},
			{Kind: "has_visible", Selectors: []string{".editor"}},
		}}
		p := NewRuleProber(&rule.Rule{
			PlatformCode: "local-health-no-storage",
			HomeURL:      hc.URL,
			LoginURL:     srv.URL + "/sign_in",
			HealthCheck:  rawJSON(t, hc),
		})
		report, err := p.CheckHealth(context.Background(), mgr, &platform.Account{ID: 91003}, "")
		if err != nil {
			t.Fatal(err)
		}
		if !report.OK || report.Status != "healthy" {
			t.Fatalf("no-storage health session should be healthy, got %+v", report)
		}
		if signInVisits.Load() != beforeSignIn || homeVisits.Load() != beforeHome+1 {
			t.Fatalf("no-storage health did not use exactly one target navigation: sign_in=%d home=%d",
				signInVisits.Load()-beforeSignIn, homeVisits.Load()-beforeHome)
		}
	})

	t.Run("ask reenters home and relocks composer after prepare", func(t *testing.T) {
		beforeSignIn := signInVisits.Load()
		beforeHome := homeVisits.Load()
		clears := true
		p := NewRuleProber(&rule.Rule{
			PlatformCode:      "local-ask",
			HomeURL:           srv.URL + "/home?mode=ask",
			LoginURL:          srv.URL + "/sign_in",
			InputSelectors:    rawJSON(t, []string{".editor"}),
			SendSelectors:     rawJSON(t, []string{"#send"}),
			ResponseSelectors: rawJSON(t, []string{"#answer"}),
			PrepareSteps: rawJSON(t, []rule.PrepareStep{{
				Action: "click_by_text", Texts: []string{"新对话"},
			}}),
			DoneDetection: rawJSON(t, rule.DoneDetection{
				Mode: "content_stable", StableForMs: 60, IntervalMs: 20,
				MinLength: 1, InputClearsOnSend: &clears,
			}),
			ScreenshotConfig: rawJSON(t, rule.ScreenshotConfig{Mode: "fullpage"}),
		})
		result, err := p.Ask(context.Background(), mgr, AskInput{
			Question: "唯一问题", Account: &platform.Account{ID: 91002, Cookies: bundle}, Timeout: 8 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(result.ResponseText, "sent:new-editor:唯一问题:prepare=1") {
			t.Fatalf("ask used stale composer or duplicate prepare click: %q", result.ResponseText)
		}
		if signInVisits.Load() <= beforeSignIn || homeVisits.Load() < beforeHome+2 {
			t.Fatalf("test did not exercise redirect then target re-entry: sign_in=%d home=%d",
				signInVisits.Load()-beforeSignIn, homeVisits.Load()-beforeHome)
		}
	})
}

func TestQRLoginTabClickIsSingle(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	pg := pageWith(t, br, `<!doctype html><html><body>
<button id="qr">扫码登录</button>
<script>window.qrClicks=0;document.querySelector('#qr').addEventListener('click',function(){window.qrClicks++;});</script>
</body></html>`)
	defer func() { _ = pg.Close() }()
	tryClickQRLoginTab(pg)
	res, err := evalIIFE(pg, `(function(){return String(window.qrClicks)})()`)
	if err != nil || res == nil || res.Value.Str() != "1" {
		t.Fatalf("QR login tab click count=%v err=%v, want 1", res, err)
	}
}

func rawJSON(t testing.TB, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestConsecutiveLoginContextsDoNotReuseCookiesOrStorage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><html><body>login context</body></html>`))
	}))
	defer srv.Close()
	mgr := browser.New(browser.Options{Headless: true, ChromiumPath: testBrowserBinary(t)})
	defer func() { _ = mgr.Close() }()

	id1, ctx1, err := acquireLoginContext(mgr, "")
	if err != nil {
		t.Fatal(err)
	}
	p1, err := ctx1.NewPage()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p1.Close(); _ = mgr.DiscardAllAccountContexts(id1) }()
	if err := p1.Navigate(srv.URL); err != nil {
		t.Fatal(err)
	}
	_ = p1.WaitLoad()
	if _, err := evalIIFE(p1, `(function(){
		localStorage.setItem('stale-login','old'); document.cookie='stale_login=old; path=/'; return true;
	})()`); err != nil {
		t.Fatal(err)
	}

	id2, ctx2, err := acquireLoginContext(mgr, "")
	if err != nil {
		t.Fatal(err)
	}
	if id1 == id2 {
		t.Fatalf("consecutive login sessions reused context identity %d", id1)
	}
	p2, err := ctx2.NewPage()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p2.Close(); _ = mgr.DiscardAllAccountContexts(id2) }()
	if err := p2.Navigate(srv.URL); err != nil {
		t.Fatal(err)
	}
	_ = p2.WaitLoad()
	res, err := evalIIFE(p2, `(function(){return (localStorage.getItem('stale-login')||'')+'|'+document.cookie})()`)
	if err != nil || res == nil || res.Value.Str() != "|" {
		t.Fatalf("new login context inherited old credential state: result=%v err=%v", res, err)
	}
}
