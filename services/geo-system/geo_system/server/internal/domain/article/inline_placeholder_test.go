package article

import (
	"reflect"
	"strings"
	"testing"
)

func TestInlinePlaceholderLiteralsTargetsExactSequence(t *testing.T) {
	content := "开头\n![首图](inline://1)\n中间 ![重复但不同描述](inline://1)\n![不要删](inline://10)\n![第二图](inline://2)"
	want := []string{"![首图](inline://1)", "![重复但不同描述](inline://1)"}
	if got := inlinePlaceholderLiterals(content, "1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("literals=%v, want %v", got, want)
	}

	cleaned := content
	for _, literal := range inlinePlaceholderLiterals(content, "1") {
		cleaned = strings.ReplaceAll(cleaned, literal, "")
	}
	if strings.Contains(cleaned, "(inline://1)") {
		t.Fatalf("target placeholder remains: %q", cleaned)
	}
	if !strings.Contains(cleaned, "(inline://10)") || !strings.Contains(cleaned, "(inline://2)") {
		t.Fatalf("other placeholders were removed: %q", cleaned)
	}
}

func TestInlinePlaceholderLiteralsSupportsDifferentStoredRepresentations(t *testing.T) {
	content := "<p>正文</p>\n![HTML副本描述](inline://3)"
	contentMD := "正文\n\n![Markdown副本描述](inline://3)"
	if got := inlinePlaceholderLiterals(content, "3"); len(got) != 1 || got[0] != "![HTML副本描述](inline://3)" {
		t.Fatalf("content matches=%v", got)
	}
	if got := inlinePlaceholderLiterals(contentMD, "3"); len(got) != 1 || got[0] != "![Markdown副本描述](inline://3)" {
		t.Fatalf("content_md matches=%v", got)
	}
}
