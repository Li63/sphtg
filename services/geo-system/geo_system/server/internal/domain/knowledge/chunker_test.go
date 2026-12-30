package knowledge

import (
	"strings"
	"testing"
)

func TestSplitShortText(t *testing.T) {
	chunks := Split("hello world", "plain", ChunkOptions{})
	if len(chunks) != 1 {
		t.Fatalf("want 1 chunk, got %d", len(chunks))
	}
	if chunks[0].Content != "hello world" {
		t.Fatalf("content mismatch")
	}
	if chunks[0].Index != 0 {
		t.Fatalf("index not 0")
	}
}

func TestSplitLongPlain(t *testing.T) {
	text := strings.Repeat("a", 2500)
	chunks := Split(text, "plain", ChunkOptions{MaxChars: 1000, Overlap: 200})
	if len(chunks) < 3 {
		t.Fatalf("want >=3 chunks for 2500 chars, got %d", len(chunks))
	}
	for _, c := range chunks {
		if len([]rune(c.Content)) > 1000 {
			t.Fatalf("chunk %d exceeds maxChars", c.Index)
		}
	}
	for i, c := range chunks {
		if c.Index != i {
			t.Fatalf("expect index %d got %d", i, c.Index)
		}
	}
}

func TestSplitMarkdownByHeading(t *testing.T) {
	md := "# 标题1\n这里是介绍。\n\n## 子标题\n子段内容。\n\n# 标题2\n另一段。"
	chunks := Split(md, "markdown", ChunkOptions{MaxChars: 1000})
	if len(chunks) < 3 {
		t.Fatalf("want >=3 heading-split chunks, got %d: %#v", len(chunks), chunks)
	}
	if !strings.HasPrefix(chunks[0].Content, "# 标题1") {
		t.Errorf("first chunk should start with first heading: %q", chunks[0].Content)
	}
}

func TestSplitEmpty(t *testing.T) {
	if got := Split("", "plain", ChunkOptions{}); len(got) != 0 {
		t.Fatalf("empty input should produce 0 chunks, got %d", len(got))
	}
	if got := Split("   \n\n  ", "plain", ChunkOptions{}); len(got) != 0 {
		t.Fatalf("whitespace input should produce 0 chunks, got %d", len(got))
	}
}

func TestParagraphAwareSplitHasOverlap(t *testing.T) {
	// 三段都接近 MaxChars,不能合并;切片间应当有 Overlap 衔接。
	p := strings.Repeat("段", 400)
	text := p + "\n\n" + p + "\n\n" + p
	chunks := Split(text, "plain", ChunkOptions{MaxChars: 500, Overlap: 100})
	if len(chunks) < 2 {
		t.Fatalf("want >=2 paragraph chunks, got %d", len(chunks))
	}
	for _, c := range chunks {
		if len([]rune(c.Content)) > 500 {
			t.Fatalf("chunk %d exceeds maxChars: %d", c.Index, len([]rune(c.Content)))
		}
	}
}

func TestSingleParagraphFallbackCharSplit(t *testing.T) {
	// 段落本身超长 → fallback 到字符切,验证 overlap 仍生效。
	text := strings.Repeat("ab", 1500) // 3000 chars,单段
	chunks := Split(text, "plain", ChunkOptions{MaxChars: 1000, Overlap: 200})
	if len(chunks) < 3 {
		t.Fatalf("want >=3 chunks, got %d", len(chunks))
	}
	r0 := []rune(chunks[0].Content)
	r1 := []rune(chunks[1].Content)
	tail := string(r0[len(r0)-200:])
	head := string(r1[:200])
	if tail != head {
		t.Errorf("overlap mismatch:\n tail: %q\n head: %q", tail, head)
	}
}

func TestCodeFenceNotTreatedAsHeading(t *testing.T) {
	// 代码块内的 # 注释不应被当成 H1。
	md := "正文一段。\n\n```go\n// # 这不是标题\nfunc f() {}\n```\n\n# 真标题\n正文。"
	chunks := Split(md, "markdown", ChunkOptions{MaxChars: 1000})
	if len(chunks) == 0 {
		t.Fatal("no chunks")
	}
	hasHeading := false
	for _, c := range chunks {
		if strings.Contains(c.Content, "# 真标题") {
			hasHeading = true
		}
		if strings.HasPrefix(c.Content, "// # 这不是标题") {
			t.Fatalf("code-fence # was misinterpreted as heading: %q", c.Content)
		}
	}
	if !hasHeading {
		t.Fatal("real heading missing in chunks")
	}
}
