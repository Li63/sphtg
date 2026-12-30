package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/generation"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func TestBulkCreateReqOptimizeForLLMDefaultsOff(t *testing.T) {
	var legacy BulkCreateReq
	if err := json.Unmarshal([]byte(`{"name":"batch"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.OptimizeForLLM {
		t.Fatal("legacy request must retain single-pass default")
	}

	var enabled BulkCreateReq
	if err := json.Unmarshal([]byte(`{"name":"batch","optimize_for_llm":true}`), &enabled); err != nil {
		t.Fatal(err)
	}
	if !enabled.OptimizeForLLM {
		t.Fatal("explicit batch rewrite flag was not decoded")
	}
}

func TestBulkCreateRejectsUnavailableRewriteBeforeOtherServices(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{
		"name":"batch",
		"keyword_group_ids":[1],
		"prompt_template_ids":[1],
		"total_count":1,
		"optimize_for_llm":true
	}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/portal/batch-tasks/bulk", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = req
	c.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{TenantID: 7, Role: string(jwt.RoleOrgAdmin)})

	// Deliberately leave every dependency nil. The rewrite capability check must
	// reject the request before keyword expansion, title optimization or writes.
	(&BatchTaskHandler{}).BulkCreate(c)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Error != "文章二次优化暂不可用，请稍后重试或关闭该选项" {
		t.Fatalf("unexpected error: %q", response.Error)
	}
}

func TestDedupeInputIssues(t *testing.T) {
	issue := generation.InputIssue{
		Code:         generation.InputIssueMissingVariables,
		TemplateID:   7,
		TemplateName: "联网模板",
		Message:      "提示词模板要求联网",
	}
	got := dedupeInputIssues([]generation.InputIssue{issue, issue})
	if len(got) != 1 || got[0].TemplateID != issue.TemplateID {
		t.Fatalf("dedupeInputIssues()=%+v", got)
	}
}

func TestPromptAssignmentStrategies(t *testing.T) {
	ids := []int64{11, 22, 33}
	wantRoundRobin := []int64{11, 22, 33, 11, 22}
	for i, want := range wantRoundRobin {
		if got := selectPromptID(ids, "round_robin", i); got != want {
			t.Fatalf("round_robin idx=%d got=%d want=%d", i, got, want)
		}
		if got := selectPromptID(ids, "first", i); got != 11 {
			t.Fatalf("first idx=%d got=%d", i, got)
		}
	}
	for i := 0; i < 30; i++ {
		if got, again := selectPromptID(ids, "random", i), selectPromptID(ids, "random", i); got != again {
			t.Fatalf("random assignment changed for idx=%d: %d/%d", i, got, again)
		}
	}
}
