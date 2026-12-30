// headings.go 文章出口的标题层级规整(确定性,不调 LLM)。
//
// 治理对象(2026-06-10 线上稿件实拍):LLM 偶发把正文小节写成 ###/####(全文没有一个 ##,
// 层级整体塌一级),媒体稿件里章节标题渲染成 <h3>/<h4> 视觉过小;还会输出整行只有 "##" 的
// 空标题。prompt 已加【标题结构硬约束】,本函数做确定性兜底:
//  1. 删除空标题行(整行只有 # 与空白)
//  2. 层级整体上提:正文没有任何二级标题、却有更深层级标题时,把所有 ≥2 级的标题
//     统一上提到「最浅的为二级」(### → ##、#### → ###),保持相对层级不变;一级标题不动。
//
// 围栏代码块(``` / ~~~)内的行原样保留,不参与识别与改写。
//
// 另含 enforceTitleHeading:正文完成并反推出最终标题后，把开头一级标题与标题字段统一。
package generation

import (
	"regexp"
	"strings"
)

// leadingH1Re 锚定正文最开头(允许前导空白)的【单个】一级标题行 `# xxx`。
//
// \A 锚定字符串开头,故至多命中一次;`#[ \t]+` 要求 # 后必须有空格/制表符(CommonMark 规定),
// 从而把正文里的二级标题 `## 小节`(# 后紧跟 # 而非空白)排除在外 —— 只认主标题,不碰小节。
// `[^\n]*` 只吃到行尾、不含换行,替换/剥离时保留其后的换行与正文。
//
// 与发布侧 browserkit.StripLeadingTitle、meiti.stripLeadingTitleHeading 的「剥正文首个 H1」同口径,
// 保证站内(生成)与站外(发布)对「正文主标题」的认定一致。
//
// `[^\r\n]*` 只吃到行尾(不含 \r / \n),CRLF 文本下也不会把行尾 \r 吃进标题、保持行尾一致。
var leadingH1Re = regexp.MustCompile(`\A\s*#[ \t]+[^\r\n]*`)

// singleLineTitle 把标题折叠成单行洁净文本:任意空白(含换行/制表符)折叠成单个空格、裁去首尾。
//
// 主标题与「标题字段」必须用【同一份单行文本】落库,否则标题里的内部换行会被 leadingH1Re 的
// 行尾边界把正文 H1 截半(后半段掉成游离正文)、字段却存完整多行串 → 二者不再一字不差且非幂等。
// 普通单篇页是单行输入难触发,但批量/自动任务标题、直连 API(防绕过)可能传入多行串,故确定性折叠。
// 单行也天然契合自媒体平台标题(平台标题本就要求单行)。与 handlers.sanitizeBrand 同款折叠思路。
func singleLineTitle(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// enforceTitleHeading 让正文的「主标题」(开头一级标题 #)与给定 title 严格一致(一字不差)。
//
// 正文驱动流程在生成结束后先确定最终标题，再由本函数把正文 H1 与标题字段对齐。
//
// 规则(只动正文最开头的那一个一级标题,正文内部小节 ## / ### 一律不碰):
//   - 正文开头(跳过前导空白)是一级标题 `# 旧主标题` → 整行替换为 `# <title>`
//   - 正文开头不是一级标题(LLM 漏写主标题,或先写了正文/小节)→ 在最前面插入 `# <title>` + 空行
//
// title 为空时原样返回(由调用方 saveArticle 走 extractTitleFromContent 回填兜底,不在此强插标题)。
func enforceTitleHeading(title, content string) string {
	title = singleLineTitle(title) // 折叠为单行,确保主标题恒单行、与字段一致且幂等
	if title == "" {
		return content
	}
	heading := "# " + title
	if leadingH1Re.MatchString(content) {
		// 命中开头一级标题:连同其前导空白一起替换为规整的 `# <title>`(其后换行与正文保留)。
		// 必须用 ReplaceAllLiteralString 按字面替换 —— 标题可能含 `$`(如「$100优惠」),
		// ReplaceAllString 会把替换串里的 `$1`/`$名` 当分组引用展开,导致标题被破坏。
		return leadingH1Re.ReplaceAllLiteralString(content, heading)
	}
	// 没有开头一级标题:前置插入主标题,去掉可能的前导空白避免插出夹空行。
	return heading + "\n\n" + strings.TrimLeft(content, " \t\r\n")
}

// headingLinePattern 匹配 ATX 标题行:行首 1-6 个 #,后跟空白+文字(CommonMark 规定
// # 后必须有空白才算标题;整行只有 # 是合法的空标题)。
var headingLinePattern = regexp.MustCompile(`^(#{1,6})(\s+.*)?$`)

// normalizeHeadings 出口标题规整,见包注释。
func normalizeHeadings(content string) string {
	lines := strings.Split(content, "\n")

	// 第一遍:识别标题行(跳过代码块),删空标题,统计 ≥2 级标题的最浅层级。
	type headingAt struct {
		idx   int
		level int
		rest  string // "#" 之后的部分(含前导空白)
	}
	var headings []headingAt
	kept := make([]string, 0, len(lines))
	inFence := false
	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			kept = append(kept, ln)
			continue
		}
		if inFence {
			kept = append(kept, ln)
			continue
		}
		m := headingLinePattern.FindStringSubmatch(trimmed)
		if m == nil {
			kept = append(kept, ln)
			continue
		}
		if strings.TrimSpace(m[2]) == "" {
			continue // 空标题行(如孤零零的 "##"):直接删除
		}
		headings = append(headings, headingAt{idx: len(kept), level: len(m[1]), rest: m[2]})
		kept = append(kept, ln)
	}

	// 第二遍:没有 ## 但有更深层级 → 整体上提。
	minSub := 0 // ≥2 级标题中的最浅层级
	for _, h := range headings {
		if h.level >= 2 && (minSub == 0 || h.level < minSub) {
			minSub = h.level
		}
	}
	if shift := minSub - 2; shift > 0 {
		for _, h := range headings {
			if h.level < 2 {
				continue
			}
			kept[h.idx] = strings.Repeat("#", h.level-shift) + h.rest
		}
	}
	return strings.Join(kept, "\n")
}
