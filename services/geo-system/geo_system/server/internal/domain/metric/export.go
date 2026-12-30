// export.go 测效果报告 PDF 导出 + 频率限制 + AI 总报告生成。
//
// 设计要点:
//   - PDF 渲染走现有 rod 浏览器(chromium 自带中文字体回退,无需引入新依赖)
//   - 模板用 html/template 拼装,内嵌 base64 logo 与版权信息(打印安全)
//   - 频率限制走 Redis 固定窗口:单任务导出 60s 内 ≤ 3 次,
//     AI 总报告 60s 内 ≤ 1 次 / 1h 内 ≤ 5 次
//   - AI 总报告:把当前看板 DashboardSummary 喂给 LLM 生成中文 markdown,再渲染入 PDF
//
// 安全:
//   - PDF 渲染发生在 about:blank 页面 + setContent,不会被外部 URL 影响
//   - 限流 key 含 tenantID,跨租户独立
//   - logo 通过 systemsettings.site_logo_url 取,空时 fallback 到模板内置 SVG 占位
//
// 时延:
//   - 单任务 PDF:无 LLM 调用,通常 1-3s(chromium 复用进程,只新建 page)
//   - 看板 AI 报告:LLM 25-60s + chromium 1-3s,前端 axios timeout 给到 120s
package metric

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	htmltmpl "html/template"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/go-rod/rod/lib/proto"
	"go.uber.org/zap"

	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
)

// logoHTTPClient 下载 systemsettings 配的 http(s) logo URL。
// 短超时 + 限制下载体积,失败一律走内置 default_logo 兜底,不阻塞报告生成。
var logoHTTPClient = &http.Client{Timeout: 3 * time.Second}

const logoMaxBytes = 2 * 1024 * 1024 // 2MB 上限,大于此尺寸 PDF 渲染会卡或破图

// NeutralPublisher 报告/看板「出品方」在无任何品牌时(代理未套牌且 systemsettings 站点名为空,
// 如新装独立节点)的中性兜底文案。绝不内置平台真名——白标场景下平台品牌泄漏的命门
// (systemsettings.KeySiteName 默认已改空,见 branding-must-be-variable)。
const NeutralPublisher = "AI 测评报告"

// ErrRateLimited 命中频率限制时返回;handler 把它映射为 HTTP 429 + retry_after。
var ErrRateLimited = errors.New("rate limited")

// RateLimitInfo 触发限流时附带的"还要等多少秒"信息。
type RateLimitInfo struct {
	RetryAfterSec int    `json:"retry_after"`
	Scope         string `json:"scope"` // single_task / dashboard_minute / dashboard_hour
}

// ExportLimiter 用 Redis 做固定窗口限流。
// nil 实例或 nil rdb 直接放行 — 本地开发未配 redis 时不阻塞功能。
type ExportLimiter struct {
	rdb *redis.Client
}

func NewExportLimiter(rdb *redis.Client) *ExportLimiter {
	return &ExportLimiter{rdb: rdb}
}

// Allow 原子自增 + 设 TTL。超出 limit 时返回 (false, 剩余秒数)。
// Redis 故障下不阻塞主流程,返回 (true, 0)。
func (l *ExportLimiter) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, int) {
	if l == nil || l.rdb == nil || limit <= 0 {
		return true, 0
	}
	pipe := l.rdb.TxPipeline()
	incr := pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, window)
	if _, err := pipe.Exec(ctx); err != nil {
		return true, 0
	}
	cnt := int(incr.Val())
	if cnt > limit {
		ttl, _ := l.rdb.TTL(ctx, key).Result()
		remain := int(ttl.Seconds())
		if remain <= 0 {
			remain = int(window.Seconds())
		}
		return false, remain
	}
	return true, 0
}

// SetExportLimiter 让 app 装配时注入 limiter(可选;nil 则放行)。
func (s *Service) SetExportLimiter(l *ExportLimiter) {
	s.exportLimiter = l
}

// CheckExportLimit 给 handler 在调 ExportTaskPDF / ExportDashboardPDF 之前先调一次。
// 命中限流返回 ErrRateLimited + RateLimitInfo,handler 直接返 429。
//
// scope:
//   - "task":单任务导出,key=metric:export:task:<tenant>,limit=3/min
//   - "dashboard_minute":看板报告 60s 内 1 次
//   - "dashboard_hour":  看板报告 1h 内 5 次(防止刷 LLM)
func (s *Service) CheckExportLimit(ctx context.Context, tenantID int64, scope string) (*RateLimitInfo, error) {
	if s.exportLimiter == nil {
		return nil, nil
	}
	var key string
	var limit int
	var window time.Duration
	switch scope {
	case "task":
		key = fmt.Sprintf("metric:export:task:%d", tenantID)
		limit, window = 3, time.Minute
	case "dashboard_minute":
		key = fmt.Sprintf("metric:export:dash:m:%d", tenantID)
		limit, window = 1, time.Minute
	case "dashboard_hour":
		key = fmt.Sprintf("metric:export:dash:h:%d", tenantID)
		limit, window = 5, time.Hour
	default:
		return nil, nil
	}
	ok, remain := s.exportLimiter.Allow(ctx, key, limit, window)
	if !ok {
		return &RateLimitInfo{RetryAfterSec: remain, Scope: scope}, ErrRateLimited
	}
	return nil, nil
}

// ── PDF 渲染:模板 + chromium ───────────────────────────────────────

//go:embed export_template.html
var exportTemplateHTML string

// 内置默认 logo:systemsettings.site_logo_url 为空 / 读盘失败时兜底,
// 避免模板退化成纯文字占位块。打包进二进制,不依赖部署环境文件。
//
//go:embed default_logo.png
var defaultLogoBytes []byte

var (
	defaultLogoDataURIOnce sync.Once
	defaultLogoDataURI     string
)

// getDefaultLogoDataURI 返回内置 logo 的 data URI(只算一次)。
func getDefaultLogoDataURI() string {
	defaultLogoDataURIOnce.Do(func() {
		if len(defaultLogoBytes) == 0 {
			return
		}
		defaultLogoDataURI = "data:image/png;base64," + base64.StdEncoding.EncodeToString(defaultLogoBytes)
	})
	return defaultLogoDataURI
}

var (
	exportTmpl     *htmltmpl.Template
	exportTmplOnce sync.Once
	exportTmplErr  error
)

func getExportTemplate() (*htmltmpl.Template, error) {
	exportTmplOnce.Do(func() {
		funcs := htmltmpl.FuncMap{
			"safehtml": func(s string) htmltmpl.HTML { return htmltmpl.HTML(s) },
			"pct": func(f float64) string {
				return fmt.Sprintf("%d%%", int(f*100+0.5))
			},
			"barwidth": func(value, max int) string {
				if max <= 0 {
					return "0%"
				}
				v := float64(value) / float64(max) * 100
				if v > 100 {
					v = 100
				}
				return fmt.Sprintf("%.1f%%", v)
			},
			"add": func(a, b int) int { return a + b },
		}
		exportTmpl, exportTmplErr = htmltmpl.New("export").Funcs(funcs).Parse(exportTemplateHTML)
	})
	return exportTmpl, exportTmplErr
}

