package sidecar

import (
	"context"
	"encoding/json"
)

type MetricAskParams struct {
	QueryID       int64           `json:"queryId"`
	AccountID     int64           `json:"accountId"`
	PlatformCode  string          `json:"platformCode"`
	Question      string          `json:"question"`
	EvalKind      string          `json:"evalKind,omitempty"`
	Rule          json.RawMessage `json:"rule"`
	BrandNames    []string        `json:"brandNames,omitempty"`
	Bundle        BundleV2        `json:"bundle"`
	ScreenshotDir string          `json:"screenshotDir"`
	OnProgress    func(string)    `json:"-"`
}

type MetricCitation struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

type MetricAskResult struct {
	ResponseText   string           `json:"responseText"`
	ShareURL       string           `json:"shareUrl"`
	ScreenshotPath string           `json:"screenshotPath"`
	Citations      []MetricCitation `json:"citations"`
	DurationMs     int              `json:"durationMs"`
	ResultMode     string           `json:"resultMode"`
}

func (c *Client) MetricAsk(ctx context.Context, params MetricAskParams) (*MetricAskResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, newRPCError(errorCodeSidecarClosed, "")
	}
	worker := New(c.path, c.log)
	worker.browserPath = c.browserPath
	c.mu.Unlock()
	worker.metricProgress = params.OnProgress
	defer worker.Close()
	var result MetricAskResult
	if err := worker.call(ctx, "metricAsk", params, &result, true); err != nil {
		return nil, err
	}
	return &result, nil
}
