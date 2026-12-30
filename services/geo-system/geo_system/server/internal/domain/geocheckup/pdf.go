// pdf.go 体检专属 PDF 报告的 HTML 构建(纯函数:PDFData → 整页 HTML)。
//
// 章节结构对齐 sale 版客户 GEO 分析 Word 报告,并按 0172 双轨扩展:
//   封面 → 执行摘要(结构化汇总:综合分+口碑定级+headline+关键数字+双轨结论)
//   → 一、行业与搜索意图 → 二、AI 搜索词与抓取概览 → 三、综合表现评估(6 维度+竞品)
//   → 四、口碑负面体检(三期定级+命中明细) → 五、GEO 优化建议 → 六、综合分析正文
//   → 附录:各平台原始回答(截图 + 全文,品牌名高亮)。
//
// chromium 渲染(metric.RenderPDFFromHTML)约定:页边距由 CSS @page 控制,底部 0.55in
// 留给页脚页码栏。html/template 陷阱规避:data: URI 用 template.URL(否则 #ZgotmplZ)、
// 动态宽度用 template.CSS、样式全部集中在静态 <style> 块。
package geocheckup

import (
	"bytes"
	_ "embed"
	"fmt"
	"html"
	"html/template"
	"regexp"
	"sort"
	"strings"
	"sync"
)

//go:embed checkup_pdf.html
var checkupPDFTemplate string

var (
	pdfTmplOnce sync.Once
	pdfTmpl     *template.Template
	pdfTmplErr  error
)

// PDFAnswerItem 附录里「一个问题在一个平台」的展示单元(两轨共用)。
type PDFAnswerItem struct {
	Platform    string
	Status      string
	Mentioned   bool
	Strong      []string
	Mild        []string
	Response    string
	ShotDataURI template.URL // data:image/png;base64,…;空=无截图
}

// PDFKeyword 曝光轨一个搜索词(跨平台)。
type PDFKeyword struct {
	Keyword   string
	Mentioned bool
	Items     []PDFAnswerItem
}

// PDFProbe 口碑轨一道负面探针(跨平台)。
type PDFProbe struct {
	Question string
	Items    []PDFAnswerItem
}

// PDFData 体检 PDF 的全部输入(handler 组装)。
type PDFData struct {
	SiteName    string
	LogoDataURI string
	Contact     string
	GeneratedAt string
	Brand       string
	Industry    string

	IndustryAnalysis string
	SearchPatterns   []string

	Report *Report // 可为 nil(报告未生成/旧版记录):相关章节降级隐藏

	NegLevel  string
	NegLabel  string
	NegAdvice string

	Keywords []PDFKeyword
	Probes   []PDFProbe
}

// ── 模板视图结构(预处理后交给 html/template,模板内零逻辑) ──────────────────

type pdfOverviewRow struct {
	Question string
	Cells    []string // 与 Platforms 对齐
}

type pdfOverviewTable struct {
	Platforms []string
	Rows      []pdfOverviewRow
}

type pdfDimView struct {
	Name     string
	Score    int
	BarStyle template.CSS // width:NN%
	Notes    string
}

type pdfAnswerView struct {
	Platform   string
	StatusText string
	Mentioned  bool
	NegTags    []pdfNegTag
	Shot       template.URL
	Response   template.HTML // 已转义+品牌高亮
}

type pdfNegTag struct {
	Text   string
	Strong bool
}

type pdfQAView struct {
	Title     string
	Mentioned bool
	HasMark   bool // 曝光轨才显示提及徽标
	Items     []pdfAnswerView
}

type pdfView struct {
	SiteName    string
	Logo        template.URL
	Contact     string
	GeneratedAt string
	Brand       string
	Industry    string

	IndustryAnalysis string
	SearchPatterns   []string

	HasReport   bool
	Score       int
	ScoreStyle  template.CSS
	Headline    string
	ExposureSum string
	ReputSum    string
	Numbers     []pdfStat
	Dims        []pdfDimView
	Competitors []CompetitorItem
	Suggestions []string
	SummaryHTML template.HTML

	NegLevel  string
	NegLabel  string
	NegAdvice string

	VisOverview *pdfOverviewTable
	RepOverview *pdfOverviewTable

	VisSections []pdfQAView
	RepSections []pdfQAView
}

