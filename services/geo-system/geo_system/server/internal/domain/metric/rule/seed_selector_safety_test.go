package rule

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func builtinRuleByCode(t *testing.T, code string) Rule {
	t.Helper()
	for _, item := range BuiltinRules() {
		if item.PlatformCode == code {
			return item
		}
	}
	t.Fatalf("builtin rule %q not found", code)
	return Rule{}
}

func selectorList(t *testing.T, platform, field string, raw json.RawMessage) []string {
	t.Helper()
	var selectors []string
	if err := json.Unmarshal(raw, &selectors); err != nil {
		t.Fatalf("%s %s parse: %v", platform, field, err)
	}
	if len(selectors) == 0 {
		t.Fatalf("%s %s is empty", platform, field)
	}
	return selectors
}

func containsSelectorFragment(selectors []string, fragment string) bool {
	for _, selector := range selectors {
		if strings.Contains(selector, fragment) {
			return true
		}
	}
	return false
}

func TestDoubaoHealthAcceptsCalibratedContenteditableWithoutTextarea(t *testing.T) {
	doubao := builtinRuleByCode(t, "doubao")
	hc, err := UnmarshalHealthCheck(doubao.HealthCheck)
	if err != nil {
		t.Fatalf("parse health check: %v", err)
	}

	var visibleSelectors []string
	for _, check := range hc.AllOf {
		if check.Kind == "has_visible" {
			visibleSelectors = append(visibleSelectors, check.Selectors...)
		}
	}
	if !containsSelectorFragment(visibleSelectors, `[contenteditable="true"]`) {
		t.Fatalf("doubao health check has no contenteditable composer: %#v", visibleSelectors)
	}
	if containsSelectorFragment(visibleSelectors, `textarea`) && len(visibleSelectors) == 1 {
		t.Fatalf("doubao health still depends solely on textarea: %#v", visibleSelectors)
	}
	for _, selector := range visibleSelectors {
		if selector == "textarea" || selector == `[contenteditable="true"]` || selector == `div[contenteditable="true"]` {
			t.Fatalf("doubao health contains unsafe bare selector %q", selector)
		}
	}

	inputs := selectorList(t, doubao.PlatformCode, "input_selectors", doubao.InputSelectors)
	if !containsSelectorFragment(inputs, `[data-testid="chat_input_input"][contenteditable="true"]`) &&
		!containsSelectorFragment(inputs, `[contenteditable="true"][role="textbox"]`) {
		t.Fatalf("doubao inputs do not support the calibrated contenteditable variants: %#v", inputs)
	}
}

func TestBuiltinRuleSelectorsFailClosed(t *testing.T) {
	forbiddenInputs := map[string]struct{}{
		"textarea":                    {},
		`[contenteditable="true"]`:    {},
		`div[contenteditable="true"]`: {},
		`.chat-input-editor`:          {},
		`.ql-editor`:                  {},
	}
	forbiddenSends := map[string]struct{}{
		`button[type="submit"]`:    {},
		`button#flow-end-msg-send`: {},
		`button.send-btn`:          {},
		`[class*="send-btn"]`:      {},
	}
	forbiddenResponses := map[string]struct{}{
		"article":                    {},
		`[class*="markdown"]`:        {},
		`[class*="answer"]`:          {},
		`[class*="assistant"]`:       {},
		`.chat-content-item`:         {},
		`.infinite-scroll-component`: {},
		`div[data-message-id]`:       {},
	}

	for _, item := range BuiltinRules() {
		t.Run(item.PlatformCode, func(t *testing.T) {
			inputs := selectorList(t, item.PlatformCode, "input_selectors", item.InputSelectors)
			for _, selector := range inputs {
				if _, forbidden := forbiddenInputs[selector]; forbidden {
					t.Errorf("unsafe bare input selector %q", selector)
				}
				if !strings.Contains(selector, `:not([hidden])`) || !strings.Contains(selector, `:not([aria-hidden="true"])`) {
					t.Errorf("input selector does not exclude hidden nodes: %q", selector)
				}
			}

			sends := selectorList(t, item.PlatformCode, "send_selectors", item.SendSelectors)
			for _, selector := range sends {
				if _, forbidden := forbiddenSends[selector]; forbidden {
					t.Errorf("unsafe send selector %q", selector)
				}
				if !strings.Contains(selector, "disabled") {
					t.Errorf("send selector has no enabled-state guard: %q", selector)
				}
				if !strings.Contains(selector, `:not([hidden])`) || !strings.Contains(selector, `:not([aria-hidden="true"])`) {
					t.Errorf("send selector does not exclude hidden nodes: %q", selector)
				}
			}

			responses := selectorList(t, item.PlatformCode, "response_selectors", item.ResponseSelectors)
			for _, selector := range responses {
				if _, forbidden := forbiddenResponses[selector]; forbidden {
					t.Errorf("unsafe page-wide response selector %q", selector)
				}
			}
		})
	}
}

