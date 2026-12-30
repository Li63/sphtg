package handlers

import (
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/articleshare"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

type ArticleShareHandler struct {
	Svc interface {
		CreateBatch(tenantID, userID int64, ids []int64) ([]articleshare.Created, error)
		ListActive(tenantID int64, ids []int64) ([]articleshare.Created, error)
		Resolve(token string) (*article.Article, *articleshare.Share, error)
	}
}

func (h *ArticleShareHandler) List(c *gin.Context) {
	cl := middleware.MustClaims(c)
	raw := strings.Split(c.Query("article_ids"), ",")
	ids := make([]int64, 0, len(raw))
	for _, value := range raw {
		id, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "article_ids 格式错误"})
			return
		}
		ids = append(ids, id)
	}
	items, err := h.Svc.ListActive(cl.TenantID, ids)
	if err != nil {
		if errors.Is(err, articleshare.ErrInvalidIDs) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "单次最多查询 200 篇不重复的文章"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询分享链接失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *ArticleShareHandler) Create(c *gin.Context) {
	cl := middleware.MustClaims(c)
	var req struct {
		ArticleIDs []int64 `json:"article_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "article_ids 格式错误"})
		return
	}
	items, err := h.Svc.CreateBatch(cl.TenantID, cl.UserID, req.ArticleIDs)
	if err != nil {
		switch {
		case errors.Is(err, articleshare.ErrInvalidIDs):
			c.JSON(http.StatusBadRequest, gin.H{"error": "请选择 1 至 200 篇不重复的文章"})
		case errors.Is(err, articleshare.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "部分文章不存在或无权访问"})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "创建分享链接失败"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

var articleSharePage = template.Must(template.New("article-share").Parse(`<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <meta name="robots" content="noindex,nofollow,noarchive">
  <title>{{.Title}}</title>
  <style>
    :root{color-scheme:light;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;color:#172033;background:#f5f7fb}
    *{box-sizing:border-box}body{margin:0}.wrap{max-width:900px;margin:40px auto;padding:0 20px}.paper{background:#fff;border:1px solid #e7eaf0;border-radius:14px;padding:42px 52px;box-shadow:0 10px 35px rgba(20,34,66,.06)}
    h1{font-size:32px;line-height:1.35;margin:0 0 12px}.meta{font-size:13px;color:#7a8498;margin-bottom:28px}.summary{font-size:16px;color:#566176;background:#f7f9fc;border-left:3px solid #4f6ef7;padding:13px 16px;margin:0 0 28px;line-height:1.75}
    .cover{display:block;width:100%;max-height:480px;object-fit:cover;border-radius:10px;margin:0 0 30px}.content{font-size:16px;line-height:1.9;word-break:break-word}.content h1,.content h2,.content h3{margin-top:1.7em;line-height:1.45}.content img{max-width:100%;height:auto;border-radius:8px}.content pre{overflow:auto;background:#f4f6fa;padding:16px;border-radius:8px}.content blockquote{margin-left:0;border-left:3px solid #ccd3e0;padding-left:16px;color:#677287}.content a{color:#315ddc}.expired{text-align:center;padding:70px 30px}.expired h1{font-size:26px}
    @media(max-width:640px){.wrap{margin:16px auto;padding:0 10px}.paper{padding:26px 20px;border-radius:10px}h1{font-size:25px}}
  </style>
</head>
<body><main class="wrap"><article class="paper">
  <h1>{{.Title}}</h1>
  <div class="meta">{{.ArticleTime}} · 分享有效期至 {{.ExpiresAt}}</div>
  {{if .Summary}}<p class="summary">{{.Summary}}</p>{{end}}
  {{if .CoverURL}}<img class="cover" src="{{.CoverURL}}" alt="文章封面" referrerpolicy="no-referrer">{{end}}
  <div class="content">{{.ContentHTML}}</div>
</article></main></body></html>`))

var articleShareGonePage = []byte(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex,nofollow,noarchive"><title>分享链接已失效</title><style>body{margin:0;background:#f5f7fb;color:#172033;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif}.box{max-width:560px;margin:15vh auto;padding:60px 24px;text-align:center;background:#fff;border:1px solid #e7eaf0;border-radius:14px}.box h1{font-size:26px}.box p{color:#758096}</style></head><body><main class="box"><h1>分享链接已失效</h1><p>链接可能已过期，或文章已重新生成分享链接。</p></main></body></html>`)

func setShareHeaders(c *gin.Context) {
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	c.Header("Pragma", "no-cache")
	c.Header("X-Robots-Tag", "noindex, nofollow, noarchive")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; img-src 'self' https: http: data:; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'self'")
}

func (h *ArticleShareHandler) Preview(c *gin.Context) {
	setShareHeaders(c)
	art, share, err := h.Svc.Resolve(c.Param("token"))
	if err != nil {
		if errors.Is(err, articleshare.ErrGone) {
			c.Data(http.StatusGone, "text/html; charset=utf-8", articleShareGonePage)
			return
		}
		c.Data(http.StatusInternalServerError, "text/plain; charset=utf-8", []byte("暂时无法打开分享页面"))
		return
	}
	md := art.ContentMD
	if strings.TrimSpace(md) == "" {
		md = art.Content
	}
	articleTime := art.CreatedAt
	if art.GeneratedAt != nil {
		articleTime = *art.GeneratedAt
	}
	data := struct {
		Title       string
		Summary     string
		CoverURL    string
		ContentHTML template.HTML
		ArticleTime string
		ExpiresAt   string
	}{
		Title: art.Title, Summary: art.Summary, CoverURL: art.CoverURL,
		ContentHTML: template.HTML(browserkit.RenderMarkdownToHTML(md)),
		ArticleTime: articleTime.Local().Format("2006-01-02 15:04"),
		ExpiresAt:   share.ExpiresAt.Local().Format("2006-01-02 15:04"),
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Status(http.StatusOK)
	_ = articleSharePage.Execute(c.Writer, data)
}
