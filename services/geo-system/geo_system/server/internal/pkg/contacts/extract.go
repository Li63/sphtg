// Package contacts 从一段自然语言文本里【确定性抽取】联系方式(手机号/座机/400/邮箱/带标签微信QQ)。
//
// ⚠ 方向与 internal/domain/generation/contacts.go 相反:那个是「文章出口剥离联系方式」(把号码删掉),
// 这个是「对话入口抽取联系方式」(把号码捞出来落客资)。两者刻意分包,绝不可互相复用,以免方向错乱。
//
// 设计取舍:
//   - 手机号用 1[3-9] 前缀 + 10 位 + 非数字边界,避免从订单号/身份证等更长数字串里误切;
//   - 微信/QQ 裸号歧义大,只收【带标签】的(如「微信:abc123」),降误报;
//   - 纯确定性正则,PII 不出服务器、不喂 LLM(隐私)。
package contacts

import (
	"regexp"
	"strings"
)

var (
	// 手机号:1[3-9] 开头 11 位。用 \b 零宽边界(而非消费式 [^0-9])——既挡住身份证/订单号等更长
	// 数字串(\b 不会出现在长数字串内部,11 位子串两端无边界故不匹配),又不吞掉分隔符,
	// 故"13800138000,13900139000"这种相邻号码两个都能抽到(消费式会吞掉中间分隔符漏掉第二个)。
	reMobile = regexp.MustCompile(`\b(1[3-9]\d{9})\b`)
	// 座机:区号-号码,必带分隔符。
	reLandline = regexp.MustCompile(`\b(\d{3,4}-\d{7,8})\b`)
	// 400/800 全国客服号(多段格式)。
	reHotline400 = regexp.MustCompile(`\b([48]00[\s\-]?\d{3,4}[\s\-]?\d{3,4})\b`)
	// 邮箱。
	reEmail = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	// 带标签的微信号 / QQ 号(只收带标签的,降误报)。
	reLabeledWxQQ = regexp.MustCompile(`(?i)(?:微信号?|wechat|weixin|vx|v信|qq号?)\s*[:：]?\s*([A-Za-z0-9][\w\-]{3,})`)
)

// Result 抽取结果(各项已去重保序)。
type Result struct {
	Phones  []string // 手机号 / 座机 / 400
	Emails  []string
	Wechats []string // 带标签的微信号 / QQ 号
}

// Empty 没抽到任何联系方式。
func (r Result) Empty() bool {
	return len(r.Phones) == 0 && len(r.Emails) == 0 && len(r.Wechats) == 0
}

// HasContact 文本里是否含可识别的联系方式(对话热路径用它先短路,避免无谓抽取)。
func HasContact(text string) bool {
	return !Extract(text).Empty()
}

// Extract 确定性抽取一段文本里的联系方式。
func Extract(text string) Result {
	text = strings.TrimSpace(text)
	var r Result
	if text == "" {
		return r
	}
	r.Phones = appendCaptured(r.Phones, reMobile.FindAllStringSubmatch(text, -1))
	r.Phones = appendCaptured(r.Phones, reLandline.FindAllStringSubmatch(text, -1))
	r.Phones = appendCaptured(r.Phones, reHotline400.FindAllStringSubmatch(text, -1))
	for _, m := range reEmail.FindAllString(text, -1) {
		r.Emails = addUnique(r.Emails, strings.TrimSpace(m))
	}
	r.Wechats = appendCaptured(r.Wechats, reLabeledWxQQ.FindAllStringSubmatch(text, -1))
	return r
}

// appendCaptured 把每个匹配的第 1 个捕获组(去空白/空格/连字符)去重加入。
func appendCaptured(dst []string, matches [][]string) []string {
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		v := strings.TrimSpace(m[1])
		v = strings.ReplaceAll(v, " ", "")
		if v != "" {
			dst = addUnique(dst, v)
		}
	}
	return dst
}

func addUnique(dst []string, v string) []string {
	for _, x := range dst {
		if x == v {
			return dst
		}
	}
	return append(dst, v)
}

// First 取切片首元素(空则空串),便于落库时取主联系方式。
func First(ss []string) string {
	if len(ss) > 0 {
		return ss[0]
	}
	return ""
}
