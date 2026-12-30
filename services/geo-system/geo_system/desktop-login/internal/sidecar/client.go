package sidecar

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

const maxProtocolLine = 8 << 20

type Client struct {
	path           string
	log            *slog.Logger
	browserPath    string
	metricProgress func(string)

	mu           sync.Mutex
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	guard        processGuard
	pending      map[uint64]chan response
	nextID       atomic.Uint64
	closed       bool
	expectedExit bool
}

func New(path string, logger *slog.Logger) *Client {
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{path: path, log: logger, pending: make(map[uint64]chan response)}
}

func DefaultPath() string {
	if configured := os.Getenv("GEO_DESKTOP_SIDECAR"); configured != "" {
		return configured
	}
	executable, err := os.Executable()
	if err != nil {
		return "geo-pybrowser-stdio"
	}
	name := "geo-pybrowser-stdio"
	if filepath.Ext(executable) == ".exe" {
		name += ".exe"
	}
	return filepath.Join(filepath.Dir(executable), name)
}

func (c *Client) Start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd != nil {
		return nil
	}
	if c.closed {
		return newRPCError(errorCodeSidecarClosed, "")
	}
	command := exec.Command(c.path)
	configureRuntime(command, c.browserPath)
	configureProcess(command)
	stdin, err := command.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := command.StderrPipe()
	if err != nil {
		return err
	}
	if err := command.Start(); err != nil {
		return fmt.Errorf("启动登录浏览器失败: %w", err)
	}
	guard, err := guardProcess(command.Process)
	if err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		return fmt.Errorf("保护登录浏览器进程失败: %w", err)
	}
	c.cmd = command
	c.stdin = stdin
	c.guard = guard
	c.expectedExit = false
	c.log.Info(eventSidecarStart, "pid", command.Process.Pid)
	go c.readResponses(stdout)
	go c.readStderr(stderr)
	go c.wait(command)
	return nil
}

// SetBrowserPath records the already-validated system Chrome executable that
// the sidecar must use. A running sidecar cannot be silently redirected.
func (c *Client) SetBrowserPath(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("Google Chrome 路径为空")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd != nil && c.browserPath != "" && !strings.EqualFold(c.browserPath, path) {
		return errors.New("登录浏览器已启动，请重启客户端后重试")
	}
	c.browserPath = path
	return nil
}

// configureRuntime passes the detected system Chrome path to the sidecar while
// preserving all unrelated environment variables. It never searches for a
// bundled Chromium runtime.
func configureRuntime(command *exec.Cmd, browserPath string) {
	if command == nil {
		return
	}
	const browserPrefix = "GEO_PYBROWSER_CHROMIUM_PATH="
	const utf8Prefix = "PYTHONUTF8="
	const ioEncodingPrefix = "PYTHONIOENCODING="
	environment := make([]string, 0, len(os.Environ())+3)
	for _, value := range os.Environ() {
		upper := strings.ToUpper(value)
		if !strings.HasPrefix(upper, browserPrefix) &&
			!strings.HasPrefix(upper, utf8Prefix) &&
			!strings.HasPrefix(upper, ioEncodingPrefix) {
			environment = append(environment, value)
		}
	}
	environment = append(environment, utf8Prefix+"1", ioEncodingPrefix+"utf-8")
	if path := strings.TrimSpace(browserPath); path != "" {
		environment = append(environment, browserPrefix+path)
	}
	command.Env = environment
}

func (c *Client) Open(ctx context.Context, params OpenParams) (*Status, error) {
	var result Status
	if err := c.call(ctx, "open", params, &result, true); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) OpenAuthenticated(ctx context.Context, params OpenAuthenticatedParams) (*Status, error) {
	var result Status
	if err := c.call(ctx, "openAuthenticated", params, &result, true); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) Status(ctx context.Context, sessionID string) (*Status, error) {
	var result Status
	if err := c.call(ctx, "status", map[string]string{"sessionId": sessionID}, &result, false); err != nil {
		return nil, err
	}
	c.log.Info(eventSidecarStatus,
		"logged_in", result.LoggedIn,
		"manual_confirm", result.ManualConfirm,
		"page_ready", result.PageReady,
	)
	return &result, nil
}

