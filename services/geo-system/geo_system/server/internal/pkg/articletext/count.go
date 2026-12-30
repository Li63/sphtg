// Package articletext provides the canonical character-counting rules shared by
// article generation, API responses and portal displays.
package articletext

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"golang.org/x/net/html"
)

const BillingUnitChars = 5000

// VisibleCount counts rendered article characters. Whitespace, Markdown syntax,
// link destinations and images are excluded. The first H1 is the article title
// and is excluded; later headings remain part of the visible body.
func VisibleCount(markdown string) int {
	if strings.TrimSpace(markdown) == "" {
		return 0
	}
	var rendered bytes.Buffer
	if err := goldmark.Convert([]byte(markdown), &rendered); err != nil {
		return nonWhitespaceRunes(markdown)
	}

	z := html.NewTokenizer(bytes.NewReader(rendered.Bytes()))
	count := 0
	skippedFirstH1 := false
	skipH1Depth := 0
	ignoredDepth := 0
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return count
		case html.StartTagToken:
			t := z.Token()
			switch t.Data {
			case "script", "style":
				ignoredDepth++
			case "h1":
				if !skippedFirstH1 {
					skippedFirstH1 = true
					skipH1Depth++
				}
			}
		case html.EndTagToken:
			t := z.Token()
			switch t.Data {
			case "script", "style":
				if ignoredDepth > 0 {
					ignoredDepth--
				}
			case "h1":
				if skipH1Depth > 0 {
					skipH1Depth--
				}
			}
		case html.TextToken:
			if skipH1Depth == 0 && ignoredDepth == 0 {
				count += nonWhitespaceRunes(string(z.Text()))
			}
		}
	}
}

// MarkdownCount counts non-whitespace Unicode characters in the Markdown
// source. Markdown punctuation, URLs and image placeholders are intentionally
// included because this is the billing metric.
func MarkdownCount(markdown string) int { return nonWhitespaceRunes(markdown) }

// BillingUnits converts the final Markdown source length to 5000-character
// billing units. Any non-empty article consumes at least one unit.
func BillingUnits(markdown string) int {
	n := MarkdownCount(markdown)
	if n <= 0 {
		return 0
	}
	return (n + BillingUnitChars - 1) / BillingUnitChars
}

func nonWhitespaceRunes(s string) int {
	count := 0
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		if size == 0 {
			break
		}
		if !unicode.IsSpace(r) {
			count++
		}
		s = s[size:]
	}
	return count
}
