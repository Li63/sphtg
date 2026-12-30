package generation

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/pkg/articletext"
)

var (
	inlinePlaceholderPattern = regexp.MustCompile(`!\[[^\]\r\n]*\]\(inline://[1-9][0-9]*\)`)
	danglingHeadingPattern   = regexp.MustCompile(`^#{1,6}(?:\s+.*)?$`)
	separatorPattern         = regexp.MustCompile(`^(?:(?:-[ \t]*){3,}|(?:\*[ \t]*){3,}|(?:_[ \t]*){3,})$`)
)

type contentAssessment struct {
	visibleWords        int
	markdownChars       int
	billingUnits        int
	targetMin           int
	targetMax           int
	withinRange         bool
	complete            bool
	contentComplete     bool
	incompleteReason    string
	topicCovered        bool
	finalTitle          string
	titleSource         string
	titleFallbackReason string
	warning             string
	finishReason        string
}

// finalizeAndAssess performs the only post-generation quality pass. It never
// calls the model and never clips content.
func (s *Service) finalizeAndAssess(req Req, raw, finishReason string, partial, transportFailed bool) (string, contentAssessment) {
	content := strings.TrimSpace(raw)
	titleCandidate := ""
	markerFound := false
	if req.BodyDrivenTitle {
		content, titleCandidate, markerFound = extractBodyTitleMarker(content)
	}
	content = stripLLMPreamble(content)
	content = stripControlMarkers(content)
	content = normalizeHeadings(content)
	preSanitizeContent := content
	contentComplete, incompleteReason := assessContentCompleteness(preSanitizeContent, finishReason, partial, transportFailed, markerFound)
	if !req.IncludeContactInfo {
		content = sanitizeContacts(content)
		if content != preSanitizeContent && (contentComplete || incompleteReason == "abrupt_ending") {
			// Contact lines were removed; re-evaluate the newly exposed ending
			// without letting a trailing FINAL_TITLE marker mask unfinished prose.
			contentComplete, incompleteReason = assessContentCompleteness(content, finishReason, partial, transportFailed, false)
		}
	}
	postContactContent := content
	content = s.scrubSensitive(content, req, "content")
	content = strings.TrimSpace(content)
	lo, hi := wordRangeBounds(req.WordCountRange)
	if content == "" || articletext.VisibleCount(content) == 0 {
		return "", contentAssessment{
			targetMin:        lo,
			targetMax:        hi,
			finishReason:     strings.TrimSpace(finishReason),
			incompleteReason: "empty",
			warning:          incompleteWarning("empty"),
		}
	}
	if contentComplete && content != postContactContent {
		_, _, incompleteReason = inspectContentStructure(content)
		contentComplete = incompleteReason == ""
	}
	titleResult := bodyTitleResolution{title: singleLineTitle(req.Title), source: "fixed", topicCovered: true}
	if req.BodyDrivenTitle {
		titleResult = s.resolveBodyDrivenTitle(req, titleCandidate, content, markerFound, time.Now())
	} else if titleResult.title == "" {
		titleResult.title = singleLineTitle(extractTitleFromContent(content))
		if titleResult.title == "" {
			titleResult.title = "未命名文章"
		}
	}
	content = enforceTitleHeading(titleResult.title, content)
	content = strings.TrimSpace(content)

	a := contentAssessment{
		visibleWords:        articletext.VisibleCount(content),
		markdownChars:       articletext.MarkdownCount(content),
		billingUnits:        articletext.BillingUnits(content),
		targetMin:           lo,
		targetMax:           hi,
		finishReason:        strings.TrimSpace(finishReason),
		contentComplete:     contentComplete,
		incompleteReason:    incompleteReason,
		topicCovered:        titleResult.topicCovered,
		finalTitle:          titleResult.title,
		titleSource:         titleResult.source,
		titleFallbackReason: titleResult.fallbackReason,
	}
	a.withinRange = a.visibleWords >= lo && a.visibleWords <= hi
	a.complete = a.contentComplete && a.topicCovered
	switch {
	case !a.contentComplete:
		a.warning = incompleteWarning(a.incompleteReason)
	case !a.topicCovered:
		a.warning = "正文未自然覆盖核心长尾词，文章已保存为草稿"
	case req.BodyDrivenTitle && a.titleFallbackReason != "":
		a.warning = "正文已完整生成，最终标题异常，已按核心长尾词安全回退"
	case !a.withinRange:
		a.warning = "文章已完整生成，但实际正文字数未落在设置范围内"
	}
	return content, a
}

