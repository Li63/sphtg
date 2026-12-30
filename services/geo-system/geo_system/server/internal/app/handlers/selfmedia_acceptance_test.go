package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
)

func TestAcceptanceRouteReportsRolloutGateClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	writeAcceptancePublishError(ctx, nil, fmt.Errorf("%w: exact canary record required", selfmedia.ErrPlatformDisabled))
	if recorder.Code != http.StatusConflict {
		t.Fatalf("status=%d, want %d", recorder.Code, http.StatusConflict)
	}
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["code"] != "rollout_gate_closed" {
		t.Fatalf("unexpected response: %s", recorder.Body.String())
	}
}