type pdfStat struct {
	Label string
	Value string
}

// RenderPDFHTML 把 PDFData 渲染成整页 HTML(交 metric.RenderPDFFromHTML 转 PDF)。
func RenderPDFHTML(d *PDFData) (string, error) {
	pdfTmplOnce.Do(func() {
		pdfTmpl, pdfTmplErr = template.New("checkup_pdf").Parse(checkupPDFTemplate)
	})
	if pdfTmplErr != nil {
		return "", fmt.Errorf("parse checkup pdf template: %w", pdfTmplErr)
	}
	v := buildPDFView(d)
	var buf bytes.Buffer
	if err := pdfTmpl.Execute(&buf, v); err != nil {
		return "", fmt.Errorf("execute checkup pdf template: %w", err)
	}
	return buf.String(), nil
}

func buildPDFView(d *PDFData) *pdfView {
	v := &pdfView{
		SiteName:         d.SiteName,
		Logo:             template.URL(d.LogoDataURI),
		Contact:          d.Contact,
		GeneratedAt:      d.GeneratedAt,
		Brand:            d.Brand,
		Industry:         d.Industry,
		IndustryAnalysis: d.IndustryAnalysis,
		SearchPatterns:   d.SearchPatterns,
		NegLevel:         d.NegLevel,
		NegLabel:         d.NegLabel,
		NegAdvice:        d.NegAdvice,
	}
	if d.Report != nil {
		r := d.Report
		v.HasReport = true
		v.Score = r.OverallScore
		v.ScoreStyle = template.CSS(fmt.Sprintf("width:%d%%", clampScore(r.OverallScore)))
		v.Headline = r.Summary.Headline
		v.ExposureSum = r.Summary.ExposureSummary
		v.ReputSum = r.Summary.ReputationSummary
		v.Competitors = r.Competitors
		v.Suggestions = r.Suggestions
		v.SummaryHTML = mdToHTML(r.SummaryMD, d.Brand)
		for _, dim := range r.Dimensions {
			v.Dims = append(v.Dims, pdfDimView{
				Name:     dim.Name,
				Score:    dim.Score,
				BarStyle: template.CSS(fmt.Sprintf("width:%d%%", clampScore(dim.Score))),
				Notes:    dim.Notes,
			})
		}
		n := r.KeyNumbers
		v.Numbers = []pdfStat{
			{Label: "覆盖 AI 平台", Value: fmt.Sprintf("%d 个", n.Platforms)},
			{Label: "求推荐搜索词", Value: fmt.Sprintf("%d 条", n.Keywords)},
			{Label: "曝光提及率", Value: fmt.Sprintf("%.0f%%(%d/%d)", n.MentionRate*100, n.VisMentioned, n.VisAnswered)},
			{Label: "识别竞品", Value: fmt.Sprintf("%d 个", n.CompetitorCount)},
			{Label: "严重负面命中", Value: fmt.Sprintf("%d 条", n.NegStrongCount)},
			{Label: "轻负面命中", Value: fmt.Sprintf("%d 条", n.NegMildCount)},
		}
	}
	if len(d.Keywords) > 0 {
		v.VisOverview = buildOverview(pdfKeywordRows(d.Keywords))
		for _, kw := range d.Keywords {
			v.VisSections = append(v.VisSections, pdfQAView{
				Title:     kw.Keyword,
				Mentioned: kw.Mentioned,
				HasMark:   true,
				Items:     buildAnswerViews(kw.Items, d.Brand, true),
			})
		}
	}
	if len(d.Probes) > 0 {
		v.RepOverview = buildOverview(pdfProbeRows(d.Probes))
		for _, pb := range d.Probes {
			v.RepSections = append(v.RepSections, pdfQAView{
				Title: pb.Question,
				Items: buildAnswerViews(pb.Items, d.Brand, false),
			})
		}
	}
	return v
}

type pdfQARow struct {
	Question string
	Items    []PDFAnswerItem
}

func pdfKeywordRows(kws []PDFKeyword) []pdfQARow {
	out := make([]pdfQARow, 0, len(kws))
	for _, k := range kws {
		out = append(out, pdfQARow{Question: k.Keyword, Items: k.Items})
	}
	return out
}