func TestBuiltinRulesUseCalibratedPlatformRoots(t *testing.T) {
	tests := []struct {
		platform string
		input    string
		send     string
		response string
	}{
		{"doubao", `chat_input_input`, `flow-end-msg-send`, `.md-box-root`},
		{"deepseek", `[role="textbox"]`, `.ds-button--primary`, `.ds-assistant-message-main-content`},
		{"qianwen", `data-slate-editor`, `aria-label="发送消息"`, `[data-chat-answers-wrap]`},
		{"tencent_yuanbao", `.chat-input-editor .ql-editor`, `yuanbao-send-btn`, `.hyc-common-markdown`},
		{"kimi", `.chat-input-editor[contenteditable="true"]`, `.send-button-container`, `.chat-content-item-assistant`},
		{"wenxin", `textarea#chat-textarea`, `ci-submit-button-ai`, `.cosd-markdown-content`},
		{"z_ai", `[role="textbox"]`, `send-message-button`, `.chat-assistant`},
		{"nano_ai", `.prompt-helper-input`, `button.send-btn`, `#message-panel .markdown-container`},
	}

	for _, tt := range tests {
		t.Run(tt.platform, func(t *testing.T) {
			item := builtinRuleByCode(t, tt.platform)
			if !containsSelectorFragment(selectorList(t, tt.platform, "input_selectors", item.InputSelectors), tt.input) {
				t.Errorf("missing calibrated input root %q", tt.input)
			}
			if !containsSelectorFragment(selectorList(t, tt.platform, "send_selectors", item.SendSelectors), tt.send) {
				t.Errorf("missing calibrated send root %q", tt.send)
			}
			if !containsSelectorFragment(selectorList(t, tt.platform, "response_selectors", item.ResponseSelectors), tt.response) {
				t.Errorf("missing calibrated response root %q", tt.response)
			}
		})
	}
}

