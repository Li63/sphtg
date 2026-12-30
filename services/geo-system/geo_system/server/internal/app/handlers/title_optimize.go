// title_optimize.go 「文章标题:时间标签 + 二次优化」共享 helper。
//
// 两个能力被拆成各自独立、可分别开关的步骤(都默认开启):
//   - 时间标签 (addTimeLabel):在标题中加入「YYYY年M月」时间标签。
//   - 二次优化 (optimize)    :调用 LLM 把原始标题/关键词词条改写为更具传播力的中文标题。
//
// 同时被两条入口复用:
//   - GenerateTitle (单条候选标题):一次 5 条候选 → 5 条改写版
//   - BulkCreate    (批量任务):每条入队前的关键词词条 → 完整标题
//
// 策略:二次优化时一次 LLM 调用至多处理 titleOptimizeBatchSize 条;失败的整批降级为原文本
// (若开了时间标签,仍确定性补上),保证 out 与 src 长度始终一致(上游可无脑用 out 入队/返回)。
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/aiprompt"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/domain/titlebrand"
)

// titleOptimizeBatchSize 单次 LLM 调用最多优化几条标题。
// 20 来自:中文标题 30 字以内 × 20 条 + prompt 模板 ≈ 1500 token,远低于 GenerateText 4000 上限,
// 同时让 1000 篇批量任务在 50 次调用内完成 (单次约 2-4s,整体 2-3 分钟可接受)。
const titleOptimizeBatchSize = 20

// titleJSONStrictTail is deliberately specific to this endpoint. The shared
// JSON tail describes object schemas, while title optimization returns a
// positional string array and must not invite extra fields.
const titleJSONStrictTail = `
【输出格式硬约束（必须严格遵守）】
- 只输出一个 JSON 字符串数组，不要任何解释、不要前后空话、不要 markdown 代码围栏（例如不要 ` + "```json" + `）
- 数组长度严格等于输入条数，顺序与输入一一对齐
- 每个元素只能是一个中文标题字符串，使用双引号；不要尾随逗号
- 输出之后立刻结束，不要追加任何额外字符
`

// listNumberPrefix 只匹配「列表行号前缀」:1-3 位数字 + 分隔符(. 、 ) )) + 紧跟的一个非数字字符。
//
// 关键修复:旧实现用 strings.TrimLeft(s, "0123456789.、) ") 会把开头所有数字字符吃光,
// 导致「2025年6月制造业GEO优化…」被截成「年6月制造业GEO优化…」(2025 整段被删)。
//
// 末尾的 (\D) 捕获组是第二层防御:要求分隔符后必须跟「非数字」才算行号,替换时用 ${1} 把它原样留回。
// 这样可同时区分:
//   - "2025年6月…"  数字后是「年」非分隔符 → 不匹配, 年份保留 (修复"年6月"丢年份 bug)
//   - "3.5吨叉车…"   句点后是数字 5 → 不匹配, 小数保留 (避免截成「5吨…」)
//   - "1. 标题" / "12、清单" / "3) 案例" → 命中, 去掉真行号
var listNumberPrefix = regexp.MustCompile(`^\s*\d{1,3}\s*[.、)）]\s*(\D)`)

// stripListNumberPrefix 去掉 LLM 偶尔带出的「1. 」「2、」「3)」行号,
// 但保留以年份 / 小数 / 数字开头的正文 (如 "2025年6月…"、"3.5吨…"、"5G…")。
func stripListNumberPrefix(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimSpace(listNumberPrefix.ReplaceAllString(s, "${1}"))
}

// titleYearMonth 返回 now 对应的 "YYYY年M月" 时间标签 (月份不补前导零)。
func titleYearMonth(now time.Time) string {
	return fmt.Sprintf("%d年%d月", now.Year(), int(now.Month()))
}

// existingTimeLabel 宽松匹配标题中已存在的「YYYY年M月」时间标签,容忍补零与空格
// (如 "2025年6月" / "2025年06月" / "2025 年 6 月")。
//
// 用于 prependTimeLabel 判重:若只用 strings.Contains 精确比对当前 yearMonth("2025年6月"),
// 当 LLM 把月份归一化成补零的 "2025年06月" 时,Contains 会漏判并再前置一次,
// 产出「2025年6月2025年06月…」双标签 —— 正是用户最初报告的「标题时间表述异常」同类问题。
var existingTimeLabel = regexp.MustCompile(`\d{4}\s*年\s*\d{1,2}\s*月`)