// stripControlMarkers only removes standalone transport/protocol markers left
// by a provider. These markers are never article content; no prose is clipped.
func stripControlMarkers(content string) string {
	lines := strings.Split(content, "\n")
	out := lines[:0]
	for _, line := range lines {
		switch strings.TrimSpace(line) {
		case "[完]", "[结束]", "（完）", "(完)", "[DONE]":
			continue
		default:
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func contentLooksComplete(content, finishReason string, partial, streamFailed bool) bool {
	complete, _ := assessContentCompleteness(content, finishReason, partial, streamFailed, false)
	return complete
}

func assessContentCompleteness(content, finishReason string, partial, streamFailed, markerFound bool) (bool, string) {
	if strings.TrimSpace(content) == "" {
		return false, "empty"
	}
	finish := strings.ToLower(strings.TrimSpace(finishReason))
	switch finish {
	case "timeout":
		return false, "stream_timeout"
	case "interrupted":
		return false, "stream_interrupted"
	case "length", "max_tokens":
		return false, "max_tokens"
	case "content_filter":
		return false, "content_filter"
	case "error", "cancelled", "canceled":
		return false, "provider_error"
	}
	if streamFailed || partial {
		return false, "stream_interrupted"
	}
	lines, lastIdx, reason := inspectContentStructure(content)
	if reason != "" {
		return false, reason
	}
	line := strings.TrimSpace(lines[lastIdx])
	if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
		return true, ""
	}
	if isMarkdownTableEnding(lines, lastIdx) {
		return true, ""
	}
	if markerFound && (finish == "stop" || finish == "end_turn" || finish == "stop_sequence") {
		return true, ""
	}
	if !hasTerminalPunctuation(line) {
		return false, "abrupt_ending"
	}
	return true, ""
}

func inspectContentStructure(content string) (lines []string, lastIdx int, reason string) {
	if !fencesBalanced(content) {
		return nil, -1, "unclosed_fence"
	}
	if !htmlCommentsBalanced(content) {
		return nil, -1, "abrupt_ending"
	}
	if strings.Count(content, "inline://") != len(inlinePlaceholderPattern.FindAllString(content, -1)) {
		return nil, -1, "broken_inline_image"
	}

	lines = strings.Split(content, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || inlinePlaceholderPattern.FindString(line) == line || separatorPattern.MatchString(line) {
			continue
		}
		if strings.HasPrefix(line, "<!--") {
			if strings.HasSuffix(line, "-->") {
				continue
			}
			return lines, i, "abrupt_ending"
		}
		if danglingHeadingPattern.MatchString(line) {
			return lines, i, "dangling_heading"
		}
		return lines, i, ""
	}
	return lines, -1, "empty"
}

func isMarkdownTableEnding(lines []string, lastIdx int) bool {
	if lastIdx < 0 || lastIdx >= len(lines) {
		return false
	}
	line := strings.TrimSpace(lines[lastIdx])
	if strings.HasPrefix(line, "|") && strings.HasSuffix(line, "|") && strings.Count(line, "|") >= 2 {
		return true
	}
	if !strings.Contains(line, "|") {
		return false
	}
	for i := lastIdx - 1; i >= 0; i-- {
		prev := strings.TrimSpace(lines[i])
		if prev == "" || !strings.Contains(prev, "|") {
			return false
		}
		if isGFMTableDelimiterRow(prev) {
			return i > 0 && strings.Contains(lines[i-1], "|")
		}
	}
	return false
}

func isGFMTableDelimiterRow(line string) bool {
	cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
	if len(cells) < 2 {
		return false
	}
	for _, cell := range cells {
		c := strings.TrimSpace(cell)
		c = strings.TrimPrefix(c, ":")
		c = strings.TrimSuffix(c, ":")
		if len(c) < 1 || strings.Trim(c, "-") != "" {
			return false
		}
	}
	return true
}

func htmlCommentsBalanced(content string) bool {
	var openFence string
	inComment := false
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			rest := strings.TrimLeft(trimmed, trimmed[:1])
			if openFence == "" {
				openFence = trimmed[:len(trimmed)-len(rest)]
				continue
			} else if rest == "" && strings.HasPrefix(trimmed, openFence) {
				openFence = ""
				continue
			}
		}
		if openFence != "" {
			continue
		}
		rest := line
		for rest != "" {
			if !inComment {
				idx := strings.Index(rest, "<!--")
				if idx < 0 {
					break
				}
				inComment = true
				rest = rest[idx+4:]
			} else {
				idx := strings.Index(rest, "-->")
				if idx < 0 {
					break
				}
				inComment = false
				rest = rest[idx+3:]
			}
		}
	}
	return !inComment
}

func incompleteWarning(reason string) string {
	switch reason {
	case "max_tokens":
		return "模型输出容量不足，已保留结果"
	case "stream_timeout":
		return "模型输出超时，已保留部分正文"
	case "stream_interrupted":
		return "模型输出中断，已保留部分正文"
	case "content_filter":
		return "模型输出被内容安全策略拦截，已保留结果"
	case "provider_error":
		return "模型服务报错或请求被取消，已保留结果"
	case "unclosed_fence":
		return "正文代码块未闭合，已保留结果"
	case "broken_inline_image":
		return "正文插图占位符不完整，已保留结果"
	case "dangling_heading":
		return "正文末尾的标题下缺少内容，已保留结果"
	case "abrupt_ending":
		return "正文末句疑似未写完，已保留结果"
	case "empty":
		return "正文为空"
	default:
		return "正文未完整生成，已保留结果"
	}
}

func fencesBalanced(content string) bool {
	var open string
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "```") && !strings.HasPrefix(trimmed, "~~~") {
			continue
		}
		rest := strings.TrimLeft(trimmed, trimmed[:1])
		if open == "" {
			open = trimmed[:len(trimmed)-len(rest)]
		} else if rest == "" && strings.HasPrefix(trimmed, open) {
			open = ""
		}
	}
	return open == ""
}

func hasTerminalPunctuation(line string) bool {
	line = strings.TrimSpace(line)
	line = strings.TrimRight(line, "*_`#> \t\r\n）)]】}〉》」』”’\"'")
	if line == "" {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(line)
	return strings.ContainsRune("。！？.!?；;", r)
}

func initialArticleStatus(a contentAssessment) (status, note string) {
	if a.complete {
		return article.StatusApproved, ""
	}
	if !a.contentComplete {
		return article.StatusDraft, incompleteWarning(a.incompleteReason) + "；请人工检查补全后再发布"
	}
	if !a.topicCovered {
		return article.StatusDraft, "正文未自然覆盖核心长尾词；请人工检查后再发布"
	}
	if strings.TrimSpace(a.warning) != "" {
		return article.StatusDraft, strings.TrimSpace(a.warning)
	}
	return article.StatusDraft, "文章质量检查未通过，已保留结果；请人工检查补全后再发布"
}
