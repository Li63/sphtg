package prober

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
)

func TestYuanbaoLoginNavigationTextInOrdinaryNodes(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()

	item := runtimeBuiltinRule(t, "tencent_yuanbao")
	check := rule.UnmarshalLoginCheck(item.LoginCheck)
	if len(check.AllOf) != 3 || check.AllOf[0].Kind != "no_text" || check.AllOf[1].Kind != "no_text" || check.AllOf[2].Kind != "has_nav_text" {
		t.Fatalf("yuanbao must retain guest DSL and scoped navigation text: %#v", check.AllOf)
	}
	prober := NewRuleProber(&item)
	composer := `<div class="chat-input-editor" style="position:absolute;left:420px;top:420px">
		<div class="ql-editor" contenteditable="true" style="width:320px;height:44px"></div></div>`
	nav := `<div style="position:absolute;left:24px;top:44px;width:180px;height:40px"><span>新建对话</span></div>`

	tests := []struct {
		name      string
		body      string
		wantCheck bool
		wantVeto  bool
	}{
		{
			name:      "logged in ordinary span",
			body:      nav + composer,
			wantCheck: true,
		},
		{
			name:     "guest login entry",
			body:     nav + composer + `<button style="position:absolute;left:24px;bottom:20px;width:120px;height:32px">未登录</button>`,
			wantVeto: true,
		},
		{
			name: "guest login entry in ordinary div",
			body: nav + composer + `<div style="position:absolute;left:24px;bottom:20px;width:120px;height:32px">未登录</div>`,
		},
		{
			name:      "login dialog still open",
			body:      nav + composer + `<div role="dialog" style="position:absolute;left:650px;top:80px;width:200px;height:120px">验证码</div>`,
			wantCheck: true,
			wantVeto:  true,
		},
		{
			name: "history text is not navigation",
			body: `<div data-message-id="old" style="position:absolute;left:24px;top:44px;width:180px;height:40px"><span>新建对话</span></div>` + composer,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pg := pageWith(t, br, runtimeHTML(tt.body))
			defer func() { _ = pg.Close() }()
			if got := evalLoginCheck(pg, check); got != tt.wantCheck {
				t.Fatalf("login check=%v, want %v", got, tt.wantCheck)
			}
			if !hasInteractableInput(pg, runtimeSelectorList(t, item.InputSelectors)) {
				t.Fatal("test composer must be interactable")
			}
			if got := prober.hasLoginCompletionVeto(pg, check, nil); got != tt.wantVeto {
				t.Fatalf("completion veto=%v, want %v", got, tt.wantVeto)
			}
		})
	}
}

func TestYuanbaoLoginRequiresThreeConsecutivePassiveChecks(t *testing.T) {
	count := 0
	for i := 1; i <= stableLoginEvidenceChecks; i++ {
		ready := loginCompletionEvidenceReady(true, true, true)
		var observed int
		var loggedIn bool
		count, observed, loggedIn = advanceLoginEvidenceOnTick("tencent_yuanbao", count, ready)
		if observed != i || loggedIn != (i == stableLoginEvidenceChecks) {
			t.Fatalf("check %d: count=%d loggedIn=%v", i, observed, loggedIn)
		}
	}

	count, _, _ = advanceLoginEvidenceOnTick("tencent_yuanbao", count, false)
	if count != 0 {
		t.Fatalf("failed evidence did not reset count: %d", count)
	}
	manualOnly := loginCompletionEvidenceReady(false, true, false)
	count, observed, loggedIn := advanceLoginEvidenceOnTick("tencent_yuanbao", count, manualOnly)
	if count != 0 || observed != 0 || loggedIn {
		t.Fatalf("manual confirmation bypassed evidence: count=%d observed=%d loggedIn=%v", count, observed, loggedIn)
	}

	// The targeted fix must not change another platform's observed count.
	otherPersisted, otherObserved, otherLoggedIn := advanceLoginEvidenceOnTick("doubao", 0, true)
	if otherPersisted != 0 || otherObserved != 1 || otherLoggedIn {
		t.Fatalf("other platform behavior changed: persisted=%d observed=%d loggedIn=%v", otherPersisted, otherObserved, otherLoggedIn)
	}
}
