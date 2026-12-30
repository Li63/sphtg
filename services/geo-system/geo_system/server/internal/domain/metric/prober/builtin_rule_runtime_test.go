package prober

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
)

type builtinRuntimeCase struct {
	code          string
	editorDOM     string
	sendDOM       string
	loginExtraDOM string
	responseDOM   string
	stopDOM       string
	stopClearJS   string
}

const runtimeDOMStyle = `<style>
body{margin:8px;font:16px sans-serif}
[contenteditable],textarea{display:block;width:360px;height:44px}
button,a,[role=button],.send-button-container{display:block;width:96px;height:34px}
img{display:block;width:32px;height:32px}
svg{display:block;width:32px;height:32px}
.md-box-root,.ds-assistant-message-main-content,.qk-markdown,.hyc-common-markdown,
.markdown,.cosd-markdown-content,.chat-assistant,.markdown-container{display:block;width:420px;min-height:28px}
</style>`

func builtinRuntimeCases() []builtinRuntimeCase {
	return []builtinRuntimeCase{
		{
			code: "doubao",
			editorDOM: `<div data-testid="chat_input_input" contenteditable="true" hidden data-probe="hidden"></div>
<div data-testid="chat_input_input" contenteditable="true" role="searchbox" data-probe="search"></div>
<div role="dialog"><div data-testid="chat_input_input" contenteditable="true" data-probe="modal"></div></div>
<div data-message-id="old"><div data-testid="chat_input_input" contenteditable="true" data-probe="history"></div></div>
<div data-testid="chat_input_input" contenteditable="true" data-probe="current"></div>`,
			sendDOM: `<button id="flow-end-msg-send" aria-disabled="false" disabled data-probe="disabled">发送</button>
<button id="flow-end-msg-send" aria-disabled="false" hidden data-probe="hidden">发送</button>
<button id="flow-end-msg-send" aria-disabled="false" data-probe="current">发送</button>`,
			responseDOM: `<div class="md-box-root">这是一段已经达到长度门槛的豆包合成回答正文。</div>`,
			stopDOM:     `<div class="loading-container" id="runtime-generating">生成中</div>`,
			stopClearJS: `document.getElementById('runtime-generating').remove()`,
		},
		{
			code: "deepseek",
			editorDOM: `<div contenteditable="true" role="textbox" aria-label="发送消息给 DeepSeek" hidden data-probe="hidden"></div>
<div contenteditable="true" role="textbox" aria-label="搜索" data-probe="search"></div>
<div role="dialog"><div contenteditable="true" role="textbox" aria-label="发送消息给 DeepSeek" data-probe="modal"></div></div>
<div data-message-id="old"><div contenteditable="true" role="textbox" aria-label="发送消息给 DeepSeek" data-probe="history"></div></div>
<div contenteditable="true" role="textbox" aria-label="发送消息给 DeepSeek" data-probe="current"></div>`,
			sendDOM: `<div role="button" class="ds-button--primary ds-button--circle ds-button--disabled" data-probe="disabled">发送</div>
<div role="button" class="ds-button--primary ds-button--circle" hidden data-probe="hidden">发送</div>
<div role="button" class="ds-button--primary ds-button--circle" data-probe="current">发送</div>`,
			responseDOM: `<div class="ds-assistant-message-main-content">这是一段已经达到长度门槛的 DeepSeek 合成回答正文。</div>`,
			stopDOM: `<div class="ds-button--primary ds-button--filled ds-button--circle" id="runtime-generating">
<svg><path id="runtime-stop-path" d="M2 4.88 L8 8"></path></svg></div>`,
			stopClearJS: `document.getElementById('runtime-stop-path').setAttribute('d','M8.3125 2 L9 9')`,
		},
		{
			code: "qianwen",
			editorDOM: `<div data-chat-input-shell="true"><div data-slate-editor="true" contenteditable="true" role="textbox" hidden data-probe="hidden"></div></div>
<div contenteditable="true" role="searchbox" data-probe="search"></div>
<div role="dialog"><div data-chat-input-shell="true"><div data-slate-editor="true" contenteditable="true" role="textbox" data-probe="modal"></div></div></div>
<div data-message-id="old"><div data-chat-input-shell="true"><div data-slate-editor="true" contenteditable="true" role="textbox" data-probe="history"></div></div></div>
<div data-chat-input-shell="true"><div data-slate-editor="true" contenteditable="true" role="textbox" data-probe="current"></div></div>`,
			sendDOM: `<button type="button" aria-label="发送消息" disabled data-probe="disabled">发送</button>
<button type="button" aria-label="发送消息" hidden data-probe="hidden">发送</button>
<button type="button" aria-label="发送消息" data-probe="current">发送</button>`,
			responseDOM: `<div data-chat-answers-wrap><div id="qk-markdown-react" class="qk-markdown qk-markdown-react">这是一段已经达到长度门槛的千问合成回答正文。</div></div>`,
			stopDOM:     `<div class="rotate-circle runtime-loading" id="runtime-generating">生成中</div>`,
			stopClearJS: `document.getElementById('runtime-generating').className='rotate-circle'`,
		},
		{
			code: "tencent_yuanbao",
			editorDOM: `<div class="chat-input-editor"><div class="ql-editor" contenteditable="true" hidden data-probe="hidden"></div></div>
<div class="chat-input-editor"><div class="ql-editor" contenteditable="true" role="searchbox" data-probe="search"></div></div>
<div role="dialog"><div class="chat-input-editor"><div class="ql-editor" contenteditable="true" data-probe="modal"></div></div></div>
<div data-message-id="old"><div class="chat-input-editor"><div class="ql-editor" contenteditable="true" data-probe="history"></div></div></div>
<div class="chat-input-editor"><div class="ql-editor" contenteditable="true" data-probe="current"></div></div>`,
			sendDOM: `<a id="yuanbao-send-btn" aria-label="发送" class="disabled" data-probe="disabled">发送</a>
<a id="yuanbao-send-btn" aria-label="发送" hidden data-probe="hidden">发送</a>
<a id="yuanbao-send-btn" aria-label="发送" data-probe="current">发送</a>`,
			loginExtraDOM: `<button>新建对话</button>`,
			responseDOM:   `<div class="hyc-common-markdown">这是一段已经达到长度门槛的元宝合成回答正文。</div>`,
			stopDOM:       `<a class="runtime-send-btn"><svg><rect id="runtime-generating" width="8.57143" height="8.57143"></rect></svg></a>`,
			stopClearJS:   `document.getElementById('runtime-generating').remove()`,
		},
		{
			code: "kimi",
			editorDOM: `<div class="chat-input-editor" contenteditable="true" hidden data-probe="hidden"></div>
<div class="chat-input-editor" contenteditable="true" role="searchbox" data-probe="search"></div>
<div role="dialog"><div class="chat-input-editor" contenteditable="true" data-probe="modal"></div></div>
<div data-message-id="old"><div class="chat-input-editor" contenteditable="true" data-probe="history"></div></div>
<div class="chat-input-editor" contenteditable="true" data-probe="current"></div>`,
			sendDOM: `<div class="send-button-container disabled" data-probe="disabled">发送</div>
<div class="send-button-container" hidden data-probe="hidden">发送</div>
<div class="send-button-container" data-probe="current">发送</div>`,
			responseDOM: `<div class="chat-content-item-assistant"><div class="segment-content-box"><div class="markdown-container"><div class="markdown">这是一段已经达到长度门槛的 Kimi 合成回答正文。</div></div></div></div>`,
			stopDOM:     `<div class="send-button-container stop" id="runtime-generating">停止</div>`,
			stopClearJS: `document.getElementById('runtime-generating').className='send-button-container'`,
		},
		{
			code: "wenxin",
			editorDOM: `<textarea id="chat-textarea" hidden data-probe="hidden"></textarea>
<textarea class="ci-textarea" type="search" data-probe="search"></textarea>
<div role="dialog"><textarea id="chat-textarea" data-probe="modal"></textarea></div>
<div data-message-id="old"><textarea id="chat-textarea" data-probe="history"></textarea></div>
<textarea id="chat-textarea" data-probe="current"></textarea>`,
			sendDOM: `<button id="ci-submit-button-ai" disabled data-probe="disabled">发送</button>
<button id="ci-submit-button-ai" hidden data-probe="hidden">发送</button>
<button id="ci-submit-button-ai" data-probe="current">发送</button>`,
			responseDOM: `<div class="cosd-markdown-content cosd-markdown-content-typingall">这是一段已经达到长度门槛的文心合成回答正文。</div>`,
			stopClearJS: `document.querySelector('.cosd-markdown-content').classList.remove('cosd-markdown-content-typingall')`,
		},
		{
			code: "z_ai",
			editorDOM: `<div contenteditable="true" role="textbox" aria-label="有什么我能帮您的" hidden data-probe="hidden"></div>
<div contenteditable="true" role="textbox" aria-label="搜索" data-probe="search"></div>
<div role="dialog"><div contenteditable="true" role="textbox" aria-label="有什么我能帮您的" data-probe="modal"></div></div>
<div data-message-id="old"><div contenteditable="true" role="textbox" aria-label="有什么我能帮您的" data-probe="history"></div></div>
<div contenteditable="true" role="textbox" aria-label="有什么我能帮您的" data-probe="current"></div>`,
			sendDOM: `<button id="send-message-button" type="submit" disabled data-probe="disabled">发送</button>
<button id="send-message-button" type="submit" hidden data-probe="hidden">发送</button>
<button id="send-message-button" type="submit" data-probe="current">发送</button>`,
			responseDOM: `<div class="chat-assistant">这是一段已经达到长度门槛的 Z.ai 合成回答正文。</div>`,
			stopDOM:     `<button aria-label="停止" id="runtime-generating">停止</button>`,
			stopClearJS: `document.getElementById('runtime-generating').remove()`,
		},
		{
			code: "nano_ai",
			editorDOM: `<div class="prompt-helper-input" contenteditable="true" hidden data-probe="hidden"></div>
<div class="prompt-helper-input" contenteditable="true" role="searchbox" data-probe="search"></div>
<div role="dialog"><div class="prompt-helper-input" contenteditable="true" data-probe="modal"></div></div>
<div data-message-id="old"><div class="prompt-helper-input" contenteditable="true" data-probe="history"></div></div>
<div class="prompt-helper-input" contenteditable="true" data-probe="current"></div>`,
			sendDOM: `<button class="send-btn" disabled data-probe="disabled">发送</button>
<button class="send-btn" hidden data-probe="hidden">发送</button>
<button class="send-btn" data-probe="current">发送</button>`,
			loginExtraDOM: `<div class="header_setting"><img class="ant-dropdown-trigger" alt="已登录账号"></div>`,
			responseDOM:   `<div id="message-panel"><div class="markdown-container">这是一段已经达到长度门槛的纳米 AI 合成回答正文。</div></div>`,
		},
	}
}

