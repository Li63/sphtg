package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

const MetricScreenshotMaxBytes = 10 << 20

type MetricQuery struct {
	LeaseID        string          `json:"lease_id"`
	LeaseExpiresAt time.Time       `json:"lease_expires_at"`
	QueryID        int64           `json:"query_id"`
	TaskID         int64           `json:"task_id"`
	TaskName       string          `json:"task_name"`
	EvalKind       string          `json:"eval_kind"`
	QuestionID     int64           `json:"question_id"`
	Question       string          `json:"question"`
	PlatformCode   string          `json:"platform_code"`
	AccountID      int64           `json:"account_id"`
	CookieBundle   BundleV2        `json:"cookie_bundle"`
	Rule           json.RawMessage `json:"rule"`
	BrandNames     []string        `json:"brand_names"`
}

type MetricLease struct {
	Cancelled      bool      `json:"cancelled"`
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
}

type MetricCitation struct {
	Link  string `json:"link"`
	Title string `json:"title"`
}

type MetricCompleteRequest struct {
	LeaseID        string           `json:"lease_id"`
	Status         string           `json:"status"`
	ResponseText   string           `json:"response_text"`
	ShareURL       string           `json:"share_url"`
	ScreenshotPath string           `json:"screenshot_path"`
	Citations      []MetricCitation `json:"citations"`
	DurationMs     int              `json:"duration_ms"`
	ResultMode     string           `json:"result_mode"`
	ErrorCode      string           `json:"error_code"`
	ErrorMessage   string           `json:"error_message"`
}

func (c *Client) ClaimMetricQuery(ctx context.Context, revision string) (*MetricQuery, error) {
	var response struct {
		Query *MetricQuery `json:"query"`
	}
	input := map[string]any{"executor_revision": revision, "supported_platforms": []string{}}
	if err := c.do(ctx, http.MethodPost, "/api/v1/desktop/metric/claim", input, &response, true, true); err != nil {
		return nil, err
	}
	if query := response.Query; query != nil && (query.QueryID <= 0 || query.LeaseID == "") {
		return nil, errors.New("桌面监测租约信息不完整")
	}
	return response.Query, nil
}

func (c *Client) metricPost(ctx context.Context, queryID int64, action string, input, output any) error {
	path := fmt.Sprintf("/api/v1/desktop/metric/queries/%d/%s", queryID, action)
	return c.do(ctx, http.MethodPost, path, input, output, true, true)
}

func (c *Client) RenewMetricLease(ctx context.Context, queryID int64, leaseID string) (*MetricLease, error) {
	var lease MetricLease
	if err := c.metricPost(ctx, queryID, "renew", map[string]string{"lease_id": leaseID}, &lease); err != nil {
		return nil, err
	}
	return &lease, nil
}

func (c *Client) UploadMetricScreenshot(ctx context.Context, queryID int64, leaseID string, png []byte) (string, error) {
	if len(png) == 0 || len(png) > MetricScreenshotMaxBytes {
		return "", errors.New("桌面监测截图大小无效")
	}
	var response struct {
		Path string `json:"screenshot_path"`
	}
	input := map[string]any{"lease_id": leaseID, "png_base64": png}
	if err := c.metricPost(ctx, queryID, "screenshot", input, &response); err != nil {
		return "", err
	}
	if response.Path == "" {
		return "", errors.New("服务端未返回监测截图路径")
	}
	return response.Path, nil
}

func (c *Client) CompleteMetricQuery(ctx context.Context, queryID int64, request MetricCompleteRequest) error {
	return c.metricPost(ctx, queryID, "complete", request, nil)
}

func (c *Client) ReleaseMetricQuery(ctx context.Context, queryID int64, leaseID, reason string) error {
	return c.metricPost(ctx, queryID, "release", map[string]string{"lease_id": leaseID, "reason": reason}, nil)
}