func (c *Client) Confirm(ctx context.Context, sessionID string) (*Status, error) {
	var result Status
	if err := c.call(ctx, "confirm", map[string]string{"sessionId": sessionID}, &result, false); err != nil {
		return nil, err
	}
	c.log.Info(eventSidecarConfirm,
		"logged_in", result.LoggedIn,
		"manual_confirm", result.ManualConfirm,
		"page_ready", result.PageReady,
	)
	return &result, nil
}

func (c *Client) Collect(ctx context.Context, sessionID string) (*CollectResult, error) {
	var raw json.RawMessage
	if err := c.call(ctx, "collect", map[string]string{"sessionId": sessionID}, &raw, false); err != nil {
		return nil, err
	}
	result, err := decodeCollectResult(raw)
	if err != nil {
		return nil, fmt.Errorf("browser response format: %w", err)
	}
	c.log.Info(eventSidecarCollect, "complete", result.Complete, "missing_count", len(result.Missing))
	return result, nil
}

func decodeCollectResult(raw json.RawMessage) (*CollectResult, error) {
	var status struct {
		Complete *bool    `json:"complete"`
		Missing  []string `json:"missing"`
		LoggedIn bool     `json:"loggedIn"`
	}
	if err := json.Unmarshal(raw, &status); err != nil {
		return nil, err
	}
	if status.Complete == nil {
		return nil, errors.New("missing collect completion status")
	}
	if !*status.Complete {
		// An incomplete collection has no usable credential bundle. The sidecar
		// may serialize absent timestamps as empty strings; never decode or
		// upload that partial bundle.
		return &CollectResult{
			Complete: false, Missing: status.Missing, LoggedIn: status.LoggedIn,
		}, nil
	}
	var result CollectResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) CloseSession(ctx context.Context, sessionID string) error {
	c.log.Info(eventSidecarClose)
	return c.call(ctx, "close", map[string]string{"sessionId": sessionID}, nil, false)
}

func (c *Client) PublishStart(ctx context.Context, params PublishStartParams) (*PublishStatus, error) {
	var result PublishStatus
	if err := c.call(ctx, "publishStart", params, &result, true); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) PublishStatus(ctx context.Context, sessionID string, afterSequence uint64) (*PublishStatus, error) {
	var result PublishStatus
	params := map[string]any{"sessionId": sessionID, "afterSequence": afterSequence}
	if err := c.call(ctx, "publishStatus", params, &result, false); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) PublishCheckpointAck(ctx context.Context, sessionID string) error {
	return c.call(ctx, "checkpointAck", map[string]string{"sessionId": sessionID}, nil, false)
}

func (c *Client) ToutiaoPreflightAck(ctx context.Context, sessionID string) error {
	return c.call(ctx, "toutiaoPreflightAck", map[string]string{"sessionId": sessionID}, nil, false)
}

func (c *Client) PublishPause(ctx context.Context, sessionID, reason string) error {
	return c.call(ctx, "publishPause", map[string]string{"sessionId": sessionID, "reason": reason}, nil, false)
}

func (c *Client) PublishResume(ctx context.Context, sessionID string) error {
	return c.call(ctx, "publishResume", map[string]string{"sessionId": sessionID}, nil, false)
}

func (c *Client) PublishCancel(ctx context.Context, sessionID string) error {
	return c.call(ctx, "publishCancel", map[string]string{"sessionId": sessionID}, nil, false)
}

func (c *Client) PublishClose(ctx context.Context, sessionID string) error {
	return c.call(ctx, "publishClose", map[string]string{"sessionId": sessionID}, nil, false)
}

