package metric

import (
	"bytes"
	"context"
	"encoding/json"
	stdhtml "html"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	gmhtml "github.com/yuin/goldmark/renderer/html"

	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
)

type SearchReportOpts struct {
	TenantID     int64
	TaskID       int64
	Page         int
	PageSize     int
	PlatformCode string
	Keyword      string
	Mentioned    *bool
	ResultMode   string
}

type SearchReportItem struct {
	QueryID        int64      `json:"query_id"`
	SnapshotID     int64      `json:"snapshot_id,omitempty"`
	Keyword        string     `json:"keyword"`
	Question       string     `json:"question"`
	PlatformCode   string     `json:"platform_code"`
	PlatformName   string     `json:"platform_name"`
	ResultMode     string     `json:"result_mode"`
	Mentioned      bool       `json:"mentioned"`
	Rank           int        `json:"rank"`
	Sentiment      string     `json:"sentiment"`
	Recommend      string     `json:"recommend"`
	CitationCount  int        `json:"citation_count"`
	CompletedAt    *time.Time `json:"completed_at"`
	ShareURL       string     `json:"share_url"`
	ScreenshotPath string     `json:"screenshot_path"`
	Operation      string     `json:"operation,omitempty"`
}

type SearchReportPage struct {
	Items    []SearchReportItem `json:"items"`
	Total    int64              `json:"total"`
	Page     int                `json:"page"`
	PageSize int                `json:"page_size"`
}

// SearchReportVoucher is the standalone, tenant-scoped view of one completed
// search result. Browser evidence and account details never enter this DTO.
type SearchReportVoucher struct {
	Question     string            `json:"question"`
	PlatformCode string            `json:"platform_code"`
	PlatformName string            `json:"platform_name"`
	ResponseHTML string            `json:"response_html"`
	Citations    []prober.Citation `json:"citations"`
}

// GetSearchReportVoucher uses the same completed/unbranded boundary as the
// report list. Guided results must come from the successful public snapshot;
// the first round and the stored browser artifacts are never fallback data.
func (s *Service) GetSearchReportVoucher(ctx context.Context, tenantID, queryID int64) (*SearchReportVoucher, error) {
	q, err := s.repo.GetQuery(ctx, tenantID, queryID)
	if err != nil {
		return nil, err
	}
	if q.Status != QueryStatusDone || q.EvalKind != EvalKindUnbranded {
		return nil, ErrNotFound
	}
	question, err := s.repo.GetQuestion(ctx, q.QuestionID)
	if err != nil {
		return nil, err
	}
	if question.TenantID != tenantID || question.TaskID != q.TaskID {
		return nil, ErrNotFound
	}

	view := &SearchReportVoucher{
		Question: question.Question, PlatformCode: q.PlatformCode,
		PlatformName: platformDisplayName(q.PlatformCode),
		Citations:    make([]prober.Citation, 0),
	}
	if q.ResultMode == ResultModeGuidedSnapshot {
		ids, err := s.repo.SucceededGuidedSnapshotIDsByQuery(ctx, tenantID, []int64{queryID})
		if err != nil {
			return nil, err
		}
		if ids[queryID] == 0 {
			return nil, ErrNotFound
		}
		snapshot, err := s.GetGuidedSnapshotView(ctx, tenantID, ids[queryID])
		if err != nil {
			return nil, err
		}
		view.Question = snapshot.Question
		view.ResponseHTML = snapshot.ResponseText
		view.Citations = safeSearchReportCitations(snapshot.Citations)
		return view, nil
	}

	return naturalSearchReportVoucher(q, question.Question), nil
}

func naturalSearchReportVoucher(q *Query, question string) *SearchReportVoucher {
	var citations []prober.Citation
	_ = json.Unmarshal(q.Citations, &citations)
	view := &SearchReportVoucher{
		Question: question, PlatformCode: q.PlatformCode,
		PlatformName: platformDisplayName(q.PlatformCode),
		ResponseHTML: renderGuidedSnapshotHTML(q.ResponseText),
		Citations:    safeSearchReportCitations(citations),
	}
	return view
}

