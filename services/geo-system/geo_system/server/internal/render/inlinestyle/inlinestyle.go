// Package inlinestyle 给"干净 HTML"(goldmark 渲染产物或手工维护的文章 HTML)
// 注入行内样式(style="..."),让外发文章在没有我们站点 CSS 的环境里也有
// 可读的排版:行距、段距、首行缩进、字距、两端对齐、标题层级、图片留白等。
//
// 为什么是行内样式:文章外发的两类去处都"带不走样式表"——
//  1. 媒体广场(网络媒体发稿):正文 HTML 原样下发给供应商渲染在对方页面上,
//     <style>/class 全部失效,只有 style="..." 行内属性能存活;
//  2. 自媒体富文本编辑器(UEditor/CKEditor 等):粘贴/setData 时编辑器只保留
//     白名单标签 + 行内样式,class 一律剥掉。
//
// 为什么用真 HTML parser(x/net/html)而不是正则:
// 排版规则是上下文相关的——blockquote/li/td 里的 <p> 不能首行缩进、
// 纯图片段落要居中且去缩进、<pre> 里的 <code> 不能再套内联 code 底色。
// 正则拿不到祖先链,parser 可以。
//
// 不变量:
//   - 已带非空 style 属性的标签不覆盖(尊重手工排版/上游已有样式);唯一例外是
//     th/td 上 goldmark GFM 列对齐产出的纯 text-align 声明——做合并而非跳过,
//     否则「|:---:|」对齐表格会整体丢框线(见 setCellStyle);
//   - 解析或序列化失败时原样返回输入,绝不让排版美化挡住发文主流程;
//   - 只加 style 属性,不主动增删标签/文本;但输入会按 HTML5 解析规范归一化——
//     结构良好的 HTML(goldmark 产物)字节形态稳定,畸形/半截结构(孤儿 <tr>、
//     块嵌段等)会被浏览器同款树修复规则重构,整页文档(<!DOCTYPE>/<html>)
//     不是片段,直接原样返回不装点;
//   - 样式值全部品牌中性(灰阶),严禁出现品牌色/品牌字体硬编码;
//     样式值禁含 `>` 与字面 `src="`(各 publisher 的 [^>]* 图片正则会被截断)。
package inlinestyle

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Profile 外发排版参数表。所有"看起来怎么样"的旋钮集中在这里,
// 调排版只改 DefaultProfile,不动遍历逻辑。
type Profile struct {
	// FontFamily 字体栈;空 = 继承目标平台字体(默认,避免与平台字体打架)。
	FontFamily string

	// BodyFontSizePx 正文字号(px)。标题字号按固定差值从它派生,见 headingFontSizePx。
	BodyFontSizePx int

	// LineHeight 正文行高(无单位倍数,如 "1.8")。
	LineHeight string

	// LetterSpacing 字距(如 "0.5px");空 = 不设置。
	LetterSpacing string

	// ParagraphSpacingPx 段后距(px),作用于 p/ul/ol/table/pre 等块级元素的 margin-bottom。
	ParagraphSpacingPx int

	// FirstLineIndent 首行缩进(如 "2em");空 = 不缩进。
	// 只作用于"正文文字段落";列表项、引用内段落、表格内段落、纯图片段落一律不缩进。
	FirstLineIndent string

	// Justify 是否两端对齐正文。
	Justify bool

	// TextColor 正文颜色;HeadingColor 标题颜色;QuoteTextColor 引用文字颜色。
	TextColor      string
	HeadingColor   string
	QuoteTextColor string

	// BorderColor 表格框线/分隔线颜色;QuoteBarColor 引用左竖线;QuoteBgColor 引用底色;
	// CodeBgColor 代码底色。全部灰阶,保持品牌中性。
	BorderColor   string
	QuoteBarColor string
	QuoteBgColor  string
	CodeBgColor   string

	// ImgSpacingPx 图片上下留白(px);ImgRadiusPx 图片圆角(px)。
	ImgSpacingPx int
	ImgRadiusPx  int
}