func (c *Client) call(ctx context.Context, method string, params, output any, allowStart bool) error {
	c.log.Info(eventSidecarRPC, "method", safeRPCMethod(method))
	if allowStart {
		if err := c.Start(); err != nil {
			return err
		}
	}
	id := c.nextID.Add(1)
	ch := make(chan response, 1)
	encoded, err := json.Marshal(request{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		return fmt.Errorf("生成登录浏览器命令失败: %w", err)
	}
	encoded = append(encoded, '\n')
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return newRPCError(errorCodeSidecarClosed, "")
	}
	if c.cmd == nil || c.stdin == nil {
		c.mu.Unlock()
		return newRPCError(errorCodeSidecarStopped, "")
	}
	c.pending[id] = ch
	_, err = c.stdin.Write(encoded)
	c.mu.Unlock()
	if err != nil {
		c.removePending(id)
		return newRPCError(errorCodeSidecarStopped, "")
	}
	select {
	case <-ctx.Done():
		c.removePending(id)
		return ctx.Err()
	case response := <-ch:
		if response.Error != nil {
			return errorFromProtocol(response.Error)
		}
		if output == nil || len(response.Result) == 0 || string(response.Result) == "null" {
			return nil
		}
		if err := json.Unmarshal(response.Result, output); err != nil {
			return fmt.Errorf("browser response format: %w", err)
		}
		return nil
	}
}

func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.expectedExit = true
	stdin := c.stdin
	guard := c.guard
	c.guard = nil
	process := (*os.Process)(nil)
	if c.cmd != nil {
		process = c.cmd.Process
	}
	c.stdin = nil
	for id, ch := range c.pending {
		delete(c.pending, id)
		item := protocolError{Code: -32000, Message: "登录浏览器已关闭"}
		item.Data.Code = errorCodeSidecarClosed
		ch <- response{ID: id, Error: &item}
	}
	c.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if guard != nil {
		return guard.Close()
	}
	if process != nil {
		return process.Kill()
	}
	return nil
}

func (c *Client) readResponses(reader io.Reader) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), maxProtocolLine)
	for scanner.Scan() {
		var item response
		if err := json.Unmarshal(scanner.Bytes(), &item); err != nil {
			c.log.Warn("invalid browser sidecar response")
			continue
		}
		if item.ID == 0 {
			if item.Method == "metricProgress" && c.metricProgress != nil &&
				(item.Params.Status == "asking" || item.Params.Status == "waiting_human") {
				c.metricProgress(item.Params.Status)
			}
			continue
		}
		c.mu.Lock()
		ch := c.pending[item.ID]
		delete(c.pending, item.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- item
		}
	}
	if err := scanner.Err(); err != nil {
		c.log.Debug("browser sidecar output stopped")
	}
}

func (c *Client) readStderr(reader io.Reader) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 8*1024), 256*1024)
	for scanner.Scan() {
		// Browser/runtime diagnostics are third-party text and may contain URLs or
		// credentials. Consume them to avoid blocking the process, but never log.
	}
}

func (c *Client) wait(command *exec.Cmd) {
	_ = command.Wait()
	var guard processGuard
	expected := false
	c.mu.Lock()
	if c.cmd == command {
		c.cmd = nil
		c.stdin = nil
		guard = c.guard
		c.guard = nil
		expected = c.expectedExit || c.closed
	}
	for id, ch := range c.pending {
		delete(c.pending, id)
		item := protocolError{Code: -32000, Message: "登录浏览器已退出"}
		item.Data.Code = errorCodeSidecarStopped
		ch <- response{ID: id, Error: &item}
	}
	c.mu.Unlock()
	exitCode := -1
	if command.ProcessState != nil {
		exitCode = command.ProcessState.ExitCode()
	}
	c.log.Info(eventSidecarExit, "exit_code", exitCode, "expected", expected)
	if guard != nil {
		_ = guard.Close()
	}
}

func safeRPCMethod(method string) string {
	switch method {
	case "open", "openAuthenticated", "status", "confirm", "collect", "close", "ping", "shutdown", "metricAsk",
		"publishStart", "publishStatus", "publishPause", "publishResume", "publishCancel", "checkpointAck", "toutiaoPreflightAck", "publishClose":
		return method
	default:
		return "unknown"
	}
}

func (c *Client) removePending(id uint64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}
