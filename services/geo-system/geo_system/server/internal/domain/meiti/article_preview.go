// article_preview.go 默认 ArticleURLProvider 实现:
//
// 把文章渲染成一个静态 HTML 文件落盘到 storage/uploads/articles-preview/<tenant>-<id>.html,
// 通过 r.Static("/uploads") 暴露成 publicBaseURL + 路径,供外部代理抓取。
//
// 图片处理要点(对接外部代理时最容易踩的坑):
//  1. 封面图(article.cover_url)在正文上方显式插入 <img>,对方编辑能看到配图;
//  2. markdown 里 ![alt](url) 用 goldmark 完整渲染,不再被字面 escape;
//  3. 所有相对路径(/uploads/... 或 / 开头)都补全成 publicBase 拼出的绝对 URL,
//     避免对方在自家域 fetch /uploads/... 时 404;
//  4. 已经是 HTML 的 content 也走一次 absolutize 修正 img/a 的 src/href。
//
// 设计取舍:
//   - 不依赖企业 AI 官网,任何文章都能投放
//   - 文件名带 tenant_id + article_id,避免不同租户碰撞
//   - 写入失败不删旧文件,旧 URL 仍可用(外部代理已抓走的稿件不能突然失效)
package meiti

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	stdhtml "html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	gmhtml "github.com/yuin/goldmark/renderer/html"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/articlecover"
	"github.com/yuanxujie/geo-system/internal/render/inlinestyle"
)

// md 全局 markdown 渲染器:GFM + 不打开 unsafe(LLM 输出可能含 <script>,要 sanitize)。
//
// 不开 WithUnsafe:goldmark 默认会把内联 <html> 当字面 escape 掉,我们不需要也不想要
// 让 LLM 注入任意 HTML 给外部审核。
var md = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	goldmark.WithRendererOptions(
		gmhtml.WithHardWraps(), // 单换行 → <br>,贴合 LLM 输出习惯
	),
)

// imgPattern 用于把已渲染 HTML 里的 <img src="..."> 抓出来重写。
//   - 允许双引号或单引号
//   - 允许 src 之前出现其它属性
var imgPattern = regexp.MustCompile(`(?i)<img\b[^>]*?\bsrc=("([^"]*)"|'([^']*)')`)

// hrefPattern 同理处理 <a href="...">。
var hrefPattern = regexp.MustCompile(`(?i)<a\b[^>]*?\bhref=("([^"]*)"|'([^']*)')`)

// mdImagePattern 匹配 markdown 图片语法 ![alt](url "title?")。
//   - alt 可以为空
//   - title 可选(我们当前不抓 title,简单点只抓 url)
//   - 不处理引用式图片 ![alt][ref];生产里 LLM 几乎不会输出引用式
var mdImagePattern = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)

// LocalArticlePreview 把文章渲染到 uploads/articles-preview 目录。
type LocalArticlePreview struct {
	articles   *article.Service
	uploadsDir string
	publicBase string // 例如 https://geo.example.com/uploads
	log        *zap.Logger
}

// NewLocalArticlePreview 构造。
//
// uploadsDir 是 storage/uploads 绝对路径;publicBase 是该目录的公网 URL 前缀(含 /uploads)。
// log 可为 nil。
func NewLocalArticlePreview(articles *article.Service, uploadsDir, publicBase string, log *zap.Logger) *LocalArticlePreview {
	if log == nil {
		log = zap.NewNop()
	}
	return &LocalArticlePreview{
		articles:   articles,
		uploadsDir: uploadsDir,
		publicBase: strings.TrimRight(publicBase, "/"),
		log:        log,
	}
}

// localizeBodyTimeout 单篇文章正文里所有外链图本地化的总超时。
//
// LLM 实际很少在正文里插图,常见 0~3 张;给 60s 余量足够,
// 单张下载本身由 articlecover.LocalizeRemoteImage 内部的 90s 超时再兜底一层。
const localizeBodyTimeout = 60 * time.Second

