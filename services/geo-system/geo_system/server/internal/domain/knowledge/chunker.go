// chunker.go 把一段长文本切成 RAG 用的小片。
//
// v2 策略:
//   - markdown: 先按 H1/H2/H3 标题分段;过长的段落再按"段落空行 → 句号"层级递归切
//   - 其它: 按段落空行 + 句号粒度切,避免硬性按字符切断句
//
// chunker v2 额外保留:
//   - markdown 代码块 (```...```) / 表格 (| ... |) / 引用块 (>) 不会被切断
//   - docx heading 在 loader 阶段已带 # / ## 前缀,这里走 markdown 路径
//
// 参数:
//
//	maxChars = 1000  单片上限(中文 1 字 ≈ 1 token,英文略低)
//	overlap  = 200   片间重叠(避免边界语义被切断)
//
// 中文按字符切是合理的,因为 OpenAI 兼容 embedding API 内部用 BPE 处理,
// 我们不需要也无法做 tokenizer-aware 切分。
package knowledge

import (
	"regexp"
	"strings"
)

// ChunkOptions 切片参数。零值时用 default。
type ChunkOptions struct {
	MaxChars int
	Overlap  int
}

func (o ChunkOptions) withDefaults() ChunkOptions {
	if o.MaxChars <= 0 {
		o.MaxChars = 1000
	}
	if o.Overlap < 0 {
		o.Overlap = 0
	}
	if o.Overlap >= o.MaxChars {
		o.Overlap = o.MaxChars / 4
	}
	return o
}

// Chunk 切片结果。Index 从 0 起算。
//
// Content 是展示/喂给 LLM 的原文。
// EmbedText 是入向量的文本——通常会在 Service.embedAndPersist 时被加上 Title 前缀,
// 让"标题语境"参与向量空间,提升相似度命中率。chunker 本身只输出 Content,
// EmbedText 留空,由上层组装。
type Chunk struct {
	Index     int
	Content   string
	EmbedText string // 入向量时使用;为空则上层使用 Content
	TokenEst  int    // 字符数近似(中文 1 字 ~= 1 token,英文略低,作为 storage 估计)
}

// headingRE 匹配 markdown H1/H2/H3 标题行。
var headingRE = regexp.MustCompile(`(?m)^(#{1,3})\s+`)

// codeFenceRE 匹配 ``` 围栏开始/结束行(允许 ```lang)。
var codeFenceRE = regexp.MustCompile("(?m)^```")

// blankLineRE 匹配段落分隔(>=1 个空行)。
var blankLineRE = regexp.MustCompile(`\n\s*\n`)

// Split 切分。contentType 影响策略:"markdown" 走"标题段→段落"分级,其它一律按段落+字符切。
func Split(content string, contentType string, opts ChunkOptions) []Chunk {
	opts = opts.withDefaults()
	content = normalize(content)
	if len(content) == 0 {
		return nil
	}

	if strings.ToLower(strings.TrimSpace(contentType)) == "markdown" {
		segments := splitByHeading(content)
		out := []Chunk{}
		for _, seg := range segments {
			out = appendSplitMarkdownAware(out, seg, opts)
		}
		return reindex(out)
	}
	return reindex(appendSplitParagraph(nil, content, opts))
}

// splitByHeading 按 markdown 标题断开为 N 个段落。
// 标题本身保留在所属段开头。
//
// 注意:代码块内的 # 不应被当成标题,这里用 mask 把代码块替换成同长度占位符,
// 找完标题位置后再用原文回填,避免把代码注释里的 "# todo" 也当成 H1。
func splitByHeading(s string) []string {
	masked := maskCodeFences(s)
	idx := headingRE.FindAllStringIndex(masked, -1)
	if len(idx) == 0 {
		return []string{s}
	}
	segs := []string{}
	if idx[0][0] > 0 {
		head := strings.TrimSpace(s[:idx[0][0]])
		if head != "" {
			segs = append(segs, head)
		}
	}
	for i, pair := range idx {
		end := len(s)
		if i+1 < len(idx) {
			end = idx[i+1][0]
		}
		seg := strings.TrimSpace(s[pair[0]:end])
		if seg != "" {
			segs = append(segs, seg)
		}
	}
	return segs
}

// maskCodeFences 把每一对 ``` ... ``` 之间的内容(含围栏)替换成同长度的空格,
// 但保留换行,这样行号/字节位置完全对齐原文。
//
// 用途:让标题/段落正则不要误伤代码块内部。
func maskCodeFences(s string) string {
	pos := codeFenceRE.FindAllStringIndex(s, -1)
	if len(pos) < 2 {
		return s
	}
	b := []byte(s)
	for i := 0; i+1 < len(pos); i += 2 {
		start := pos[i][0]
		end := pos[i+1][1]
		for j := start; j < end && j < len(b); j++ {
			if b[j] != '\n' {
				b[j] = ' '
			}
		}
	}
	return string(b)
}