// ReportPDFContext 注入模板的所有数据。
type ReportPDFContext struct {
	SiteName       string
	LogoDataURI    string
	ContactInfo    string
	GeneratedAt    string
	BrandName      string
	TaskName       string
	Region         string
	Kind           string // task / dashboard
	OverallScore   int
	Grade          string
	GradeHint      string
	Dimensions     []ReportPDFDimension
	PlatformBars   []ReportPDFPlatformBar
	Sentiment      ReportPDFSentiment
	SentimentTotal int
	Suggestions    []ReportPDFSuggestion
	MonthlyTrend   []ReportPDFMonthRow
	Stats          []ReportPDFKPI
	Competitors    []ReportPDFCompetitor
	SummaryHTML    string
	// SummarySections 按 ## 章节拆分后的 AI 报告 — 每个章节单独成卡片,
	// 防止单一超长卡片跨页时出现"半页空白 + 下页接续"的视觉断层。
	// 优先于 SummaryHTML;两者都为空时不渲染 AI 报告段落。
	SummarySections  []ReportPDFSummarySection
	Subtitle         string
	CopyrightLine    string
	MaxPlatformTotal int // 模板里给柱图算宽度用
	// 口径统一四维(仅任务报告填充;dashboard PDF 留空,模板 {{if}} 跳过):
	RankRows      []ReportPDFRankRow
	RankTop1Rate  string
	RankMentioned int
	RecRows       []ReportPDFRecRow
	RecTotal      int
	Citations     []ReportPDFCitation
	Attributes    []ReportPDFAttribute
}

type ReportPDFRankRow struct {
	Label string
	Count int
}
type ReportPDFRecRow struct {
	Label string
	Count int
	Pct   string
}
type ReportPDFCitation struct {
	Source string
	Count  int
	Share  string
}
type ReportPDFAttribute struct {
	Word   string
	Weight int
}

type ReportPDFSummarySection struct {
	Title string // 章节标题(## 后面的文字);为空时模板用默认 fallback
	HTML  string // 章节正文渲染后的 HTML
}

type ReportPDFDimension struct {
	Name  string
	Score int
	Count int // 0=本轮未覆盖(score 不参与最高/最低维度计算)
}
type ReportPDFPlatformBar struct {
	Name     string
	Total    int
	Hits     int
	Rate     float64
	BarColor string
}
type ReportPDFSentiment struct {
	Positive int
	Neutral  int
	Negative int
}
type ReportPDFSuggestion struct {
	Title    string
	Detail   string
	Priority string
}
type ReportPDFMonthRow struct {
	Month  string
	Done   int
	Failed int
}
type ReportPDFKPI struct {
	Label string
	Value string
	Sub   string
}
type ReportPDFCompetitor struct {
	Name    string
	Count   int
	Share   string
	AvgRank string
}

func renderHTML(ctx *ReportPDFContext) (string, error) {
	tmpl, err := getExportTemplate()
	if err != nil {
		return "", fmt.Errorf("parse pdf template: %w", err)
	}
	// 算 max 给柱图宽度用
	if len(ctx.PlatformBars) > 0 {
		max := 0
		for _, b := range ctx.PlatformBars {
			if b.Total > max {
				max = b.Total
			}
		}
		ctx.MaxPlatformTotal = max
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, ctx); err != nil {
		return "", fmt.Errorf("execute pdf template: %w", err)
	}
	return buf.String(), nil
}

// pdfFooterTemplate 构造 chromium PrintToPDF 的页脚模板(每页底部页码 + 出品方品牌)。
//
// chromium 页眉/页脚模板约束:① 只认内联样式(无外部 CSS);② 必须显式给 font-size(默认 0=不可见);
// ③ 特殊 class .pageNumber/.totalPages 由 chromium 注入当前页码/总页数;④ 渲染在物理页边距内。
// siteName 经 html.EscapeString 转义防注入;白标场景下随租户品牌变量化(绝不硬编码平台名)。
func pdfFooterTemplate(siteName string) string {
	brand := html.EscapeString(strings.TrimSpace(siteName))
	// 白标铁律2:页脚只用按归属解析出来的 siteName(白标品牌),绝不再拼接任何固定产品品牌词。
	// 无白标品牌时回退到中性品类词(非品牌),避免泄漏平台产品名。
	left := brand
	if left == "" {
		left = "AI 可见度监测"
	}
	return `<div style="width:100%;font-size:8px;color:#939EB0;font-family:'Microsoft YaHei','PingFang SC',sans-serif;padding:0 0.4in;display:flex;align-items:center;justify-content:space-between;-webkit-print-color-adjust:exact;print-color-adjust:exact;">` +
		`<span style="letter-spacing:0.4px;">` + left + `</span>` +
		`<span style="letter-spacing:0.4px;">第 <span class="pageNumber"></span> / <span class="totalPages"></span> 页</span>` +
		`</div>`
}

// renderPDFFromHTML 用 rod 临时 page + Page.PDF 把 HTML 转 PDF。siteName 注入每页页脚的页码栏(白标)。
func (s *Service) renderPDFFromHTML(ctx context.Context, htmlContent, siteName string) ([]byte, error) {
	if s.browser == nil || !s.browser.Available() {
		return nil, errors.New("browser unavailable")
	}
	page, err := s.browser.NewPage()
	if err != nil {
		return nil, fmt.Errorf("new page: %w", err)
	}
	defer func() { _ = page.Close() }()

	page = page.Context(ctx)

	// PageSetDocumentContent 需要 frameID — 取主 frame
	tree, err := proto.PageGetFrameTree{}.Call(page)
	if err != nil {
		return nil, fmt.Errorf("get frame tree: %w", err)
	}
	if err := (proto.PageSetDocumentContent{
		FrameID: tree.FrameTree.Frame.ID,
		HTML:    htmlContent,
	}).Call(page); err != nil {
		return nil, fmt.Errorf("set document content: %w", err)
	}

	// 等加载稳定:WaitLoad 走 domcontentloaded;额外 250ms 给字体回退
	waitCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	_ = page.Context(waitCtx).WaitLoad()
	select {
	case <-time.After(250 * time.Millisecond):
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	// 页面四边距改由模板 CSS @page margin 统一控制(chromium 中 CSS @page margin 会覆盖这里的
	// MarginTop/Left/Right —— 此前模板 @page{margin:0} 正是把这些参数盖成 0,才导致第 2 页起卡片贴顶)。
	// 故这里顶/左/右归零,把内容边距完全交给 CSS @page(0.7"/0.4"),避免两套边距叠加或互相打架;
	// 仅保留 MarginBottom 给 chromium 页脚(页码栏)预留物理底带,与 @page 底边距 0.55" 对齐、不压正文。
	stream, err := page.PDF(&proto.PagePrintToPDF{
		PrintBackground:   true,
		PaperWidth:        floatPtr(8.27), // A4 inches
		PaperHeight:       floatPtr(11.69),
		MarginTop:         floatPtr(0),
		MarginBottom:      floatPtr(0.55), // 给 chromium 页脚(页码栏)预留底带,与 CSS @page 底边距一致
		MarginLeft:        floatPtr(0),
		MarginRight:       floatPtr(0),
		PreferCSSPageSize: false,
		// 每页底部页码栏(出品方品牌 + 第 N / M 页)。HeaderTemplate 给空 span 抑制 chromium 默认页眉
		// (否则会自动渲染日期/标题)。footer 模板见 pdfFooterTemplate 的 chromium 约束说明。
		DisplayHeaderFooter: true,
		HeaderTemplate:      `<span></span>`,
		FooterTemplate:      pdfFooterTemplate(siteName),
	})
	if err != nil {
		return nil, fmt.Errorf("page.PDF: %w", err)
	}
	defer stream.Close()

	var buf bytes.Buffer
	chunk := make([]byte, 32*1024)
	for {
		n, rerr := stream.Read(chunk)
		if n > 0 {
			buf.Write(chunk[:n])
		}
		if rerr != nil {
			break
		}
	}
	return buf.Bytes(), nil
}

func floatPtr(f float64) *float64 { return &f }

// mapUploadsWebPathToDisk 把 logo 的对外 web 路径(uploadsPublicBase 前缀,如 "/uploads/branding/x.png")
// 映射为磁盘真实路径(uploadsDir + 相对部分)。非该前缀 / 未注入 uploadsDir 时返回空串(调用方维持原值)。
//
// 安全:拒绝任何含 ".." 的相对部分,杜绝目录穿越(logo 相对路径由系统生成,正常不含 ..)。
func (s *Service) mapUploadsWebPathToDisk(webPath string) string {
	if s.uploadsDir == "" || s.uploadsPublicBase == "" {
		return ""
	}
	p := webPath
	// 去掉可能的查询串 / 锚点(logo 一般没有,防御性处理)。
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	prefix := s.uploadsPublicBase + "/" // 如 "/uploads/"
	if !strings.HasPrefix(p, prefix) {
		return ""
	}
	rel := strings.TrimPrefix(p, prefix)
	if rel == "" || strings.Contains(rel, "..") {
		return ""
	}
	return filepath.Join(s.uploadsDir, filepath.FromSlash(rel))
}

// resolveLogoDataURI 把 systemsettings.site_logo_url 转 base64 data URI。
//
// 优先级:
//  1. http(s) URL:发短超时 GET 下载(≤2MB),按 Content-Type 推断 MIME
//  2. uploads web 路径(如 /uploads/branding/x.png):映射回磁盘真实文件读盘
//  3. 其它本地路径:按字面读盘
//  4. 任何一步失败:回落到内置 default_logo.png(打包进二进制,不会破图)
//
// 嵌入 base64 而非透传 URL 的原因:chromium 离线渲染 PDF 时无法跨域,
// 直接 <img src="https://..."> 会渲染为 broken image 占位。
func (s *Service) resolveLogoDataURI(logoURL string) string {
	logoURL = strings.TrimSpace(logoURL)
	if logoURL == "" {
		return getDefaultLogoDataURI()
	}
	if strings.HasPrefix(logoURL, "http://") || strings.HasPrefix(logoURL, "https://") {
		if uri := fetchRemoteLogoDataURI(logoURL); uri != "" {
			return uri
		}
		return getDefaultLogoDataURI()
	}
	// 上传的 logo 落库的是对外 web 路径(如 "/uploads/branding/x.png"),并非磁盘路径。
	// 先把它映射回磁盘真实文件;否则按字面 os.ReadFile("/uploads/...") 必失败而回落默认 logo,
	// 导致代理/平台上传的 logo 进不了 PDF。映射不命中(非 uploads 前缀)时维持原值按字面读。
	path := logoURL
	if mapped := s.mapUploadsWebPathToDisk(logoURL); mapped != "" {
		path = mapped
	} else if !strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "./") {
		path = "./" + path
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return getDefaultLogoDataURI()
	}
	// magic bytes 校验:本地文件可能被错配成非图片(如 .txt / .md),
	// 直接编码会让前端渲染破图,这里识别失败统一走兜底。
	mime := detectImageMime(data)
	if mime == "" {
		return getDefaultLogoDataURI()
	}
	return fmt.Sprintf("data:%s;base64,%s", mime, base64.StdEncoding.EncodeToString(data))
}

