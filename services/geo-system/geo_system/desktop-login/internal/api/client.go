package api

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/origin"
	"github.com/yuanxujie/geo-system/desktop-login/internal/redact"
)

const maxResponseBytes = 4 << 20
const maxAssetBytes = 12 << 20

// ResponseError preserves the machine-readable API code separately from the
// user-facing, redacted message. Callers making safety decisions must match
// Code through errors.As instead of parsing text or inferring from HTTP status.
type ResponseError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *ResponseError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return fmt.Sprintf("%s (%s, HTTP %d)", e.Message, e.Code, e.StatusCode)
	}
	return fmt.Sprintf("%s (HTTP %d)", e.Message, e.StatusCode)
}

type Client struct {
	mu            sync.RWMutex
	base          *url.URL
	accessToken   string
	deviceID      string
	clientVersion string
	signer        crypto.Signer
	http          *http.Client
}

func New(base *url.URL) *Client {
	client := &Client{base: base}
	client.http = &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			// Redirects change RequestURI and invalidate request proofs. Never
			// forward credentials or signature headers automatically.
			return http.ErrUseLastResponse
		},
	}
	return client
}

func (c *Client) SetAccessToken(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.accessToken = token
}

func (c *Client) SetClientVersion(value string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clientVersion = strings.TrimSpace(value)
}

// SetDeviceIdentity configures proof-of-possession signing for refresh and all
// authenticated desktop endpoints. The signer is intentionally memory-only.
func (c *Client) SetDeviceIdentity(deviceID string, signer crypto.Signer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deviceID = strings.TrimSpace(deviceID)
	c.signer = signer
}

func (c *Client) Login(ctx context.Context, request LoginRequest) (*LoginResponse, error) {
	var response LoginResponse
	if err := c.do(ctx, http.MethodPost, "/api/v1/public/desktop/auth/login", request, &response, false, false); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) Branding(ctx context.Context) (*BrandingResponse, error) {
	var response BrandingResponse
	if err := c.do(ctx, http.MethodGet, "/api/v1/public/branding", nil, &response, false, false); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) Refresh(ctx context.Context, request RefreshRequest) (*RefreshResponse, error) {
	var response RefreshResponse
	if err := c.do(ctx, http.MethodPost, "/api/v1/public/desktop/auth/refresh", request, &response, false, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) Platforms(ctx context.Context) ([]PlatformManifest, error) {
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodGet, "/api/v1/desktop/platforms", nil, &raw, true, true); err != nil {
		return nil, err
	}
	var wrapped listPlatformsResponse
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.Items != nil {
		return wrapped.Items, nil
	}
	var direct []PlatformManifest
	if err := json.Unmarshal(raw, &direct); err != nil {
		return nil, fmt.Errorf("平台列表响应格式错误: %w", err)
	}
	return direct, nil
}

func (c *Client) Accounts(ctx context.Context, kind string) ([]AccountView, error) {
	path := "/api/v1/desktop/accounts"
	if strings.TrimSpace(kind) != "" {
		path += "?kind=" + url.QueryEscape(kind)
	}
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodGet, path, nil, &raw, true, true); err != nil {
		return nil, err
	}
	var wrapped listAccountsResponse
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.Items != nil {
		return wrapped.Items, nil
	}
	var direct []AccountView
	if err := json.Unmarshal(raw, &direct); err != nil {
		return nil, fmt.Errorf("账号列表响应格式错误: %w", err)
	}
	return direct, nil
}

