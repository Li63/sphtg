package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestSettingsRejectsInvalidVideoRate(t *testing.T) {
	for _, value := range []string{"-1", "1.5", "invalid"} {
		t.Run(value, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/settings", strings.NewReader(
				`{"items":[{"category":"billing","key":"video_credits_per_second","value":"`+value+`"}]}`,
			))
			c.Request.Header.Set("Content-Type", "application/json")
			(&SettingsHandler{}).Save(c)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("value %q: status=%d body=%s", value, recorder.Code, recorder.Body.String())
			}
		})
	}
}
