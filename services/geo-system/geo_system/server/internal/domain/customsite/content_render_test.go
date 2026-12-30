package customsite

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

const sampleMarkdown = `# 选型指南

### 产品对比

| 型号 | 价格 |
| --- | --- |
| A | **加粗** |

#### 图片示例

![alt](/uploads/example.png)
`

func TestRenderArticleHTML(t *testing.T) {
	art := &article.Article{Title: " 选型指南 ", Content: sampleMarkdown + `
##### 配件
###### 备注

- ~~旧款~~
- https://example.org

> <em>说明</em>
` + "\n```html\n## 示例\n<h1>代码</h1>\n### 不变\n```"}
	got := articleHTML(art)
	for _, part := range []string{
		"<h2>产品对比</h2>", "<h3>图片示例</h3>", "<h4>配件</h4>", "<h5>备注</h5>",
		"<table>", "<strong>加粗</strong>", `<img src="/uploads/example.png" alt="alt">`,
		"<ul>", "<del>旧款</del>", `<a href="https://example.org">`, "<blockquote>", "<em>说明</em>",
		"## 示例\n&lt;h1&gt;代码&lt;/h1&gt;\n### 不变",
	} {
		if !strings.Contains(got, part) {
			t.Errorf("missing %q in %s", part, got)
		}
	}
	if strings.Contains(got, "选型指南") || strings.Contains(got, "<h1>") {
		t.Fatalf("duplicate title in %s", got)
	}
}

func TestRenderArticleHTMLPreservesStructure(t *testing.T) {
	for _, input := range []string{"  <P class=\"intro\">**原文**</P>\n", "<div>内容</div>", "<h3>小节</h3>", "<table><tr><td>价格</td></tr></table>"} {
		if got := articleHTML(&article.Article{Content: input, ContentMD: "# 不使用"}); got != input {
			t.Errorf("got %q, want unchanged %q", got, input)
		}
	}
	for _, sample := range []struct{ source, want string }{
		{"# Title\r\n\r\n### 内容", "<h2>内容</h2>"},
		{"# Other\n### 内容", "<h1>Other</h1>\n<h3>内容</h3>"},
		{"## 部分\n### 内容", "<h2>部分</h2>\n<h3>内容</h3>"},
		{"#### 内容", "<h4>内容</h4>"},
		{"\n\t", ""},
	} {
		got := articleHTML(&article.Article{Title: "Title", ContentMD: sample.source})
		if strings.TrimSpace(got) != sample.want {
			t.Errorf("render %q = %q, want %q", sample.source, got, sample.want)
		}
	}
}

func TestBuildPlainSummary(t *testing.T) {
	art := &article.Article{Summary: "  **短答**：  __优先__ | [官网](https://example.org) `示例`\n# 说明 "}
	if got := buildPlainSummary(art, "<p>正文</p>"); got != "短答： 优先 官网 示例 说明" {
		t.Fatalf("summary = %q", got)
	}
	art.Summary = "  "
	if got := buildPlainSummary(art, `<style>p{}</style><h2>A &amp; B</h2><p>选<strong>型</strong>&nbsp;指南</p><script>bad()</script>`); got != "A & B 选型 指南" {
		t.Fatalf("fallback = %q", got)
	}
	long := strings.Repeat("图🙂", 75)
	if got := buildPlainSummary(art, "<p>"+long+"多余</p>"); got != long {
		t.Fatalf("truncated = %q", got)
	}
}

