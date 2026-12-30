package rule

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBuiltinRulesSendStrategy(t *testing.T) {
	strategies := make(map[string]string)
	for _, item := range BuiltinRules() {
		done, err := UnmarshalDone(item.DoneDetection)
		if err != nil {
			t.Fatalf("%s done_detection parse: %v", item.PlatformCode, err)
		}
		strategies[item.PlatformCode] = done.SendStrategy
	}

	if got := strategies["tencent_yuanbao"]; got != "cdp_enter" {
		t.Fatalf("tencent_yuanbao send_strategy = %q, want cdp_enter", got)
	}

	for _, platform := range []string{
		"doubao",
		"deepseek",
		"qianwen",
		"kimi",
		"wenxin",
		"z_ai",
		"nano_ai",
	} {
		got, ok := strategies[platform]
		if !ok {
			t.Errorf("%s missing from builtin rules", platform)
			continue
		}
		if got != "" {
			t.Errorf("%s send_strategy = %q, want empty default", platform, got)
		}
	}
}

func TestTencentYuanbaoSendCandidateAndResponseAreScoped(t *testing.T) {
	var yuanbao *Rule
	rules := BuiltinRules()
	for i := range rules {
		item := &rules[i]
		if item.PlatformCode == "tencent_yuanbao" {
			yuanbao = item
			break
		}
	}
	if yuanbao == nil {
		t.Fatal("tencent_yuanbao missing from builtin rules")
	}
	done, err := UnmarshalDone(yuanbao.DoneDetection)
	if err != nil {
		t.Fatalf("unmarshal done detection: %v", err)
	}
	if !done.RequireStableResponse {
		t.Fatal("tencent_yuanbao must require stable DOM response")
	}

	var selectors []string
	if err := json.Unmarshal(yuanbao.SendSelectors, &selectors); err != nil {
		t.Fatalf("unmarshal send selectors: %v", err)
	}
	want := []string{
		`#yuanbao-send-btn[aria-label="发送"]:not([class*="disabled"]):not([aria-disabled="true"]):not([hidden]):not([aria-hidden="true"])`,
	}
	if len(selectors) != len(want) {
		t.Fatalf("send selectors = %#v, want %#v", selectors, want)
	}
	for i := range want {
		if selectors[i] != want[i] {
			t.Fatalf("send selector[%d] = %q, want %q", i, selectors[i], want[i])
		}
	}

	var responses []string
	if err := json.Unmarshal(yuanbao.ResponseSelectors, &responses); err != nil {
		t.Fatalf("unmarshal response selectors: %v", err)
	}
	if len(responses) != 1 || responses[0] != `.hyc-common-markdown` {
		t.Fatalf("response selectors = %#v, want only calibrated answer root", responses)
	}
}

func TestTencentYuanbaoBuiltinInteractionSafety(t *testing.T) {
	var yuanbao *Rule
	rules := BuiltinRules()
	for i := range rules {
		if rules[i].PlatformCode == "tencent_yuanbao" {
			yuanbao = &rules[i]
			break
		}
	}
	if yuanbao == nil {
		t.Fatal("tencent_yuanbao missing from builtin rules")
	}

	tests := []struct {
		name  string
		check func(t *testing.T)
	}{
		{
			name: "uses one CDP Enter send",
			check: func(t *testing.T) {
				done, err := UnmarshalDone(yuanbao.DoneDetection)
				if err != nil {
					t.Fatalf("unmarshal done detection: %v", err)
				}
				if done.SendStrategy != "cdp_enter" {
					t.Fatalf("send strategy = %q, want cdp_enter", done.SendStrategy)
				}
			},
		},
		{
			name: "new chat eval dispatches one click",
			check: func(t *testing.T) {
				steps, err := UnmarshalPrepareSteps(yuanbao.PrepareSteps)
				if err != nil {
					t.Fatalf("unmarshal prepare steps: %v", err)
				}
				var newChatScript string
				for _, step := range steps {
					if step.Action == "eval" && strings.Contains(step.Script, "icon-yb-ic_newchat") {
						newChatScript = step.Script
						break
					}
				}
				if newChatScript == "" {
					t.Fatal("new chat eval step missing")
				}
				if got := strings.Count(newChatScript, `'click'`); got != 1 {
					t.Fatalf("new chat eval dispatch click count = %d, want 1", got)
				}
				if strings.Contains(newChatScript, ".click()") {
					t.Fatal("new chat eval must not call click() after dispatching a click event")
				}
			},
		},
		{
			name: "share evals dispatch one click each",
			check: func(t *testing.T) {
				share := UnmarshalShare(yuanbao.ShareConfig)
				var scripts []string
				for _, step := range share.Steps {
					if step.Action == "eval" {
						scripts = append(scripts, step.Script)
					}
				}
				if len(scripts) != 2 {
					t.Fatalf("share eval script count = %d, want 2", len(scripts))
				}
				for i, script := range scripts {
					if strings.Contains(script, `'click'`) {
						t.Errorf("share eval[%d] manually dispatches click before click(): %s", i, script)
					}
					if got := strings.Count(script, ".click()"); got != 1 {
						t.Errorf("share eval[%d] click() count = %d, want 1", i, got)
					}
				}
			},
		},
		{
			name: "input selectors stay inside composer wrappers",
			check: func(t *testing.T) {
				var selectors []string
				if err := json.Unmarshal(yuanbao.InputSelectors, &selectors); err != nil {
					t.Fatalf("unmarshal input selectors: %v", err)
				}
				for _, selector := range selectors {
					if selector == `[contenteditable="true"]` {
						t.Fatalf("input selectors contain bare contenteditable fallback: %#v", selectors)
					}
				}
				for _, required := range []string{
					`.chat-input-editor .ql-editor[contenteditable="true"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
					`#searchbar-editor .ql-editor[contenteditable="true"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
					`#search-bar .ql-editor[contenteditable="true"]:not([hidden]):not([aria-hidden="true"])` + composerScopeExclusions,
				} {
					found := false
					for _, selector := range selectors {
						if selector == required {
							found = true
							break
						}
					}
					if !found {
						t.Errorf("required composer selector %q missing from %#v", required, selectors)
					}
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, tt.check)
	}
}
