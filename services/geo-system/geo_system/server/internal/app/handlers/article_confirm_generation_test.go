package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func TestConfirmGenerationRoleGate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name string
		role jwt.Role
		want int
	}{
		{name: "ordinary member forbidden", role: jwt.RoleOrgUser, want: http.StatusForbidden},
		{name: "admin reaches service", role: jwt.RoleOrgAdmin, want: http.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := gin.New()
			h := &ArticleHandler{}
			r.POST("/articles/:id/confirm-generation", func(c *gin.Context) {
				c.Set(middleware.ContextKeyClaims, &jwt.GeoClaims{UserID: 1, TenantID: 10, Role: string(tt.role)})
				c.Next()
			}, h.ConfirmGeneration)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/articles/1/confirm-generation", nil))
			if w.Code != tt.want {
				t.Fatalf("status = %d, want %d; body=%s", w.Code, tt.want, w.Body.String())
			}
		})
	}
}

func TestParseArticleListOptsGenerationStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(
		http.MethodGet,
		"/api/v1/portal/articles?generation_status=needs_review&batch_task_id=42&category_id=9&page=2&page_size=50",
		nil,
	)

	opts := parseArticleListOpts(c, 10)
	if opts.TenantID != 10 {
		t.Fatalf("TenantID = %d, want 10", opts.TenantID)
	}
	if opts.Status != "" {
		t.Fatalf("Status = %q, want empty", opts.Status)
	}
	if opts.GenerationStatus != article.GenerationStatusNeedsReview {
		t.Fatalf("GenerationStatus = %q, want %q", opts.GenerationStatus, article.GenerationStatusNeedsReview)
	}
	if opts.BatchTaskID != 42 || opts.CategoryID != 9 || opts.Page != 2 || opts.PageSize != 50 {
		t.Fatalf("unexpected opts: %+v", opts)
	}
}

func TestOrgUserArticleNeedsReviewVisibility(t *testing.T) {
	base := article.ListOpts{TenantID: 10, GenerationStatus: article.GenerationStatusNeedsReview}

	userOpts := scopeArticleListOptsForRole(base, string(jwt.RoleOrgUser))
	if userOpts.ExcludeGenerationStatus != article.GenerationStatusNeedsReview {
		t.Fatalf("org_user ExcludeGenerationStatus = %q, want %q", userOpts.ExcludeGenerationStatus, article.GenerationStatusNeedsReview)
	}

	adminOpts := scopeArticleListOptsForRole(base, string(jwt.RoleOrgAdmin))
	if adminOpts.ExcludeGenerationStatus != "" {
		t.Fatalf("org_admin ExcludeGenerationStatus = %q, want empty", adminOpts.ExcludeGenerationStatus)
	}

	needsReviewArticle := &article.Article{ID: 1, GenerationStatus: article.GenerationStatusNeedsReview}
	succeededArticle := &article.Article{ID: 2, GenerationStatus: article.GenerationStatusSucceeded}

	if articleVisibleForRole(needsReviewArticle, string(jwt.RoleOrgUser)) {
		t.Fatalf("org_user should not see needs_review article")
	}
	if !articleVisibleForRole(succeededArticle, string(jwt.RoleOrgUser)) {
		t.Fatalf("org_user should see succeeded article")
	}
	if !articleVisibleForRole(needsReviewArticle, string(jwt.RoleOrgAdmin)) {
		t.Fatalf("org_admin should see needs_review article")
	}
}