// localizeBodyImages 把 article.content_md / content 里的"外链 img"
// 下载到本地并把 URL 替换成 /uploads/... 形式,然后写回数据库。
//
// 行为约定:
//   - 失败时只 warn,不中断主流程(预览页仍能渲染,只是仍然外链)
//   - 已是 /uploads/... 或 publicBase 自家 host 的 img 跳过
//   - 替换后调用 article.UpdateContent 持久化,避免下次再投放/再审核又下载一次
//
// 入口:PreviewURL 在审核通过时调用,只对真正要外发的文章付出"下载一次"的代价。
func (p *LocalArticlePreview) localizeBodyImages(ctx context.Context, art *article.Article) {
	if art == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, localizeBodyTimeout)
	defer cancel()

	// 已知"自家域"判定:与 publicBase 同 host 的 URL 不需要再下载
	selfHost := ""
	if u, err := url.Parse(p.publicBase); err == nil {
		selfHost = strings.ToLower(u.Host)
	}

	cache := map[string]string{} // remoteURL → /uploads/...,避免同篇文章里重复图被多次下载

	localize := func(remote string) string {
		if v, ok := cache[remote]; ok {
			return v
		}
		// articlecover 的 publicBase 期望路径前缀(返回值会成为 "/uploads/<...>"),
		// 我们这里复用统一前缀 "/uploads",拼绝对域名由后续 absolutizeURLs 处理
		loc, err := articlecover.LocalizeRemoteImage(ctx, p.uploadsDir, "/uploads", art.TenantID, remote)
		if err != nil {
			p.log.Warn("media-square: localize body image failed",
				zap.Int64("article_id", art.ID),
				zap.String("remote", remote),
				zap.Error(err))
			return ""
		}
		cache[remote] = loc.PublicURL
		return loc.PublicURL
	}

	contentMD := art.ContentMD
	content := art.Content
	changed := false

	// 1) markdown 图片 ![alt](url)
	if strings.TrimSpace(contentMD) != "" {
		newMD := mdImagePattern.ReplaceAllStringFunc(contentMD, func(match string) string {
			m := mdImagePattern.FindStringSubmatch(match)
			if len(m) < 3 {
				return match
			}
			origURL := m[2]
			if !shouldLocalize(origURL, selfHost) {
				return match
			}
			localURL := localize(origURL)
			if localURL == "" {
				return match
			}
			changed = true
			return fmt.Sprintf("![%s](%s)", m[1], localURL)
		})
		contentMD = newMD
	}

	// 2) 已渲染 HTML 正文里的 <img src="...">
	if isHTML(content) && strings.TrimSpace(content) != "" {
		newHTML := imgPattern.ReplaceAllStringFunc(content, func(match string) string {
			g := imgPattern.FindStringSubmatch(match)
			raw := g[2]
			if raw == "" {
				raw = g[3]
			}
			if !shouldLocalize(raw, selfHost) {
				return match
			}
			localURL := localize(raw)
			if localURL == "" {
				return match
			}
			changed = true
			return strings.Replace(match, g[1], `"`+localURL+`"`, 1)
		})
		content = newHTML
	}

	if !changed {
		return
	}
	if err := p.articles.UpdateContent(art.TenantID, art.ID, art.Title, contentMD, content, art.Summary, nil); err != nil {
		p.log.Warn("media-square: persist localized content failed",
			zap.Int64("article_id", art.ID), zap.Error(err))
		return
	}
	// 让调用方拿到最新内容用于本次渲染
	art.ContentMD = contentMD
	art.Content = content
	p.log.Info("media-square: body images localized",
		zap.Int64("article_id", art.ID),
		zap.Int("count", len(cache)))
}

// shouldLocalize 判定一个 URL 是否需要本地化。
//
// 规则:
//   - 必须是 http(s):// 开头(相对路径、data: 等都不动)
//   - host 与 selfHost 一致 → 视为自家资源,跳过
func shouldLocalize(u, selfHost string) bool {
	lower := strings.ToLower(u)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return false
	}
	if selfHost == "" {
		return true
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return false
	}
	return !strings.EqualFold(parsed.Host, selfHost)
}