// fetchRemoteLogoDataURI 拉取 http(s) logo,失败/超大/非图片都返回空(由调用方走兜底)。
func fetchRemoteLogoDataURI(url string) string {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return ""
	}
	resp, err := logoHTTPClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}
	// io.LimitReader + 多读 1 字节判断是否超出上限
	reader := io.LimitReader(resp.Body, logoMaxBytes+1)
	data, err := io.ReadAll(reader)
	if err != nil || len(data) == 0 || len(data) > logoMaxBytes {
		return ""
	}
	// 通过 magic bytes 校验数据真是图片 — Content-Type 头不可信,
	// 用户可能把 HTML 登录页 / JSON 错配为 logo URL,直接编码会破图。
	mime := detectImageMime(data)
	if mime == "" {
		return ""
	}
	return fmt.Sprintf("data:%s;base64,%s", mime, base64.StdEncoding.EncodeToString(data))
}

// detectImageMime 通过文件头 magic bytes 推断 MIME。
// 未识别为已知图片格式返回 "" — 调用方据此走兜底,避免破图。
func detectImageMime(data []byte) string {
	if len(data) < 4 {
		return ""
	}
	switch {
	case bytes.HasPrefix(data, []byte{0x89, 0x50, 0x4E, 0x47}):
		return "image/png"
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		return "image/jpeg"
	case bytes.HasPrefix(data, []byte{0x47, 0x49, 0x46, 0x38}):
		return "image/gif"
	case len(data) >= 12 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	}
	// SVG 是文本,扫开头 256 字节找 "<svg"
	head := data
	if len(head) > 256 {
		head = head[:256]
	}
	lower := bytes.ToLower(bytes.TrimSpace(head))
	if bytes.HasPrefix(lower, []byte("<svg")) || (bytes.HasPrefix(lower, []byte("<?xml")) && bytes.Contains(lower, []byte("<svg"))) {
		return "image/svg+xml"
	}
	return ""
}

// ── 单任务 PDF 导出 ──────────────────────────────────────────────

type ExportTaskPDFInput struct {
	TenantID    int64
	TaskID      int64
	SiteName    string
	LogoURL     string
	ContactInfo string
}

func (s *Service) ExportTaskPDF(ctx context.Context, in ExportTaskPDFInput) ([]byte, error) {
	detail, err := s.GetTaskDetail(ctx, in.TenantID, in.TaskID)
	if err != nil {
		return nil, err
	}
	if detail.Report == nil {
		return nil, ErrNotFound
	}
	rdata, err := decodeReportForPDF(detail.Report)
	if err != nil {
		return nil, fmt.Errorf("decode report: %w", err)
	}
	siteName := in.SiteName
	if siteName == "" {
		siteName = NeutralPublisher
	}
	grade, gradeHint := scoreGrade(detail.Report.OverallScore)
	pctx := &ReportPDFContext{
		Kind:           "task",
		SiteName:       siteName,
		LogoDataURI:    s.resolveLogoDataURI(in.LogoURL),
		ContactInfo:    in.ContactInfo,
		GeneratedAt:    time.Now().Format("2006-01-02 15:04"),
		BrandName:      detail.Task.BrandName,
		TaskName:       detail.Task.Name,
		Region:         detail.Task.Region,
		OverallScore:   detail.Report.OverallScore,
		Grade:          grade,
		GradeHint:      gradeHint,
		Dimensions:     rdata.Dimensions,
		PlatformBars:   rdata.PlatformBars,
		Sentiment:      rdata.Sentiment,
		SentimentTotal: rdata.SentimentTotal,
		Suggestions:    rdata.Suggestions,
		Competitors:    rdata.Competitors,
		RankRows:       rdata.RankRows,
		RankTop1Rate:   rdata.RankTop1Rate,
		RankMentioned:  rdata.RankMentioned,
		RecRows:        rdata.RecRows,
		RecTotal:       rdata.RecTotal,
		Citations:      rdata.Citations,
		Attributes:     rdata.Attributes,
		SummaryHTML:    markdownToSafeHTML(detail.Report.SummaryMD),
		Subtitle:       buildSubtitle(detail.Task.BrandName, detail.Task.ProductDescription, detail.Task.Region),
		CopyrightLine:  fmt.Sprintf("© %d %s · 报告由系统自动生成,仅供企业内部参考。", time.Now().Year(), siteName),
	}
	htmlStr, err := renderHTML(pctx)
	if err != nil {
		return nil, err
	}
	pdfCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	return s.renderPDFFromHTML(pdfCtx, htmlStr, siteName)
}

// ── 效果看板 AI 总报告 ────────────────────────────────────────────