func TestResolveArticleKeywords(t *testing.T) {
	art := &article.Article{Title: "选型指南：设备、材料？参数｜价格—对比", Keywords: json.RawMessage(`[" GEO ","geo","", "设备"]`)}
	got := resolveArticleKeywords(art, "<h2>不应添加</h2>", []string{"设备", "词包"})
	if !slices.Equal(got, []string{"GEO", "设备", "词包"}) {
		t.Fatalf("article + group = %q", got)
	}
	art.Keywords = nil
	got = resolveArticleKeywords(art, "", nil)
	if !slices.Equal(got, []string{"选型指南", "设备", "材料", "参数", "价格", "对比"}) {
		t.Fatalf("title = %q", got)
	}
	art.Title = "总结：甲,设备"
	got = resolveArticleKeywords(art, `<h1>设备</h1><h2 id="spec">选<strong>型</strong></h2><h3>价格 &amp; 成本</h3><h4>忽略</h4>`, []string{"词包"})
	if !slices.Equal(got, []string{"词包", "设备", "选型", "价格 & 成本"}) {
		t.Fatalf("group + title + headings = %q", got)
	}
	long := strings.Repeat("词", 24)
	got = resolveArticleKeywords(art, "", []string{long + "甲", long + "乙", "设备", "材料", "价格", "规格", "型号", "超限"})
	if !slices.Equal(got, []string{long, "设备", "材料", "价格", "规格", "型号"}) {
		t.Fatalf("limits = %q", got)
	}
}

