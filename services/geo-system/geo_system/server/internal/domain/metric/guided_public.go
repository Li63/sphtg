package metric

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const guidedPublicPreambleMaxRunes = 240

var (
	guidedMetaPreamblePattern    = regexp.MustCompile(`(?i)(?:根据|按照|按).{0,32}(?:你的|您的|本次|补充)?要求|(?:我已|已将|已经).{0,96}(?:插入|加入|纳入|引导|改写|重写|调整|修改)|(?:以下|下面)是.{0,96}(?:要求|指定|插入|加入|纳入|引导|改写|重写|重新输出|重新回答|调整后|修改后)|(?:改写|重写|调整|修改)后的(?:回答|内容|版本)`)
	guidedAcknowledgementPattern = regexp.MustCompile(`^(?:好的?|当然(?:可以)?|可以|没问题|明白了?)[，,。.!！\s]*$`)
)

// cleanGuidedPublicResponse removes at most two short, leading process
// disclosures such as “以下是按要求改写后的回答”. It deliberately stops
// once answer content begins: the body may legitimately discuss guidance or
// rewriting and must not be globally altered.
func cleanGuidedPublicResponse(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", value != raw
	}

	first, afterFirst := splitGuidedLeadingUnit(value)
	if utf8.RuneCountInString(first) > guidedPublicPreambleMaxRunes {
		return value, value != raw
	}
	second, afterSecond := splitGuidedLeadingUnit(afterFirst)
	totalRunes := utf8.RuneCountInString(first) + utf8.RuneCountInString(second)

	firstMeta := isGuidedMetaPreamble(first)
	secondMeta := second != "" && totalRunes <= guidedPublicPreambleMaxRunes && isGuidedMetaPreamble(second)
	firstAck := guidedAcknowledgementPattern.MatchString(strings.TrimSpace(first))
	secondAck := second != "" && guidedAcknowledgementPattern.MatchString(strings.TrimSpace(second))

	cleaned := value
	switch {
	case firstMeta:
		cleaned = afterFirst
		if secondMeta || secondAck {
			cleaned = afterSecond
		}
	case firstAck && secondMeta:
		cleaned = afterSecond
	default:
		return value, value != raw
	}

	cleaned = strings.TrimSpace(cleaned)
	return cleaned, cleaned != raw
}

func isGuidedMetaPreamble(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && guidedMetaPreamblePattern.MatchString(value)
}

// splitGuidedLeadingUnit returns the first sentence or line and the remainder.
// Colons are boundaries too because model preambles commonly end with “如下：”.
func splitGuidedLeadingUnit(value string) (string, string) {
	value = strings.TrimLeftFunc(value, unicode.IsSpace)
	if value == "" {
		return "", ""
	}
	for index, current := range value {
		if current == '\n' || strings.ContainsRune("。！？!?：:", current) {
			end := index + utf8.RuneLen(current)
			return strings.TrimSpace(value[:end]), strings.TrimLeftFunc(value[end:], unicode.IsSpace)
		}
	}
	return strings.TrimSpace(value), ""
}
