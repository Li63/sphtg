package handlers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/metric"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func TestAccountProxyErrorResponse(t *testing.T) {
	for _, test := range []struct {
		err    error
		status int
	}{
		{metric.ErrAccountBusy, http.StatusConflict},
		{metric.ErrProxyUnavailable, http.StatusBadRequest},
		{metric.ErrAccountProxyMode, http.StatusBadRequest},
		{metric.ErrNotFound, http.StatusNotFound},
		{errors.New("password_cipher"), http.StatusInternalServerError},
	} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		writeAccountProxyResponse(ctx, nil, test.err)
		if recorder.Code != test.status || strings.Contains(recorder.Body.String(), "password") {
			t.Fatalf("error=%v status=%d body=%s", test.err, recorder.Code, recorder.Body)
		}
		if test.status == http.StatusConflict && recorder.Body.String() != `{"error":"该账号当前正在执行询问或登录会话，请稍后再切换代理"}` {
			t.Fatalf("unexpected conflict: %s", recorder.Body)
		}
	}
}

func TestAdminSetAccountProxyRejectsInvalidBody(t *testing.T) {
	for _, body := range []string{`{}`, `null`, `{"proxy_id":-1}`, `{"proxy_id":"19"}`, `{"proxy_id":1.5}`} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPut, "/accounts/402/proxy", strings.NewReader(body))
		ctx.Params = gin.Params{{Key: "id", Value: "402"}}
		ctx.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{TenantID: 7, Role: string(jwt.RoleSuperAdmin)})
		new(MetricHandler).AdminSetAccountProxy(ctx)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d", body, recorder.Code)
		}
	}
}
