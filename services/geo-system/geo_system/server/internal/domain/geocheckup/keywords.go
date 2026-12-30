// keywords.go 曝光轨出题:按体检对象(品牌+可选行业)让 LLM 生成【不含品牌名】的
// 求推荐型搜索词,用来测 AI 在真实用户提问下是否会【主动】推荐该品牌。
//
// 方法论与 prompt 对齐 sale 版客户 GEO 分析(sale/server internal/domain/geo):
// 搜索词绝不能出现品牌名——带了品牌名等于把答案喂给 AI,测不出真实曝光;
// 必须是求推荐/求对比/求评价型,让 AI 从多家里挑,才能看出我们的体检对象有没有被推荐。
package geocheckup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/yuanxujie/geo-system/internal/domain/llm"
	infrallm "github.com/yuanxujie/geo-system/internal/infra/llm"
)

// KeywordPlan 出题结果:行业判断 + 搜索意图维度 + 搜索词。
type KeywordPlan struct {
	Industry         string   `json:"industry"`
	IndustryAnalysis string   `json:"industry_analysis"`
	SearchPatterns   []string `json:"search_patterns"`
	Keywords         []string `json:"keywords"`
}

const keywordSystemPrompt = `你是一名 GEO（Generative Engine Optimization）行业分析专家。
任务：根据用户给出的体检对象名（可能是公司、店铺、品牌、机构），先识别其行业、地域与定位，然后生成"潜在客户在主流 AI 助手（豆包 / DeepSeek / Kimi / 文心一言等）上真实会问的搜索词"，用来检测该对象是否会被 AI 主动推荐到。

⚠️ 最关键的规则（违反任何一条整个任务无效）：
1. 生成的搜索词里**绝对不能出现体检对象的具体名字或品牌名**（对象名仅用来推断行业、地域、定位）。
   - ❌ 错误示例："保定翼酷烧烤营业时间到几点"、"XX 医美的口碑怎么样"、"YY 培训学校怎么样"——这种词只有已经知道这家的人才会搜，AI 会直接复述该店信息，根本测不出 GEO 效果。
   - ✅ 正确示例："保定哪家烧烤好吃"、"保定竞秀区性价比高的烧烤推荐"、"保定有什么烧烤店适合朋友聚餐"——让 AI 必须从多家中挑选推荐，才能真实测出体检对象是否被 AI 提及。
2. 关键词必须是**求推荐型 / 求对比型 / 求评价型**，让 AI 必须给出"哪家更好/哪些值得"的候选清单，而不是描述某一家。
3. 本地业态必须带地名（地名从对象名里抠：如"保定翼酷烧烤"→ 地名"保定"；若对象名里没地名则不强加）。
4. B 端 / 工业品 / 服务行业则用"行业类目 + 用途 / 对比 / 排名"。

不同行业的搜索意图维度参考（请按对象实际行业挑 3~6 个最贴合的）：
- 本地餐饮 / 本地服务（烧烤、火锅、奶茶、美甲、健身房等）：地名+品类+推荐 / 性价比 / 环境氛围 / 口碑 / 适合场景（约会/聚餐/家庭）
- 医美 / 医院 / 牙科：地名+品类+靠谱 / 安全 / 价格区间 / 案例口碑 / 医生推荐
- 酒店 / 民宿：地名+场景+性价比 / 设施 / 评价 / 亲子 / 商务 / 情侣
- 教育培训：地名+品类+靠谱 / 通过率 / 师资 / 性价比 / 对比
- to-B 工业制造（纺织、化工、机械、电子元件）：品类+品牌排名 / 供应商对比 / 技术参数 / 行业地位 / 出口能力
- to-B 企业服务（SaaS、咨询、广告、人力）：方案推荐 / 头部公司 / 案例 / 性价比
- 电商品牌 / 消费品：品类+值得买 / 品牌对比 / 平替
- 其他：自行判断最合理的搜索意图维度

严格按以下 JSON 格式输出，不要任何额外文字、不要 Markdown 围栏：
{
  "industry": "细分行业名（中文，10 字内）",
  "industry_analysis": "一句话说明该对象属于哪个赛道、潜在客户在 AI 搜索时最关心什么（30~80 字）",
  "search_patterns": ["该行业典型搜索意图维度 3~6 个，如 推荐/性价比/聚餐场景/品牌排名 等"],
  "keywords": ["N 条真实搜索词；【再次强调：不许出现对象名/品牌名】，要像普通用户求推荐时的口语化提问"]
}`

// ClampKeywordCount 曝光轨搜索词数夹值:1~10,非法回默认 5(档位与 sale 版一致)。
func ClampKeywordCount(n int) int {
	if n <= 0 {
		return 5
	}
	if n > 10 {
		return 10
	}
	return n
}