func runtimeBuiltinRule(t *testing.T, code string) rule.Rule {
	t.Helper()
	for _, item := range rule.BuiltinRules() {
		if item.PlatformCode == code {
			return item
		}
	}
	t.Fatalf("builtin rule %q not found", code)
	return rule.Rule{}
}

func runtimeSelectorList(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var selectors []string
	if err := json.Unmarshal(raw, &selectors); err != nil {
		t.Fatalf("parse selectors: %v", err)
	}
	return selectors
}

func runtimeHTML(body string) string {
	return `<!doctype html><html><head>` + runtimeDOMStyle + `</head><body>` + body + `</body></html>`
}

func runtimeProbeValue(t *testing.T, page *rod.Page, selector string) string {
	t.Helper()
	res, err := evalIIFE(page, fmt.Sprintf(`(function(){var el=document.querySelector(%s);return el?(el.getAttribute('data-probe')||''):'';})()`, jsStringLiteral(selector)))
	if err != nil || res == nil {
		t.Fatalf("read selected probe for %q: result=%v err=%v", selector, res, err)
	}
	return res.Value.Str()
}

func runtimeEvalBool(t *testing.T, page *rod.Page, script string) bool {
	t.Helper()
	res, err := evalIIFE(page, script)
	if err != nil || res == nil {
		t.Fatalf("eval runtime JS: result=%v err=%v", res, err)
	}
	return res.Value.Bool()
}

