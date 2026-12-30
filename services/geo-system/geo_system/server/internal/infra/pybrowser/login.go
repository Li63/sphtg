// login.go geo-pybrowser 交互式登录会话客户端。
//
// 跨进程契约逐字对齐 Python app/api/login.py(端点 /v1/login/sessions 及子资源):
//
//	POST   /v1/login/sessions                  开会话(开浏览器导航登录页,暴露 viewer)
//	GET    /v1/login/sessions/{id}             轮询状态(logged_in/phase/page_ready)
//	POST   /v1/login/sessions/{id}/confirm     用户「我已完成登录」(置 manual_confirm)
//	POST   /v1/login/sessions/{id}/captcha-solved  用户「我已通过人机验证」
//	POST   /v1/login/sessions/{id}/collect     抓全量登录态(cookies+storage)
//	DELETE /v1/login/sessions/{id}             关会话释放浏览器(幂等)
//
// 设计同 client.go:只依赖标准库 + 同包 Supervisor,绝不 import domain 包;Bearer=本次启动
// supervisor token。这些端点用 HTTPException 表达错误(非 in-band error_code),故复用 do()
// 的「200→解 out / 非 200→*APIError」分支即可,无需 in-band error_code 解析。
//
// ⚠ DTO 的 json tag 即契约:改字段须 Go/Python 双改(LoginOpenArgs↔LoginOpenRequest、
//
//	LoginStatusResp↔LoginStatusResponse、CollectResp↔CollectResponse;bundle 复用既有
//	CookieBundle,storage 字段 camelCase 已对齐 schemas.py)。
package pybrowser

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// LoginOpenArgs 对齐 login.py 的 LoginOpenRequest。
//
//   - SessionID 传 Go 侧 DB 登录会话行 id 的字符串化(Python 据此键入会话注册表 + viewer 桥)。
//   - AuthCookieNames:出现任意一个非空即视为已登录(对齐 Spec.AuthCookieNames)。
//   - RequiredCookieNames:collect 收尾门槛,必须全齐才 complete(对齐 Spec.RequiredCookieNames)。
//   - AccountID:隔离用 pseudo accountID(Go 侧传 -sessID),0 时 Python 由 session_id 派生。
type LoginOpenArgs struct {
	SessionID              string        `json:"session_id"`
	PlatformCode           string        `json:"platform_code"`
	LoginURL               string        `json:"login_url"`
	HomeURL                string        `json:"home_url,omitempty"`
	AuthCookieNames        []string      `json:"auth_cookie_names,omitempty"`
	RequiredCookieNames    []string      `json:"required_cookie_names,omitempty"`
	ProxyURL               string        `json:"proxy_url,omitempty"`
	AccountID              int64         `json:"account_id,omitempty"`
	FingerprintSeed        int64         `json:"fingerprint_seed,omitempty"`
	CollectPlatformSubject bool          `json:"collect_platform_subject,omitempty"`
	AllowedOrigins         []string      `json:"allowed_origins,omitempty"`
	InitialBundle          *CookieBundle `json:"initial_bundle,omitempty"`
	// ── metric(AI 测评)交互式登录专用(自媒体登录留空)──────────────────────────
	// Rule:整条 metric_rules DSL(json.RawMessage,与 AskRequestDTO.Rule 同源);非空=metric 登录,
	// Python 据此 selector 检测登录态 + 用 ProbeQuestion 发探针消息验证/触发人机验证。
	Rule          json.RawMessage `json:"rule,omitempty"`
	ProbeQuestion string          `json:"probe_question,omitempty"`
}

// LoginStatusResp 对齐 login.py 的 LoginStatusResponse。
type LoginStatusResp struct {
	SessionID         string `json:"session_id"`
	Status            string `json:"status"` // waiting/success/failed/expired/cancelled
	Phase             string `json:"phase"`  // interactive_login/probing/captcha_pending/finalizing
	LoggedIn          bool   `json:"logged_in"`
	ManualConfirm     bool   `json:"manual_confirm"`
	PageReady         bool   `json:"page_ready"`
	Note              string `json:"note"`
	AuthenticatedOpen bool   `json:"authenticated_open"`
}