func TestArticleGroupKeywords(t *testing.T) {
	art := &article.Article{TenantID: 7, KeywordGroupID: 42}
	if got := (&Service{}).articleGroupKeywords(t.Context(), art); len(got) != 0 {
		t.Fatalf("without database: %q", got)
	}
	svc, mock := newMockService(t)
	mock.ExpectQuery("SELECT .* FROM `keyword_groups`").WithArgs(7, 42, 1).
		WillReturnRows(sqlmock.NewRows([]string{"name", "dimensions", "primary_keywords", "expand_mode", "manual_keywords", "ai_keywords"}).
			AddRow("词包", []byte(`{"core":["新产品"],"industry":["厂家"]}`), []byte(`["旧产品"]`), "manual", []byte(`["手动词"]`), []byte(`["过期缓存"]`)))
	if got := svc.articleGroupKeywords(t.Context(), art); !slices.Equal(got, []string{"词包", "新产品", "手动词", "厂家"}) {
		t.Fatalf("matrix keywords = %q", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

type postedArticle struct {
	ContentHTML    string           `json:"content_html"`
	ContentMD      string           `json:"content_md"`
	Summary        string           `json:"summary"`
	SEOTitle       string           `json:"seo_title"`
	SEODescription string           `json:"seo_description"`
	Keywords       []string         `json:"keywords"`
	Images         []whArticleImage `json:"images"`
}

func captureArticlePost(t *testing.T) <-chan postedArticle {
	t.Helper()
	posted := make(chan postedArticle, 1)
	original := customSiteHTTPOptions
	t.Cleanup(func() { customSiteHTTPOptions = original })
	customSiteHTTPOptions.AllowedHosts = []string{"127.0.0.1"}
	customSiteHTTPOptions.DialContext = func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			req, err := http.ReadRequest(bufio.NewReader(server))
			if err != nil {
				t.Error(err)
				return
			}
			defer req.Body.Close()
			var envelope struct {
				Type    string         `json:"type"`
				Article *postedArticle `json:"article"`
			}
			if err := json.NewDecoder(req.Body).Decode(&envelope); err != nil || req.Method != http.MethodPost || envelope.Type != "article.publish" || envelope.Article == nil {
				t.Errorf("unexpected request: %+v, err=%v", envelope, err)
				return
			}
			posted <- *envelope.Article
			_, _ = io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		}()
		return client, nil
	}
	return posted
}

func TestPublishWebhookRenderedArticle(t *testing.T) {
	svc, mock := newMockService(t)
	svc.siteBase = "https://example.org"
	svc.uploadsDir = t.TempDir()
	image := []byte("image bytes")
	if err := os.WriteFile(filepath.Join(svc.uploadsDir, "example.png"), image, 0600); err != nil {
		t.Fatal(err)
	}
	secret, err := svc.cipher.EncryptWithAAD([]byte("secret"), []byte(cipherAAD))
	if err != nil {
		t.Fatal(err)
	}
	posted := captureArticlePost(t)
	site := &SiteConfig{SiteType: TypeWebhook, WHURL: "http://127.0.0.1/hook", WHSecretCipher: secret, WHTimeoutSec: 5, WHFormat: "html", ImageMode: "upload"}
	art := &article.Article{ID: 101, TenantID: 7, KeywordGroupID: 42, Title: " 选型指南 ", ContentMD: sampleMarkdown}
	mock.ExpectQuery("SELECT .* FROM `keyword_groups` WHERE tenant_id = .*deleted_at.*IS NULL").WithArgs(7, 42, 1).
		WillReturnRows(sqlmock.NewRows([]string{"name", "primary_keywords", "sub_keywords"}).AddRow("产品词包", []byte(`["设备"]`), []byte(`["厂家"]`)))
	if _, err := svc.publishWebhook(t.Context(), site, art, articleHTML(art), 1, false); err != nil {
		t.Fatal(err)
	}
	got := <-posted
	if got.ContentMD != "" || !strings.Contains(got.ContentHTML, "<h2>产品对比</h2>") || !strings.Contains(got.ContentHTML, "<table>") {
		t.Fatalf("HTML payload = %+v", got)
	}
	if got.SEOTitle != "选型指南" || got.Summary != "产品对比 型号 价格 A 加粗 图片示例" || got.SEODescription != got.Summary || !slices.Equal(got.Keywords, []string{"产品词包", "设备", "厂家"}) {
		t.Fatalf("SEO payload = %+v", got)
	}
	if len(got.Images) != 1 || got.Images[0].Mode != "base64" || got.Images[0].Data != base64.StdEncoding.EncodeToString(image) || !strings.Contains(got.ContentHTML, `src="`+got.Images[0].PlaceholderURL+`"`) {
		t.Fatalf("image payload = %+v", got)
	}
	site.WHFormat = "markdown"
	mock.ExpectQuery("SELECT .* FROM `keyword_groups`").WillReturnError(errors.New("lookup unavailable"))
	if _, err := svc.publishWebhook(t.Context(), site, art, articleHTML(art), 2, false); err != nil {
		t.Fatal(err)
	}
	got = <-posted
	if got.ContentMD != sampleMarkdown || got.ContentHTML != "" || !slices.Equal(got.Keywords, []string{"选型指南", "产品对比", "图片示例"}) {
		t.Fatalf("Markdown payload = %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestExecuteRecordInlineImages(t *testing.T) {
	svc, mock := newMockService(t)
	secret, err := svc.cipher.EncryptWithAAD([]byte("secret"), []byte(cipherAAD))
	if err != nil {
		t.Fatal(err)
	}
	posted := captureArticlePost(t)
	record := &publish.Record{ID: 1, TenantID: 7, AccountID: 11, ArticleID: 101}
	for _, format := range []string{"html", "markdown"} {
		for _, expired := range []bool{false, true} {
			record.CreatedAt = time.Now()
			if expired {
				record.CreatedAt = record.CreatedAt.Add(-imagesWaitCap)
			}
			mock.ExpectQuery("SELECT .* FROM `organizations`").WillReturnRows(sqlmock.NewRows([]string{"id", "cert_status"}).AddRow(7, tenant.CertStatusVerified))
			mock.ExpectQuery("SELECT .* FROM `custom_site_configs`").WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "site_type", "enabled", "wh_url", "wh_secret_cipher", "wh_timeout_sec", "wh_format"}).AddRow(11, 7, TypeWebhook, 1, "http://127.0.0.1/hook", secret, 5, format))
			mock.ExpectQuery("SELECT .* FROM `articles`").WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "title", "content_md"}).AddRow(101, 7, "标题", "### 正文\n\n![图](inline://1)"))
			_, err := svc.executeRecord(t.Context(), record)
			if !expired {
				if !errors.Is(err, errImagesNotReady) {
					t.Fatalf("%s: expected image wait, got %v", format, err)
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			got := <-posted
			if strings.Contains(got.ContentHTML+got.ContentMD, "inline://") || got.Summary != "正文" {
				t.Fatalf("%s: unexpected payload %+v", format, got)
			}
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
