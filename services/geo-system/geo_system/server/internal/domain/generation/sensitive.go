// sensitive.go 敏感话术禁用词的确定性出口过滤。
//
// 背景:企业可在备语料维护「敏感话术模板」(如医疗行业禁提"手术室/X光"),生成文章时多选启用。
// 纯 prompt 负向约束不可靠(与联系方式过滤同教训),故与 sanitizeContacts 同位置做确定性兜底:
// prompt 已列出【敏感话术硬约束】,这里在正文/摘要出口把仍然溜出来的禁用词整词删除。
//
// 设计取舍:
//   - 只做「整词删除」不做同义替换 —— 机械替换可能引入新的违规表述;prompt 约束已让 LLM 用安全
//     表述改写,这层兜底极少触发,触发时宁可句子略生硬也绝不让禁用词外发(fail-closed)。
//   - 词条按长度降序处理:先删长词再删短词,避免"手术室"被"手术"先匹配后残留"室"。
//   - 命中会记 Warn 日志(租户/词/次数),便于运营复盘哪些模板经常被 LLM 顶撞。
package generation

import (
	"sort"
	"strings"

	"go.uber.org/zap"
)

// maxSensitivePhrases 单次生成注入 prompt 的禁用词上限:防超长模板把 user prompt 撑爆。
// 超出部分仍参与出口确定性删除(ScrubSensitivePhrases 不设上限),只是不再逐词写进 prompt。
const maxSensitivePhrases = 200

// normalizeSensitivePhrases 清洗禁用词列表:去首尾空白、去空串、去重(保序),并截断到 prompt 注入上限。
func normalizeSensitivePhrases(phrases []string) []string {
	if len(phrases) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(phrases))
	out := make([]string, 0, len(phrases))
	for _, p := range phrases {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
		if len(out) >= maxSensitivePhrases {
			break
		}
	}
	return out
}

// ScrubSensitivePhrases 从文本中整词删除全部禁用词,返回清理后文本与总命中次数。
// 幂等:重复调用结果一致。空词表/空文本原样返回。
func ScrubSensitivePhrases(content string, phrases []string) (string, int) {
	if content == "" || len(phrases) == 0 {
		return content, 0
	}
	// 长词优先:避免短词先删导致长词残缺(如先删"手术"剩"室")。
	words := make([]string, 0, len(phrases))
	seen := make(map[string]struct{}, len(phrases))
	for _, p := range phrases {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		words = append(words, p)
	}
	sort.Slice(words, func(i, j int) bool { return len([]rune(words[i])) > len([]rune(words[j])) })

	hits := 0
	for _, w := range words {
		if n := strings.Count(content, w); n > 0 {
			hits += n
			content = strings.ReplaceAll(content, w, "")
		}
	}
	return content, hits
}

// scrubSensitive 出口过滤包装:执行删除并把命中情况记日志(kind 标注 content/summary 便于排查)。
func (s *Service) scrubSensitive(text string, req Req, kind string) string {
	if text == "" || len(req.SensitivePhrases) == 0 {
		return text
	}
	cleaned, hits := ScrubSensitivePhrases(text, req.SensitivePhrases)
	if hits > 0 && s.log != nil {
		s.log.Warn("generation: 敏感话术出口兜底触发(prompt 约束被 LLM 顶撞,已确定性删除)",
			zap.Int64("tenant_id", req.TenantID),
			zap.String("kind", kind),
			zap.Int("hits", hits))
	}
	return cleaned
}