// PreviewURL 实现 ArticleURLProvider 接口。
//
// 渲染文件:articles-preview/<tenantID>-<articleID>.html
//
// 同时校验 publicBase 必须是公网可达的 http/https URL,且 host 不能是
// localhost / 127.x / ::1 —— 外部代理无法抓本机回环,提前在审核动作时拦截,
// 避免下单成功后稿件 content 404 失败浪费一次接口配额。
func (p *LocalArticlePreview) PreviewURL(tenantID, articleID int64) (string, error) {
	if p.uploadsDir == "" || p.publicBase == "" {
		return "", errors.New("article preview: uploads_dir / public_base 未配置;请在 server config.yaml 里配置 site.url 为公网可达的 https 地址")
	}
	if err := assertPublicReachable(p.publicBase); err != nil {
		return "", err
	}
	art, err := p.articles.Get(tenantID, articleID)
	if err != nil {
		return "", err
	}
	// 把正文里的外链图片提前下载到本地,并写回 article。
	// 失败仅 warn,预览页仍会渲染外链图,只是有 24~72h 失效风险。
	p.localizeBodyImages(context.Background(), art)
	dir := filepath.Join(p.uploadsDir, "articles-preview")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	filename := fmt.Sprintf("%d-%d.html", tenantID, articleID)
	full := filepath.Join(dir, filename)
	// 站点公网 URL 前缀:publicBase 是 ".../uploads",去掉末尾 /uploads 得到站点根
	siteRoot := strings.TrimSuffix(p.publicBase, "/uploads")
	body := renderArticleHTML(art, siteRoot)
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/articles-preview/%s", p.publicBase, filename), nil
}

// RenderForOrder 为发稿准备"正文 HTML + 来源预览 URL"。
//
// 与 PreviewURL 共享同一套"图片本地化 + 落盘预览页"逻辑(确保正文里的图片被下载到
// 本站公网可达地址,媒体编辑能看到配图);额外返回正文 HTML(含封面/摘要/正文,
// 图片已绝对化),供上游 receive 的 prop["neirong"] 使用,真正"根据我们的文章适配"。
func (p *LocalArticlePreview) RenderForOrder(tenantID, articleID int64) (contentHTML, sourceURL string, err error) {
	// PreviewURL 内部已做:校验公网可达 → localize 图片 → 落盘预览页。
	sourceURL, err = p.PreviewURL(tenantID, articleID)
	if err != nil {
		return "", "", err
	}
	// 取本地化后的最新文章内容渲染正文片段。
	art, err := p.articles.Get(tenantID, articleID)
	if err != nil {
		return "", sourceURL, err
	}
	siteRoot := strings.TrimSuffix(p.publicBase, "/uploads")
	return renderArticleBody(art, siteRoot), sourceURL, nil
}

// tagPattern 粗略剥 HTML 标签,仅用于审核预览的字数统计(非安全用途)。
var tagPattern = regexp.MustCompile(`(?s)<[^>]+>`)

// RenderBodyReadonly 渲染文章正文片段(只读),供超管「投放审核」预览。
//
// 与 RenderForOrder 的关键区别:**绝不产生任何副作用**——
//   - 不下载外链图、不写回 article(命门:绝不写回存储,见 inlinestyle 笔记)
//   - 不落盘预览页、不要求公网可达(assertPublicReachable)
//
// 纯只读地把「将要外发的正文」渲染成 HTML 给审核员看,以及粗略字数。
// 跨租户:用 AdminGet 取文,仅供 super_admin 审核路由调用(角色已在 admin 路由组收口)。
func (p *LocalArticlePreview) RenderBodyReadonly(articleID int64) (title, contentHTML string, wordCount int, err error) {
	art, err := p.articles.AdminGet(articleID)
	if err != nil {
		return "", "", 0, err
	}
	siteRoot := strings.TrimSuffix(p.publicBase, "/uploads")
	body := renderArticleBody(art, siteRoot)
	// 字数:从渲染后的正文剥标签取纯文本长度(粗略,供审核员判断内容充分度)。
	plain := tagPattern.ReplaceAllString(body, "")
	plain = strings.Join(strings.Fields(plain), "")
	return art.Title, body, runeCount(plain), nil
}