// DefaultProfile 默认排版:简体中文长文的通用阅读参数
// (16px/1.8 行高/18px 段距/2em 首行缩进/两端对齐/0.5px 字距)。
func DefaultProfile() Profile {
	return Profile{
		BodyFontSizePx:     16,
		LineHeight:         "1.8",
		LetterSpacing:      "0.5px",
		ParagraphSpacingPx: 18,
		FirstLineIndent:    "2em",
		Justify:            true,
		TextColor:          "#333333",
		HeadingColor:       "#1f1f1f",
		QuoteTextColor:     "#595959",
		BorderColor:        "#e0e3e8",
		QuoteBarColor:      "#d9d9d9",
		QuoteBgColor:       "#f7f8fa",
		CodeBgColor:        "#f6f8fa",
		ImgSpacingPx:       24,
		ImgRadiusPx:        6,
	}
}

// Apply 用默认排版参数装点 HTML 片段。
func Apply(fragment string) string {
	return DefaultProfile().Apply(fragment)
}

// fullPageRE 识别整页文档(<!DOCTYPE>/<html>)。整页不是正文片段:按片段解析会
// 剥掉文档壳、把 <title>/<style> 内联混进正文,宁可不装点也不能静默重构。
var fullPageRE = regexp.MustCompile(`(?i)<!doctype\s|<html[\s>]`)

// Apply 把 Profile 编译成各元素的行内样式注入 fragment。
// 解析/序列化失败或输入是整页文档时,原样返回输入。
func (p Profile) Apply(fragment string) string {
	if strings.TrimSpace(fragment) == "" || fullPageRE.MatchString(fragment) {
		return fragment
	}
	body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(fragment), body)
	if err != nil {
		return fragment
	}
	var buf bytes.Buffer
	for _, n := range nodes {
		p.decorate(n, context{})
		if err := html.Render(&buf, n); err != nil {
			return fragment
		}
	}
	return buf.String()
}

// context 遍历时携带的祖先信息,决定上下文相关的排版规则。
type context struct {
	inBlockquote bool // 引用内:段落不缩进、颜色继承引用
	inList       bool // 列表项内:段落不缩进、段距收紧
	inTable      bool // 单元格内:段落不缩进、margin 归零
	inPre        bool // 代码块内:code 不再套内联底色
	imageBlock   bool // 纯图片段落内:img 走块级居中样式
}

// decorate 深度优先遍历,按标签 + 上下文写入 style(已有 style 的节点跳过)。
func (p Profile) decorate(n *html.Node, ctx context) {
	if n.Type == html.ElementNode {
		child := ctx
		switch n.DataAtom {
		case atom.P:
			if isImageOnly(n) {
				setStyle(n, p.imageParagraphStyle())
				child.imageBlock = true
			} else {
				setStyle(n, p.paragraphStyle(ctx))
			}
		case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
			setStyle(n, p.headingStyle(headingLevel(n.DataAtom)))
		case atom.Ul, atom.Ol:
			setStyle(n, p.listStyle(ctx))
			child.inList = true
		case atom.Li:
			setStyle(n, p.listItemStyle())
			child.inList = true
		case atom.Blockquote:
			setStyle(n, p.blockquoteStyle())
			child.inBlockquote = true
		case atom.Img:
			setStyle(n, p.imageStyle(ctx))
		case atom.Table:
			setStyle(n, p.tableStyle())
			child.inTable = true
		case atom.Th:
			setCellStyle(n, p.tableCellStyle(true))
		case atom.Td:
			setCellStyle(n, p.tableCellStyle(false))
		case atom.Pre:
			setStyle(n, p.preStyle())
			child.inPre = true
		case atom.Code:
			if !ctx.inPre {
				setStyle(n, p.inlineCodeStyle())
			}
		case atom.Hr:
			setStyle(n, p.hrStyle())
		}
		ctx = child
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		p.decorate(c, ctx)
	}
}

