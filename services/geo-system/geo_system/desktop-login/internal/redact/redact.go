package redact

import (
	"regexp"
	"strings"
)

var patterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(authorization\s*[:=]\s*bearer\s+)[^\s,;\"}]+`),
	regexp.MustCompile(`(?i)(access_token|refresh_token|password|cookie|private_key)(\"?\s*[:=]\s*\"?)[^\s,;\"}]+`),
}

func String(value string) string {
	value = strings.ReplaceAll(value, "\r", " ")
	value = strings.ReplaceAll(value, "\n", " ")
	for _, pattern := range patterns {
		value = pattern.ReplaceAllString(value, `${1}${2}[REDACTED]`)
	}
	if len(value) > 1000 {
		value = value[:1000] + "…"
	}
	return value
}