type ExportDashboardPDFInput struct {
	TenantID    int64
	Scope       string
	Focus       []string
	UserNote    string
	SiteName    string
	LogoURL     string
	ContactInfo string
}

func (s *Service) ExportDashboardPDF(ctx context.Context, in ExportDashboardPDFInput) ([]byte, error) {
	summary, err := s.GetDashboardSummary(ctx, in.TenantID)
	if err != nil {
		return nil, fmt.Errorf("dashboard summary: %w", err)
	}
	if summary.TotalTasks <= 0 {
		return nil, ErrNotFound
	}
	brandName := ""
	if s.tenants != nil {
		if t, _ := s.tenants.Get(in.TenantID); t != nil {
			brandName = t.Name
		}
	}
	summaryMD := s.aiDashboardSummary(ctx, in, summary, brandName)

	platformBars := make([]ReportPDFPlatformBar, 0, len(summary.PlatformMentions))
	for _, b := range summary.PlatformMentions {
		platformBars = append(platformBars, ReportPDFPlatformBar{
			Name:     platformDisplayName(b.PlatformCode),
			Total:    b.TotalQueries,
			Hits:     b.BrandHits,
			Rate:     b.Rate,
			BarColor: platformColor(b.PlatformCode),
		})
	}
	monthly := make([]ReportPDFMonthRow, 0, len(summary.MonthlyTrend))
	for _, m := range summary.MonthlyTrend {
		monthly = append(monthly, ReportPDFMonthRow{Month: m.YearMonth, Done: m.Done, Failed: m.Failed})
	}
	// "全部综合分" 与 portal KPI 保持一致(按 query 数加权平均);
	// "品牌曝光率" 副标对齐新口径(分母 = 推荐场景询问数)。
	overallScoreSub := "尚未完成任何任务"
	if summary.ScoredTasks > 0 {
		overallScoreSub = fmt.Sprintf("%d 个任务加权平均", summary.ScoredTasks)
	}
	exposureSub := "命中 / 推荐场景询问"
	if summary.RelevantQueries > 0 {
		exposureSub = fmt.Sprintf("推荐场景询问 %d 次", summary.RelevantQueries)
	}
	stats := []ReportPDFKPI{
		{Label: "累计任务", Value: fmt.Sprintf("%d", summary.TotalTasks), Sub: "全部测效果任务"},
		{Label: "已完成", Value: fmt.Sprintf("%d", summary.DoneTasks), Sub: fmt.Sprintf("运行中 %d", summary.RunningTasks)},
		{Label: "综合分", Value: latestScoreLabel(summary.OverallScoreAvg), Sub: overallScoreSub},
		{Label: "品牌曝光率", Value: fmt.Sprintf("%d%%", int(summary.BrandExposureRate*100+0.5)), Sub: exposureSub},
		{Label: "覆盖平台", Value: fmt.Sprintf("%d", summary.PlatformCount), Sub: "有曝光的 AI 平台"},
	}
	siteName := in.SiteName
	if siteName == "" {
		siteName = NeutralPublisher
	}
	pctx := &ReportPDFContext{
		Kind:           "dashboard",
		SiteName:       siteName,
		LogoDataURI:    s.resolveLogoDataURI(in.LogoURL),
		ContactInfo:    in.ContactInfo,
		GeneratedAt:    time.Now().Format("2006-01-02 15:04"),
		BrandName:      brandName,
		TaskName:       "效果看板 · AI 总报告",
		Subtitle:       buildDashboardSubtitle(in.Scope, in.UserNote),
		PlatformBars:   platformBars,
		Sentiment:      ReportPDFSentiment{Positive: summary.Sentiment.Positive, Neutral: summary.Sentiment.Neutral, Negative: summary.Sentiment.Negative},
		SentimentTotal: summary.Sentiment.Positive + summary.Sentiment.Neutral + summary.Sentiment.Negative,
		MonthlyTrend:   monthly,
		Stats:          stats,
		// 看板 AI 报告按 ## 章节拆 — 每章节独立卡片,避免单一超长卡片跨页留白
		SummarySections: splitMarkdownSections(summaryMD),
		CopyrightLine:   fmt.Sprintf("© %d %s · 本报告由 AI 基于您的看板数据自动生成,仅供经营决策参考。", time.Now().Year(), siteName),
	}
	htmlStr, err := renderHTML(pctx)
	if err != nil {
		return nil, err
	}
	pdfCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	return s.renderPDFFromHTML(pdfCtx, htmlStr, siteName)
}

func latestScoreLabel(score int) string {
	if score <= 0 {
		return "—"
	}
	return fmt.Sprintf("%d / 100", score)
}

func (s *Service) aiDashboardSummary(ctx context.Context, in ExportDashboardPDFInput, sum *DashboardSummary, brand string) string {
	if s.llm == nil {
		return fallbackDashboardSummary(sum, brand)
	}
	// 在调 LLM 前先拉一批任务级精简报告 — 直接拿 summary 给的聚合数据太"宏观",
	// 模型只能写两段套话,无法产出有内容的总报告。
	briefs := s.collectTaskBriefs(ctx, in.TenantID)
	prompt := buildDashboardAIPrompt(in, sum, brand, briefs)
	llmCtx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	resp, err := s.llm.Completion(llmCtx, domainllm.ChatReq{
		TenantID: in.TenantID,
		Messages: []infrallm.Message{
			{Role: "system", Content: "你是一名资深品牌 AI 可见度(生成式引擎优化)分析顾问。基于用户提供的看板数据与各任务的精简报告,撰写一份结构完整、洞察具体的中文综合报告;**只输出 Markdown,不要附加任何解释或代码块**,且不得出现任何产品品牌缩写或模型/token 等内部技术词。"},
			{Role: "user", Content: prompt},
		},
		Temperature: 0.5,
		// 0=按 provider 配置的输出上限走(看板报告要求 ≥1200 字 + 多章节,靠所选模型配置的上限给足)。
		MaxTokens: 0,
	})
	if err != nil {
		s.log.Warn("metric: AI dashboard report fallback", zap.Error(err))
		return fallbackDashboardSummary(sum, brand)
	}
	text := extractLLMText(resp)
	if strings.TrimSpace(text) == "" {
		return fallbackDashboardSummary(sum, brand)
	}
	// 铁律1:看板综合报告的 LLM 文本同样做确定性脱敏后再渲染进 PDF / 门户(prompt 软约束之外的硬兜底)。
	return scrubLLMSensitive(text)
}

func extractLLMText(resp *infrallm.ChatResponse) string {
	if resp == nil || len(resp.Choices) == 0 {
		return ""
	}
	switch v := resp.Choices[0].Message.Content.(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", v)
	}
}

// taskBrief 单个任务的"喂给 LLM"精简快照。
//
// 设计原则:让 LLM 写总报告时能"看到具体任务",但不爆 prompt:
//   - 维度只取最高 + 最低各 1 条(揭示优劣短板)
//   - 平台命中只列 Top 3(避免长尾噪声)
//   - 建议只取 1 条(高优先级优先);太多会让总报告抄建议
//   - SummaryHead 截 120 字,反映 LLM 对该任务原文的判断
type taskBrief struct {
	Name          string
	BrandName     string
	Region        string
	OverallScore  int
	Grade         string
	BestDim       string
	BestScore     int
	WorstDim      string
	WorstScore    int
	PlatformTops  []string
	Sentiment     ReportPDFSentiment
	TopSuggest    string
	TopCompetitor string
	SummaryHead   string
}

