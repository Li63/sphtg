// contacts.go 文章联系方式的确定性识别与剥离。
//
// 背景:关闭「文章带联系方式」开关后,仅靠 prompt 负向软约束并不可靠 —— 一旦电话/微信
// 进入上下文(知识库片段、提示词模板、转化目标联系结果),LLM 经常无视指令照抄进正文。
// 这里在「LLM 出口、落库之前」做一道确定性兜底:把正文里仍出现的联系方式删掉,根治泄露。
//
// 设计取舍(必须避免误删合法正文 —— 这是比"漏删"更严重的事故):
//   - 裸手机号/座机:加【非数字边界】并只删中间分组,绝不从身份证/订单号/银行卡等更长数字串里切走一段。
//   - 网址:URL 体只含 ASCII URL 合法字符,绝不跨越中文 —— 否则会把"访问www.x.com是官网"整句吞掉。
//   - 整行删除只用于【无歧义】的联系标签(电话/手机号/座机/微信/QQ/邮箱/门店地址 等),
//     绝不含 网站/网址/官网/主页/链接/地址(裸)/邮件/手机(裸) 这类高频普通词
//     —— 它们会误删 SEO/建站类正文里的定义句、要点行、无 # 小标题。其中真出现的网址/电话交给 token 级正则。
//   - 清理空内联代码只删【真正为空】的成对反引号,绝不破坏 ``` 代码围栏 / “code“ 内联代码。
package generation

import (
	"regexp"
	"strings"
)

// contactLabelAlt 无歧义联系方式标签集合(整行删除 / 残留空标签清理共用)。
// 刻意不含 网站/网址/官网/主页/链接/地址(裸)/邮件/手机(裸):这些是高频普通词,整行删会误伤正文。
const contactLabelAlt = `联系电话|联系方式|联系人|联系我们|咨询电话|咨询热线|客服电话|客服热线|服务热线|热线电话|手机号码|手机号|电话|座机|微信号|微信|wechat|weixin|qq号|qq|邮箱|门店地址|联系地址`

var (
	// 手机号:加非数字边界,ReplaceAll 用 "$1$3" 只删中间分组,避免从更长数字串内部切走 11 位。
	reMobile = regexp.MustCompile(`(^|[^0-9])(1[3-9]\d{9})([^0-9]|$)`)
	// 座机:必带分隔符 + 非数字边界。
	reLandline = regexp.MustCompile(`(^|[^0-9])(\d{3,4}-\d{7,8})([^0-9]|$)`)
	// 邮箱。
	reEmail = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	// 网址:URL 体只含 ASCII URL 合法字符集,匹配到第一个 CJK / 空白 / 句读即止,绝不吞掉网址后的中文。
	reURL = regexp.MustCompile(`(?i)(?:https?://|www\.)[A-Za-z0-9._~:/?#@%=&+\-]+`)
	// 行内带标签的微信号 / QQ 号(标签紧贴值,如"加微信abc123""微信:abc123")。
	reInlineWxQQ = regexp.MustCompile(`(?i)(微信号?|wechat|weixin|vx|v信|qq号?)\s*[:：]?\s*[A-Za-z0-9][\w\-]{3,}`)

	// 强标签整行删除:行首(可带 markdown 列表/引用/强调符,但不含 #,故 markdown 标题安全)以无歧义联系标签 + 冒号起头。
	reContactLine = regexp.MustCompile(`(?im)^[ \t>*_~·•\-+]*(?:` + contactLabelAlt + `)[ \t]*[:：][^\n]*$`)
	// 删值后只剩标签的空行(如"电话:"或无冒号的"电话 "),整行清掉。
	reDanglingLabel  = regexp.MustCompile(`(?im)^[ \t>*_~·•\-+]*(?:` + contactLabelAlt + `)[ \t]*[:：]?[ \t]*` + "`*" + `[ \t]*$`)
	reContactHeading = regexp.MustCompile(`^#{1,6}[ \t]+(?:\*\*|__)?(?:联系我们|联系方式|联系信息|如何联系我们|联系咨询|咨询方式|咨询热线|咨询电话|联系电话|热线电话|客服电话|客服热线|服务热线)[ \t]*[:：]?(?:\*\*|__)?[ \t]*[:：]?[ \t]*#*$`)

	// 注:不做"清理空成对反引号"——空对 `` 与双反引号内联代码 ``code`` / 代码围栏 ``` 的分隔符在字符串层面
	// 完全无法区分,任何全局清理都会破坏代码块。labeled 电话行(主场景)已整行删除无残留;极少数
	// 裸内联代码包裹的 token 留下空 `` 仅是观感小瑕,远胜于损坏技术正文里的代码块。
	reEmptyParen = regexp.MustCompile(`[（(][\s、,，;；:：]*[）)]`)
	reMultiNL    = regexp.MustCompile(`\n{3,}`)
	reTrailSpace = regexp.MustCompile(`[ \t]+\n`)

	// ── 摘要专用(单行短文本)联系方式清洗 ──
	// 摘要是单行长句,联系方式常嵌在句中:绝不能用上面的「整行删除」(reContactLine 的 [^\n]*$ 会把整条
	// 摘要一并吞掉),改为【行内 token 级】删除「标签+值」与裸号码。
	//
	// 标签+值整段删(连标签一起,不留"咨询热线:"残尾):值至少 5 位字母数字(含 . _ @ -),覆盖号码/微信号/邮箱本体。
	reSummaryLabeled = regexp.MustCompile(`(?i)(?:` + contactLabelAlt + `)\s*[:：]?\s*[0-9A-Za-z][0-9A-Za-z._@\-]{4,}`)
	// 400/800 全国客服号(裸,无标签兜底):400-123-4567 / 4001234567 / 400 123 4567。座机正则不覆盖这种多段格式。
	reHotline400 = regexp.MustCompile(`(^|[^0-9])([48]00[\s\-]?\d{3,4}[\s\-]?\d{3,4})([^0-9]|$)`)
	// 收尾:删值后残留的连续标点 → 单个;标点紧贴句末标点 → 只留句末标点。
	reSummaryDupComma = regexp.MustCompile(`[，,、；;]{2,}`)
	reSummaryPunctEnd = regexp.MustCompile(`[，,、；;]+([。！？!?])`)
)