// prependTimeLabel 在标题前确定性加上「YYYY年M月」时间标签;
// 若标题里已存在任意「YYYY年M月」时间标签(含补零/空格变体),则原样返回,避免重复出现。
func prependTimeLabel(title, yearMonth string) string {
	s := strings.TrimSpace(title)
	if s == "" {
		return s
	}
	if existingTimeLabel.MatchString(s) {
		return s
	}
	return yearMonth + s
}

// sanitizeBrand 把企业品牌名 (org.Name) 清洗成可安全拼入系统 prompt 的单行短文本:
// 去掉换行/制表符 (防租户把企业名设成含越权指令的多行串、破坏 prompt 结构),
// 并截断到 40 字符 (防异常长企业名撑大 prompt、抬高 token 成本)。品牌名仍全程变量化。
func sanitizeBrand(name string) string {
	s := strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(name)
	s = strings.Join(strings.Fields(s), " ") // 折叠连续空白
	return truncateRune(s, 40)
}

// dedupeStrings 按值保序去重 (顺带丢弃空串),供二次优化后避免返回重复候选标题。
func dedupeStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		t := strings.TrimSpace(s)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// resolveTitleToggles 解析两个独立开关,均默认 true (用 *bool 区分「未传」与「显式 false」)。
//
// legacy 是旧前端的单一字段 optimize_with_time:仅当两个新字段都未传时,用 legacy 同步两者,
// 保证老调用方行为不变;只要任一新字段出现,就以新字段为准、忽略 legacy。
func resolveTitleToggles(addTimeLabel, optimizeTitle, legacy *bool) (bool, bool) {
	if addTimeLabel == nil && optimizeTitle == nil && legacy != nil {
		return *legacy, *legacy
	}
	at := true
	if addTimeLabel != nil {
		at = *addTimeLabel
	}
	ot := true
	if optimizeTitle != nil {
		ot = *optimizeTitle
	}
	return at, ot
}

// resolveBrandToggle 解析「标题带品牌词」开关。
//
// 与时间标签 / 二次优化两个【默认开启】的开关不同:品牌词默认【关闭】(标题默认不带品牌词)——
// 这是产品方定的默认值。未传(老前端 / 缺省)即按 false 处理,只有显式 true 才在标题里嵌入品牌名。
func resolveBrandToggle(includeBrand *bool) bool {
	return includeBrand != nil && *includeBrand
}

// titleBrandRule 生成「标题品牌词」约束行,作为可选开关(默认关闭=标题不带品牌词)。
//
//   - includeBrand=true 且有品牌名:鼓励自然嵌入企业品牌名至多 1 次(老行为)。
//   - includeBrand=false(默认):明确【禁止】标题出现企业品牌名 / 公司名,保持中立表述。
//
// brand 已由调用方 sanitizeBrand 清洗;为空时不点名具体品牌,仍给出通用的禁出现约束。
func titleBrandRule(includeBrand bool, brand string) string {
	if includeBrand {
		if brand == "" {
			return ""
		}
		return "- 可自然嵌入企业品牌名「" + brand + "」至多 1 次,不允许硬塞或反复出现;若品牌名与主题不贴合,可不出现\n"
	}
	// 关闭=「不新增」而非「见了就删」:词条本身带品牌(如"某某科技总部在哪里")时必须原样保留 ——
	// 那是词条的主题主体,剥掉品牌等于把品牌问句劫持成匿名泛题(线上实拍:「福宝科技总部在哪里」
	// 被改成「河北这家科技公司总部到底设在哪个城市」,写公司总部的文章标题不敢提公司名)。
	line := "- 不要新增「原词条里没有的」企业品牌名 / 公司名称(含简称、英文名或缩写);但若某条词条本身就包含品牌名或公司名,改写后必须【原样保留】它,不得删除或替换成\"这家公司/某企业\"等模糊指代"
	if brand != "" {
		line += "(即:词条没提「" + brand + "」就不要写它;词条里已有「" + brand + "」就必须保留)"
	}
	return line + "\n"
}

// titleHasContact 标题是否携带联系方式(电话/网址等)。
// 权威实现在 titlebrand.HasContact(自动任务单篇标题链共用同一道闸,双链绝不漂移)。
func titleHasContact(s string) bool {
	return titlebrand.HasContact(s)
}