// collectTaskBriefs 取该租户最近 30 个已完成任务,每个生成 ~150 字的精简快照。
// 失败的任务全部跳过(没报告)。返回空切片时 prompt 会自动省略对应段落。
func (s *Service) collectTaskBriefs(ctx context.Context, tenantID int64) []taskBrief {
	const maxTasks = 30
	tasks, _, err := s.repo.ListTasks(ctx, ListTaskOpts{
		TenantID: tenantID,
		Status:   TaskStatusDone,
		Page:     1,
		PageSize: maxTasks,
	})
	if err != nil || len(tasks) == 0 {
		return nil
	}
	out := make([]taskBrief, 0, len(tasks))
	for _, t := range tasks {
		rep, err := s.repo.GetReport(ctx, t.ID)
		if err != nil || rep == nil {
			continue
		}
		data, err := decodeReportForPDF(rep)
		if err != nil {
			continue
		}
		grade, _ := scoreGrade(rep.OverallScore)
		brief := taskBrief{
			Name:         t.Name,
			BrandName:    t.BrandName,
			Region:       t.Region,
			OverallScore: rep.OverallScore,
			Grade:        grade,
			Sentiment:    data.Sentiment,
			SummaryHead:  truncateText(stripMarkdown(rep.SummaryMD), 120),
		}
		// 最高 / 最低维度:只在【真实覆盖维度 count>0】间计算,未覆盖维度(score=0)不参与,
		// 避免把一个本轮根本没测的维度报成"最弱维度"(F2a 固定10维后未覆盖维恒占一轴 score=0)。
		// 旧报告无 count 字段(全 0):退回全量计算,保持原行为(hasCount=false)。
		hasCount := false
		for i := range data.Dimensions {
			if data.Dimensions[i].Count > 0 {
				hasCount = true
				break
			}
		}
		var best, worst *ReportPDFDimension
		for i := range data.Dimensions {
			d := &data.Dimensions[i]
			if hasCount && d.Count == 0 {
				continue // 新报告:跳过未覆盖维度
			}
			if best == nil || d.Score > best.Score {
				best = d
			}
			if worst == nil || d.Score < worst.Score {
				worst = d
			}
		}
		if best != nil {
			brief.BestDim, brief.BestScore = best.Name, best.Score
			if worst != nil && worst.Name != best.Name {
				brief.WorstDim, brief.WorstScore = worst.Name, worst.Score
			}
		}
		// Top 3 平台命中
		if len(data.PlatformBars) > 0 {
			bars := append([]ReportPDFPlatformBar(nil), data.PlatformBars...)
			// 按 hit 数降序;hits 相同按 rate 降序
			for i := 1; i < len(bars); i++ {
				for j := i; j > 0; j-- {
					if bars[j].Hits > bars[j-1].Hits ||
						(bars[j].Hits == bars[j-1].Hits && bars[j].Rate > bars[j-1].Rate) {
						bars[j], bars[j-1] = bars[j-1], bars[j]
						continue
					}
					break
				}
			}
			limit := min(len(bars), 3)
			for i := range limit {
				b := bars[i]
				brief.PlatformTops = append(brief.PlatformTops,
					fmt.Sprintf("%s %d/%d(%.0f%%)", b.Name, b.Hits, b.Total, b.Rate*100))
			}
		}
		// 顶部建议(优先 high)
		if len(data.Suggestions) > 0 {
			pick := data.Suggestions[0]
			for _, sg := range data.Suggestions {
				if sg.Priority == "高优先级" {
					pick = sg
					break
				}
			}
			brief.TopSuggest = truncateText(pick.Title, 40)
		}
		// 头号竞品
		if len(data.Competitors) > 0 {
			brief.TopCompetitor = fmt.Sprintf("%s(%d 次)", data.Competitors[0].Name, data.Competitors[0].Count)
		}
		out = append(out, brief)
	}
	return out
}

func truncateText(s string, n int) string {
	s = strings.TrimSpace(s)
	if s == "" || n <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}

// stripMarkdown 去掉 markdown 标题 / 列表标记 / 加粗,只留可读文本。
// 用在喂给 LLM 的精简快照里 — 不需要排版,只需要原意。
func stripMarkdown(s string) string {
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	var out []string
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		// 跳过 markdown 表格 / 分隔行
		if strings.HasPrefix(t, "|") || strings.HasPrefix(t, "---") {
			continue
		}
		for strings.HasPrefix(t, "#") || strings.HasPrefix(t, "-") || strings.HasPrefix(t, "*") {
			t = strings.TrimSpace(t[1:])
		}
		t = strings.ReplaceAll(t, "**", "")
		t = strings.ReplaceAll(t, "`", "")
		if t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, " ")
}

func buildDashboardAIPrompt(in ExportDashboardPDFInput, sum *DashboardSummary, brand string, briefs []taskBrief) string {
	var sb strings.Builder
	sb.WriteString("请基于以下「测效果」看板数据与各任务精简报告,为企业撰写一份品牌 AI 可见度综合分析报告。\n\n")
	if brand != "" {
		sb.WriteString("【企业品牌】" + brand + "\n")
	}
	if in.Scope == "all" {
		sb.WriteString("【时间范围】全部历史数据\n")
	} else {
		sb.WriteString("【时间范围】近期(默认最近 30 天为重点)\n")
	}
	if len(in.Focus) > 0 {
		sb.WriteString("【重点关注】" + strings.Join(in.Focus, "、") + "\n")
	}
	if strings.TrimSpace(in.UserNote) != "" {
		sb.WriteString("【附加说明】" + in.UserNote + "\n")
	}
	sb.WriteString("\n【看板聚合数据】\n")
	sb.WriteString(fmt.Sprintf("- 累计任务:%d (已完成 %d,运行中 %d)\n", sum.TotalTasks, sum.DoneTasks, sum.RunningTasks))
	sb.WriteString(fmt.Sprintf("- 综合分(加权):%d / 100\n", sum.OverallScoreAvg))
	sb.WriteString(fmt.Sprintf("- 最新综合分:%d\n", sum.LatestScore))
	sb.WriteString(fmt.Sprintf("- 品牌曝光率:%.1f%% (相关询问 %d / 全部询问 %d)\n",
		sum.BrandExposureRate*100, sum.RelevantQueries, sum.TotalQueries))
	sb.WriteString(fmt.Sprintf("- 覆盖平台:%d\n", sum.PlatformCount))
	if len(sum.PlatformMentions) > 0 {
		sb.WriteString("- 各平台曝光:\n")
		for _, b := range sum.PlatformMentions {
			sb.WriteString(fmt.Sprintf("  · %s 询问 %d / 命中 %d (%.0f%%)\n",
				platformDisplayName(b.PlatformCode), b.TotalQueries, b.BrandHits, b.Rate*100))
		}
	}
	total := sum.Sentiment.Positive + sum.Sentiment.Neutral + sum.Sentiment.Negative
	if total > 0 {
		sb.WriteString(fmt.Sprintf("- 累计情感:正面 %d / 中性 %d / 负面 %d\n",
			sum.Sentiment.Positive, sum.Sentiment.Neutral, sum.Sentiment.Negative))
	}
	if len(sum.MonthlyTrend) > 0 {
		sb.WriteString("- 月度任务趋势:\n")
		for _, m := range sum.MonthlyTrend {
			sb.WriteString(fmt.Sprintf("  · %s 完成 %d / 失败 %d\n", m.YearMonth, m.Done, m.Failed))
		}
	}

	if len(briefs) > 0 {
		sb.WriteString(fmt.Sprintf("\n【任务级精简报告(近 %d 个已完成任务)】\n", len(briefs)))
		for i, b := range briefs {
			sb.WriteString(fmt.Sprintf("\n%d. %s", i+1, b.Name))
			if b.BrandName != "" {
				sb.WriteString(" · " + b.BrandName)
			}
			if b.Region != "" {
				sb.WriteString(" · " + b.Region)
			}
			sb.WriteString("\n")
			sb.WriteString(fmt.Sprintf("   - 综合分:%d (%s)\n", b.OverallScore, b.Grade))
			if b.BestDim != "" {
				sb.WriteString(fmt.Sprintf("   - 最强维度:%s %d", b.BestDim, b.BestScore))
				if b.WorstDim != "" {
					sb.WriteString(fmt.Sprintf(";最弱维度:%s %d", b.WorstDim, b.WorstScore))
				}
				sb.WriteString("\n")
			}
			if len(b.PlatformTops) > 0 {
				sb.WriteString("   - Top 平台:" + strings.Join(b.PlatformTops, "、") + "\n")
			}
			st := b.Sentiment.Positive + b.Sentiment.Neutral + b.Sentiment.Negative
			if st > 0 {
				sb.WriteString(fmt.Sprintf("   - 情感:正 %d / 中 %d / 负 %d\n",
					b.Sentiment.Positive, b.Sentiment.Neutral, b.Sentiment.Negative))
			}
			if b.TopCompetitor != "" {
				sb.WriteString("   - 头号竞品:" + b.TopCompetitor + "\n")
			}
			if b.TopSuggest != "" {
				sb.WriteString("   - 关键建议:" + b.TopSuggest + "\n")
			}
			if b.SummaryHead != "" {
				sb.WriteString("   - 报告摘要:" + b.SummaryHead + "\n")
			}
		}
	}

	sb.WriteString("\n【报告结构要求】\n")
	sb.WriteString("1. ## 概览结论:一段话(80-150 字)总结整体 AI 可见度表现;\n")
	sb.WriteString("2. ## 关键发现:4-6 条,每条引用具体任务/平台/数字佐证(必须出现真实任务名或品牌);\n")
	sb.WriteString("3. ## 平台表现解读:对每个被覆盖的平台单独点评(高曝光、低曝光分别说);\n")
	sb.WriteString("4. ## 任务亮点与短板:挑出综合分最高与最低的任务并解释原因;\n")
	sb.WriteString("5. ## 舆情倾向与风险提示:基于累计情感与单任务情感分布;\n")
	sb.WriteString("6. ## 优化建议:5-7 条,按优先级排序,每条给出具体可执行动作(如\"补足 X 平台内容\"、\"针对 Y 维度增加 Z 类素材\");\n")
	sb.WriteString("\n硬性要求:\n")
	sb.WriteString("- 必须引用上面【任务级精简报告】里的真实任务名 / 综合分 / 平台命中率;不要凭空编造。\n")
	sb.WriteString("- 输出长度不少于 1200 中文字。\n")
	sb.WriteString("- 仅输出 Markdown 正文,使用 ## / ### 作章节,不要用代码块包裹整篇内容。\n")
	return sb.String()
}