func TestPageWideComposerFallbacksStayForbidden(t *testing.T) {
	tests := []struct {
		platform        string
		allowedEvidence []string
		forbidden       []string
	}{
		{
			platform:        "deepseek",
			allowedEvidence: []string{"DeepSeek", "发送消息", "textarea#chat-input"},
			forbidden:       []string{`div[contenteditable="true"][role="textbox"]:not(`},
		},
		{
			platform:        "qianwen",
			allowedEvidence: []string{"data-chat-input-shell", "data-slate-editor"},
			forbidden:       []string{`div[contenteditable="true"][role="textbox"]`},
		},
		{
			platform:        "z_ai",
			allowedEvidence: []string{"有什么我能帮您的", "textarea#chat-input"},
			forbidden: []string{
				`div[contenteditable="true"][role="textbox"]:not(`,
				`textarea.input-scroll`,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.platform, func(t *testing.T) {
			item := builtinRuleByCode(t, tt.platform)
			selectors := selectorList(t, tt.platform, "input_selectors", item.InputSelectors)
			selectors = append(selectors, selectorList(t, tt.platform, "logged_in_selectors", item.LoggedInSelectors)...)
			hc, err := UnmarshalHealthCheck(item.HealthCheck)
			if err != nil {
				t.Fatal(err)
			}
			selectors = append(selectors, hc.SuccessSelector)
			for _, check := range append(hc.AllOf, hc.AnyOf...) {
				selectors = append(selectors, check.Selectors...)
			}
			login := UnmarshalLoginCheck(item.LoginCheck)
			for _, check := range append(login.AllOf, login.AnyOf...) {
				selectors = append(selectors, check.Selectors...)
			}
			for _, selector := range selectors {
				if selector == "" {
					continue
				}
				for _, forbidden := range tt.forbidden {
					if strings.Contains(selector, forbidden) {
						t.Errorf("page-wide composer fallback remains: %q", selector)
					}
				}
				hasEvidence := false
				for _, evidence := range tt.allowedEvidence {
					if strings.Contains(selector, evidence) {
						hasEvidence = true
						break
					}
				}
				if !hasEvidence {
					t.Errorf("selector lacks calibrated platform evidence: %q", selector)
				}
			}
		})
	}
}

func TestBuiltinHealthAndLoginUseTheSameEvidence(t *testing.T) {
	for _, item := range BuiltinRules() {
		hc, err := UnmarshalHealthCheck(item.HealthCheck)
		if err != nil {
			t.Fatalf("%s health_check parse: %v", item.PlatformCode, err)
		}
		login := UnmarshalLoginCheck(item.LoginCheck)
		if login.IsEmpty() {
			t.Errorf("%s login_check is empty", item.PlatformCode)
			continue
		}
		hasNegativeEvidence := false
		for _, check := range login.AllOf {
			if check.Kind == "no_text" || check.Kind == "not_on_url" {
				hasNegativeEvidence = true
				break
			}
		}
		if !hasNegativeEvidence {
			t.Errorf("%s login_check has no explicit guest/login-page veto", item.PlatformCode)
		}
		if !reflect.DeepEqual(hc.AllOf, login.AllOf) || !reflect.DeepEqual(hc.AnyOf, login.AnyOf) {
			t.Errorf("%s health/login evidence diverged: health=%#v/%#v login=%#v/%#v", item.PlatformCode, hc.AllOf, hc.AnyOf, login.AllOf, login.AnyOf)
		}
	}
}

func TestBuiltinRulesUsePlatformCompletionEvidence(t *testing.T) {
	for _, item := range BuiltinRules() {
		done, err := UnmarshalDone(item.DoneDetection)
		if err != nil {
			t.Fatalf("%s done_detection parse: %v", item.PlatformCode, err)
		}
		if item.PlatformCode != "nano_ai" && strings.TrimSpace(done.GeneratingJS) == "" {
			t.Errorf("%s has no platform generation signal", item.PlatformCode)
		}
		for _, selector := range done.StableSelectors {
			if selector == "article" || selector == `[class*="markdown"]` || selector == `.chat-content-item` || selector == `.infinite-scroll-component` {
				t.Errorf("%s completion uses broad selector %q", item.PlatformCode, selector)
			}
		}
	}

	nano := builtinRuleByCode(t, "nano_ai")
	done, err := UnmarshalDone(nano.DoneDetection)
	if err != nil {
		t.Fatalf("parse nano completion rule: %v", err)
	}
	if !done.RequireStableResponse {
		t.Fatal("nano must fail closed when its answer API and reloaded DOM are empty")
	}
	answerAPI := UnmarshalAnswerAPI(nano.AnswerAPI)
	if answerAPI.URLPattern != "nami_ai/chat" || answerAPI.TextPath != "message.content" || !answerAPI.RenderViaReload {
		t.Fatalf("nano network completion fallback is not calibrated: %#v", answerAPI)
	}
}

func TestBuiltinRulesDetectCaptchaAndHaveBoundedCompletion(t *testing.T) {
	for _, item := range BuiltinRules() {
		captcha, err := UnmarshalCaptcha(item.CaptchaConfig)
		if err != nil {
			t.Fatalf("%s captcha_config parse: %v", item.PlatformCode, err)
		}
		if len(captcha.Selectors) == 0 || !containsSelectorFragment(captcha.Selectors, "captcha") {
			t.Errorf("%s has no scoped captcha selector: %#v", item.PlatformCode, captcha.Selectors)
		}
		if len(captcha.Keywords) == 0 {
			t.Errorf("%s has no captcha keyword fallback", item.PlatformCode)
		}

		done, err := UnmarshalDone(item.DoneDetection)
		if err != nil {
			t.Fatalf("%s done_detection parse: %v", item.PlatformCode, err)
		}
		if done.MinLength <= 0 || done.StableForMs <= 0 || done.HardStableForMs <= done.StableForMs {
			t.Errorf("%s has unsafe completion thresholds: %#v", item.PlatformCode, done)
		}
	}
}

func TestNanoAuthenticationDoesNotTrustGuestComposer(t *testing.T) {
	nano := builtinRuleByCode(t, "nano_ai")
	hc, err := UnmarshalHealthCheck(nano.HealthCheck)
	if err != nil {
		t.Fatalf("parse nano health check: %v", err)
	}
	encoded, err := json.Marshal(hc.AllOf)
	if err != nil {
		t.Fatalf("marshal nano health evidence: %v", err)
	}
	evidence := string(encoded)
	if !strings.Contains(evidence, `.header_setting img.ant-dropdown-trigger`) {
		t.Fatalf("nano health lacks authenticated avatar evidence: %s", evidence)
	}
	if strings.Contains(evidence, "contenteditable") || strings.Contains(evidence, "textarea") {
		t.Fatalf("nano health trusts guest composer: %s", evidence)
	}
}