func safeSearchReportCitations(citations []prober.Citation) []prober.Citation {
	out := make([]prober.Citation, 0, len(citations))
	for _, citation := range citations {
		if link := safeSearchReportShareURL(citation.Link); link != "" {
			out = append(out, prober.Citation{Title: citation.Title, Link: link})
		}
	}
	return out
}

type searchReportRow struct {
	AccountID              int64
	QueryID                int64
	SnapshotID             int64
	SourceWords            json.RawMessage
	Question               string
	PlatformCode           string
	ResultMode             string
	MentionedBrand         int8
	Citations              json.RawMessage
	CompletedAt            *time.Time
	ShareURL               string
	ScreenshotPath         string
	BrandPositionRank      int
	BrandSentiment         string
	RecommendationStrength string
	PublicAccount          int8
}

func (s *Service) GetSearchReport(ctx context.Context, opts SearchReportOpts) (*SearchReportPage, error) {
	if opts.TaskID > 0 {
		// 显式 task_id 既是筛选条件也是资源边界：先按 tenant_id + task_id
		// 验证所有权，避免“合法空页”泄露其它租户任务 ID 是否存在。
		if _, err := s.repo.GetTask(ctx, opts.TenantID, opts.TaskID); err != nil {
			return nil, err
		}
	}
	page := opts.Page
	if page < 1 {
		page = 1
	}
	size := opts.PageSize
	if size < 1 || size > 100 {
		size = 20
	}
	base := s.repo.DB().WithContext(ctx).Table("metric_queries AS q").
		Joins("INNER JOIN metric_questions AS qs ON qs.id = q.question_id AND qs.tenant_id = q.tenant_id").
		Joins("LEFT JOIN metric_query_insights AS i ON i.query_id = q.id AND i.tenant_id = q.tenant_id").
		Joins("LEFT JOIN metric_guided_snapshots AS gs ON gs.query_id = q.id AND gs.tenant_id = q.tenant_id AND gs.status = ?", GuidedSnapshotStatusSucceeded).
		Joins("LEFT JOIN platform_accounts AS pa ON pa.id = q.account_id").
		Where("q.tenant_id = ? AND q.status = ? AND q.eval_kind = ?", opts.TenantID, QueryStatusDone, EvalKindUnbranded)
	if opts.TaskID > 0 {
		base = base.Where("q.task_id = ?", opts.TaskID)
	}
	if code := strings.TrimSpace(opts.PlatformCode); code != "" {
		base = base.Where("q.platform_code = ?", code)
	}
	if kw := strings.TrimSpace(opts.Keyword); kw != "" {
		pattern := "%" + escapeLike(kw) + "%"
		base = base.Where("(qs.question LIKE ? ESCAPE '\\\\' OR CAST(qs.source_words AS CHAR) LIKE ? ESCAPE '\\\\')", pattern, pattern)
	}
	if opts.Mentioned != nil {
		base = base.Where("q.mentioned_brand = ?", boolToInt8(*opts.Mentioned))
	}
	if opts.ResultMode == ResultModeNatural || opts.ResultMode == ResultModeGuidedSnapshot {
		base = base.Where("COALESCE(NULLIF(q.result_mode, ''), ?) = ?", ResultModeNatural, opts.ResultMode)
	}
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, err
	}
	var rows []searchReportRow
	if err := base.Select(`q.account_id, q.id AS query_id,
		CASE WHEN COALESCE(NULLIF(q.result_mode, ''), 'natural') = 'guided_snapshot' THEN COALESCE(gs.id, 0) ELSE 0 END AS snapshot_id,
		qs.source_words, qs.question, q.platform_code,
		COALESCE(NULLIF(q.result_mode, ''), 'natural') AS result_mode,
		q.mentioned_brand, q.citations, q.completed_at, q.share_url, q.screenshot_path,
		COALESCE(i.brand_position_rank, -1) AS brand_position_rank,
		COALESCE(i.brand_sentiment, '') AS brand_sentiment,
		COALESCE(i.recommendation_strength, '') AS recommendation_strength,
		CASE WHEN pa.tenant_id = 0 AND pa.is_public_pool = 1 THEN 1 ELSE 0 END AS public_account`).
		Order("q.completed_at DESC, q.id DESC").Offset((page - 1) * size).Limit(size).Scan(&rows).Error; err != nil {
		return nil, err
	}
	accountIDs := make([]int64, 0, len(rows))
	for _, row := range rows {
		if row.AccountID > 0 {
			accountIDs = append(accountIDs, row.AccountID)
		}
	}
	managed := map[int64]bool{}
	if s.accountsSvc != nil {
		var classifyErr error
		managed, classifyErr = s.accountsSvc.ManagedMetricAccountIDsForViewer(opts.TenantID, accountIDs)
		if classifyErr != nil {
			return nil, classifyErr
		}
	} else {
		for _, id := range accountIDs {
			managed[id] = true
		}
	}
	items := make([]SearchReportItem, 0, len(rows))
	for _, row := range rows {
		if managed[row.AccountID] {
			row.PublicAccount = 1
			row.ShareURL = ""
			row.ScreenshotPath = ""
		}
		items = append(items, searchReportItemFromRow(row))
	}
	return &SearchReportPage{Items: items, Total: total, Page: page, PageSize: size}, nil
}