// ─────────────────────────── 各元素样式 ───────────────────────────

// paragraphStyle 正文文字段落。
// 首行缩进/两端对齐只给"顶层正文段";引用、列表、表格内的段落收紧 margin 且不缩进。
func (p Profile) paragraphStyle(ctx context) string {
	var b styleBuilder
	b.add("line-height", p.LineHeight)
	b.add("letter-spacing", p.LetterSpacing)
	b.add("word-break", "break-word")
	switch {
	case ctx.inTable:
		b.add("margin", "0")
	case ctx.inBlockquote, ctx.inList:
		b.addf("margin", "0 0 %dpx", p.ParagraphSpacingPx/2)
	default:
		b.addf("margin", "0 0 %dpx", p.ParagraphSpacingPx)
		b.addf("font-size", "%dpx", p.BodyFontSizePx)
		b.add("color", p.TextColor)
		b.add("text-indent", p.FirstLineIndent)
		if p.Justify {
			b.add("text-align", "justify")
		}
	}
	return b.String()
}

// imageParagraphStyle 纯图片段落:居中、去缩进、上下留白由段落统一控制。
func (p Profile) imageParagraphStyle() string {
	var b styleBuilder
	b.addf("margin", "%dpx 0", p.ImgSpacingPx)
	b.add("text-indent", "0")
	b.add("text-align", "center")
	b.add("line-height", "1")
	return b.String()
}

// headingFontSizePx 标题字号 = 正文字号 + 层级差值(h1..h4+;h5/h6 与 h4 同档)。
func (p Profile) headingFontSizePx(level int) int {
	deltas := [...]int{8, 5, 3, 1} // h1..h4
	if level > len(deltas) {
		level = len(deltas)
	}
	return p.BodyFontSizePx + deltas[level-1]
}

// headingStyle 标题:上间距大于下间距(亲下原则,标题黏住所属段落)。
func (p Profile) headingStyle(level int) string {
	var b styleBuilder
	b.addf("font-size", "%dpx", p.headingFontSizePx(level))
	b.add("font-weight", "700")
	b.add("line-height", "1.5")
	top := max(40-4*level, 24) // h1:36 h2:32 h3:28 h4+:24
	b.addf("margin", "%dpx 0 %dpx", top, p.ParagraphSpacingPx-2)
	b.add("color", p.HeadingColor)
	b.add("letter-spacing", p.LetterSpacing)
	return b.String()
}

func (p Profile) listStyle(ctx context) string {
	var b styleBuilder
	if ctx.inList {
		b.addf("margin", "%dpx 0", p.ParagraphSpacingPx/3)
	} else {
		b.addf("margin", "0 0 %dpx", p.ParagraphSpacingPx)
	}
	b.add("padding-left", "2em")
	return b.String()
}

func (p Profile) listItemStyle() string {
	var b styleBuilder
	b.add("line-height", p.LineHeight)
	b.add("letter-spacing", p.LetterSpacing)
	b.addf("margin", "%dpx 0", p.ParagraphSpacingPx/3)
	b.addf("font-size", "%dpx", p.BodyFontSizePx)
	b.add("color", p.TextColor)
	if p.Justify {
		b.add("text-align", "justify")
	}
	return b.String()
}

func (p Profile) blockquoteStyle() string {
	var b styleBuilder
	b.addf("margin", "%dpx 0", p.ParagraphSpacingPx+6)
	b.add("padding", "12px 20px")
	b.addf("border-left", "4px solid %s", p.QuoteBarColor)
	b.add("background", p.QuoteBgColor)
	b.add("color", p.QuoteTextColor)
	b.addf("font-size", "%dpx", p.BodyFontSizePx-1)
	return b.String()
}

