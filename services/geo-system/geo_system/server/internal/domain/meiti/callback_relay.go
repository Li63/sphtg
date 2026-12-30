package meiti

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/pkg/safehttp"
)

const (
	callbackEventResource      = "resource"
	callbackEventOrderProgress = "order_progress"
	callbackEventReceipt       = "receipt"
	callbackEventRefund        = "refund"
	callbackEventRewrite       = "rewrite"
	callbackEventRewriteResult = "rewrite_result"
)

var callbackRelayPaths = map[string]string{
	callbackEventResource:      "/api/upstream/media-procurement/callbacks/resources",
	callbackEventOrderProgress: "/api/upstream/media-procurement/callbacks/order-progress",
	callbackEventReceipt:       "/api/upstream/media-procurement/callbacks/receipts",
	callbackEventRefund:        "/api/upstream/media-procurement/callbacks/refund-results",
	callbackEventRewrite:       "/api/upstream/media-procurement/callbacks/rewrite-messages",
	callbackEventRewriteResult: "/api/upstream/media-procurement/callbacks/rewrite-results",
}

var currentSystemOrderPattern = regexp.MustCompile(`^(?:MT|O)\d{12}[A-Z0-9]{10}$`)
var numericOrderPattern = regexp.MustCompile(`^\d+$`)

type callbackDestination int

const (
	callbackDestinationLocal callbackDestination = iota
	callbackDestinationRelay
)

type callbackRelay interface {
	Forward(context.Context, string, string, url.Values) error
}

type httpCallbackRelay struct {
	http *http.Client
	log  *zap.Logger
}

func newHTTPCallbackRelay(log *zap.Logger) *httpCallbackRelay {
	if log == nil {
		log = zap.NewNop()
	}
	opts := callbackRelayURLOptions
	opts.Timeout = 8 * time.Second
	opts.DialContext = (&net.Dialer{Timeout: 3 * time.Second}).DialContext
	client := safehttp.NewClient(opts)
	// The request body contains app_key. Never follow even a same-host redirect,
	// and never allow net/http to rewrite this POST into a GET.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &httpCallbackRelay{http: client, log: log}
}

func (r *httpCallbackRelay) Forward(ctx context.Context, baseURL, event string, form url.Values) error {
	path, ok := callbackRelayPaths[event]
	if !ok {
		return fmt.Errorf("未知回调转发类型: %s", event)
	}
	target := strings.TrimRight(baseURL, "/") + path
	parsed, _ := url.Parse(target)
	started := time.Now()
	httpStatus := 0
	logFailure := func(err error) error {
		r.log.Warn("媒体广场回调转发失败",
			zap.String("event", event), zap.String("target_host", parsed.Host),
			zap.Int("http_status", httpStatus), zap.Duration("duration", time.Since(started)),
			zap.Error(err))
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewBufferString(form.Encode()))
	if err != nil {
		return logFailure(fmt.Errorf("创建回调转发请求失败: %w", err))
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := r.http.Do(req)
	if err != nil {
		return logFailure(fmt.Errorf("回调转发请求失败: %w", err))
	}
	defer resp.Body.Close()
	httpStatus = resp.StatusCode
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if readErr != nil {
		return logFailure(fmt.Errorf("读取回调转发响应失败: %w", readErr))
	}

	var envelope struct {
		ErrorCode *string `json:"errorCode"`
	}
	decodeErr := json.Unmarshal(body, &envelope)
	var resultErr error
	switch {
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		resultErr = fmt.Errorf("目标系统返回 HTTP %d", resp.StatusCode)
	case decodeErr != nil || envelope.ErrorCode == nil:
		resultErr = errors.New("目标系统返回的 JSON 协议无效")
	case *envelope.ErrorCode != "":
		resultErr = fmt.Errorf("目标系统返回业务错误 %q", *envelope.ErrorCode)
	}

	fields := []zap.Field{
		zap.String("event", event), zap.String("target_host", parsed.Host),
		zap.Int("http_status", resp.StatusCode), zap.Duration("duration", time.Since(started)),
	}
	if resultErr != nil {
		return logFailure(resultErr)
	}
	r.log.Info("媒体广场回调转发成功", fields...)
	return nil
}

func classifyCallbackOrderReference(value any) (callbackDestination, error) {
	reference := strings.TrimSpace(anyToStr(value))
	if currentSystemOrderPattern.MatchString(reference) {
		return callbackDestinationRelay, nil
	}
	if numericOrderPattern.MatchString(reference) {
		id, err := strconv.ParseInt(reference, 10, 64)
		if err == nil && id > 0 {
			return callbackDestinationLocal, nil
		}
	}
	return callbackDestinationLocal, errors.New("回调订单号不属于 GEO 或当前媒体系统")
}

func (s *Service) forwardCallback(ctx context.Context, providerID int64, event string, form url.Values, required bool) error {
	provider, err := s.creds.GetByID(providerID)
	if err != nil {
		return fmt.Errorf("读取回调转发配置失败: %w", err)
	}
	if provider == nil {
		return errors.New("回调平台不存在")
	}
	if provider.CallbackRelayEnabled != 1 {
		if required {
			return errors.New("该平台的回调转发尚未启用")
		}
		return nil
	}
	baseURL, err := normalizeCallbackRelayBaseURL(provider.CallbackRelayBaseURL)
	if err != nil {
		return err
	}
	if baseURL == "" {
		return errors.New("回调转发基址未配置")
	}
	if s.callbackRelay == nil {
		return errors.New("回调转发客户端未初始化")
	}
	return s.callbackRelay.Forward(ctx, baseURL, event, form)
}