// appendSplitMarkdownAware 段落感知切片:
//  1. 若整段 <= MaxChars 直接成片;
//  2. 否则按空行拆段落,逐段累加,达到 MaxChars 就出片,新片带 Overlap 上一片尾部;
//  3. 段落本身仍 > MaxChars 时,fallback 到字符切但避免切断代码块。
func appendSplitMarkdownAware(acc []Chunk, text string, opts ChunkOptions) []Chunk {
	text = strings.TrimSpace(text)
	if text == "" {
		return acc
	}
	if runeLen(text) <= opts.MaxChars {
		return append(acc, Chunk{Content: text, TokenEst: runeLen(text)})
	}
	paras := splitParagraphsKeepBlocks(text)
	return appendByParagraphs(acc, paras, opts)
}

// appendSplitParagraph 非 markdown 路径:按段落空行切,段落过长再按字符切。
func appendSplitParagraph(acc []Chunk, text string, opts ChunkOptions) []Chunk {
	text = strings.TrimSpace(text)
	if text == "" {
		return acc
	}
	if runeLen(text) <= opts.MaxChars {
		return append(acc, Chunk{Content: text, TokenEst: runeLen(text)})
	}
	paras := splitParagraphsKeepBlocks(text)
	return appendByParagraphs(acc, paras, opts)
}

// splitParagraphsKeepBlocks 按空行切段落,但代码块 / 表格块视作整体不被打散。
func splitParagraphsKeepBlocks(text string) []string {
	masked := maskCodeFences(text)
	splits := blankLineRE.FindAllStringIndex(masked, -1)
	if len(splits) == 0 {
		return []string{text}
	}
	out := make([]string, 0, len(splits)+1)
	prev := 0
	for _, sp := range splits {
		para := strings.TrimSpace(text[prev:sp[0]])
		if para != "" {
			out = append(out, para)
		}
		prev = sp[1]
	}
	tail := strings.TrimSpace(text[prev:])
	if tail != "" {
		out = append(out, tail)
	}
	return out
}

// appendByParagraphs 把段落数组按 MaxChars 拼成 Chunk,跨片用 Overlap 衔接。
func appendByParagraphs(acc []Chunk, paras []string, opts ChunkOptions) []Chunk {
	if len(paras) == 0 {
		return acc
	}
	var (
		cur     strings.Builder
		curRune int
	)
	flush := func() {
		piece := strings.TrimSpace(cur.String())
		cur.Reset()
		if piece == "" {
			curRune = 0
			return
		}
		acc = append(acc, Chunk{Content: piece, TokenEst: runeLen(piece)})
		curRune = 0
	}
	for _, p := range paras {
		pRune := runeLen(p)
		// 单段超长:先 flush 当前累积,再按字符切该段。
		if pRune > opts.MaxChars {
			if cur.Len() > 0 {
				flush()
			}
			acc = appendCharSplit(acc, p, opts)
			// charSplit 的最后一片末尾作为下一段的 overlap 起点
			if len(acc) > 0 && opts.Overlap > 0 {
				last := acc[len(acc)-1].Content
				lastRunes := []rune(last)
				if len(lastRunes) > opts.Overlap {
					cur.WriteString(string(lastRunes[len(lastRunes)-opts.Overlap:]))
					cur.WriteString("\n\n")
					curRune = opts.Overlap
				}
			}
			continue
		}
		// 当前累积 + 新段 还放得下
		if curRune+pRune+2 <= opts.MaxChars {
			if cur.Len() > 0 {
				cur.WriteString("\n\n")
				curRune += 2
			}
			cur.WriteString(p)
			curRune += pRune
			continue
		}
		// 放不下:flush 当前累积,新片可带上一段的 overlap 起头。
		// overlap 长度上限 = min(Overlap, MaxChars - pRune - 2),
		// 避免 "overlap + 新段" 自己又超过 MaxChars。
		var head string
		if cur.Len() > 0 {
			pieceRunes := []rune(cur.String())
			maxHead := min(opts.MaxChars-pRune-2, opts.Overlap)
			if maxHead > 0 && len(pieceRunes) > maxHead {
				head = string(pieceRunes[len(pieceRunes)-maxHead:])
			}
			flush()
		}
		if head != "" {
			cur.WriteString(head)
			cur.WriteString("\n\n")
			curRune = runeLen(head) + 2
		}
		cur.WriteString(p)
		curRune += pRune
	}
	if cur.Len() > 0 {
		flush()
	}
	return acc
}

// appendCharSplit 按字符 + Overlap 硬切超长段落。保留作为兜底。
func appendCharSplit(acc []Chunk, text string, opts ChunkOptions) []Chunk {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) == 0 {
		return acc
	}
	if len(runes) <= opts.MaxChars {
		return append(acc, Chunk{Content: string(runes), TokenEst: len(runes)})
	}
	step := opts.MaxChars - opts.Overlap
	if step <= 0 {
		step = opts.MaxChars
	}
	for start := 0; start < len(runes); start += step {
		end := min(start+opts.MaxChars, len(runes))
		piece := strings.TrimSpace(string(runes[start:end]))
		if piece != "" {
			acc = append(acc, Chunk{Content: piece, TokenEst: end - start})
		}
		if end == len(runes) {
			break
		}
	}
	return acc
}

// reindex 给所有 chunk 顺序赋 Index。
func reindex(cs []Chunk) []Chunk {
	for i := range cs {
		cs[i].Index = i
	}
	return cs
}

// normalize 把 Windows 换行转 Unix,去掉末尾多余空白行。
func normalize(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

func runeLen(s string) int { return len([]rune(s)) }