// imageStyle 图片:纯图片段落里块级居中;混排在文字里保持行内。
// 两个分支都显式声明 display/margin 完整自描述:行内样式只覆盖自己声明的属性,
// 留空会被目标页面的 img 元素级 CSS(如预览页壳、供应商站方样式)接管,
// 造成"预览块级居中、实发行内左起"的不一致。
func (p Profile) imageStyle(ctx context) string {
	var b styleBuilder
	b.add("max-width", "100%")
	b.add("height", "auto")
	if ctx.imageBlock {
		b.add("display", "block")
		b.add("margin", "0 auto")
		if p.ImgRadiusPx > 0 {
			b.addf("border-radius", "%dpx", p.ImgRadiusPx)
		}
	} else {
		b.add("display", "inline-block")
		b.add("margin", "0")
		b.add("vertical-align", "middle")
	}
	return b.String()
}

func (p Profile) tableStyle() string {
	var b styleBuilder
	b.add("border-collapse", "collapse")
	b.addf("margin", "%dpx auto", p.ImgSpacingPx)
	b.add("max-width", "100%")
	b.addf("font-size", "%dpx", p.BodyFontSizePx-1)
	return b.String()
}

func (p Profile) tableCellStyle(header bool) string {
	var b styleBuilder
	b.addf("border", "1px solid %s", p.BorderColor)
	b.add("padding", "8px 14px")
	b.add("line-height", "1.7")
	if header {
		b.add("background", p.QuoteBgColor)
		b.add("font-weight", "600")
	}
	return b.String()
}

func (p Profile) preStyle() string {
	var b styleBuilder
	b.add("background", p.CodeBgColor)
	b.add("padding", "14px 16px")
	b.add("border-radius", "6px")
	b.add("overflow-x", "auto")
	b.add("line-height", "1.6")
	b.addf("font-size", "%dpx", p.BodyFontSizePx-2)
	b.addf("margin", "0 0 %dpx", p.ParagraphSpacingPx)
	return b.String()
}

func (p Profile) inlineCodeStyle() string {
	var b styleBuilder
	b.add("background", p.CodeBgColor)
	b.add("padding", "2px 6px")
	b.add("border-radius", "4px")
	b.addf("font-size", "%dpx", p.BodyFontSizePx-2)
	return b.String()
}

// SummaryStyle 摘要/导语段的行内样式(浅底 + 左竖线的导语条)。
// 供手工拼装片段的调用方(如 meiti 稿件的「摘要：」段)使用;带上该样式后
// Apply 会跳过这个段落,不再套普通正文段的首行缩进。
func (p Profile) SummaryStyle() string {
	var b styleBuilder
	b.addf("margin", "0 0 %dpx", p.ParagraphSpacingPx)
	b.add("padding", "12px 16px")
	b.addf("border-left", "4px solid %s", p.QuoteBarColor)
	b.add("background", p.QuoteBgColor)
	b.add("color", p.QuoteTextColor)
	b.add("line-height", p.LineHeight)
	b.addf("font-size", "%dpx", p.BodyFontSizePx-1)
	b.add("letter-spacing", p.LetterSpacing)
	b.add("word-break", "break-word")
	return b.String()
}

// SummaryStyle 默认排版参数下的摘要导语条样式。
func SummaryStyle() string {
	return DefaultProfile().SummaryStyle()
}

func (p Profile) hrStyle() string {
	var b styleBuilder
	b.add("border", "none")
	b.addf("border-top", "1px solid %s", p.BorderColor)
	b.addf("margin", "%dpx 0", p.ParagraphSpacingPx*2)
	return b.String()
}

// ─────────────────────────── 工具 ───────────────────────────

// styleBuilder 拼 "k:v;k:v" 样式串;空值键直接跳过,让 Profile 字段可选。
type styleBuilder struct {
	parts []string
}

func (b *styleBuilder) add(key, value string) {
	if value == "" {
		return
	}
	b.parts = append(b.parts, key+":"+value)
}