// renderArticleBody 渲染"正文片段"(封面图 + 摘要 + 正文),不含 <html> 外壳。
//
// 与 renderArticleHTML 共用绝对化逻辑;用于直接作为 receive 的稿件内容下发。
func renderArticleBody(art *article.Article, siteRoot string) string {
	siteRoot = strings.TrimRight(siteRoot, "/")
	rawBody, bodyIsHTML, _ := selectArticleBody(art)
	// fullBody 保留剥标题前的原文:存量"截断回声"摘要以「标题+正文前 200 字」开头,
	// 回声判定必须对着含标题的原文做,否则剥了标题反而判不出回声。
	fullBody := rawBody
	// 标题已由 receive 的 prop["biaoti"] 单独下发、上游页面顶部已展示;
	// 正文开头再带一级标题会让标题显示两遍(2026-06-10 用户实拍)。
	rawBody = stripLeadingTitleHeading(rawBody, art.Title, bodyIsHTML)
	var rendered string
	if bodyIsHTML {
		rendered = rawBody
	} else {
		rendered = renderMarkdown(rawBody)
	}
	rendered = absolutizeURLs(rendered, siteRoot)
	cover := absolutizeURL(strings.TrimSpace(art.CoverURL), siteRoot)

	var b strings.Builder
	if cover != "" {
		// 封面 <p><img></p> 不手写样式:交给下面的 inlinestyle.Apply 统一按
		// 「纯图片段落」装点(块级居中 + max-width:100%),与正文插图观感一致。
		fmt.Fprintf(&b, "<p><img src=\"%s\" alt=\"%s\" /></p>\n",
			htmlEscape(cover), htmlEscape(art.Title))
	}
	if s := strings.TrimSpace(art.Summary); s != "" && !summaryEchoesBody(s, fullBody) {
		// 摘要走专属导语条样式;带了 style 后 Apply 会跳过,不再套正文段的首行缩进。
		fmt.Fprintf(&b, "<p style=\"%s\"><strong>摘要：</strong>%s</p>\n",
			inlinestyle.SummaryStyle(), htmlEscape(s))
	}
	b.WriteString(rendered)
	// 行内样式注入必须在出口侧、absolutize 之后做:供应商把 neirong 原样渲染在
	// 自家媒体页上,只有 style="..." 能带过去;绝不能把装点后的 HTML 写回
	// article 存储(UpdateContent),否则会污染其它出口(官网 SSR 会把它转义成字面)。
	return inlinestyle.Apply(b.String())
}