// This is deliberately a browser-runtime test, not a JSON-string assertion: it runs
// the production selector locks, login evaluator and completion gate against decoy DOM.
func TestBuiltinRulesSyntheticDOMRuntime(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()

	for _, tc := range builtinRuntimeCases() {
		t.Run(tc.code, func(t *testing.T) {
			item := runtimeBuiltinRule(t, tc.code)

			t.Run("composer skips hidden search modal and history", func(t *testing.T) {
				pg := pageWith(t, br, runtimeHTML(tc.editorDOM))
				defer func() { _ = pg.Close() }()
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				selected, err := waitFirstSelector(ctx, pg, runtimeSelectorList(t, item.InputSelectors), 900*time.Millisecond)
				if err != nil {
					t.Fatalf("wait composer: %v", err)
				}
				if got := runtimeProbeValue(t, pg, selected); got != "current" {
					t.Fatalf("selected composer %q, want current", got)
				}
			})

			t.Run("send skips disabled and hidden", func(t *testing.T) {
				pg := pageWith(t, br, runtimeHTML(tc.sendDOM))
				defer func() { _ = pg.Close() }()
				note, selected := waitForSendButtonEnabled(pg, runtimeSelectorList(t, item.SendSelectors), 700*time.Millisecond)
				if selected == "" {
					t.Fatalf("no enabled send candidate: %s", note)
				}
				if got := runtimeProbeValue(t, pg, selected); got != "current" {
					t.Fatalf("selected send control %q, want current (%s)", got, note)
				}
			})

			t.Run("login evidence executes", func(t *testing.T) {
				login := rule.UnmarshalLoginCheck(item.LoginCheck)
				pg := pageWith(t, br, runtimeHTML(tc.editorDOM+tc.loginExtraDOM))
				defer func() { _ = pg.Close() }()
				if !evalLoginCheck(pg, login) {
					t.Fatal("calibrated authenticated DOM did not satisfy login_check")
				}

				if tc.code == "deepseek" {
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						_, _ = w.Write([]byte(runtimeHTML(tc.editorDOM)))
					}))
					defer srv.Close()
					loginPage, err := br.Page(proto.TargetCreateTarget{URL: srv.URL + "/sign_in"})
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = loginPage.Close() }()
					if err := loginPage.WaitLoad(); err != nil {
						t.Fatal(err)
					}
					if evalLoginCheck(loginPage, login) {
						t.Fatal("/sign_in did not veto login_check")
					}
					return
				}

				if _, err := evalIIFE(pg, `(function(){var b=document.createElement('button');b.textContent='登录';document.body.appendChild(b);return true;})()`); err != nil {
					t.Fatal(err)
				}
				if evalLoginCheck(pg, login) {
					t.Fatal("visible login button did not veto login_check")
				}
			})

			t.Run("completion gate executes", func(t *testing.T) {
				done, err := rule.UnmarshalDone(item.DoneDetection)
				if err != nil {
					t.Fatal(err)
				}
				selectors := done.StableSelectors
				if len(selectors) == 0 {
					selectors = runtimeSelectorList(t, item.ResponseSelectors)
				}
				pg := pageWith(t, br, runtimeHTML(tc.responseDOM+tc.stopDOM))
				defer func() { _ = pg.Close() }()

				if done.GeneratingJS != "" && !runtimeEvalBool(t, pg, done.GeneratingJS) {
					t.Fatal("synthetic generation marker did not activate generating_js")
				}
				if tc.stopClearJS != "" {
					script := fmt.Sprintf(`(function(){setTimeout(function(){%s;},180);return true;})()`, tc.stopClearJS)
					if !runtimeEvalBool(t, pg, script) {
						t.Fatal("failed to schedule generation stop")
					}
				}
				start := time.Now()
				stable, maxLen, err := WaitContentStable(context.Background(), pg, WaitStableOpts{
					Selectors:     selectors,
					Timeout:       3 * time.Second,
					StableFor:     90 * time.Millisecond,
					Interval:      25 * time.Millisecond,
					MinLength:     5,
					GeneratingJS:  done.GeneratingJS,
					HardStableFor: 1500 * time.Millisecond,
				})
				if err != nil || !stable || maxLen < 5 {
					t.Fatalf("completion did not stabilize: stable=%v len=%d err=%v", stable, maxLen, err)
				}
				if done.GeneratingJS != "" && time.Since(start) < 180*time.Millisecond {
					t.Fatalf("completion ignored active generation gate: elapsed=%s", time.Since(start))
				}
			})
		})
	}
}

