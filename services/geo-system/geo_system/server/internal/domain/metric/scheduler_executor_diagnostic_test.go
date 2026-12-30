package metric

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

func TestMetricFailureDiagnosticDistinguishesExecutorHTTPAndTransport(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		status       int
	}{
		{name: "http non success", status: 503, reason: "executor_http_error"},
		{name: "no response", status: 0, reason: "executor_transport_unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stage, reason, state := metricFailureDiagnostic(&pybrowser.APIError{Status: tc.status})
			if stage != "transport" || reason != tc.reason || state != "unknown" {
				t.Fatalf("diagnostic = %q/%q/%q", stage, reason, state)
			}
		})
	}
}
