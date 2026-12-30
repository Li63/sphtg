// local_embed.go 提供一个不依赖任何外部 API / 模型文件的纯 Go embedding 函数。
//
// 用途:
//   - 用户没配 embedding provider 时,RAG 仍能工作(基础召回)
//   - 单元测试 / 集成测试不需要外网
//
// 原理 (hashing trick / "random projection"):
//  1. 把文本切成 token:
//     - 英文:小写按空格拆词
//     - 中文(rune > 127):每个 char + 相邻 bigram
//     - 数字:整段
//  2. 每个 token 用 FNV-1a 32 位 hash
//  3. hash 低 LocalEmbedDim 位决定该 token 的维度 index
//  4. hash 高位决定 +1 / -1(sign trick,防止向量过密)
//  5. L2 normalize,得到 [-1,1] 范围、模长 1 的向量
//
// 优劣:
//
//	✓ 零依赖、零模型文件、极快(O(n) 文本长度)
//	✓ 同义不识别但"重叠词"召回有效 → 对 RAG 关键词检索够用
//	✗ 语义相似度差(比如"汽车"vs"轿车"完全不像)
//	✗ 配置真实 embedding provider 后会自动切换,留作兜底
//
// ⚠️ 维度切换约束:
//
//	chromem-go 的 collection 首次 Add 时锁定向量维度。如果先用本地(384 维)
//	入库一批,再切到 OpenAI(1536 维)或 BGE-large(1024 维),后续 Query 会报维度
//	不匹配。切换 provider 后必须:
//	  1. portal 端把该 tenant 的所有 knowledge_items 删掉再重新创建,或
//	  2. 让超管调"重置向量库"运维 endpoint(后续阶段实现)
package vector

import (
	"context"
	"hash/fnv"
	"math"
	"strings"
	"unicode"
)

// LocalEmbedDim 本地 embedding 维度。
//
// 选 384 与 BGE-small / bge-small-zh-v1.5 同维度,方便切换到真实 provider 时
// chromem collection 维度连续(不过 chromem 不强制同维,这里只是规约)。
const LocalEmbedDim = 384

// LocalEmbed 计算一段文本的本地 hash-trick embedding。
//
// 总是返回 LocalEmbedDim 维 float32 向量,模长 1。空文本返回零向量。
func LocalEmbed(text string) []float32 {
	v := make([]float32, LocalEmbedDim)
	for _, tok := range tokenize(text) {
		h := fnv.New32a()
		_, _ = h.Write([]byte(tok))
		sum := h.Sum32()
		idx := sum % uint32(LocalEmbedDim)
		// sign trick:hash 高位的奇偶决定 ±1。
		sign := float32(1)
		if (sum>>16)&1 == 0 {
			sign = -1
		}
		v[idx] += sign
	}
	// L2 normalize
	var sq float64
	for _, x := range v {
		sq += float64(x) * float64(x)
	}
	if sq > 0 {
		norm := float32(math.Sqrt(sq))
		for i := range v {
			v[i] /= norm
		}
	}
	return v
}

// LocalEmbedFn 返回符合 chromem 接口的本地 embedding 闭包。
func LocalEmbedFn() EmbedFn {
	return func(_ context.Context, text string) ([]float32, error) {
		return LocalEmbed(text), nil
	}
}

// tokenize 切词。
//
// 设计原则:
//   - 中文按 char + bigram(相邻 2 字符)。bigram 让"百度搜索"!="百度"的差异有体现
//   - 英文小写按空格拆,长度 >=2 的词才计入(过滤 "a","the" 之类)
//   - 数字保留(可能是型号 / 年份等)
func tokenize(text string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	var tokens []string
	var runes []rune
	for _, r := range text {
		runes = append(runes, r)
	}

	// 中文 unigram
	for _, r := range runes {
		if isCJK(r) {
			tokens = append(tokens, string(r))
		}
	}
	// 中文 bigram(相邻 2 个 CJK 字符)
	for i := 0; i+1 < len(runes); i++ {
		if isCJK(runes[i]) && isCJK(runes[i+1]) {
			tokens = append(tokens, string([]rune{runes[i], runes[i+1]}))
		}
	}
	// 英文 / 数字:按非字母数字分隔
	var cur strings.Builder
	flush := func() {
		s := cur.String()
		cur.Reset()
		if len(s) >= 2 {
			tokens = append(tokens, strings.ToLower(s))
		}
	}
	for _, r := range runes {
		if isCJK(r) {
			flush()
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

// isCJK 判定是否中日韩字符。简化:U+4E00-U+9FFF 包含绝大多数中文常用字。
func isCJK(r rune) bool {
	return r >= 0x4E00 && r <= 0x9FFF
}