// assertPublicReachable 拒绝明显的本机回环 URL,降低运维误配置导致下单失败的概率。
func assertPublicReachable(base string) error {
	u, err := url.Parse(base)
	if err != nil {
		return fmt.Errorf("article preview: public_base 无效: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("article preview: public_base scheme 必须为 http/https,当前 %q", u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.HasPrefix(host, "127.") {
		return fmt.Errorf("article preview: public_base host=%q 是本机回环,外部代理无法抓取,请把 server config.yaml 的 site.url 改为公网域名", host)
	}
	return nil
}

// renderArticleHTML 把 article 渲染成完整 HTML。
//
// siteRoot 是站点的公网 URL 根(不含 /uploads),用于把相对路径资源补成绝对地址。
func renderArticleHTML(art *article.Article, siteRoot string) string {
	siteRoot = strings.TrimRight(siteRoot, "/")
	rawBody, bodyIsHTML, _ := selectArticleBody(art)
	// 回声判定要用剥标题前的原文(与 renderArticleBody 同理)。
	fullBody := rawBody
	// 预览页壳下方自渲染 <h1>{title}</h1>,正文开头与标题同义的一级标题剥掉,避免标题显示两遍。
	rawBody = stripLeadingTitleHeading(rawBody, art.Title, bodyIsHTML)

	var rendered string
	if bodyIsHTML {
		rendered = rawBody
	} else {
		rendered = renderMarkdown(rawBody)
	}
	// 关键:把所有相对路径资源补成绝对 URL
	rendered = absolutizeURLs(rendered, siteRoot)
	// 正文片段注入行内样式,让预览页排版与实发稿件(renderArticleBody)所见即所发;
	// 只装点 <article> 内的正文,页面壳(<h1>/封面/摘要)由下方模板自管。
	rendered = inlinestyle.Apply(rendered)

	cover := absolutizeURL(strings.TrimSpace(art.CoverURL), siteRoot)

	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"zh-CN\">\n<head>\n")
	b.WriteString("<meta charset=\"UTF-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width,initial-scale=1.0\">\n")
	if cover != "" {
		// 让外部抓取器识别封面图(社交分享卡片用 og:image)
		fmt.Fprintf(&b, "<meta property=\"og:image\" content=\"%s\">\n", htmlEscape(cover))
	}
	fmt.Fprintf(&b, "<title>%s</title>\n", htmlEscape(art.Title))
	// img 元素级规则只兜底防溢出,不设 display/margin:正文图的块级/行内形态由
	// inlinestyle 行内样式完整自描述,页级 CSS 再插手会让预览与实发(供应商页无
	// 此样式表)排版不一致;.cover 是壳自渲染的封面(不经 Apply),单独给块级居中。
	b.WriteString("<style>body{font-family:'PingFang SC','Microsoft YaHei',sans-serif;max-width:800px;margin:32px auto;padding:0 16px;line-height:1.8;color:#1f1f1f;}h1{font-size:28px;margin-bottom:8px;}article{font-size:16px;}img{max-width:100%;height:auto;}.cover{display:block;margin:0 auto 16px;}</style>\n")
	b.WriteString("</head>\n<body>\n")
	fmt.Fprintf(&b, "<h1>%s</h1>\n", htmlEscape(art.Title))
	if cover != "" {
		fmt.Fprintf(&b, "<img class=\"cover\" src=\"%s\" alt=\"%s\" />\n",
			htmlEscape(cover), htmlEscape(art.Title))
	}
	if s := strings.TrimSpace(art.Summary); s != "" && !summaryEchoesBody(s, fullBody) {
		fmt.Fprintf(&b, "<p class=\"summary\" style=\"%s\"><strong>摘要：</strong>%s</p>\n",
			inlinestyle.SummaryStyle(), htmlEscape(s))
	}
	b.WriteString("<article>\n")
	b.WriteString(rendered)
	b.WriteString("\n</article>\n</body>\n</html>")
	return b.String()
}

// renderMarkdown 用 goldmark 渲染 GFM markdown,失败时退回纯文本。
func renderMarkdown(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	var buf bytes.Buffer
	if err := md.Convert([]byte(s), &buf); err != nil {
		// 渲染失败 → 当作纯文本兜底,不要把原始 markdown 暴露给外部
		return "<p>" + htmlEscape(s) + "</p>"
	}
	return buf.String()
}

// absolutizeURLs 把 HTML 里的 <img src> / <a href> 相对路径改写成 siteRoot + path。
//
// 处理范围:
//   - 以 "/" 开头的相对路径(如 /uploads/x.png)
//   - 不处理已经是 http(s):// 或 data: 的绝对 URL,以及 // 协议相对(罕见)
func absolutizeURLs(htmlStr, siteRoot string) string {
	if siteRoot == "" {
		return htmlStr
	}
	out := imgPattern.ReplaceAllStringFunc(htmlStr, func(match string) string {
		groups := imgPattern.FindStringSubmatch(match)
		raw := groups[2]
		if raw == "" {
			raw = groups[3]
		}
		abs := absolutizeURL(raw, siteRoot)
		if abs == raw {
			return match
		}
		// 替换 src=... 部分
		return strings.Replace(match, groups[1], `"`+abs+`"`, 1)
	})
	out = hrefPattern.ReplaceAllStringFunc(out, func(match string) string {
		groups := hrefPattern.FindStringSubmatch(match)
		raw := groups[2]
		if raw == "" {
			raw = groups[3]
		}
		abs := absolutizeURL(raw, siteRoot)
		if abs == raw {
			return match
		}
		return strings.Replace(match, groups[1], `"`+abs+`"`, 1)
	})
	return out
}

