package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/pricing"
)

func TestWriteCreditPreflightError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, code string
		err        error
		status     int
	}{
		{name: "shortage", err: &pricing.CreditShortfall{Required: 30, Available: 4}, status: http.StatusPaymentRequired, code: "insufficient_credits"},
		{name: "query failure", err: errors.New("database unavailable"), status: http.StatusServiceUnavailable, code: "credit_preflight_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			if !writeCreditPreflightError(c, tc.err) || w.Code != tc.status {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
			var fields map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil {
				t.Fatal(err)
			}
			if fields["code"] != tc.code || fields["error"] == "" {
				t.Fatalf("body = %v", fields)
			}
			if tc.status == http.StatusPaymentRequired && (fields["required_credits"] != float64(30) || fields["available_credits"] != float64(4)) {
				t.Fatalf("credit details = %v", fields)
			}
		})
	}
}