func fallbackDashboardSummary(sum *DashboardSummary, brand string) string {
	var sb strings.Builder
	sb.WriteString("## 报告概要\n\n")
	if brand != "" {
		sb.WriteString(fmt.Sprintf("本报告基于「%s」的测效果累计数据自动汇总。\n\n", brand))
	} else {
		sb.WriteString("本报告基于您的测效果累计数据自动汇总。\n\n")
	}
	sb.WriteString("## 关键指标\n\n")
	sb.WriteString(fmt.Sprintf("- 累计任务:%d 个,已完成 %d 个,运行中 %d 个\n", sum.TotalTasks, sum.DoneTasks, sum.RunningTasks))
	sb.WriteString(fmt.Sprintf("- 最新综合分:%d / 100\n", sum.LatestScore))
	sb.WriteString(fmt.Sprintf("- 品牌曝光率:%.1f%%\n", sum.BrandExposureRate*100))
	sb.WriteString(fmt.Sprintf("- 覆盖平台:%d 个\n\n", sum.PlatformCount))
	sb.WriteString("## 建议\n\n")
	sb.WriteString("- 持续运营内容并扩大覆盖维度;\n")
	sb.WriteString("- 关注暂未提及品牌的 AI 平台,补足 AI 可见度内容缺口;\n")
	sb.WriteString("- 留意月度任务的失败比例,排查账号 / 代理稳定性。\n")
	return sb.String()
}

func buildSubtitle(brand, product, region string) string {
	parts := []string{}
	if brand != "" {
		parts = append(parts, brand)
	}
	if region != "" {
		parts = append(parts, region)
	}
	if product != "" {
		parts = append(parts, product)
	}
	return strings.Join(parts, " · ")
}

func buildDashboardSubtitle(scope, note string) string {
	scopeLabel := "近期数据"
	if scope == "all" {
		scopeLabel = "全部历史数据"
	}
	if strings.TrimSpace(note) != "" {
		return scopeLabel + " · " + note
	}
	return scopeLabel
}

// ── 辅助 ──────────────────────────────────────────────────────────

func scoreGrade(score int) (string, string) {
	switch {
	case score >= 85:
		return "优秀", "品牌曝光突出,继续保持当前内容策略。"
	case score >= 70:
		return "良好", "整体表现稳定,部分维度仍有提升空间。"
	case score >= 50:
		return "一般", "存在明显短板,建议优先补足低分维度。"
	default:
		return "待改进", "曝光不足,需要系统性 AI 可见度内容投入。"
	}
}

func platformDisplayName(code string) string {
	m := map[string]string{
		"doubao":          "豆包",
		"deepseek":        "DeepSeek",
		"tencent_yuanbao": "腾讯元宝",
		"wenxin":          "文心一言",
		"qianwen":         "通义千问",
		"kimi":            "Kimi",
		"z_ai":            "Z.ai",
		"baidu_ai":        "百度 AI",
		"douyin_ai":       "抖音 AI",
		"quark_ai":        "夸克 AI",
		"nano_ai":         "纳米 AI",
		"xunfei_xinghuo":  "讯飞星火",
	}
	if name, ok := m[code]; ok {
		return name
	}
	return code
}

func platformColor(code string) string {
	m := map[string]string{
		"doubao":          "#FF7F00",
		"deepseek":        "#4F46E5",
		"tencent_yuanbao": "#0086FF",
		"wenxin":          "#E54D2E",
		"qianwen":         "#7B61FF",
		"kimi":            "#1F1F1F",
		"z_ai":            "#2F5BFF",
		"baidu_ai":        "#3370FF",
		"douyin_ai":       "#000000",
		"quark_ai":        "#22A6F1",
		"nano_ai":         "#00B4D8",
		"xunfei_xinghuo":  "#FF6B35",
	}
	if c, ok := m[code]; ok {
		return c
	}
	if code == "" {
		return "#4F46E5"
	}
	palette := []string{"#7c3aed", "#06b6d4", "#f59e0b", "#10b981", "#ef4444", "#8b5cf6", "#ec4899"}
	h := 0
	for i := 0; i < len(code); i++ {
		h = (h<<5 - h) + int(code[i])
	}
	if h < 0 {
		h = -h
	}
	return palette[h%len(palette)]
}