// titleFaithful 判断改写标题是否忠实于原词条(≥3 字连续共串)。
// 权威实现在 titlebrand.Faithful(与自动任务单篇标题链共用,取舍与实拍案例见彼处注释)。
func titleFaithful(src, rewritten string) bool {
	return titlebrand.Faithful(src, rewritten)
}

// optimizeTitles 按两个独立开关改写一组原始标题 / 关键词词条:
//   - addTimeLabel: 是否在标题中加入「YYYY年M月」时间标签
//   - optimize:     是否做二次优化 (LLM 改写为更具传播力的标题)
//
// 四种组合:
//
//	optimize=true,  addTimeLabel=true  → LLM 改写 + 必含时间标签
//	optimize=true,  addTimeLabel=false → LLM 改写,不含任何时间标签
//	optimize=false, addTimeLabel=true  → 不调 LLM,确定性前置「YYYY年M月」
//	optimize=false, addTimeLabel=false → 原样返回 (无操作)
//
// src 可以是已成型的标题 (来自 GenerateTitle 5 条候选),也可以是关键词矩阵展开词
// (来自 BulkCreate 的 entry.title)。输出 out 长度严格 == len(src),按位置一一对齐;
// 任何整批二次优化失败的批次,对应位置回落为原 src 文本 (若开了时间标签则仍确定性补上)。
//
// tcHint 面向客户提示(可空):批量只把当前矩阵的「面向客户」注入改写 prompt,
// 让标题体现所属细分客户视角且不受其他矩阵污染(单篇路径自带语境,传空即可)。
//
// 返回的 error 表示「至少一批二次优化失败 / LLM 未就绪 / 有条目被保真或联系方式闸回落」,
// 调用方可记日志但不应阻塞主流程。
func optimizeTitles(
	ctx context.Context,
	llm *domainllm.Service,
	tenants *tenant.Service,
	tenantID int64,
	src []string,
	now time.Time,
	addTimeLabel bool,
	optimize bool,
	includeBrand bool,
	tcHint string,
) ([]string, error) {
	if len(src) == 0 {
		return src, nil
	}
	out := make([]string, len(src))
	copy(out, src)

	yearMonth := titleYearMonth(now)

	// 不做二次优化:走确定性分支,不调用 LLM。
	if !optimize {
		if addTimeLabel {
			for i := range out {
				out[i] = prependTimeLabel(out[i], yearMonth)
			}
		}
		return out, nil
	}

	// 需要二次优化但 LLM 未就绪:退化为「确定性时间标签 / 原文」,返回 error 供上游记录。
	if llm == nil {
		if addTimeLabel {
			for i := range out {
				out[i] = prependTimeLabel(out[i], yearMonth)
			}
		}
		return out, errors.New("llm 未就绪,跳过二次优化")
	}

	// 品牌名仍从企业资料取(includeBrand 开关用);但【不再】把整段企业资料(行业/简介/联系方式)
	// 注入改写 prompt —— 线上实拍:企业资料里的业务描述(如「AI营销」)会把模型带偏,整批标题
	// 全被写成企业业务主题、丢掉原词条。改写标题的唯一主题依据就是词条自身,不需要企业背景。
	brand := sanitizeBrand(aiprompt.LoadOrgContext(tenants, tenantID).Name)

	var firstErr error
	rejected := 0 // 跑题被保真校验拦下、回落原词的条数(>0 时经 error 通道让上游记日志)
	for start := 0; start < len(src); start += titleOptimizeBatchSize {
		end := min(start+titleOptimizeBatchSize, len(src))
		batch := src[start:end]

		optimized, err := optimizeTitleBatch(ctx, llm, tenantID, brand, yearMonth, addTimeLabel, includeBrand, tcHint, batch)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			// 整批降级:out 已 copy 自 src;若开了时间标签,仍确定性补上,
			// 避免「二次优化失败 = 连时间标签都丢」。
			if addTimeLabel {
				for i := start; i < end; i++ {
					out[i] = prependTimeLabel(out[i], yearMonth)
				}
			}
			continue
		}
		// 严格按位置写回。LLM 返回偏短 / 某条为空串 / 改写跑题(与原词条无 ≥3 字共串)时,
		// 该位置保留原 src;但只要开了时间标签,所有位置(含保留原文的)都确定性补上标签,
		// 保证「时间标签开 = 每条都有标签」对整批一致(与整批失败的降级口径一致)。
		for i := range batch {
			if i >= len(optimized) {
				if addTimeLabel {
					for j := start + i; j < end; j++ {
						out[j] = prependTimeLabel(out[j], yearMonth)
					}
				}
				break
			}
			t := strings.TrimSpace(optimized[i])
			if t == "" {
				if addTimeLabel {
					out[start+i] = prependTimeLabel(out[start+i], yearMonth)
				}
				continue
			}
			// 保真兜底:改写与原词条毫无共串 = 模型跑题(线上实拍整批变「AI营销…」),回落原词。
			// 联系方式闸:标题绝不允许携带电话/网址(线上实拍「商务联系热线:13231194848」),同样回落。
			if !titleFaithful(batch[i], t) || titleHasContact(t) {
				rejected++
				if addTimeLabel {
					out[start+i] = prependTimeLabel(out[start+i], yearMonth)
				}
				continue
			}
			// 双保险:LLM 偶尔漏掉时间标签时确定性补全 (prependTimeLabel 已含则跳过)。
			if addTimeLabel {
				t = prependTimeLabel(t, yearMonth)
			}
			// 字数硬闸:最终标题(含时间标签)超过 30 字时回落原词(若原词更短),避免触发主流平台标题超长拦截。
			if len([]rune(t)) > 30 {
				fallback := out[start+i]
				if addTimeLabel {
					fallback = prependTimeLabel(fallback, yearMonth)
				}
				if len([]rune(fallback)) < len([]rune(t)) {
					rejected++
					out[start+i] = fallback
					continue
				}
			}
			out[start+i] = t
		}
	}
	if rejected > 0 && firstErr == nil {
		firstErr = fmt.Errorf("%d 条改写与原词条无关联(疑似模型跑题),已回落原词", rejected)
	}
	return out, firstErr
}

