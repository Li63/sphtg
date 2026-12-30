package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/articleshare"
)

type fakeArticleShareService struct {
	article *article.Article
	share   *articleshare.Share
	err     error
}

func (f fakeArticleShareService) CreateBatch(int64, int64, []int64) ([]articleshare.Created, error) {
	return nil, f.err
}

func (f fakeArticleShareService) ListActive(int64, []int64) ([]articleshare.Created, error) {
	return nil, f.err
}

func (f fakeArticleShareService) Resolve(string) (*article.Article, *articleshare.Share, error) {
	return f.article, f.share, f.err
}

func TestArticleSharePreview(t *testing.T) {
	gin.SetMode(gin.TestMode)
	expiry := time.Now().Add(time.Hour)
	h := &ArticleShareHandler{Svc: fakeArticleShareService{
		article: &article.Article{Title: "<script>alert(1)</script>", ContentMD: "## 正文\n\n**内容**", CreatedAt: time.Now()},
		share:   &articleshare.Share{ExpiresAt: expiry},
	}}
	r := gin.New()
	r.GET("/article-share/:token", h.Preview)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/article-share/valid", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()
	if strings.Contains(body, "<script>alert(1)</script>") || !strings.Contains(body, "<strong>内容</strong>") {
		t.Fatalf("unsafe or unrendered body: %s", body)
	}
	if got := w.Header().Get("Cache-Control"); !strings.Contains(got, "no-store") {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := w.Header().Get("X-Robots-Tag"); !strings.Contains(got, "noindex") {
		t.Fatalf("X-Robots-Tag = %q", got)
	}
}

func TestArticleSharePreviewGone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &ArticleShareHandler{Svc: fakeArticleShareService{err: articleshare.ErrGone}}
	r := gin.New()
	r.GET("/article-share/:token", h.Preview)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/article-share/expired", nil))
	if w.Code != http.StatusGone || !strings.Contains(w.Body.String(), "分享链接已失效") {
		t.Fatalf("status/body = %d %q", w.Code, w.Body.String())
	}
}