// absolutizeURL 把单个 URL 补全成绝对地址。
//
// 规则:
//   - 已是 http(s):// → 原样返回
//   - data: / mailto: / tel: / about: → 原样返回(不可补全)
//   - "//" 开头 → 加上 https: 前缀
//   - "/" 开头 → siteRoot + path
//   - 相对路径(不带 /)→ siteRoot + "/" + path
//   - 空串 → 空串
func absolutizeURL(raw, siteRoot string) string {
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
		return raw
	case strings.HasPrefix(lower, "data:"), strings.HasPrefix(lower, "mailto:"),
		strings.HasPrefix(lower, "tel:"), strings.HasPrefix(lower, "about:"),
		strings.HasPrefix(lower, "#"):
		return raw
	case strings.HasPrefix(raw, "//"):
		return "https:" + raw
	case strings.HasPrefix(raw, "/"):
		return siteRoot + raw
	default:
		return siteRoot + "/" + raw
	}
}

// leadingMDH1Pattern 匹配 markdown 一级标题行的起头("# xxx";恰好一个 #,后跟空白)。
var leadingMDH1Pattern = regexp.MustCompile(`^#\s+`)

// leadingHTMLH1Pattern 匹配 HTML 正文最开头(允许前导空白)的 <h1>…</h1>,捕获内文。
var leadingHTMLH1Pattern = regexp.MustCompile(`(?is)\A\s*<h1\b[^>]*>(.*?)</h1>`)

// htmlTagPattern 粗剥 HTML 标签,取 <h1> 内文纯文本用于与标题比对。
var htmlTagPattern = regexp.MustCompile(`<[^>]*>`)

// stripLeadingTitleHeading 剥掉正文【最开头】与文章标题同义的一级标题。
//
// 标题已单独下发(发稿走 prop["biaoti"]、预览页壳自渲染 <h1>),正文开头再带 "# 标题"/<h1>
// 会让上游页面把标题显示两遍(2026-06-10 用户实拍:biaoti「元序界geo」+ 正文 <h1>元序界GEO</h1>)。
//
// 门槛(防误删真内容):仅当 H1 文本与 title 同义(titleMatchesHeading)才剥 —— 手动编辑/导入
// 的文章可能以「# 引言:为什么是现在」这类真实小节标题开头,无门槛剥除等于静默丢正文。
// 只动最开头的一级标题:小节标题(##/###/<h2>…)与正文中部出现的 H1 绝不触碰。
func stripLeadingTitleHeading(body, title string, isHTMLBody bool) string {
	if isHTMLBody {
		m := leadingHTMLH1Pattern.FindStringSubmatch(body)
		if m == nil || !titleMatchesHeading(title, stdhtml.UnescapeString(htmlTagPattern.ReplaceAllString(m[1], ""))) {
			return body
		}
		loc := leadingHTMLH1Pattern.FindStringIndex(body)
		return strings.TrimSpace(body[loc[1]:])
	}
	lines := strings.Split(body, "\n")
	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue // 跳过前导空行,找首个非空行
		}
		if leadingMDH1Pattern.MatchString(t) && titleMatchesHeading(title, strings.TrimPrefix(t, "#")) {
			return strings.TrimSpace(strings.Join(lines[i+1:], "\n"))
		}
		break // 首个非空行不是 H1 或与标题不同义:原样保留
	}
	return body
}