func pdfProbeRows(pbs []PDFProbe) []pdfQARow {
	out := make([]pdfQARow, 0, len(pbs))
	for _, p := range pbs {
		out = append(out, pdfQARow{Question: p.Question, Items: p.Items})
	}
	return out
}

// buildOverview 抓取概览表:行=问题,列=平台,格=状态短语。
func buildOverview(rows []pdfQARow) *pdfOverviewTable {
	platformSet := map[string]struct{}{}
	for _, r := range rows {
		for _, it := range r.Items {
			platformSet[it.Platform] = struct{}{}
		}
	}
	platforms := make([]string, 0, len(platformSet))
	for p := range platformSet {
		platforms = append(platforms, p)
	}
	sort.Strings(platforms)
	t := &pdfOverviewTable{Platforms: platforms}
	for _, r := range rows {
		byPlatform := map[string]PDFAnswerItem{}
		for _, it := range r.Items {
			byPlatform[it.Platform] = it
		}
		row := pdfOverviewRow{Question: r.Question}
		for _, p := range platforms {
			it, ok := byPlatform[p]
			switch {
			case !ok:
				row.Cells = append(row.Cells, "—")
			case it.Status == "done" && it.Mentioned:
				row.Cells = append(row.Cells, "✓ 提及")
			case it.Status == "done":
				n := len([]rune(it.Response))
				row.Cells = append(row.Cells, fmt.Sprintf("已获取(%d 字)", n))
			case it.Status == "failed":
				row.Cells = append(row.Cells, "失败")
			default:
				row.Cells = append(row.Cells, "未完成")
			}
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

func buildAnswerViews(items []PDFAnswerItem, brand string, showMention bool) []pdfAnswerView {
	out := make([]pdfAnswerView, 0, len(items))
	for _, it := range items {
		av := pdfAnswerView{
			Platform:   it.Platform,
			StatusText: answerStatusText(it),
			Mentioned:  showMention && it.Mentioned,
			Shot:       it.ShotDataURI,
			Response:   highlightBrandHTML(truncateRunes(it.Response, 1500), brand),
		}
		for _, s := range it.Strong {
			av.NegTags = append(av.NegTags, pdfNegTag{Text: s, Strong: true})
		}
		for _, m := range it.Mild {
			av.NegTags = append(av.NegTags, pdfNegTag{Text: m})
		}
		out = append(out, av)
	}
	return out
}

func answerStatusText(it PDFAnswerItem) string {
	switch it.Status {
	case "done":
		return fmt.Sprintf("已获取(%d 字)", len([]rune(it.Response)))
	case "failed":
		return "抓取失败"
	default:
		return "未完成"
	}
}

// ── 品牌高亮 + 轻量 markdown 渲染 ─────────────────────────────────────────

// highlightBrandHTML 把纯文本转义成 HTML,并把品牌名出现位置包 <mark>(视觉与前端一致)。
// 按命中区间合并后一次性拼装,避免"长针替换后短针二次命中 <mark> 内文本"的嵌套错乱。
func highlightBrandHTML(text, brand string) template.HTML {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	var sb strings.Builder
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		sb.WriteString("<p>")
		sb.WriteString(string(highlightInline(line, brand)))
		sb.WriteString("</p>")
	}
	return template.HTML(sb.String())
}

// highlightInline 单行文本 → 转义 + 品牌 <mark>。
func highlightInline(line, brand string) template.HTML {
	segs := splitByNeedles(line, brandNeedles(brand))
	var sb strings.Builder
	for _, s := range segs {
		if s.hl {
			sb.WriteString("<mark>")
			sb.WriteString(html.EscapeString(s.text))
			sb.WriteString("</mark>")
		} else {
			sb.WriteString(html.EscapeString(s.text))
		}
	}
	return template.HTML(sb.String())
}

type hlSeg struct {
	text string
	hl   bool
}

// splitByNeedles 把一段文本按 needles 切成「高亮/非高亮」片段(命中区间排序合并)。
func splitByNeedles(text string, needles []string) []hlSeg {
	if text == "" || len(needles) == 0 {
		return []hlSeg{{text: text}}
	}
	type hit struct{ start, end int }
	var hits []hit
	for _, n := range needles {
		if n == "" {
			continue
		}
		from := 0
		for from < len(text) {
			idx := strings.Index(text[from:], n)
			if idx < 0 {
				break
			}
			start := from + idx
			hits = append(hits, hit{start, start + len(n)})
			from = start + len(n)
		}
	}
	if len(hits) == 0 {
		return []hlSeg{{text: text}}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].start < hits[j].start })
	var merged []hit
	for _, h := range hits {
		if len(merged) > 0 && h.start <= merged[len(merged)-1].end {
			if h.end > merged[len(merged)-1].end {
				merged[len(merged)-1].end = h.end
			}
			continue
		}
		merged = append(merged, h)
	}
	var out []hlSeg
	cursor := 0
	for _, h := range merged {
		if h.start > cursor {
			out = append(out, hlSeg{text: text[cursor:h.start]})
		}
		out = append(out, hlSeg{text: text[h.start:h.end], hl: true})
		cursor = h.end
	}
	if cursor < len(text) {
		out = append(out, hlSeg{text: text[cursor:]})
	}
	return out
}