func searchReportItemFromRow(row searchReportRow) SearchReportItem {
	keyword := row.Question
	var words []string
	if json.Unmarshal(row.SourceWords, &words) == nil && len(words) > 0 && strings.TrimSpace(words[0]) != "" {
		keyword = strings.TrimSpace(words[0])
	}
	var citations []prober.Citation
	_ = json.Unmarshal(row.Citations, &citations)
	item := SearchReportItem{
		QueryID: row.QueryID, SnapshotID: row.SnapshotID, Keyword: keyword, Question: row.Question,
		PlatformCode: row.PlatformCode, PlatformName: platformDisplayName(row.PlatformCode), ResultMode: row.ResultMode,
		Mentioned: row.MentionedBrand == 1, Rank: row.BrandPositionRank, Sentiment: row.BrandSentiment,
		Recommend: row.RecommendationStrength, CitationCount: len(citations), CompletedAt: row.CompletedAt,
		ShareURL: safeSearchReportShareURL(row.ShareURL), ScreenshotPath: row.ScreenshotPath,
	}
	if row.PublicAccount == 1 {
		item.ShareURL, item.ScreenshotPath, item.Operation = "", "", ""
	} else if row.ResultMode == ResultModeGuidedSnapshot {
		item.ShareURL, item.ScreenshotPath = "", ""
		if item.SnapshotID > 0 {
			item.Operation = "snapshot"
		}
	} else if item.ShareURL != "" {
		item.Operation = "official_link"
	} else if item.ScreenshotPath != "" {
		item.Operation = "screenshot"
	}
	return item
}

// safeSearchReportShareURL is the final DTO boundary for platform-provided
// links. Only absolute HTTP(S) URLs may become clickable official links.
func safeSearchReportShareURL(raw string) string {
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" ||
		(!strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https")) {
		return ""
	}
	return raw
}

type GuidedSnapshotView struct {
	Question     string            `json:"question"`
	PlatformCode string            `json:"platform_code"`
	PlatformName string            `json:"platform_name"`
	ResponseText string            `json:"response_text"`
	Citations    []prober.Citation `json:"citations"`
	CapturedAt   time.Time         `json:"captured_at"`
}

