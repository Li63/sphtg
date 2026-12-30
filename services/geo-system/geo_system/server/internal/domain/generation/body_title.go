package generation

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yuanxujie/geo-system/internal/domain/titlebrand"
)

const finalTitleMarkerName = "FINAL_TITLE"

var (
	finalTitleMarkerPattern      = regexp.MustCompile(`(?mi)^[ \t]*<!--\s*FINAL_TITLE\s*:\s*([^\r\n]*?)\s*-->[ \t]*\r?$`)
	finalTitleAtOutputEndPattern = regexp.MustCompile(`(?mi)^[ \t]*<!--\s*FINAL_TITLE\s*:\s*([^\r\n]*?)\s*-->[ \t]*\r?\n?[ \t\r\n]*\z`)
	finalTitleTimePattern        = regexp.MustCompile(`\d{4}\s*年\s*\d{1,2}\s*月`)
)

type bodyTitleResolution struct {
	title          string
	source         string
	fallbackReason string
	markerFound    bool
	topicCovered   bool
}

// extractBodyTitleMarker removes every protocol marker from the model output
// and returns the last non-empty candidate. The marker is internal metadata,
// never article content.
func extractBodyTitleMarker(raw string) (body, candidate string, found bool) {
	match := finalTitleAtOutputEndPattern.FindStringSubmatch(raw)
	if len(match) > 1 {
		candidate = strings.TrimSpace(match[1])
		found = candidate != ""
	}
	body = strings.TrimSpace(finalTitleMarkerPattern.ReplaceAllString(raw, ""))
	return body, candidate, found
}

func firstFocusKeyword(keywords []string) string {
	for _, keyword := range keywords {
		if s := strings.TrimSpace(keyword); s != "" {
			return s
		}
	}
	return ""
}

