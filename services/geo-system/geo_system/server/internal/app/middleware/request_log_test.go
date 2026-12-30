package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestRequestLogOmitsAllQueryValues(t *testing.T) {
	gin.SetMode(gin.TestMode)
	core, observed := observer.New(zap.InfoLevel)
	router := gin.New()
	router.Use(RequestLog(zap.New(core)))
	router.GET("/probe", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	canaries := []string{"title-canary", "body-canary", "content-canary", "secret-token"}
	req := httptest.NewRequest(http.MethodGet, "/probe?title=title-canary&body=body-canary&content=content-canary&token=secret-token&page=7", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status=%d", rec.Code)
	}
	entries := observed.All()
	if len(entries) != 1 {
		t.Fatalf("log entries=%d, want 1", len(entries))
	}
	path, ok := entries[0].ContextMap()["path"].(string)
	if !ok {
		t.Fatalf("path field missing: %+v", entries[0].ContextMap())
	}
	for _, canary := range canaries {
		if strings.Contains(path, canary) {
			t.Fatalf("request log leaked %q: %s", canary, path)
		}
	}
	if path != "/probe" || strings.Contains(path, "?") {
		t.Fatalf("request log must omit the complete query: %s", path)
	}
}