func (s *Service) GetGuidedSnapshotView(ctx context.Context, tenantID, snapshotID int64) (*GuidedSnapshotView, error) {
	row, err := s.repo.GetGuidedSnapshot(ctx, tenantID, snapshotID)
	if err != nil {
		return nil, err
	}
	if row.Status != GuidedSnapshotStatusSucceeded {
		return nil, ErrNotFound
	}
	publicResponse, _ := cleanGuidedPublicResponse(row.GuidedResponseText)
	if strings.TrimSpace(publicResponse) == "" {
		return nil, ErrNotFound
	}
	citations := make([]prober.Citation, 0)
	_ = json.Unmarshal(row.GuidedCitations, &citations)
	return &GuidedSnapshotView{
		Question: row.Question, PlatformCode: row.PlatformCode,
		PlatformName: platformDisplayName(row.PlatformCode),
		ResponseText: renderGuidedSnapshotHTML(publicResponse),
		Citations:    citations,
		CapturedAt:   row.CapturedAt,
	}, nil
}

// guidedSnapshotMarkdown renders the stored answer as display-only HTML. Raw
// HTML deliberately remains disabled: snapshot answers come from an external
// model and must never become a script/style or arbitrary element injection.
var guidedSnapshotMarkdown = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithRendererOptions(gmhtml.WithHardWraps()),
)

// Older captures may contain citation-number remnants at lost DOM boundaries,
// such as "。-4派雅门窗：" or "。-13💎". Reflow only repeated clear labels
// and symbols for display; never rewrite the stored answer or treat the
// citation number as an ordered-list position.
var legacyAnswerBoundary = regexp.MustCompile("(^|[。！？；])\\s*-(?:\\d{1,2}(?:-\\d{1,2})?)([\\p{Han}]{2,20}[：:]|[\\p{Han}]{2}|[\\p{So}])")
var legacyAnswerEmojiBoundary = regexp.MustCompile("([。！？；])\\s*(🏛️|🎯|🌲|🇨🇳|📝|🏆|📐|💎|📌)")
var legacyAnswerEmojiHeading = regexp.MustCompile("(?m)^(🏛️|🎯|🌲|🇨🇳|📝|🏆|📐|💎|📌)([ \\t]*[\\p{Han}]{2,20}[：:])")
var legacyMarkdownBlock = regexp.MustCompile("(?m)^(#{1,6}[ \\t]|[-*+][ \\t]|[0-9]+\\.[ \\t]|>[ \\t]|```|~~~)")
var legacyTableSeparator = regexp.MustCompile(`^\|[ \t]*:?-{3,}:?[ \t]*\|(?:[ \t]*:?-{3,}:?[ \t]*\|)+[ \t]*$`)
var legacyDetailLabels = []string{
	"性能亮点：", "做工细节：", "需要注意：", "定位：", "选购关键：", "权衡点：",
	"技术路线：", "适合：", "做工：", "注意：", "核心工艺：", "性能配置：",
}

func formatLegacyAnswer(markdown string) string {
	// Existing Markdown already supplies its own boundaries. Older captures can
	// still contain newlines solely inside a table, so do not reject those.
	if strings.Contains(markdown, "\n\n") || legacyMarkdownBlock.MatchString(markdown) {
		return markdown
	}
	var formatted strings.Builder
	remaining := markdown
	for {
		before, table, after, ok := splitLegacyTable(remaining)
		if !ok {
			formatted.WriteString(formatLegacyProse(remaining))
			break
		}
		formatted.WriteString(formatLegacyProse(before))
		formatted.WriteString("\n\n")
		formatted.WriteString(table)
		formatted.WriteString("\n\n")
		remaining = after
	}
	result := formatted.String()
	if result == markdown {
		return markdown
	}
	return strings.TrimSpace(result)
}