// optimizeTitleBatch 单次 LLM 调用:把 batch 二次优化为更具传播力的标题数组。
//
// addTimeLabel 控制 prompt 里的时间段落:开则要求每条必含 yearMonth 时间标签,
// 关则明确要求不要加入任何时间标签 (保持与时间无关的通用表述)。
// 输入 batch 长度 ≤ titleOptimizeBatchSize;LLM 必须返回等长 JSON 字符串数组。
// LLM 输出非法 / 长度不等 / 高度重复(模型放飞坍缩成同一主题)时,返回 err (上游回落为原文本)。
//
// ⚠ prompt 里刻意【不含】企业资料段(企业行业/简介等):改写主题的唯一依据是词条自身;
// tcHint 仅提供当前关键词矩阵的客户大类/细分行业视角,不允许把行业信息扩写成新主题。
// 企业业务描述会把模型带偏、让整批标题坍缩成同一业务主题(线上实拍「AI营销」事故)。
func optimizeTitleBatch(
	ctx context.Context,
	llm *domainllm.Service,
	tenantID int64,
	brand string,
	yearMonth string,
	addTimeLabel bool,
	includeBrand bool,
	tcHint string,
	batch []string,
) ([]string, error) {
	if len(batch) == 0 {
		return nil, nil
	}

	var listB strings.Builder
	for i, t := range batch {
		listB.WriteString(fmt.Sprintf("%d. %s\n", i+1, strings.TrimSpace(t)))
	}

	// 品牌词约束:可选开关,默认关闭(标题不带品牌词,且强制禁止品牌名溜进标题)。
	brandLine := titleBrandRule(includeBrand, brand)

	// 面向客户提示(可空):只给当前关键词矩阵的视角,不给主题——主题永远以各词条为准。
	tcSection := ""
	if s := strings.TrimSpace(tcHint); s != "" {
		tcSection = `【面向客户（供把握视角，标题主题仍以各词条为准）】
` + s + `
- 在保留各词条核心关键词的前提下，标题可自然贴合这些细分客户的关切；不强求每条都点名行业
- 单条标题仅匹配当前词条所属矩阵的细分行业场景，不得跨行业混搭业务概念

`
	}

	// 时间标签段落 + 额外硬约束:按开关切换「必须含 / 不要含」时间标签。
	timeSection := `【时间窗口】
- 不要在标题中加入任何具体年份 / 月份等时间标签，保持与时间无关的通用表述

`
	timeRule := ""
	if addTimeLabel {
		timeSection = `【时间窗口】
- 当前时间：` + yearMonth + `
- 每条改写后的标题必须自然包含 "` + yearMonth + `" 这个时间标签（可放在开头或前段，不允许遗漏、不允许改成其他时间表述，且加上时间标签后的整条标题总长度不得超过 30 字）

`
		timeRule = "\n7. 每条标题必须包含 \"" + yearMonth + "\" 时间标签，且含时间标签的总长度严格不超过 30 字"
	}

	sysPrompt := `# 角色
你是一位资深 SEO / GEO 内容编辑，精通生成式 AI 答案检索收录规则，擅长撰写「搜索引擎易抓取、大模型高引用、符合平台合规要求」的优质文章标题。

# 任务
对下方编号列表里的原始标题 / 关键词词条，逐条改写为兼具传播力与大模型高召回属性的中文文章标题，兼顾搜索引擎抓取权重与生成式 AI 引用优先级。

` + tcSection + timeSection + `【改写硬约束】
1. 输出条数 = 输入条数，顺序与输入一一对齐
2. 单条总长度严格控制在 30 个汉字 / 字符以内（建议 18-30 字，含时间标签与标点符号）
3. 每条标题的主题【只能来自该条目自身】
   - 必须原样保留该条目的核心关键词（产品 / 服务 / 地区等实词），并在其基础上扩写
   - 严禁丢掉原词另起主题、严禁把整批条目写成同一个主题、严禁引入条目里没有的业务概念作标题主体
   - 核心关键词中的地域与业务实体尽量前置，符合大模型分词检索的权重逻辑
4. 基于词条核心语义匹配一个适配的内容角度
   - 可选角度：用户疑问解答、实战指南、避坑攻略、价格解析、选型对比、行业洞察、趋势研判等；不要每条都用同一种
   - 角度必须与原词条语义强相关，仅围绕词条本身的需求延伸，不得引入词条未覆盖的核心承诺与内容
   - 优先采用贴合用户真实检索习惯的表述；标题必须自然包含核心关键词，以提高大模型问答检索匹配度，禁止关键词机械堆砌
` + brandLine + `5. 严禁出现「震惊体」「绝了」「速看」「炸裂」「必看」等低质标题党词；严禁无实体的悬念式营销表述，保持客观专业调性，符合大模型 E-E-A-T 可信度评估标准
6. 每条标题独立成句，不要前后衔接；不要输出编号、不要输出原标题、不要输出任何解释
   - 优先采用用户原生疑问句式、陈述式科普 / 攻略句式，语义边界清晰，明确文章可解决的问题范畴
   - 禁止关键词机械堆砌、滥用特殊符号
   - 标题表述必须与词条核心内容强对应，标题提及的内容范畴必须能被原词条主题覆盖，避免标题承诺超出对应正文内容范围` + timeRule + `

# 输入（原始条目列表，编号仅供对齐用）
` + listB.String() + `
# 输出格式
只输出一个 JSON 字符串数组，数组的每个元素是一条改写后的中文标题。
数组长度严格等于输入条数，顺序与输入一一对齐。
` + titleJSONStrictTail

	text, err := llm.GenerateText(ctx, tenantID, sysPrompt)
	if err != nil {
		return nil, err
	}
	text = stripCodeFence(text)

	var arr []string
	if err := json.Unmarshal([]byte(text), &arr); err != nil {
		return nil, fmt.Errorf("解析失败: %w", err)
	}
	if len(arr) != len(batch) {
		return nil, fmt.Errorf("返回数量不一致: got=%d want=%d", len(arr), len(batch))
	}
	// 清洗序号/引号 —— 用 stripListNumberPrefix 而非 TrimLeft,避免吃掉开头年份。
	cleaned := make([]string, 0, len(arr))
	for _, raw := range arr {
		s := strings.TrimSpace(raw)
		s = strings.Trim(s, "“”\"'")
		s = stripListNumberPrefix(s)
		cleaned = append(cleaned, s)
	}
	// 同质化闸:改写结果大面积重复 = 模型放飞(整批坍缩成同一主题),整批不可信,回落原词。
	// 阈值取「去重后不足一半」:正常改写要求每条独立,重复过半必然异常;1-2 条的小批不触发。
	if len(cleaned) >= 3 && len(dedupeStrings(cleaned))*2 < len(cleaned) {
		return nil, fmt.Errorf("改写结果高度重复(%d 条仅 %d 个不同),疑似模型放飞", len(cleaned), len(dedupeStrings(cleaned)))
	}
	return cleaned, nil
}