// CollectResp 对齐 login.py 的 CollectResponse。bundle 复用既有 CookieBundle(camelCase 已对齐)。
type CollectResp struct {
	SessionID       string       `json:"session_id"`
	Complete        bool         `json:"complete"` // RequiredCookieNames 是否全齐(且 cookies>0)
	Missing         []string     `json:"missing"`
	Bundle          CookieBundle `json:"bundle"`
	AccountName     string       `json:"account_name"`     // 抓到的平台账号显示名(metric;空=没抓到)
	PlatformSubject string       `json:"platform_subject"` // Stable platform ID, never a nickname.
}

// OpenLogin 开交互式登录会话(Python 后台 worker 异步开浏览器,本调用很快返回初始状态)。
func (c *Client) OpenLogin(ctx context.Context, args LoginOpenArgs) (LoginStatusResp, error) {
	var out LoginStatusResp
	if err := c.do(ctx, "/v1/login/sessions", args, &out, 30*time.Second); err != nil {
		return LoginStatusResp{}, err
	}
	return out, nil
}

// GetLoginStatus 轮询会话状态(logged_in 由 Python 据 auth cookie / manual_confirm 判定)。
func (c *Client) GetLoginStatus(ctx context.Context, sessionID string) (LoginStatusResp, error) {
	raw, err := c.GetJSON(ctx, "/v1/login/sessions/"+sessionID)
	if err != nil {
		return LoginStatusResp{}, err
	}
	var out LoginStatusResp
	if jerr := json.Unmarshal(raw, &out); jerr != nil {
		return LoginStatusResp{}, &APIError{Code: CodeUnknown, Message: "decode login status: " + jerr.Error()}
	}
	return out, nil
}

// ConfirmLogin 转达用户「我已完成登录」(Python 置 manual_confirm,放宽 auth cookie 判定)。
func (c *Client) ConfirmLogin(ctx context.Context, sessionID string) (LoginStatusResp, error) {
	var out LoginStatusResp
	if err := c.do(ctx, "/v1/login/sessions/"+sessionID+"/confirm", nil, &out, 15*time.Second); err != nil {
		return LoginStatusResp{}, err
	}
	return out, nil
}

// CaptchaSolved 转达用户「我已通过人机验证」(Python captcha_pending → probing,恢复 cookie 轮询)。
func (c *Client) CaptchaSolved(ctx context.Context, sessionID string) (LoginStatusResp, error) {
	var out LoginStatusResp
	if err := c.do(ctx, "/v1/login/sessions/"+sessionID+"/captcha-solved", nil, &out, 15*time.Second); err != nil {
		return LoginStatusResp{}, err
	}
	return out, nil
}

// CollectLogin 抓全量登录态(cookies + localStorage + sessionStorage);complete=false 时调用方继续等。
func (c *Client) CollectLogin(ctx context.Context, sessionID string) (CollectResp, error) {
	var out CollectResp
	if err := c.do(ctx, "/v1/login/sessions/"+sessionID+"/collect", nil, &out, 30*time.Second); err != nil {
		return CollectResp{}, err
	}
	return out, nil
}

// CloseLogin 关闭登录会话释放浏览器(幂等:Python 对不存在的会话也回 {ok:true})。
func (c *Client) CloseLogin(ctx context.Context, sessionID string) error {
	if c == nil || c.sup == nil {
		return &APIError{Code: CodePlatformDown, Message: "pybrowser supervisor nil"}
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodDelete, c.sup.BaseURL()+"/v1/login/sessions/"+sessionID, nil)
	if err != nil {
		return &APIError{Code: CodeUnknown, Message: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+c.sup.Token())
	resp, err := c.http.Do(req)
	if err != nil {
		return &APIError{Code: CodePlatformDown, Message: err.Error()}
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return &APIError{Status: resp.StatusCode, Code: httpStatusToCode(resp.StatusCode),
			Message: "close login: http " + http.StatusText(resp.StatusCode)}
	}
	return nil
}