func TestTencentYuanbaoShareEvalClicksExactlyOnce(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()
	pg := pageWith(t, br, runtimeHTML(`<div class="Toolbar_icon_runtime" data-probe="share"><span class="icon-yb-ic_share_2504"></span></div>
<div class="agent-chat__share-bar__item">复制链接<span class="agent-chat__share-bar__item__logo" data-probe="copy"></span></div>
<script>
window.runtimeShareClicks=0;window.runtimeCopyClicks=0;
document.querySelector('[data-probe="share"]').addEventListener('click',function(){window.runtimeShareClicks++});
document.querySelector('[data-probe="copy"]').addEventListener('click',function(){window.runtimeCopyClicks++});
</script>`))
	defer func() { _ = pg.Close() }()

	yuanbao := runtimeBuiltinRule(t, "tencent_yuanbao")
	share := rule.UnmarshalShare(yuanbao.ShareConfig)
	var scripts []string
	for _, step := range share.Steps {
		if step.Action == "eval" {
			scripts = append(scripts, step.Script)
		}
	}
	if len(scripts) != 2 {
		t.Fatalf("share eval script count=%d, want 2", len(scripts))
	}
	for _, script := range scripts {
		if !runtimeEvalBool(t, pg, script) {
			t.Fatal("share eval returned false")
		}
	}
	res, err := evalIIFE(pg, `(function(){return String(window.runtimeShareClicks)+'|'+String(window.runtimeCopyClicks)})()`)
	if err != nil || res == nil || res.Value.Str() != "1|1" {
		t.Fatalf("share/copy click counts=%v err=%v, want 1|1", res, err)
	}
}