// markdownToSafeHTML 简易 Markdown→HTML。
// 故意不引第三方:LLM 输出经 prompt 约束,只需要标题/列表/段落/加粗/表格。
//
// 表格识别:连续以 "|" 起始且至少含两个 "|" 的行视为表格;
// 若第二行是分隔行(只含 -|: 和空白)→ 首行作 thead,其余作 tbody;
// 否则全部当 tbody。空表格行(只有分隔)单独出现 → 丢弃,避免渲染空表。
func markdownToSafeHTML(md string) string {
	if strings.TrimSpace(md) == "" {
		return "<p class=\"muted\">(报告内容暂无)</p>"
	}
	var sb strings.Builder
	lines := strings.Split(md, "\n")
	inList := false
	inPara := false

	flushPara := func() {
		if inPara {
			sb.WriteString("</p>")
			inPara = false
		}
	}
	flushList := func() {
		if inList {
			sb.WriteString("</ul>")
			inList = false
		}
	}

	for i := 0; i < len(lines); i++ {
		raw := strings.TrimRight(lines[i], " \t\r")
		trim := strings.TrimSpace(raw)
		if trim == "" {
			flushPara()
			flushList()
			continue
		}
		if strings.HasPrefix(trim, "```") {
			flushPara()
			flushList()
			continue
		}

		// 表格起始?连续收集表格行,一次性渲染
		if isTableRowLine(trim) {
			flushPara()
			flushList()
			j := i
			for j < len(lines) && isTableRowLine(strings.TrimSpace(lines[j])) {
				j++
			}
			renderMarkdownTable(&sb, lines[i:j])
			i = j - 1
			continue
		}

		switch {
		case strings.HasPrefix(trim, "### "):
			flushPara()
			flushList()
			sb.WriteString("<h4>" + inlineFormat(strings.TrimPrefix(trim, "### ")) + "</h4>")
		case strings.HasPrefix(trim, "## "):
			flushPara()
			flushList()
			sb.WriteString("<h3>" + inlineFormat(strings.TrimPrefix(trim, "## ")) + "</h3>")
		case strings.HasPrefix(trim, "# "):
			flushPara()
			flushList()
			sb.WriteString("<h2>" + inlineFormat(strings.TrimPrefix(trim, "# ")) + "</h2>")
		case strings.HasPrefix(trim, "- "), strings.HasPrefix(trim, "* "), strings.HasPrefix(trim, "• "):
			flushPara()
			if !inList {
				sb.WriteString("<ul>")
				inList = true
			}
			item := strings.TrimSpace(strings.TrimLeft(trim, "-*• "))
			sb.WriteString("<li>" + inlineFormat(item) + "</li>")
		case strings.HasPrefix(trim, "---") && len(strings.Trim(trim, "-")) == 0:
			// 水平分割线
			flushPara()
			flushList()
			sb.WriteString("<hr class=\"md-hr\">")
		default:
			flushList()
			if !inPara {
				sb.WriteString("<p>")
				inPara = true
			} else {
				sb.WriteString(" ")
			}
			sb.WriteString(inlineFormat(trim))
		}
	}
	flushPara()
	flushList()
	return sb.String()
}

// splitMarkdownSections 按 "## " 一级章节把 AI 报告拆成多个 section,
// 每个 section 后续会渲染成独立的 .card,从而避免单一超长 card 跨页时
// 出现"上半页结尾 + 下半页接续"的视觉断层。
//
// 行为:
//   - 遇到 "## xxx" → flush 当前 section,开启新 section,title = xxx
//   - 遇到 "# xxx"  → 同上(LLM 偶尔会用 #;按章节看待)
//   - 其他行 → 累加到 curBody
//   - 章节内仍然支持 ### / 列表 / 表格 / 段落 — body 走 markdownToSafeHTML
//   - 空标题 + 空 body 的 section 直接跳过(模板对空数组会回落到 SummaryHTML)
//   - 全文没有 ## → 返回 1 个 title="" 的 section,模板按默认标题渲染
func splitMarkdownSections(md string) []ReportPDFSummarySection {
	if strings.TrimSpace(md) == "" {
		return nil
	}
	var (
		sections []ReportPDFSummarySection
		curTitle string
		curBody  strings.Builder
	)
	flush := func() {
		body := strings.TrimSpace(curBody.String())
		if curTitle == "" && body == "" {
			return
		}
		sections = append(sections, ReportPDFSummarySection{
			Title: curTitle,
			HTML:  markdownToSafeHTML(body),
		})
		curTitle = ""
		curBody.Reset()
	}
	for _, line := range strings.Split(md, "\n") {
		trim := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trim, "## "):
			flush()
			curTitle = strings.TrimSpace(strings.TrimPrefix(trim, "## "))
		case strings.HasPrefix(trim, "# ") && !strings.HasPrefix(trim, "## "):
			flush()
			curTitle = strings.TrimSpace(strings.TrimPrefix(trim, "# "))
		default:
			curBody.WriteString(line)
			curBody.WriteString("\n")
		}
	}
	flush()
	return sections
}

// isTableRowLine 判断一行是不是 markdown 表格行。
// 标准:左右可有空白,实际首字符是 "|",且行内至少 2 个 "|"(确保是表格而不是 OR 符)。
func isTableRowLine(s string) bool {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "|") {
		return false
	}
	count := 0
	for _, r := range t {
		if r == '|' {
			count++
			if count >= 2 {
				return true
			}
		}
	}
	return false
}

// isTableSeparator 第二行是否为 markdown 表格的列分隔行(只含 -|: 和空白)。
// 例如:|----|:--:|---:|
func isTableSeparator(s string) bool {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "|") {
		return false
	}
	hasDash := false
	for _, r := range t {
		switch r {
		case '|', '-', ':', ' ', '\t':
			if r == '-' {
				hasDash = true
			}
		default:
			return false
		}
	}
	return hasDash
}

