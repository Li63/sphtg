// preamble.go LLM「开场白/元话语」的确定性剥离。
//
// 背景:即便 prompt 反复要求「直接从正文开始」,模型仍会概率性地在正文最前面写一段客服腔开场白,
// 例如:「好的,作为一位专业的 GEO 行业分析师,我将按照您的要求,为您撰写这篇关于 XX 的深度测评文章,
// 并严格遵循所有格式、内容与约束条件。」——这段不属于文章,会原样落库、发布到媒体。
//
// 这里在「LLM 出口、落库之前」做一道确定性兜底:只剥掉正文【最开头】连续的元话语段落/句子,
// 一旦遇到第一处实质正文(markdown 标题、或非元话语句子)立即停手,绝不误伤正文。
package generation

import (
	"regexp"
	"strings"
)

// reConfirmOpener 规则 A:整行以「确认词 + 标点」起头(好的,/好,/当然,/收到,…)。
// 这是最高精度的开场白信号 —— 正文绝不会以「好的,」这类对话确认词开头。
// 注意必须紧跟标点:避免误伤「好物推荐」「好的产品如下」(确认词后非标点)。
var reConfirmOpener = regexp.MustCompile(`^\s*(?:好的|好|OK|ok|当然|明白|没问题|收到|了解)[,，。!！]`)

// selfRefWritePhrases 规则 B:自指「(我来/我将)为您撰写【这篇文章】」类承诺短语。
// 这些短语几乎只出现在 LLM 开场白里(模型在谈论"写这篇文章"这件事本身),正文谈的是主题而非写作动作。
// 刻意【不】收录「作为一位/严格遵循/按照要求」等——它们在中文第一人称正文口吻里也合法出现,收录会误删正文。
var selfRefWritePhrases = []string{
	"为您撰写", "为你撰写", "为您写这", "为您创作", "为您呈现这", "为您整理这", "为您准备这",
	"撰写这篇", "撰写本文", "撰写这份", "创作这篇", "创作本文", "写这篇文章", "呈现这篇", "完成这篇",
	"我来为您撰", "我将为您撰", "我会为您撰", "我来为您写", "我将为您写",
	"以下是为您", "以下是这篇", "下面是为您", "下面这篇",
}

// looksLikeMeta 判断一行是否「整体就是一句开场白元话语」。高精度优先(宁可漏剥,绝不误删正文):
//
//	规则 A:以确认词(好的,/当然,…)起头 → 是开场白。
//	规则 B:含「为您撰写这篇文章」类自指写作承诺,且整行不太长(≤120 字)→ 是开场白。
//
// markdown 标题/列表/引用绝不当开场白。第一人称正文口吻(如「作为一位深耕…的人,我严格遵循…」)不会命中。
func looksLikeMeta(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	if strings.HasPrefix(t, "#") || strings.HasPrefix(t, ">") ||
		strings.HasPrefix(t, "-") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "|") {
		return false
	}
	if reConfirmOpener.MatchString(t) {
		return true
	}
	if len([]rune(t)) <= 120 {
		for _, p := range selfRefWritePhrases {
			if strings.Contains(t, p) {
				return true
			}
		}
	}
	return false
}

// stripLLMPreamble 剥除正文最开头连续的开场白行;遇到第一处实质正文立即停止。
// 幂等:重复调用结果一致。设计原则同 sanitizeContacts —— 宁可漏剥个别开场白,也绝不误删正文。
func stripLLMPreamble(content string) string {
	if strings.TrimSpace(content) == "" {
		return content
	}
	lines := strings.Split(content, "\n")
	cut := 0          // 已确认属于开场白的行数(将被删除)
	scanned := 0      // 已扫描的非空行(开场白只可能在最前几行)
	const maxScan = 4 // 最多在前 4 个非空行里找开场白,超过即认定进入正文
	for i := 0; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue // 前导空行跟随被删,不计入扫描
		}
		scanned++
		if scanned > maxScan {
			break
		}
		if looksLikeMeta(t) {
			cut = i + 1
			continue
		}
		break // 第一处实质正文 → 停手
	}
	if cut == 0 {
		return content
	}
	return strings.TrimSpace(strings.Join(lines[cut:], "\n"))
}