func (b *styleBuilder) addf(key, format string, args ...any) {
	b.add(key, fmt.Sprintf(format, args...))
}

func (b *styleBuilder) String() string { return strings.Join(b.parts, ";") }

// setStyle 给节点写 style 属性;已有非空 style 的节点跳过(尊重既有排版)。
// style="" 空值不承载任何排版,视同缺失直接写入,避免上游 sanitizer 残留的
// 空属性让个别段落在同一篇文章里"裸奔"。
func setStyle(n *html.Node, style string) {
	if style == "" {
		return
	}
	for i := range n.Attr {
		if strings.EqualFold(n.Attr[i].Key, "style") {
			if strings.TrimSpace(n.Attr[i].Val) == "" {
				n.Attr[i].Val = style
			}
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: "style", Val: style})
}

// alignOnlyRE 匹配"纯列对齐"的 style 值(goldmark GFM 表格 |:---:| 的渲染产物)。
var alignOnlyRE = regexp.MustCompile(`(?i)^\s*text-align:\s*(left|right|center)\s*;?\s*$`)

// setCellStyle 表格单元格(th/td)专用注入。
//
// goldmark GFM 把列对齐标记渲染成 th/td 上的 style="text-align:..." 行内属性;
// 若按"已有 style 即跳过"处理,带对齐的表格会整体丢失框线/内边距/表头底色,
// 与不带对齐的表格在同一篇文章里观感割裂。检测到纯对齐声明时合并:注入样式
// 在前、对齐声明在后(后者优先,保住作者的对齐意图)。其它手工样式仍跳过。
func setCellStyle(n *html.Node, style string) {
	for i := range n.Attr {
		if !strings.EqualFold(n.Attr[i].Key, "style") {
			continue
		}
		switch {
		case strings.TrimSpace(n.Attr[i].Val) == "":
			n.Attr[i].Val = style
		case alignOnlyRE.MatchString(n.Attr[i].Val):
			align := strings.TrimRight(strings.TrimSpace(n.Attr[i].Val), ";")
			n.Attr[i].Val = style + ";" + align
		}
		return
	}
	setStyle(n, style)
}

// headingLevel h1→1 … h6→6。
func headingLevel(a atom.Atom) int {
	switch a {
	case atom.H1:
		return 1
	case atom.H2:
		return 2
	case atom.H3:
		return 3
	case atom.H4:
		return 4
	case atom.H5:
		return 5
	default:
		return 6
	}
}

// isImageOnly 判断 <p> 是否是"纯图片段落":
// 子节点只有 img / br / 注释 / 仅含空白的文本,且至少有一张图。
// goldmark 把独立成行的 ![alt](url) 渲染成 <p><img ...></p>,正是这种形态;
// 链接包图(<a><img></a>)与 span 包图(WYSIWYG 导出常见)也算——视觉上同样是
// 独立图块。注释必须忽略:goldmark 不开 WithUnsafe 时,图片行夹带的裸 HTML
// (如 <br/>)会渲染成 <!-- raw HTML omitted -->,不忽略会把独立图误判成
// 混排图,被首行缩进推歪。
func isImageOnly(p *html.Node) bool {
	imgs := 0
	for c := p.FirstChild; c != nil; c = c.NextSibling {
		switch {
		case c.Type == html.CommentNode:
			// 注释不占视觉,忽略
		case c.Type == html.TextNode:
			if strings.TrimSpace(c.Data) != "" {
				return false
			}
		case c.Type == html.ElementNode && c.DataAtom == atom.Img:
			imgs++
		case c.Type == html.ElementNode && c.DataAtom == atom.Br:
			// 多图换行排版,允许
		case c.Type == html.ElementNode && (c.DataAtom == atom.A || c.DataAtom == atom.Span):
			if !isImageOnly(c) { // 复用同一判定:容器里只有图才算
				return false
			}
			imgs++
		default:
			return false
		}
	}
	return imgs > 0
}