// splitTableCells 把 "| a | b | c |" 拆成 ["a", "b", "c"]。
// 处理首尾的空 pipe;不处理转义 \| (LLM 输出几乎不会用)。
func splitTableCells(line string) []string {
	t := strings.TrimSpace(line)
	t = strings.TrimPrefix(t, "|")
	t = strings.TrimSuffix(t, "|")
	parts := strings.Split(t, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

// renderMarkdownTable 把一段 markdown 表格行渲染成 HTML <table>。
//
// rows 必须全部是 isTableRowLine == true 的行。如果第二行是分隔行 → 首行为 thead;
// 否则全部为 tbody(无 header)。
func renderMarkdownTable(sb *strings.Builder, rows []string) {
	if len(rows) == 0 {
		return
	}
	hasHeader := false
	if len(rows) >= 2 && isTableSeparator(rows[1]) {
		hasHeader = true
	}
	// 若所有非分隔行都为空白(只有竖线),直接丢弃
	hasContent := false
	for i, r := range rows {
		if hasHeader && i == 1 {
			continue
		}
		for _, c := range splitTableCells(r) {
			if strings.TrimSpace(c) != "" {
				hasContent = true
				break
			}
		}
		if hasContent {
			break
		}
	}
	if !hasContent {
		return
	}

	sb.WriteString("<table class=\"md-table\">")
	rowsToBody := rows
	if hasHeader {
		sb.WriteString("<thead><tr>")
		for _, c := range splitTableCells(rows[0]) {
			sb.WriteString("<th>")
			sb.WriteString(inlineFormat(c))
			sb.WriteString("</th>")
		}
		sb.WriteString("</tr></thead>")
		rowsToBody = rows[2:] // 跳过 header + separator
	}
	sb.WriteString("<tbody>")
	for _, r := range rowsToBody {
		cells := splitTableCells(r)
		if len(cells) == 0 {
			continue
		}
		sb.WriteString("<tr>")
		for _, c := range cells {
			sb.WriteString("<td>")
			sb.WriteString(inlineFormat(c))
			sb.WriteString("</td>")
		}
		sb.WriteString("</tr>")
	}
	sb.WriteString("</tbody></table>")
}

func inlineFormat(s string) string {
	esc := html.EscapeString(s)
	var out strings.Builder
	i := 0
	for i < len(esc) {
		if i+1 < len(esc) && esc[i] == '*' && esc[i+1] == '*' {
			end := strings.Index(esc[i+2:], "**")
			if end >= 0 {
				out.WriteString("<strong>")
				out.WriteString(esc[i+2 : i+2+end])
				out.WriteString("</strong>")
				i = i + 2 + end + 2
				continue
			}
		}
		out.WriteByte(esc[i])
		i++
	}
	return out.String()
}

// ── 报告 JSON 字段拆解 ────────────────────────────────────────────

type reportPDFData struct {
	Dimensions     []ReportPDFDimension
	PlatformBars   []ReportPDFPlatformBar
	Sentiment      ReportPDFSentiment
	SentimentTotal int
	Suggestions    []ReportPDFSuggestion
	Competitors    []ReportPDFCompetitor
	// 口径统一四维(任务报告):
	RankRows      []ReportPDFRankRow
	RankTop1Rate  string
	RankMentioned int
	RecRows       []ReportPDFRecRow
	RecTotal      int
	Citations     []ReportPDFCitation
	Attributes    []ReportPDFAttribute
}

func decodeReportForPDF(r *Report) (reportPDFData, error) {
	var out reportPDFData

	var dims []dimensionScoreDTO
	if len(r.Dimensions) > 0 {
		if err := json.Unmarshal(r.Dimensions, &dims); err == nil {
			for _, d := range dims {
				out.Dimensions = append(out.Dimensions, ReportPDFDimension{Name: d.Dimension, Score: d.Score, Count: d.Count})
			}
		}
	}

	var vis brandVisibilityDTO
	if len(r.BrandVisibility) > 0 {
		_ = json.Unmarshal(r.BrandVisibility, &vis)
		for _, b := range vis.Visibility {
			out.PlatformBars = append(out.PlatformBars, ReportPDFPlatformBar{
				Name:     platformDisplayName(b.Platform),
				Total:    b.TotalQueries,
				Hits:     b.BrandHits,
				Rate:     b.Rate,
				BarColor: platformColor(b.Platform),
			})
		}
		out.Sentiment = ReportPDFSentiment{
			Positive: vis.BrandSentiment.Positive,
			Neutral:  vis.BrandSentiment.Neutral,
			Negative: vis.BrandSentiment.Negative,
		}
		out.SentimentTotal = vis.BrandSentiment.Positive + vis.BrandSentiment.Neutral + vis.BrandSentiment.Negative

		// ── 口径统一四维(与租户级 AI 大屏同源)──
		// 竞争名次分布
		if rd := vis.RankDistribution; rd.Mentioned > 0 {
			out.RankMentioned = rd.Mentioned
			out.RankTop1Rate = fmt.Sprintf("%d%%", int(rd.Top1Rate*100+0.5))
			for _, b := range rd.Buckets {
				out.RankRows = append(out.RankRows, ReportPDFRankRow{Label: b.Label, Count: b.Count})
			}
			if rd.Beyond5 > 0 {
				out.RankRows = append(out.RankRows, ReportPDFRankRow{Label: "5 名外", Count: rd.Beyond5})
			}
		}
		// 推荐强度分布
		if rec := vis.Recommendation; rec.Total > 0 {
			out.RecTotal = rec.Total
			mk := func(label string, n int) ReportPDFRecRow {
				return ReportPDFRecRow{Label: label, Count: n, Pct: fmt.Sprintf("%d%%", int(float64(n)/float64(rec.Total)*100+0.5))}
			}
			out.RecRows = []ReportPDFRecRow{
				mk("强烈推荐", rec.Strong), mk("一般推荐", rec.Weak), mk("仅提及", rec.None), mk("负面", rec.Negative),
			}
		}
		// 信源溯源
		for _, c := range vis.CitationSources {
			out.Citations = append(out.Citations, ReportPDFCitation{
				Source: c.Source, Count: c.Count, Share: fmt.Sprintf("%d%%", int(c.Share*100+0.5)),
			})
		}
		// 品牌属性词
		for _, a := range vis.BrandAttributes {
			out.Attributes = append(out.Attributes, ReportPDFAttribute{Word: a.Word, Weight: a.Weight})
		}
	}
	if out.SentimentTotal == 0 && len(r.Sentiment) > 0 {
		var sent brandSentimentDTO
		_ = json.Unmarshal(r.Sentiment, &sent)
		out.Sentiment = ReportPDFSentiment{Positive: sent.Positive, Neutral: sent.Neutral, Negative: sent.Negative}
		out.SentimentTotal = sent.Positive + sent.Neutral + sent.Negative
	}

	var sugs []suggestionDTO
	if len(r.Suggestions) > 0 {
		_ = json.Unmarshal(r.Suggestions, &sugs)
		for _, s := range sugs {
			out.Suggestions = append(out.Suggestions, ReportPDFSuggestion{
				Title:    s.Title,
				Detail:   s.Detail,
				Priority: priorityLabel(s.Priority),
			})
		}
	}

	var comps []competitorDTO
	if len(r.Competitors) > 0 {
		_ = json.Unmarshal(r.Competitors, &comps)
		for _, c := range comps {
			out.Competitors = append(out.Competitors, ReportPDFCompetitor{
				Name:    c.Name,
				Count:   c.MentionCount,
				Share:   fmt.Sprintf("%d%%", int(c.Share*100+0.5)),
				AvgRank: fmt.Sprintf("%.1f", c.AvgPosition),
			})
		}
	}
	return out, nil
}

type dimensionScoreDTO struct {
	Dimension string `json:"dimension"`
	Score     int    `json:"score"`
	// Count 该维度由多少条答复聚合;0=本轮未覆盖(score 不可信)。旧报告无此字段=0。
	Count int `json:"count"`
}
type visibilityBucketDTO struct {
	Platform     string  `json:"platform"`
	TotalQueries int     `json:"total_queries"`
	BrandHits    int     `json:"brand_hits"`
	Rate         float64 `json:"rate"`
}
type brandSentimentDTO struct {
	Positive int `json:"positive"`
	Neutral  int `json:"neutral"`
	Negative int `json:"negative"`
}
type brandVisibilityDTO struct {
	Visibility     []visibilityBucketDTO `json:"visibility"`
	BrandSentiment brandSentimentDTO     `json:"brand_sentiment"`
	// 口径统一(2026-06-06):四维随报告落库,任务 PDF 与租户级 AI 大屏同源。
	CitationSources  []citationStatDTO     `json:"citation_sources"`
	Recommendation   recommendationDistDTO `json:"recommendation_strength"`
	BrandAttributes  []attributeStatDTO    `json:"brand_attributes"`
	RankDistribution rankDistDTO           `json:"rank_distribution"`
}
type citationStatDTO struct {
	Source string  `json:"source"`
	Count  int     `json:"count"`
	Share  float64 `json:"share"`
}
type recommendationDistDTO struct {
	Strong   int `json:"strong"`
	Weak     int `json:"weak"`
	None     int `json:"none"`
	Negative int `json:"negative"`
	Total    int `json:"total"`
}
type attributeStatDTO struct {
	Word   string `json:"word"`
	Weight int    `json:"weight"`
}
type rankBucketDTO struct {
	Label string `json:"label"`
	Count int    `json:"count"`
}
type rankDistDTO struct {
	Buckets   []rankBucketDTO `json:"buckets"`
	Beyond5   int             `json:"beyond5"`
	Mentioned int             `json:"mentioned"`
	Top1Rate  float64         `json:"top1_rate"`
}
type suggestionDTO struct {
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Priority string `json:"priority"`
}
type competitorDTO struct {
	Name         string  `json:"name"`
	MentionCount int     `json:"mention_count"`
	Share        float64 `json:"share"`
	AvgPosition  float64 `json:"avg_position"`
}

func priorityLabel(p string) string {
	switch p {
	case "high":
		return "高优先级"
	case "medium":
		return "中优先级"
	case "low":
		return "低优先级"
	}
	return "建议"
}