func TestDoubaoCheckHealthRuntime(t *testing.T) {
	composer := `<div data-testid="chat_input_input" contenteditable="true" data-probe="current"></div>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/healthy":
			_, _ = w.Write([]byte(runtimeHTML(composer)))
		case "/expired":
			_, _ = w.Write([]byte(runtimeHTML(`<button>登录</button>` + composer)))
		case "/delayed":
			_, _ = w.Write([]byte(runtimeHTML(`<script>setTimeout(function(){document.body.insertAdjacentHTML('beforeend',` + fmt.Sprintf("%q", composer) + `)},450)</script>`)))
		default:
			_, _ = w.Write([]byte(runtimeHTML(`<main>页面可访问但编辑器未挂载</main>`)))
		}
	}))
	defer srv.Close()

	mgr := browser.New(browser.Options{Headless: true, ChromiumPath: testBrowserBinary(t)})
	defer func() { _ = mgr.Close() }()
	doubao := runtimeBuiltinRule(t, "doubao")

	tests := []struct {
		name       string
		path       string
		wantStatus string
		wantOK     bool
	}{
		{name: "contenteditable only", path: "/healthy", wantStatus: "healthy", wantOK: true},
		{name: "visible login button", path: "/expired", wantStatus: "expired"},
		{name: "composer renders late", path: "/delayed", wantStatus: "healthy", wantOK: true},
		{name: "composer never renders", path: "/unknown", wantStatus: "unknown"},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hc, err := rule.UnmarshalHealthCheck(doubao.HealthCheck)
			if err != nil {
				t.Fatal(err)
			}
			hc.URL = srv.URL + tt.path
			raw, err := json.Marshal(hc)
			if err != nil {
				t.Fatal(err)
			}
			localRule := doubao
			localRule.HealthCheck = raw
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			report, err := NewRuleProber(&localRule).CheckHealth(ctx, mgr, &platform.Account{ID: int64(9000 + i)}, "")
			if err != nil {
				t.Fatal(err)
			}
			if report.Status != tt.wantStatus || report.OK != tt.wantOK {
				t.Fatalf("health report=%+v, want status=%s ok=%v", report, tt.wantStatus, tt.wantOK)
			}
		})
	}
}
