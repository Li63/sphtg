// summary.go 文章摘要:【可选功能】,勾选后在正文生成完成后用独立的第二次 LLM 调用概括产出。
//
// 为什么不并在正文那次调用里(产品方定):长文场景下让模型边写两三千字正文边在文末
// 附带摘要,容易诱发幻觉/记忆漂移污染正文;独立调用以「已成稿的正文」为唯一输入,
// 输入输出都干净。
//
// 计费口径:走 llm.GenerateTextWith(无 BillAction/BillRefID),与「面向客户分析」
// 「AI 拓词」等平台辅助调用同口径——不向客户/代理单独计费,成本随文章生成兜底。
//
// 摘要可以为空(产品方 2026-06-10 定):不勾开关、LLM 调用失败、被联系方式清洗削空时
// 摘要就是空——门户显示「暂无摘要」可手动添加,媒体稿件不拼摘要段。【没有机械截取兜底】:
// 把正文前 N 字当摘要外发是红线(媒体预览页会出现一段与正文开头重复的"假摘要")。
// 摘要失败只 warn,绝不影响文章落库。
package generation

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.uber.org/zap"
)

// summaryMaxRunes 摘要长度上限(字符)。prompt 要求 80-120 字;
// 给足余量但远小于 articles.summary varchar(500),防模型超写撑爆列。
const summaryMaxRunes = 300

// summaryLLMTimeout 摘要调用独立超时:正文已落定,摘要只是锦上添花,不许拖垮生成主流程。
const summaryLLMTimeout = 60 * time.Second

// summaryInputHeadRunes / summaryInputTailRunes 摘要输入截断:
// 超长正文(单次正文调用仍可能产出较长内容)全文喂给摘要调用浪费 prompt token;
// 取「开头 + 结尾」已足够概括主旨与结论,中间省略。
const (
	summaryInputHeadRunes = 8000
	summaryInputTailRunes = 2000
)

// summarizeArticle 用独立 LLM 调用概括正文,返回清洗后的纯文本摘要;失败返回 ""(调用方回落机械截取)。
//
// content 应传【出口处理完】的正文(已剥开场白/规整标题/按需过滤联系方式),
// 摘要的输入与最终落库正文一致,不会概括出已被过滤掉的内容。
func (s *Service) summarizeArticle(ctx context.Context, tenantID int64, title, content string) string {
	if strings.TrimSpace(content) == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, summaryLLMTimeout)
	defer cancel()
	// 低温度求稳定忠实;maxTokens 传 0 = 按所选模型 provider 配置的输出上限走(摘要输出短,无需硬编码;
	// cleanSummaryText 仍会把成稿截到 summaryMaxRunes 字)。
	text, err := s.llm.GenerateTextWith(ctx, tenantID, buildSummaryPrompt(title, content), 0.3, 0)
	if err != nil {
		s.log.Warn("generation: summarize article failed (fallback to mechanical excerpt)",
			zap.Int64("tenant_id", tenantID), zap.Error(err))
		return ""
	}
	return cleanSummaryText(text)
}

// finalizeSummary 把摘要落库前规整(纯函数,便于单测):
// 【无条件】剔除联系方式 —— 摘要用作门户列表/卡片/OG 描述/媒体稿件导语,不论「正文是否
// 允许带联系方式」开关如何,都绝不能出现电话/微信/网址/邮箱等(LLM prompt 已约束,这里双保险)。
//
// 摘要为空(开关没开/LLM 失败)或清洗后削空 → 原样返回空:摘要是可选功能,
// 【绝不】回落机械截取(把正文前 N 字当摘要外发是产品红线)。
func finalizeSummary(summary string) string {
	if summary = strings.TrimSpace(summary); summary == "" {
		return ""
	}
	// 用摘要专用行内清洗(非 sanitizeContacts 的整行删除:对单行摘要会删空)。
	return stripSummaryContacts(summary)
}

// buildSummaryPrompt 摘要 prompt:输入为已成稿正文(超长时取头尾),只输出摘要本身。
func buildSummaryPrompt(title, content string) string {
	var b strings.Builder
	b.WriteString("请为下面这篇文章写一段 80-120 字的中文摘要,供文章列表与对外分发的导语使用。\n")
	b.WriteString("要求:只输出摘要正文这一段话,不要任何前后缀、解释、标题或 markdown 标记;")
	b.WriteString("忠实概括全文核心内容与结论,不要照抄文章开头,不要换行,不要出现任何联系方式。\n\n")
	if t := strings.TrimSpace(title); t != "" {
		b.WriteString("文章标题:" + t + "\n")
	}
	b.WriteString("文章正文:\n")
	b.WriteString(clampSummaryInput(content))
	return b.String()
}

// clampSummaryInput 截断摘要输入:超长正文取「开头 + 结尾」,中间省略。
func clampSummaryInput(content string) string {
	runes := []rune(content)
	if len(runes) <= summaryInputHeadRunes+summaryInputTailRunes {
		return content
	}
	return fmt.Sprintf("%s\n\n……(篇幅原因,中间部分已省略)……\n\n%s",
		string(runes[:summaryInputHeadRunes]),
		string(runes[len(runes)-summaryInputTailRunes:]))
}

// cleanSummaryText 摘要轻量清洗:去引号/冒号前缀、剥加粗与行内代码标记、压缩空白、截断。
//
// prompt 已要求纯文本单段,这里只兜模型常见的小偏差(开头带「摘要:」、整段裹引号、加粗),
// 不做完整 markdown 解析。
func cleanSummaryText(s string) string {
	s = strings.TrimSpace(s)
	// 模型偶发把摘要包一层引号或加「摘要:」前缀
	s = strings.TrimPrefix(s, "摘要")
	s = strings.TrimLeft(s, ":： 「\"“")
	s = strings.TrimRight(s, "」\"”")
	s = strings.NewReplacer("**", "", "__", "", "`", "").Replace(s)
	s = strings.Join(strings.Fields(s), " ")
	if runes := []rune(s); len(runes) > summaryMaxRunes {
		s = string(runes[:summaryMaxRunes]) + "…"
	}
	return s
}