// stripSummaryContacts 摘要专用联系方式清洗(行内级,单行短文本)。
//
// 与 sanitizeContacts 的区别:不做「整行删除」(对单行摘要等于删空),改为行内删除「标签+值」与裸 token。
// 用途:摘要无条件不带联系方式(与 IncludeContactInfo 开关无关) —— 它用作列表/卡片/OG 描述/媒体导语。
func stripSummaryContacts(s string) string {
	if s = strings.TrimSpace(s); s == "" {
		return ""
	}
	s = reSummaryLabeled.ReplaceAllString(s, "") // 标签+值整段
	s = reInlineWxQQ.ReplaceAllString(s, "")     // 行内微信/QQ
	s = reHotline400.ReplaceAllString(s, "$1$3") // 400/800 裸号
	s = reMobile.ReplaceAllString(s, "$1$3")     // 裸手机(boundary 保护)
	s = reLandline.ReplaceAllString(s, "$1$3")   // 裸座机
	s = reEmail.ReplaceAllString(s, "")          // 邮箱
	s = reURL.ReplaceAllString(s, "")            // 网址
	// 收尾:清理删除后残留的悬空标点。
	s = reSummaryDupComma.ReplaceAllString(s, "，")
	s = reSummaryPunctEnd.ReplaceAllString(s, "$1")
	return strings.Trim(s, " \t，,、;；")
}

// looksLikeContact 判断一段文本是否属于「联系方式类型」(含电话/座机/邮箱/网址/微信号/QQ)。
//
// 用途:转化目标的「联系结果」是自由文本,可能是真联系方式(电话/微信),也可能是非联系方式动作
// (如"预约试听""下载白皮书")。关闭总开关时,只对联系方式类型的联系结果做抑制,非联系方式动作保留。
func looksLikeContact(s string) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	return reMobile.MatchString(s) || reEmail.MatchString(s) || reURL.MatchString(s) ||
		reLandline.MatchString(s) || reInlineWxQQ.MatchString(s)
}

// sanitizeContacts 从正文中删除联系方式,返回清理后的内容。
//
// 调用约束:正文【多行】场景专用,仅在「关闭带联系方式开关」时调用(IncludeContactInfo=false)。
// 摘要(单行短文本)请用 stripSummaryContacts —— 本函数的「整行删除」会把单行摘要删空。
//
// 幂等:重复调用结果一致。设计上「宁可漏删个别物理地址,也绝不误删正文」。
func sanitizeContacts(content string) string {
	if strings.TrimSpace(content) == "" {
		return content
	}
	out := content
	// 1) 无歧义强标签整行删除(电话/微信/邮箱/座机/客服热线/门店地址 等)。
	out = reContactLine.ReplaceAllString(out, "")
	// 2) 行内带标签的微信号 / QQ 号。
	out = reInlineWxQQ.ReplaceAllString(out, "")
	// 3) 裸 token:手机号/座机(boundary 保护,$1$3 只删中间分组)、邮箱、网址。
	out = reMobile.ReplaceAllString(out, "$1$3")
	out = reLandline.ReplaceAllString(out, "$1$3")
	out = reEmail.ReplaceAllString(out, "")
	out = reURL.ReplaceAllString(out, "")
	// 4) 清理删值后残留:空标签行、空括号(不动反引号,避免破坏代码块)。
	out = reDanglingLabel.ReplaceAllString(out, "")
	out = reEmptyParen.ReplaceAllString(out, "")
	// 5) 收尾:去行尾空白、压缩多余空行。
	out = reTrailSpace.ReplaceAllString(out, "\n")
	out = reMultiNL.ReplaceAllString(out, "\n\n")
	out = strings.TrimSpace(out)
	if out != strings.TrimSpace(content) {
		out = stripTrailingDanglingContactHeadings(out, content)
	}
	return out
}

func stripTrailingDanglingContactHeadings(out, original string) string {
	lines := strings.Split(out, "\n")
	origTrimmed := strings.TrimSpace(original)
	for {
		targetIdx := -1
		for i := len(lines) - 1; i >= 0; i-- {
			trimmed := strings.TrimSpace(lines[i])
			if trimmed == "" || separatorPattern.MatchString(trimmed) ||
				inlinePlaceholderPattern.FindString(trimmed) == trimmed ||
				(strings.HasPrefix(trimmed, "<!--") && strings.HasSuffix(trimmed, "-->")) {
				continue
			}
			if reContactHeading.MatchString(trimmed) && !strings.HasSuffix(origTrimmed, trimmed) {
				targetIdx = i
			}
			break
		}
		if targetIdx < 0 {
			break
		}
		lines = append(lines[:targetIdx], lines[targetIdx+1:]...)
	}
	cleaned := reMultiNL.ReplaceAllString(strings.Join(lines, "\n"), "\n\n")
	return strings.TrimSpace(cleaned)
}