// titleMatchesHeading 判断正文开头 H1 文本与文章标题是否「同义」(剥标题的门槛)。
//
// 归一口径 = normalizeForEcho(去 markdown 标记/空白) + 大小写折叠。大小写折叠不可省:
// 触发本改动的生产实拍正是 biaoti「元序界geo」vs 正文「# 元序界GEO」,只差大小写。
// 相等即同义;不等时允许一方包含另一方(LLM 偶发给标题加副题/前后缀),但要求短边 ≥8 字
// ——防「标题」⊂「标题党」这类短串误伤。
func titleMatchesHeading(title, heading string) bool {
	t := strings.ToLower(normalizeForEcho(title))
	h := strings.ToLower(normalizeForEcho(heading))
	if t == "" || h == "" {
		return false
	}
	if t == h {
		return true
	}
	shorter := t
	if runeCount(h) < runeCount(t) {
		shorter = h
	}
	if runeCount(shorter) < 8 {
		return false
	}
	return strings.Contains(t, h) || strings.Contains(h, t)
}

func runeCount(s string) int { return len([]rune(s)) }

// summaryEchoesBody 判断摘要是否只是正文开头的"截断回声"(治【存量】数据)。
//
// 2026-06-10 之前生成的文章,摘要由已删除的 generation.extractSummary 机械截取
// 正文前 N 字而来(更早的存量还是 markdown 原文截断,带 "#"/"##" 字面)。这类摘要
// 再拼到稿件正文前面,上游媒体预览页就会出现"一段与正文开头重复的假摘要"。
// 摘要改可选后新数据不再产生机械摘要,本判定专治存量,无需刷库。
// 手写/AI 概括摘要是改写过的文字,几乎不可能逐字连续出现在正文里,不受影响。
//
// 判定:双方去掉 markdown 标记字符、链接语法字符与全部空白、摘要再去掉尾部
// 省略号后,摘要是正文的子串 → 视为回声,调用方跳过摘要段。
func summaryEchoesBody(summary, body string) bool {
	sum := normalizeForEcho(summary)
	if sum == "" {
		return false
	}
	return strings.Contains(normalizeForEcho(body), sum)
}

// echoMarkStripper 去掉 markdown 标记与链接语法字符。
// 对比较的两侧做同样的删除,所以"摘要已剥标记、正文还带标记"也能对上。
var echoMarkStripper = strings.NewReplacer(
	"#", "", "*", "", "_", "", "`", "", ">", "",
	"!", "", "[", "", "]", "", "(", "", ")", "",
)

func normalizeForEcho(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimRight(s, "….")
	s = echoMarkStripper.Replace(s)
	return strings.Join(strings.Fields(s), "")
}

// htmlEscape 简单 escape 给纯文本字段(title / summary 等)用。
//
// 单独包一层是方便日后切换 escape 策略(目前用 stdlib html.EscapeString)。
func htmlEscape(s string) string {
	return stdhtml.EscapeString(s)
}

// selectArticleBody 选择预览和外发共同使用的权威正文源。
//
// portal 编辑器以 content_md 为真源；content 只是历史兼容/渲染态副本，可能仍保留旧的
// 扁平 HTML。只要 content_md 非空，就必须按 Markdown(GFM)渲染，避免企业端预览正常而
// 外发却读取旧 content，把表格的管道符原样发出去。仅存量文章缺 content_md 时才回退
// content，并兼容它可能是 HTML 或 Markdown。
func selectArticleBody(art *article.Article) (body string, bodyIsHTML bool, source string) {
	if art == nil {
		return "", false, "none"
	}
	if strings.TrimSpace(art.ContentMD) != "" {
		return art.ContentMD, false, "content_md"
	}
	return art.Content, isHTML(art.Content), "content"
}

// isHTML 粗略判断 body 是否已是 HTML(检测 <p / <h1 等常见块标记)。
func isHTML(s string) bool {
	low := strings.ToLower(s)
	for _, t := range []string{"<p>", "<p ", "<h1", "<h2", "<div", "<article"} {
		if strings.Contains(low, t) {
			return true
		}
	}
	return false
}
