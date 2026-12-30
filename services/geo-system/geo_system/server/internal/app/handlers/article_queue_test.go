package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	miniredis "github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/generation"
	"github.com/yuanxujie/geo-system/internal/infra/tenantqueue"
	appjwt "github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func TestGenerateStreamBusyTenantReturnsQueued202(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redisServer := miniredis.RunT(t)
	redisClient := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	t.Cleanup(func() { _ = redisClient.Close() })

	coordinator := tenantqueue.New(redisClient, "handler-202-test")
	gen := generation.NewService(nil, nil, nil, nil, nil, nil, zap.NewNop())
	gen.SetTenantQueue(coordinator)

	held, err := coordinator.Acquire(context.Background(), 77)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()

	enqueued := false
	h := &ArticleHandler{
		Gen: gen,
		Log: zap.NewNop(),
		enqueueArticleGenerationFn: func(
			tenantID, userID int64,
			req articleGenReq,
			title string,
			_, _, _ bool,
			_, _ string,
			_ *generation.TargetCustomerCtx,
		) (int64, error) {
			enqueued = true
			if tenantID != 77 || userID != 88 || title != "独立文章" || req.PromptCode != "article_default" {
				t.Fatalf("unexpected queued request: tenant=%d user=%d title=%q prompt=%q",
					tenantID, userID, title, req.PromptCode)
			}
			return 987, nil
		},
	}

	body := []byte(`{"title":"独立文章","prompt_code":"article_default"}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/portal/articles/generate", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(middleware.ContextKeyClaims, &appjwt.GeoClaims{TenantID: 77, UserID: 88, Role: string(appjwt.RoleOrgAdmin)})

	h.GenerateStream(c)

	if recorder.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s, want 202", recorder.Code, recorder.Body.String())
	}
	if !enqueued {
		t.Fatal("busy realtime request was not converted to a background task")
	}
	var response struct {
		Code        string `json:"code"`
		BatchTaskID int64  `json:"batch_task_id"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Code != "queued" || response.BatchTaskID != 987 {
		t.Fatalf("response=%+v, want queued task 987", response)
	}
}