func (c *Client) CheckAccount(ctx context.Context, id int64, kind string) (*AccountView, error) {
	var response AccountView
	path := "/api/v1/desktop/accounts/" + strconv.FormatInt(id, 10) + "/check"
	if err := c.do(ctx, http.MethodPost, path, AccountKindRequest{Kind: kind}, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) CreateAccountCheckSession(ctx context.Context, id int64, request OpenAccountRequest) (*OpenSessionResponse, error) {
	var response OpenSessionResponse
	path := "/api/v1/desktop/accounts/" + strconv.FormatInt(id, 10) + "/check-sessions"
	if err := c.do(ctx, http.MethodPost, path, request, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) CompleteAccountCheckSession(ctx context.Context, id int64, sessionID ID, request CompleteLocalCheckRequest) (*AccountView, error) {
	var response AccountView
	path := "/api/v1/desktop/accounts/" + strconv.FormatInt(id, 10) + "/check-sessions/" +
		url.PathEscape(string(sessionID)) + "/complete"
	if err := c.do(ctx, http.MethodPost, path, request, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) RenameAccount(ctx context.Context, id int64, request RenameAccountRequest) (*AccountView, error) {
	var response AccountView
	path := "/api/v1/desktop/accounts/" + strconv.FormatInt(id, 10) + "/name"
	if err := c.do(ctx, http.MethodPut, path, request, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) DeleteAccount(ctx context.Context, id int64, kind string) error {
	path := "/api/v1/desktop/accounts/" + strconv.FormatInt(id, 10) + "?kind=" + url.QueryEscape(kind)
	return c.do(ctx, http.MethodDelete, path, nil, nil, true, true)
}

func (c *Client) OpenAccount(ctx context.Context, id int64, request OpenAccountRequest) (*OpenSessionResponse, error) {
	var response OpenSessionResponse
	path := "/api/v1/desktop/accounts/" + strconv.FormatInt(id, 10) + "/open-sessions"
	if err := c.do(ctx, http.MethodPost, path, request, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

// DryRunPublishConfig is for native Go -> sidecar dry-run handoff only. The
// response may contain decrypted sensitive account parameters.
func (c *Client) DryRunPublishConfig(ctx context.Context, id int64) (*DryRunPublishConfigResponse, error) {
	var response DryRunPublishConfigResponse
	path := "/api/v1/desktop/accounts/" + strconv.FormatInt(id, 10) + "/dry-run-publish-config"
	if err := c.do(ctx, http.MethodGet, path, nil, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

// InternalPreSubmitPreflight checks the current open session and existing
// records without creating a publish task. A missing route or uncertain answer
// is an error to the caller, never permission to continue.
func (c *Client) InternalPreSubmitPreflight(ctx context.Context, id int64, request InternalPreSubmitPreflightRequest) (*InternalPreSubmitPreflightResponse, error) {
	var response InternalPreSubmitPreflightResponse
	path := "/api/v1/desktop/accounts/" + strconv.FormatInt(id, 10) + "/internal-pre-submit-preflight"
	if err := c.do(ctx, http.MethodPost, path, request, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) CreateSession(ctx context.Context, request CreateSessionRequest) (*LoginSession, error) {
	var response LoginSession
	if err := c.do(ctx, http.MethodPost, "/api/v1/desktop/login-sessions", request, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) PendingSession(ctx context.Context) (*PendingSession, error) {
	var response struct {
		Item *PendingSession `json:"item"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/desktop/login-sessions/pending", nil, &response, true, true); err != nil {
		return nil, err
	}
	return response.Item, nil
}

func (c *Client) EgressToken(ctx context.Context, id ID) (*EgressTokenResponse, error) {
	var response EgressTokenResponse
	path := "/api/v1/desktop/login-sessions/" + url.PathEscape(string(id)) + "/egress-token"
	if err := c.do(ctx, http.MethodPost, path, nil, &response, true, true); err != nil {
		return nil, err
	}
	if strings.TrimSpace(response.Token) == "" || strings.TrimSpace(response.WSURL) == "" {
		return nil, errors.New("企业服务返回的安全登录隧道信息不完整")
	}
	wsURL, err := c.sameOriginWebSocketURL(response.WSURL)
	if err != nil {
		return nil, err
	}
	response.WSURL = wsURL
	return &response, nil
}

func (c *Client) sameOriginWebSocketURL(value string) (string, error) {
	c.mu.RLock()
	base := *c.base
	c.mu.RUnlock()
	reference, err := url.Parse(strings.TrimSpace(value))
	if err != nil || reference.User != nil {
		return "", errors.New("企业服务返回的安全登录隧道地址无效")
	}
	if !reference.IsAbs() {
		reference = base.ResolveReference(reference)
	}
	expectedScheme := "wss"
	if base.Scheme == "http" {
		expectedScheme = "ws"
	}
	if reference.Scheme == "http" || reference.Scheme == "https" {
		if reference.Scheme == "https" {
			reference.Scheme = "wss"
		} else {
			reference.Scheme = "ws"
		}
	}
	if reference.Scheme != expectedScheme || !strings.EqualFold(reference.Host, base.Host) || reference.Fragment != "" {
		return "", errors.New("企业服务返回的安全登录隧道地址不同源")
	}
	return reference.String(), nil
}

func (c *Client) UploadCredentials(ctx context.Context, id ID, request UploadCredentialsRequest) (*SessionStatus, error) {
	var response SessionStatus
	path := "/api/v1/desktop/login-sessions/" + url.PathEscape(string(id)) + "/credentials"
	if err := c.do(ctx, http.MethodPost, path, request, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) ConfirmCandidate(ctx context.Context, id ID) (*SessionStatus, error) {
	var response SessionStatus
	path := "/api/v1/desktop/login-sessions/" + url.PathEscape(string(id)) + "/confirm-candidate"
	if err := c.do(ctx, http.MethodPost, path, nil, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) SessionStatus(ctx context.Context, id ID) (*SessionStatus, error) {
	var response SessionStatus
	path := "/api/v1/desktop/login-sessions/" + url.PathEscape(string(id))
	if err := c.do(ctx, http.MethodGet, path, nil, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) CancelSession(ctx context.Context, id ID) error {
	path := "/api/v1/desktop/login-sessions/" + url.PathEscape(string(id))
	return c.do(ctx, http.MethodDelete, path, nil, nil, true, true)
}

func (c *Client) RevokeCurrentDevice(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/desktop/devices/current", nil, nil, true, true)
}

func (c *Client) ExecutorHeartbeat(ctx context.Context, revision string) (*PublishControl, error) {
	var response PublishControl
	if err := c.do(ctx, http.MethodPost, "/api/v1/desktop/executor/heartbeat", map[string]string{"executor_revision": revision}, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) ClaimPublishTask(ctx context.Context, revision string, batchAuto ...bool) (*PublishClaimResult, error) {
	var response PublishClaimResult
	request := map[string]any{"executor_revision": revision}
	if len(batchAuto) > 0 && batchAuto[0] {
		request["batch_auto_final"] = true
	}
	if err := c.do(ctx, http.MethodPost, "/api/v1/desktop/publish-tasks/claim", request, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) PrepareDesktopDryRun(ctx context.Context, request DesktopDryRunRequest) (*DesktopDryRunPrepare, error) {
	var response DesktopDryRunPrepare
	if err := c.do(ctx, http.MethodPost, "/api/v1/desktop/dry-runs", request, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) CompleteDesktopDryRun(ctx context.Context, runID string, request DesktopDryRunCompleteRequest) (*DesktopDryRunCompleteResponse, error) {
	var response DesktopDryRunCompleteResponse
	path := "/api/v1/desktop/dry-runs/" + url.PathEscape(runID) + "/complete"
	if err := c.do(ctx, http.MethodPost, path, request, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) PublishTaskEvent(ctx context.Context, recordID int64, event PublishTaskEvent) error {
	path := "/api/v1/desktop/publish-tasks/" + strconv.FormatInt(recordID, 10) + "/events"
	return c.do(ctx, http.MethodPost, path, event, nil, true, true)
}

func (c *Client) RenewPublishLease(ctx context.Context, recordID int64, event PublishTaskEvent) (*PublishControl, error) {
	var response PublishControl
	path := "/api/v1/desktop/publish-tasks/" + strconv.FormatInt(recordID, 10) + "/lease/renew"
	if err := c.do(ctx, http.MethodPost, path, event, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) FinalSubmitCheckpoint(ctx context.Context, recordID int64, event PublishTaskEvent) (*FinalSubmitCheckpointResponse, error) {
	var response FinalSubmitCheckpointResponse
	path := "/api/v1/desktop/publish-tasks/" + strconv.FormatInt(recordID, 10) + "/final-submit-checkpoint"
	if err := c.do(ctx, http.MethodPost, path, event, &response, true, true); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) CompletePublishTask(ctx context.Context, recordID int64, request PublishCompleteRequest) error {
	path := "/api/v1/desktop/publish-tasks/" + strconv.FormatInt(recordID, 10) + "/complete"
	return c.do(ctx, http.MethodPost, path, request, nil, true, true)
}

func (c *Client) FailPublishTask(ctx context.Context, recordID int64, event PublishTaskEvent, code, message string) error {
	event.EventType = "publish_failed"
	payload := make(map[string]any)
	_ = json.Unmarshal(event.Payload, &payload)
	payload["code"] = code
	payload["message"] = message
	event.Payload, _ = json.Marshal(payload)
	path := "/api/v1/desktop/publish-tasks/" + strconv.FormatInt(recordID, 10) + "/fail"
	return c.do(ctx, http.MethodPost, path, event, nil, true, true)
}

func (c *Client) ReleasePublishTask(ctx context.Context, recordID int64, event PublishTaskEvent) error {
	path := "/api/v1/desktop/publish-tasks/" + strconv.FormatInt(recordID, 10) + "/release"
	return c.do(ctx, http.MethodPost, path, event, nil, true, true)
}

// DownloadPublishAsset streams one signed task asset into destination while
// enforcing a hard byte limit and validating the server-provided SHA-256.
// The caller owns destination and must discard any partial output on error.
func (c *Client) DownloadPublishAsset(ctx context.Context, recordID int64, assetID string, destination io.Writer, limit int64) (*DownloadedAsset, error) {
	path := "/api/v1/desktop/publish-tasks/" + strconv.FormatInt(recordID, 10) + "/assets/" + url.PathEscape(assetID)
	return c.downloadAsset(ctx, path, destination, limit)
}

func (c *Client) DownloadDryRunAsset(ctx context.Context, runID, assetID string, destination io.Writer, limit int64) (*DownloadedAsset, error) {
	path := "/api/v1/desktop/dry-runs/" + url.PathEscape(runID) + "/assets/" + url.PathEscape(assetID)
	return c.downloadAsset(ctx, path, destination, limit)
}

func (c *Client) downloadAsset(ctx context.Context, path string, destination io.Writer, limit int64) (*DownloadedAsset, error) {
	if destination == nil {
		return nil, errors.New("任务素材写入目标不可用")
	}
	if limit <= 0 || limit > maxAssetBytes {
		limit = maxAssetBytes
	}
	c.mu.RLock()
	base := *c.base
	token, deviceID, clientVersion, signer := c.accessToken, c.deviceID, c.clientVersion, c.signer
	c.mu.RUnlock()
	relative, err := url.Parse(path)
	if err != nil {
		return nil, err
	}
	endpoint := base.ResolveReference(relative)
	if !origin.Same(c.base, endpoint) || token == "" || deviceID == "" || signer == nil {
		return nil, errors.New("设备签名身份不可用，请重新登录")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "image/*")
	request.Header.Set("Cache-Control", "no-store")
	if err := signRequest(request, nil, deviceID, token, signer, time.Now(), rand.Reader); err != nil {
		return nil, err
	}
	if clientVersion != "" {
		request.Header.Set("X-Geo-Client-Version", clientVersion)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		data, readErr := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
		if readErr != nil {
			return nil, readErr
		}
		return nil, decodeError(response.StatusCode, data)
	}
	if response.ContentLength > limit {
		return nil, errors.New("任务素材超过大小限制")
	}
	expectedDigest := strings.ToLower(strings.TrimSpace(response.Header.Get("X-Geo-Asset-SHA256")))
	if len(expectedDigest) != sha256.Size*2 {
		return nil, errors.New("任务素材缺少有效 SHA-256")
	}
	digest := sha256.New()
	written, err := io.Copy(io.MultiWriter(destination, digest), io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if written > limit {
		return nil, errors.New("任务素材超过大小限制")
	}
	actualDigest := hex.EncodeToString(digest.Sum(nil))
	if !strings.EqualFold(expectedDigest, actualDigest) {
		return nil, errors.New("任务素材 SHA-256 校验失败")
	}
	return &DownloadedAsset{ContentType: response.Header.Get("Content-Type"), SHA256: actualDigest, Size: written}, nil
}

func (c *Client) do(ctx context.Context, method, path string, input, output any, authenticated, signed bool) error {
	var bodyBytes []byte
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return err
		}
		bodyBytes = encoded
	}
	c.mu.RLock()
	base := *c.base
	token := c.accessToken
	deviceID := c.deviceID
	clientVersion := c.clientVersion
	signer := c.signer
	c.mu.RUnlock()
	relative, err := url.Parse(path)
	if err != nil {
		return err
	}
	endpoint := base.ResolveReference(relative)
	if !origin.Same(c.base, endpoint) {
		return errors.New("API endpoint escaped configured enterprise origin")
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint.String(), bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cache-Control", "no-store")
	if input != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if authenticated {
		if token == "" {
			return errors.New("登录已失效，请重新登录")
		}
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if signed {
		if deviceID == "" || signer == nil {
			return errors.New("设备签名身份不可用，请重新登录")
		}
		proofToken := ""
		if authenticated {
			proofToken = token
		}
		if err := signRequest(request, bodyBytes, deviceID, proofToken, signer, time.Now(), rand.Reader); err != nil {
			return fmt.Errorf("生成设备请求签名失败: %w", err)
		}
		if clientVersion != "" {
			request.Header.Set("X-Geo-Client-Version", clientVersion)
		}
	}
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("连接企业服务失败: %w", err)
	}
	defer response.Body.Close()
	limited := io.LimitReader(response.Body, maxResponseBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return err
	}
	if len(data) > maxResponseBytes {
		return errors.New("企业服务响应过大")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if response.StatusCode == http.StatusNotFound && path == "/api/v1/public/desktop/auth/login" {
			return errors.New("线上企业端尚未开通桌面登录接口，请联系管理员升级企业端服务（HTTP 404）")
		}
		return decodeError(response.StatusCode, data)
	}
	if output == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, output); err != nil {
		return fmt.Errorf("企业服务响应格式错误: %w", err)
	}
	return nil
}

func signRequest(request *http.Request, body []byte, deviceID, accessToken string, signer crypto.Signer, now time.Time, random io.Reader) error {
	if request == nil || request.URL == nil || signer == nil || strings.TrimSpace(deviceID) == "" {
		return errors.New("invalid signing input")
	}
	nonceBytes := make([]byte, 18)
	if _, err := io.ReadFull(random, nonceBytes); err != nil {
		return err
	}
	timestamp := now.Unix()
	nonce := base64.RawURLEncoding.EncodeToString(nonceBytes)
	canonical := canonicalRequest(request.Method, request.URL.RequestURI(), body, timestamp, nonce, accessToken)
	signature, err := signer.Sign(rand.Reader, canonical, crypto.Hash(0))
	if err != nil {
		return err
	}
	request.Header.Set("X-Geo-Device-Id", strings.TrimSpace(deviceID))
	request.Header.Set("X-Geo-Timestamp", strconv.FormatInt(timestamp, 10))
	request.Header.Set("X-Geo-Nonce", nonce)
	request.Header.Set("X-Geo-Signature", base64.RawURLEncoding.EncodeToString(signature))
	return nil
}

func canonicalRequest(method, requestURI string, body []byte, timestamp int64, nonce, accessToken string) []byte {
	bodySum := sha256.Sum256(body)
	tokenSum := sha256.Sum256([]byte(accessToken))
	parts := []string{
		"geo-desktop-request-v1",
		strings.ToUpper(strings.TrimSpace(method)),
		requestURI,
		hex.EncodeToString(bodySum[:]),
		strconv.FormatInt(timestamp, 10),
		nonce,
		hex.EncodeToString(tokenSum[:]),
	}
	return []byte(strings.Join(parts, "\n"))
}

func decodeError(status int, data []byte) error {
	var body struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(data, &body)
	message := redact.String(strings.TrimSpace(body.Error))
	if message == "" {
		message = http.StatusText(status)
	}
	return &ResponseError{StatusCode: status, Code: redact.String(strings.TrimSpace(body.Code)), Message: message}
}