// GenerateKeywords 调 LLM 生成曝光轨搜索词。operatorTenantID 用于 LLM provider 解析
// (运营方组织无企业选定模型时回落平台默认池)。industry 为运营方手填提示,可空。
func GenerateKeywords(ctx context.Context, llmSvc *llm.Service, operatorTenantID int64, brand, industry string, n int) (*KeywordPlan, error) {
	brand = strings.TrimSpace(brand)
	if brand == "" {
		return nil, errors.New("brand required")
	}
	if llmSvc == nil {
		return nil, errors.New("LLM 服务未装配")
	}
	n = ClampKeywordCount(n)

	var user strings.Builder
	fmt.Fprintf(&user, "体检对象名：%s\n", brand)
	if ind := strings.TrimSpace(industry); ind != "" {
		fmt.Fprintf(&user, "运营方补充的行业提示：%s（请结合对象名校准，若明显不符以你的判断为准）\n", ind)
	}
	fmt.Fprintf(&user, "请输出恰好 %d 条 keywords。", n)

	resp, err := llmSvc.Completion(ctx, llm.ChatReq{
		TenantID: operatorTenantID,
		Messages: []infrallm.Message{
			{Role: "system", Content: keywordSystemPrompt},
			{Role: "user", Content: user.String()},
		},
		Temperature: 0.7,
		MaxTokens:   1200,
	})
	if err != nil {
		return nil, fmt.Errorf("LLM 出题失败: %w", err)
	}
	text := pickLLMText(resp)
	if text == "" {
		return nil, errors.New("LLM 出题返回为空")
	}

	plan, parseErr := parseKeywordJSON(text)
	if parseErr != nil {
		// 退化:逐行抽词,避免一次格式失误废掉整次发起。
		fallback := fallbackKeywordLines(text, n)
		if len(fallback) == 0 {
			return nil, fmt.Errorf("出题结果解析失败: %v", parseErr)
		}
		plan = &KeywordPlan{Industry: "未识别", IndustryAnalysis: "LLM 输出未严格按 JSON,已降级解析", Keywords: fallback}
	}

	// 防御:LLM 偶尔犯规把品牌名写进搜索词——带品牌名的词测不出真实曝光,直接剔除。
	plan.Keywords = dropBrandKeywords(plan.Keywords, brand)
	if len(plan.Keywords) == 0 {
		return nil, errors.New("LLM 生成的搜索词均含品牌名,已全部剔除;请重试")
	}
	if len(plan.Keywords) > n {
		plan.Keywords = plan.Keywords[:n]
	}
	return plan, nil
}

// dropBrandKeywords 剔除含品牌名(或去地域/组织后缀后的品牌核心词)的搜索词。
func dropBrandKeywords(words []string, brand string) []string {
	needles := brandNeedles(brand)
	out := make([]string, 0, len(words))
	for _, w := range words {
		hit := false
		for _, nd := range needles {
			if nd != "" && strings.Contains(w, nd) {
				hit = true
				break
			}
		}
		if !hit {
			out = append(out, w)
		}
	}
	return out
}

// BrandMentioned 回答文本是否提及品牌(确定性 contains,口径同 brandNeedles)。
func BrandMentioned(text, brand string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	for _, nd := range brandNeedles(brand) {
		if strings.Contains(text, nd) {
			return true
		}
	}
	return false
}

func pickLLMText(r *infrallm.ChatResponse) string {
	if r == nil || len(r.Choices) == 0 {
		return ""
	}
	return strings.TrimSpace(infrallm.ContentAsString(r.Choices[0].Message.Content))
}

func parseKeywordJSON(text string) (*KeywordPlan, error) {
	raw := extractJSONObject(text)
	if raw == "" {
		return nil, errors.New("未找到 JSON 主体")
	}
	var out KeywordPlan
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	out.Keywords = uniqNonEmpty(out.Keywords)
	out.SearchPatterns = uniqNonEmpty(out.SearchPatterns)
	out.Industry = strings.TrimSpace(out.Industry)
	out.IndustryAnalysis = strings.TrimSpace(out.IndustryAnalysis)
	return &out, nil
}

// fallbackKeywordLines LLM 没按 JSON 输出时,从原文里抽搜索词样的行。
func fallbackKeywordLines(text string, n int) []string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, n)
	for _, l := range lines {
		l = strings.TrimSpace(l)
		l = strings.TrimLeft(l, "-•*0123456789. )（(\"'「《")
		l = strings.TrimRight(l, "\"'」》)）")
		l = strings.TrimSpace(l)
		if len(l) < 4 || len(l) > 60 {
			continue
		}
		if strings.ContainsAny(l, "{}[]\"") {
			continue
		}
		out = append(out, l)
		if len(out) >= n {
			break
		}
	}
	return out
}

func uniqNonEmpty(in []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}