// mdToHTML 轻量 markdown → HTML(LLM 常用语法:#标题/有序无序列表/**粗体**),
// 全程转义 + 品牌高亮。不支持的语法原样当段落。
func mdToHTML(md, brand string) template.HTML {
	if strings.TrimSpace(md) == "" {
		return ""
	}
	var sb strings.Builder
	inList := false
	inOrdered := false
	closeList := func() {
		if inList {
			sb.WriteString("</ul>")
			inList = false
		}
		if inOrdered {
			sb.WriteString("</ol>")
			inOrdered = false
		}
	}
	for _, raw := range strings.Split(md, "\n") {
		line := strings.TrimRight(raw, " \t\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			closeList()
			continue
		}
		// 标题
		if strings.HasPrefix(trimmed, "#") {
			closeList()
			level := 0
			for level < len(trimmed) && trimmed[level] == '#' {
				level++
			}
			content := strings.TrimSpace(trimmed[level:])
			tag := "h4"
			if level <= 2 {
				tag = "h3"
			}
			sb.WriteString("<" + tag + ">")
			sb.WriteString(string(inlineMD(content, brand)))
			sb.WriteString("</" + tag + ">")
			continue
		}
		// 无序列表
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			if inOrdered {
				sb.WriteString("</ol>")
				inOrdered = false
			}
			if !inList {
				sb.WriteString("<ul>")
				inList = true
			}
			sb.WriteString("<li>")
			sb.WriteString(string(inlineMD(strings.TrimSpace(trimmed[2:]), brand)))
			sb.WriteString("</li>")
			continue
		}
		// 有序列表
		if m := orderedItemRe.FindStringSubmatch(trimmed); m != nil {
			if inList {
				sb.WriteString("</ul>")
				inList = false
			}
			if !inOrdered {
				sb.WriteString("<ol>")
				inOrdered = true
			}
			sb.WriteString("<li>")
			sb.WriteString(string(inlineMD(m[1], brand)))
			sb.WriteString("</li>")
			continue
		}
		closeList()
		sb.WriteString("<p>")
		sb.WriteString(string(inlineMD(trimmed, brand)))
		sb.WriteString("</p>")
	}
	closeList()
	return template.HTML(sb.String())
}

var orderedItemRe = regexp.MustCompile(`^\d+[.、)]\s*(.+)$`)

// inlineMD 行内 markdown:**粗体**,其余转义;再叠品牌高亮。
func inlineMD(line, brand string) template.HTML {
	var sb strings.Builder
	rest := line
	for {
		start := strings.Index(rest, "**")
		if start < 0 {
			sb.WriteString(string(highlightInline(rest, brand)))
			break
		}
		end := strings.Index(rest[start+2:], "**")
		if end < 0 {
			sb.WriteString(string(highlightInline(rest, brand)))
			break
		}
		sb.WriteString(string(highlightInline(rest[:start], brand)))
		sb.WriteString("<strong>")
		sb.WriteString(string(highlightInline(rest[start+2:start+2+end], brand)))
		sb.WriteString("</strong>")
		rest = rest[start+2+end+2:]
	}
	return template.HTML(sb.String())
}
