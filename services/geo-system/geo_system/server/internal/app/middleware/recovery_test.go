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

type secretPanicPayload struct {
	called *bool
}

func (p *secretPanicPayload) Error() string {
	*p.called = true
	return "cookie=secret-cookie token=secret-token article=secret-body"
}

func TestRecoveryLogsOnlyPanicTypeAndRouteTemplate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	core, observed := observer.New(zap.ErrorLevel)
	router := gin.New()
	router.Use(Recovery(zap.New(core)))
	called := false
	router.GET("/panic/:id", func(*gin.Context) {
		panic(&secretPanicPayload{called: &called})
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/panic/secret-path-token", nil)
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d", rec.Code)
	}
	if called {
		t.Fatal("panic Error method was invoked while logging")
	}
	entries := observed.All()
	if len(entries) != 1 {
		t.Fatalf("log entries=%d, want 1", len(entries))
	}
	context := entries[0].ContextMap()
	if context["route"] != "/panic/:id" || !strings.Contains(context["panic_type"].(string), "secretPanicPayload") {
		t.Fatalf("unexpected recovery fields: %+v", context)
	}
	encoded := entries[0].Message
	for key, value := range context {
		if text, ok := value.(string); ok {
			encoded += key + "=" + text
		}
	}
	for _, secret := range []string{"secret-cookie", "secret-token", "secret-body", "secret-path-token"} {
		if strings.Contains(encoded, secret) {
			t.Fatalf("recovery log leaked %q: %s", secret, encoded)
		}
	}
}
