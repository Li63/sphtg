package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/proxy"
)

func TestWriteFixedRouteErrorContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name       string
		err        error
		statusCode int
		code       string
	}{
		{name: "unavailable", err: proxy.ErrProxyUnavailable, statusCode: http.StatusServiceUnavailable, code: "proxy_unavailable"},
		{name: "wrapped ineligible", err: fmt.Errorf("selected: %w", proxy.ErrProxyNotEligible), statusCode: http.StatusConflict, code: "proxy_not_eligible"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			(&TenantHandler{}).writeFixedRouteError(ctx, tc.err)
			if recorder.Code != tc.statusCode {
				t.Fatalf("status=%d, want %d", recorder.Code, tc.statusCode)
			}
			var body struct {
				Code  string `json:"code"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Code != tc.code || body.Error == "" {
				t.Fatalf("body=%+v", body)
			}
		})
	}
}
