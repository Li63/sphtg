// content.go 发布内容装配:正文来源、图片两种模式(link=绝对化我方外链 / upload=取本地字节)。
//
// 图片字节获取复用 browserkit(与 selfmedia localizeArticleImages 同套路):
// 命中本机 /uploads 的 ResolveLocalPath 反解磁盘路径零拷贝,外链图下载到一次性 tmp。
// 行内样式注入(inlinestyle)刻意不用:发到客户自己的站应交给对方主题渲染,注入反而破坏排版。
package customsite

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"golang.org/x/net/html"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

var articleMarkdown = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithRendererOptions(gmhtml.WithUnsafe()),
)

var articleBlockTag = regexp.MustCompile(`(?i)</?(?:p|h[1-6]|div|table|ul|ol|li|blockquote|pre|section|article|figure)(?:\s|/?>)`)

func articleHTML(art *article.Article) string {
	return renderArticleHTML(art)
}

func renderArticleHTML(art *article.Article) string {
	body := art.Content
	if strings.TrimSpace(body) == "" {
		body = art.ContentMD
	}
	source := []byte(body)
	doc := articleMarkdown.Parser().Parse(text.NewReader(source))
	if first, ok := doc.FirstChild().(*ast.Heading); ok && first.Level == 1 &&
		strings.HasPrefix(strings.TrimSpace(body), "#") && first.Lines().Len() > 0 &&
		string(first.Lines().Value(source)) == strings.TrimSpace(art.Title) {
		doc.RemoveChild(doc, first)
	}

	var headings []*ast.Heading
	minLevel := 7
	richText := false
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch block := node.(type) {
		case *ast.Heading:
			minLevel = min(minLevel, block.Level)
			headings = append(headings, block)
		case *ast.HTMLBlock:
			richText = articleBlockTag.Match(block.Lines().Value(source))
		case *ast.RawHTML:
			richText = articleBlockTag.Match(block.Segments.Value(source))
		}
		if richText {
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	if richText {
		return body
	}
	if minLevel == 3 {
		for _, heading := range headings {
			heading.Level--
		}
	}
	var rendered bytes.Buffer
	if err := articleMarkdown.Renderer().Render(&rendered, source, doc); err != nil {
		return ""
	}
	return rendered.String()
}

func articleText(source string) (string, []string) {
	tokens := html.NewTokenizer(strings.NewReader(source))
	var body strings.Builder
	var headings []string
	headingStart := -1
	ignored := false
	for {
		kind := tokens.Next()
		switch kind {
		case html.ErrorToken:
			return strings.Join(strings.Fields(body.String()), " "), headings
		case html.TextToken:
			if !ignored {
				body.Write(tokens.Text())
			}
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			name, _ := tokens.TagName()
			switch string(name) {
			case "script", "style":
				ignored = kind == html.StartTagToken
			case "h1", "h2", "h3":
				if kind == html.StartTagToken {
					headingStart = body.Len()
				} else if headingStart >= 0 {
					headings = append(headings, strings.TrimSpace(body.String()[headingStart:]))
					headingStart = -1
				}
				body.WriteByte(' ')
			case "p", "div", "br", "li", "td", "th", "h4", "h5", "h6", "blockquote", "pre", "section", "article", "figure":
				body.WriteByte(' ')
			}
		}
	}
}

var markdownMarks = strings.NewReplacer("**", "", "__", "", "#", "", "|", " ", "`", "", "[", "", "]", "", "(", "", ")", "")

func buildPlainSummary(art *article.Article, renderedHTML string) string {
	if summary := strings.TrimSpace(art.Summary); summary != "" {
		var rendered bytes.Buffer
		if err := articleMarkdown.Convert([]byte(summary), &rendered); err == nil {
			plain, _ := articleText(rendered.String())
			if clean := strings.Join(strings.Fields(markdownMarks.Replace(plain)), " "); clean != "" {
				return clean
			}
		}
	}
	plain, _ := articleText(renderedHTML)
	return truncate(plain, 150)
}

func resolveArticleKeywords(art *article.Article, renderedHTML string, groupKeywords []string) []string {
	const limit = 6
	var keywords []string
	seen := make(map[string]bool)
	add := func(word string) {
		word = strings.TrimSpace(truncate(strings.Join(strings.Fields(word), " "), 24))
		key := strings.ToLower(word)
		if word != "" && !seen[key] && len(keywords) < limit {
			seen[key] = true
			keywords = append(keywords, word)
		}
	}
	for _, word := range append(keywordsOf(art), groupKeywords...) {
		add(word)
		if len(keywords) == limit {
			return keywords
		}
	}
	if len(keywords) >= 3 {
		return keywords
	}
	_, headings := articleText(renderedHTML)
	for _, title := range append([]string{art.Title}, headings...) {
		for _, phrase := range strings.FieldsFunc(title, func(char rune) bool {
			return strings.ContainsRune("：:,，?？|｜、—–-", char)
		}) {
			phrase = strings.Trim(markdownMarks.Replace(phrase), " \t\r\n。！!；;《》【】“”")
			if utf8.RuneCountInString(phrase) < 2 {
				continue
			}
			switch strings.ToLower(phrase) {
			case "前言", "引言", "概述", "目录", "短答", "总结", "结语", "结论", "常见问题", "faq", "如何", "什么是", "为什么":
				continue
			}
			add(phrase)
			if len(keywords) == limit {
				return keywords
			}
		}
	}
	return keywords
}

// uploadsURLPrefix 文章里本机图床引用的 URL 路径前缀(与 /uploads 静态路由一致)。
const uploadsURLPrefix = "/uploads"

// absolutizeRefs 把正文/封面里的本机相对图 /uploads/... 前缀为对外可达绝对地址
// (link 模式必须:客户站点/访客拉不到我方相对路径)。html 与 markdown 引用两种写法都处理。
func (s *Service) absolutizeRefs(text string) string {
	if s.siteBase == "" || text == "" {
		return text
	}
	text = strings.ReplaceAll(text, `src="/uploads/`, `src="`+s.siteBase+`/uploads/`)
	text = strings.ReplaceAll(text, `src='/uploads/`, `src='`+s.siteBase+`/uploads/`)
	text = strings.ReplaceAll(text, `](/uploads/`, `](`+s.siteBase+`/uploads/`)
	return text
}

// absolutizeOne 单个 URL 绝对化(封面用)。
func (s *Service) absolutizeOne(u string) string {
	if s.siteBase != "" && strings.HasPrefix(u, uploadsURLPrefix+"/") {
		return s.siteBase + u
	}
	return u
}

// localImages upload 模式的图片本地化结果。
type localImages struct {
	CoverPath string            // 封面本地路径(空=无)
	Inline    map[string]string // 正文原始 URL → 本地路径
	Order     []string          // 正文图出现顺序(封面回退取首图,确定性)
	cleanup   func()
}

// collectLocalImages 把正文插图 + 封面落成本地文件(upload 模式:WP 传媒体库 / webhook base64 内联)。
// 返回的 cleanup 必须在发布结束后调用(删 tmp)。
func (s *Service) collectLocalImages(ctx context.Context, recID int64, content, coverURL string) (*localImages, error) {
	tmpDir := filepath.Join(os.TempDir(), "customsite-pub-"+strconv.FormatInt(recID, 10)+"-"+strconv.FormatInt(time.Now().UnixNano(), 10))
	res := &localImages{Inline: map[string]string{}}
	var downloaded []browserkit.LocalImage
	res.cleanup = func() {
		browserkit.CleanupImages(tmpDir, downloaded)
		_ = os.RemoveAll(tmpDir)
	}

	// 正文插图:须用 ExtractImageRefs(含 /uploads 相对路径;生产 AI 配图回填的就是相对路径,
	// 只认 http(s) 会整批丢图 —— selfmedia 已踩过此坑)。
	urls := browserkit.ExtractImageRefs(content)
	res.Order = urls
	var toDownload []string
	for _, u := range urls {
		if _, seen := res.Inline[u]; seen {
			continue
		}
		if p, ok := browserkit.ResolveLocalPath(u, s.uploadsDir, uploadsURLPrefix); ok {
			if _, err := os.Stat(p); err == nil {
				res.Inline[u] = p
				continue
			}
		}
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			toDownload = append(toDownload, u)
		}
	}
	if len(toDownload) > 0 {
		imgs, _, _ := browserkit.DownloadImagesV2(ctx, tmpDir, toDownload)
		downloaded = append(downloaded, imgs...)
		for _, img := range imgs {
			res.Inline[img.OriginalURL] = img.LocalPath
		}
	}

	// 封面:反解本机文件优先,外链下载兜底。
	if coverURL != "" {
		if p, ok := browserkit.ResolveLocalPath(coverURL, s.uploadsDir, uploadsURLPrefix); ok {
			if _, err := os.Stat(p); err == nil {
				res.CoverPath = p
			}
		}
		if res.CoverPath == "" && (strings.HasPrefix(coverURL, "http://") || strings.HasPrefix(coverURL, "https://")) {
			imgs, _, _ := browserkit.DownloadImagesV2(ctx, tmpDir, []string{coverURL})
			downloaded = append(downloaded, imgs...)
			if len(imgs) > 0 {
				res.CoverPath = imgs[0].LocalPath
			}
		}
	}
	// 封面缺失 → 按正文出现顺序回退首张已落地图(确定性,杜绝 map 随机序挑图)。
	if res.CoverPath == "" {
		for _, u := range urls {
			if p := res.Inline[u]; p != "" {
				res.CoverPath = p
				break
			}
		}
	}
	return res, nil
}

// 剥「未替换的插图占位符」:html <img src="inline://N"> 与 markdown ![..](inline://N) 两种写法。
// 只在配图等待超时的兜底路径使用 —— 发出少图的干净文章,绝不把 inline:// 垃圾文本发到客户站。
var (
	inlineImgHTMLRe = regexp.MustCompile(`<img[^>]*src=["']` + article.InlinePlaceholderPrefix + `[^"']*["'][^>]*>`)
	inlineImgMDRe   = regexp.MustCompile(`!\[[^\]]*\]\(` + article.InlinePlaceholderPrefix + `[^)]*\)`)
)

func stripInlinePlaceholders(s string) string {
	s = inlineImgHTMLRe.ReplaceAllString(s, "")
	return inlineImgMDRe.ReplaceAllString(s, "")
}

// mimeByExt 按扩展名猜 MIME(WP 媒体库上传/webhook base64 标注用;未知回退 jpeg)。
func mimeByExt(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return "image/jpeg"
	}
}
