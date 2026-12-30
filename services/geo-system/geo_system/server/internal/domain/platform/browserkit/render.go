// render.go 把文章 markdown 渲染成"干净 HTML",供各平台 publisher 灌进富文本编辑器。
//
// 命门(用户实测要求):绝不能把 markdown 字面(## 标题、**加粗**、![alt](url) 图片语法)
// 直接塞进自媒体编辑器——那样发出去正文里会是字面的 ## / ** / 图片占位。必须先渲染成
// <h1>/<h2>/<p>/<strong>/<ul>/<img> 等真 HTML。这里复用与系统媒体广场发稿同款的
// goldmark(GFM)渲染,保证站内/站外格式一致。
package browserkit

import (
	"bytes"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
)

// mdRenderer 与 meiti/article_preview.go 同口径:GFM 扩展 + 自动 heading id;
// 不开 WithUnsafe(正文是 markdown,不需要内联裸 HTML)。
var mdRenderer = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
)

// RenderMarkdownToHTML 把 GFM markdown 渲染成 HTML;空串或失败返回空串。
// 输出形如 <h2 id="...">标题</h2><p>正文<strong>加粗</strong></p><ul><li>项</li></ul>
// <p><img src="url" alt="alt"></p> —— 不含任何 markdown 字面。
func RenderMarkdownToHTML(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	var buf bytes.Buffer
	if err := mdRenderer.Convert([]byte(s), &buf); err != nil {
		return ""
	}
	return buf.String()
}

var leadingH1RE = regexp.MustCompile(`(?m)\A\s*#\s+[^\n]*\r?\n?`)

// StripLeadingTitle 去掉正文开头的一级标题行(# xxx)。
//
// 自媒体编辑器的标题单独有输入框,正文若再带一个 # 一级标题会和标题重复。
func StripLeadingTitle(md string) string {
	return leadingH1RE.ReplaceAllString(md, "")
}