// splitLegacyTable repairs only a table with a real delimiter row and matching
// column count. The old extractor sometimes glued prose to the header and the
// closing sentence to the last row; neither belongs inside a Markdown table.
func splitLegacyTable(markdown string) (before, table, after string, ok bool) {
	lines := strings.Split(markdown, "\n")
	for i := 1; i < len(lines); i++ {
		separator := strings.TrimSpace(lines[i])
		if !legacyTableSeparator.MatchString(separator) {
			continue
		}
		pipe := strings.IndexByte(lines[i-1], '|')
		if pipe < 0 {
			continue
		}
		header := strings.TrimSpace(lines[i-1][pipe:])
		if !strings.HasSuffix(header, "|") || strings.Count(header, "|") != strings.Count(separator, "|") {
			continue
		}
		prefix := append([]string(nil), lines[:i-1]...)
		prefix = append(prefix, lines[i-1][:pipe])
		rows := []string{header, separator}
		j := i + 1
		for ; j < len(lines); j++ {
			row := strings.TrimSpace(lines[j])
			if !strings.HasPrefix(row, "|") || strings.Count(row, "|") < 2 {
				break
			}
			last := strings.LastIndexByte(row, '|')
			rows = append(rows, row[:last+1])
			if tail := strings.TrimSpace(row[last+1:]); tail != "" {
				return strings.Join(prefix, "\n"), strings.Join(rows, "\n"),
					strings.Join(append([]string{tail}, lines[j+1:]...), "\n"), true
			}
		}
		return strings.Join(prefix, "\n"), strings.Join(rows, "\n"), strings.Join(lines[j:], "\n"), true
	}
	return "", "", "", false
}

func formatLegacyProse(markdown string) string {
	matches := legacyAnswerBoundary.FindAllStringSubmatchIndex(markdown, -1)
	if len(matches) < 2 {
		return markdown
	}
	var formatted strings.Builder
	cursor := 0
	for _, match := range matches {
		formatted.WriteString(markdown[cursor:match[0]])
		formatted.WriteString(markdown[match[2]:match[3]])
		formatted.WriteString("\n\n")
		label := markdown[match[4]:match[5]]
		if strings.HasSuffix(label, "：") || strings.HasSuffix(label, ":") {
			formatted.WriteString("**")
			formatted.WriteString(label)
			formatted.WriteString("** ")
		} else {
			formatted.WriteString(label)
		}
		cursor = match[1]
	}
	formatted.WriteString(markdown[cursor:])
	withSections := legacyAnswerEmojiBoundary.ReplaceAllString(formatted.String(), "$1\n\n$2")
	withDetails := formatLegacyDetailLabels(withSections)
	return legacyAnswerEmojiHeading.ReplaceAllString(withDetails, "## $1$2\n\n")
}

// Repeated explicit labels survive flattening even when their list markers do
// not. Restore bullets only in a prose segment already proven to be legacy;
// a complete Markdown answer never reaches this function.
func formatLegacyDetailLabels(prose string) string {
	var out strings.Builder
	for cursor := 0; cursor < len(prose); {
		at, label := -1, ""
		for _, candidate := range legacyDetailLabels {
			if offset := strings.Index(prose[cursor:], candidate); offset >= 0 && (at < 0 || cursor+offset < at) {
				at, label = cursor+offset, candidate
			}
		}
		if at < 0 {
			out.WriteString(prose[cursor:])
			break
		}
		out.WriteString(prose[cursor:at])
		if strings.HasSuffix(out.String(), "**") {
			out.WriteString(label)
		} else {
			if !strings.HasSuffix(out.String(), "\n\n") {
				out.WriteString("\n\n")
			}
			out.WriteString("- **")
			out.WriteString(label)
			out.WriteString("** ")
		}
		cursor = at + len(label)
	}
	return out.String()
}

func renderGuidedSnapshotHTML(markdown string) string {
	markdown = formatLegacyAnswer(markdown)
	var rendered bytes.Buffer
	if err := guidedSnapshotMarkdown.Convert([]byte(markdown), &rendered); err != nil {
		return renderGuidedSnapshotFallback(markdown)
	}
	return rendered.String()
}

// renderGuidedSnapshotFallback fails closed without interpreting Markdown.
// Escaping the original answer preserves every visible character while making
// it impossible for the locked name to enter href/title/src or other attrs.
func renderGuidedSnapshotFallback(markdown string) string {
	return stdhtml.EscapeString(markdown)
}