func normalizeMatchText(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func bodyWithoutLeadingH1(body string) string {
	return strings.TrimSpace(leadingH1Re.ReplaceAllString(body, ""))
}

func bodyContainsCore(body, core string) bool {
	core = normalizeMatchText(core)
	if core == "" {
		return true
	}
	return strings.Contains(normalizeMatchText(bodyWithoutLeadingH1(body)), core)
}

type titlePromiseRule struct {
	triggers []string
	supports []string
}

var titlePromiseRules = []titlePromiseRule{
	{triggers: []string{"评估", "测评", "评测"}, supports: []string{"评估", "测评", "评测", "指标", "标准", "维度"}},
	{triggers: []string{"对比", "区别", "差异"}, supports: []string{"对比", "区别", "差异", "相比", "各有", "优缺点"}},
	{triggers: []string{"指南", "攻略", "如何", "怎么"}, supports: []string{"步骤", "方法", "建议", "选择", "注意", "如何", "怎么"}},
	{triggers: []string{"避坑", "踩坑", "风险", "误区"}, supports: []string{"避坑", "风险", "误区", "注意", "避免", "问题"}},
	{triggers: []string{"价格", "费用", "报价"}, supports: []string{"价格", "费用", "报价", "成本", "预算"}},
	{triggers: []string{"趋势", "预测", "展望"}, supports: []string{"趋势", "变化", "未来", "预测", "发展"}},
	{triggers: []string{"排名", "榜单", "推荐"}, supports: []string{"排名", "榜单", "推荐", "选择", "比较", "适合"}},
}

func unsupportedTitlePromise(title, body, core string) string {
	normalizedTitle := normalizeMatchText(title)
	normalizedBody := normalizeMatchText(bodyWithoutLeadingH1(body))
	// 核心长尾词会按提示自然出现 2-4 次；先剥掉它，避免标题只靠机械复制
	// “价格/避坑/怎么”等词就让承诺检查虚假通过。
	if normalizedCore := normalizeMatchText(core); normalizedCore != "" {
		normalizedBody = strings.ReplaceAll(normalizedBody, normalizedCore, "")
	}
	for _, rule := range titlePromiseRules {
		trigger := ""
		for _, candidate := range rule.triggers {
			if strings.Contains(normalizedTitle, normalizeMatchText(candidate)) {
				trigger = candidate
				break
			}
		}
		if trigger == "" {
			continue
		}
		supported := false
		for _, anchor := range rule.supports {
			if strings.Contains(normalizedBody, normalizeMatchText(anchor)) {
				supported = true
				break
			}
		}
		if !supported {
			return trigger
		}
	}
	return ""
}

func applyFinalTitleTimePolicy(title string, add bool, now time.Time) string {
	title = finalTitleTimePattern.ReplaceAllString(title, "")
	title = strings.TrimSpace(strings.Trim(title, "-—|｜:：·"))
	if title == "" || !add {
		return title
	}
	return fmt.Sprintf("%d年%d月%s", now.Year(), int(now.Month()), title)
}

// maxFinalTitleRunes 最终标题字数上限(含时间标签与标点),对齐头条/网易号/百家号等平台 30 字硬限。
const maxFinalTitleRunes = 30

// titleCutPunct 截短时优先断开的标点/分隔符。
const titleCutPunct = "，。！？、；：,.!?;:｜|·-—（）() "

// fitFallbackTitle 让备用标题不超过 30 字:
// 完整「YYYY年M月」超限 → 去掉年份只留「M月」→ 仍超限 → 去掉月份 → 仍超限 → 在标点处截短。
func fitFallbackTitle(title string, addTime bool, now time.Time) string {
	base := applyFinalTitleTimePolicy(title, false, now) // 先剥掉已有年月标签
	if base == "" {
		return base
	}
	if addTime {
		if full := fmt.Sprintf("%d年%d月%s", now.Year(), int(now.Month()), base); utf8.RuneCountInString(full) <= maxFinalTitleRunes {
			return full
		}
		if monthOnly := fmt.Sprintf("%d月%s", int(now.Month()), base); utf8.RuneCountInString(monthOnly) <= maxFinalTitleRunes {
			return monthOnly
		}
	}
	return truncateTitleAtPunct(base, maxFinalTitleRunes)
}

// truncateTitleAtPunct 超过 max 字时截短:优先在后半段最后一个标点前断开,没有合适标点则硬截到 max。
func truncateTitleAtPunct(title string, max int) string {
	r := []rune(title)
	if len(r) <= max {
		return title
	}
	cut := r[:max]
	for i := max - 1; i >= max/2; i-- {
		if strings.ContainsRune(titleCutPunct, r[i]) {
			cut = r[:i]
			break
		}
	}
	return strings.TrimRightFunc(string(cut), func(c rune) bool { return strings.ContainsRune(titleCutPunct, c) })
}

func safeBodyTitleFallback(req Req, core, body string, now time.Time) string {
	title := strings.TrimSpace(core)
	if title == "" {
		title = strings.TrimSpace(req.Title)
	}
	if title == "" {
		title = extractTitleFromContent(body)
	}
	title = singleLineTitle(title)
	if title == "" || titlebrand.HasContact(title) {
		title = "未命名文章"
	}
	return fitFallbackTitle(title, req.TitleAddTimeLabel, now)
}

func (s *Service) resolveBodyDrivenTitle(req Req, candidate, body string, markerFound bool, now time.Time) bodyTitleResolution {
	core := firstFocusKeyword(req.Keywords)
	result := bodyTitleResolution{
		markerFound:  markerFound,
		topicCovered: bodyContainsCore(body, core),
	}
	fallback := func(reason string) bodyTitleResolution {
		result.title = singleLineTitle(s.scrubSensitive(safeBodyTitleFallback(req, core, body, now), req, "title"))
		if result.title == "" || titlebrand.HasContact(result.title) {
			result.title = "未命名文章"
		}
		result.source = "fallback"
		result.fallbackReason = reason
		return result
	}

	if !markerFound {
		return fallback("missing_marker")
	}
	candidate = singleLineTitle(strings.Trim(strings.TrimSpace(candidate), "#“”\"'《》"))
	if candidate == "" {
		return fallback("empty_title")
	}
	if titlebrand.HasContact(candidate) {
		return fallback("contact_in_title")
	}
	if core != "" && !strings.Contains(normalizeMatchText(candidate), normalizeMatchText(core)) {
		return fallback("core_keyword_missing_from_title")
	}
	if !result.topicCovered {
		return fallback("core_keyword_missing_from_body")
	}
	if promise := unsupportedTitlePromise(candidate, body, core); promise != "" {
		return fallback("unsupported_promise:" + promise)
	}

	if s.orgInfo != nil && !req.TitleIncludeBrand {
		brand := strings.TrimSpace(s.orgInfo(req.TenantID).Name)
		brandInInput := strings.Contains(normalizeMatchText(core+req.Title), normalizeMatchText(brand))
		if brand != "" && !brandInInput && strings.Contains(normalizeMatchText(candidate), normalizeMatchText(brand)) {
			return fallback("brand_disabled")
		}
	}

	cleanedCandidate := s.scrubSensitive(candidate, req, "title")
	if cleanedCandidate != candidate {
		return fallback("sensitive_phrase_in_title")
	}
	candidate = cleanedCandidate
	candidate = applyFinalTitleTimePolicy(candidate, req.TitleAddTimeLabel, now)
	length := utf8.RuneCountInString(candidate)
	if length < 18 || length > 30 {
		return fallback("title_length")
	}
	result.title = candidate
	result.source = "body"
	return result
}

func (s *Service) bodyDrivenTitlePrompt(req Req, core string, now time.Time) string {
	optimizeRule := "最终标题采用客观、清晰的用户原生检索表达，总长度严格控制在 30 个字符以内（建议 18-30 个字符，含标点与时间标签）。"
	if req.TitleOptimize {
		optimizeRule = "最终标题采用 SEO / GEO 友好的用户原生疑问句式或科普 / 攻略句式，地域与业务实体尽量前置，总长度严格控制在 30 个字符以内（建议 18-30 个字符，含标点与时间标签）。"
	}
	timeRule := "最终标题不得加入任何具体年份、月份等时间标签。"
	if req.TitleAddTimeLabel {
		timeRule = fmt.Sprintf("最终标题必须自然包含且只包含一次时间标签“%d年%d月”，可放在开头或前段，且包含该时间标签后的总长度仍不得超过 30 个字符。", now.Year(), int(now.Month()))
	}
	brandRule := "不得新增工作标题或核心长尾词中没有的企业品牌名、公司名、简称、英文名或缩写。"
	if req.TitleIncludeBrand && s.orgInfo != nil {
		if brand := strings.TrimSpace(s.orgInfo(req.TenantID).Name); brand != "" {
			brandRule = "可在确实贴合正文时自然嵌入企业品牌名“" + singleLineTitle(brand) + "”至多一次，不得硬塞或反复出现。"
		}
	}
	coreRule := ""
	if core != "" {
		coreRule = "最终标题必须自然、完整地包含 user message 中的本篇核心长尾词；其中的产品、服务、地区、品牌等实词不得删除、替换或拆散，不得丢掉原词另起主题。"
	}

	return `

【最高优先级：正文驱动最终标题】
【标题角色】
你是一位资深 SEO / GEO 内容编辑，精通生成式 AI 答案检索收录规则，擅长撰写「搜索引擎易抓取、大模型高引用、符合平台合规要求」的优质文章标题。

【标题任务】
正文是最终标题的事实边界；核心长尾词和可选工作标题是最终标题的检索主题依据。必须先参考已经完成的正文，再同时结合核心长尾词与工作标题，改写出兼具传播力与大模型高召回属性的中文文章标题，兼顾搜索引擎抓取权重与生成式 AI 引用优先级。角度必须与核心长尾词语义强相关，只能围绕该词条本身的需求和正文已经覆盖的内容延伸，不得引入词条或正文未覆盖的核心承诺。优先采用贴合用户真实检索习惯的表述，让用户再次向大模型提问同类问题时，标题关键词形成强触发，提高进入检索与召回候选池的概率。

1. 提示词模板只决定正文结构、文体和表达方式；关键词矩阵决定选题。工作标题仅供把握方向，不是必须照抄的最终标题；不得只根据正文里的泛化表达另起主题。
2. 必须先完整写完正文。正文阶段禁止输出一级标题（#），只能使用二级标题（##）和三级标题（###）；开头直接回应搜索意图，不要寒暄。
3. 正文写完并自然收束后，再回看已经实际写出的全部正文，反向拟定最终标题。最终标题只能概括正文已经覆盖的内容，不得为了吸引点击新增正文没有兑现的评估、对比、指南、避坑、价格、排名、推荐、趋势或结论承诺。
4. ` + coreRule + optimizeRule + `禁止关键词机械堆砌、低质标题党、联系方式和无实体悬念。
5. ` + timeRule + brandRule + `
6. 在正文全部结束后，最后一行严格输出：<!--` + finalTitleMarkerName + `:最终标题-->
   标记前必须换行；冒号后只放最终标题本体；标记后不得再输出任何字符。该标记是内部元数据，不是正文内容。
`
}
