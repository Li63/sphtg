// Package titlebrand 提供「文章自动任务」单篇标题处理:时间标签 + 二次优化 + 可选品牌词嵌入。
//
// 与 app/handlers 的 title_optimize(GenerateTitle / BulkCreate 面向多条候选的批处理)相互独立:
// 那是批处理(一次 LLM 调用处理 20 条、返回 JSON 数组);这里是自动任务【单篇】标题,场景与 prompt 不同。
// 二者共享同一套语义(时间标签 / 二次优化 / 品牌词三开关,前两者默认开、品牌默认关),保证「自动任务」
// 与「单篇/批量手动生成」产出的标题口径一致 —— 根治过去自动任务直接拿拓词原文当标题、不做任何优化的 bug。
// 所有 LLM 改写失败一律降级回落(确定性时间标签 / 原文),绝不阻塞自动任务主流程。品牌名全程变量化
// (来自企业 org.Name),严禁硬编码。
package titlebrand

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/aiprompt"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// sanitizeBrand 清洗品牌名为可安全拼入 prompt 的单行短文本:折叠空白、去换行(防注入)、截断 40 字。
func sanitizeBrand(name string) string {
	s := strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(name)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40])
	}
	return s
}

// firstLine 取首个非空行并去掉两端引号/书名号(LLM 偶尔多行或带引号)。
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		t = strings.Trim(t, "“”\"'《》")
		if t != "" {
			return t
		}
	}
	return strings.TrimSpace(s)
}

// Apply 在 includeBrand 为真且有品牌名、LLM 就绪时,把 title 改写为「更具传播力且自然带企业品牌名」
// 的中文标题;其余情况(开关关 / 无品牌 / 无 LLM / 改写失败)一律原样返回 title(降级)。
//
// 调用点须在文章生成【之前】:这样 generation 的「主标题硬约束 + enforceTitleHeading」会把正文 H1
// 锁成同一份改写后标题,保证标题与正文 H1 强一致(见记忆 article-title-body-h1-consistency)。
func Apply(ctx context.Context, llm *domainllm.Service, tenantID int64, includeBrand bool, brandName, title string) string {
	title = strings.TrimSpace(title)
	if !includeBrand || llm == nil || title == "" {
		return title
	}
	brand := sanitizeBrand(brandName)
	if brand == "" {
		return title
	}

	prompt := `# 角色
你是资深 SEO / GEO 内容编辑，精通生成式 AI 问答检索匹配规则，擅长写搜索引擎易抓取、大模型高引用的专业标题。

# 任务
把下面这个「文章主题词」改写成一条「更具传播力、且自然带上企业品牌名」的中文文章标题。

# 企业品牌名
` + brand + `

# 文章主题词
` + title + `

# 硬约束(违反任意一条等于失败)
1. 自然嵌入企业品牌名「` + brand + `」恰好 1 次,不允许硬塞或反复出现
2. 必须保留主题词的核心含义,不要偏题
3. 单条长度严格控制在 30 个汉字 / 字符以内（建议 18-30 字）
4. 不要「震惊体」「速看」「炸裂」等低质标题党词;不要书名号 / 引号 / 编号 / 任何解释
5. 只输出改写后的标题本体一行`

	out, err := llm.GenerateText(ctx, tenantID, prompt)
	if err != nil {
		return title // 降级:改写失败不阻塞,回落原标题
	}
	out = firstLine(out)
	// 防御性兜底:LLM 偶尔不守约束(空 / 超长 / 没把品牌嵌进去)→ 回落原标题,绝不让无界 LLM 文本
	// 直达 article.Title 与正文 H1(下游 enforceTitleHeading 会把 H1 锁成它)。不盲截以免切断品牌名。
	if out == "" || len([]rune(out)) > 30 || !strings.Contains(out, brand) {
		return title
	}
	return out
}

// ── 标题出口安全闸(权威实现;handlers/title_optimize.go 批量路径委托这里,双链同口径)──

// titleContactPattern 标题里的联系方式特征:连续 7+ 位数字(手机/QQ/热线)、URL、
// 400 电话与座机的连字符写法。日期类「2026年7月」数字段最长 4 位,不会误伤。
var titleContactPattern = regexp.MustCompile(`\d{7,}|https?://|www\.|400[-\s]?\d{3}[-\s]?\d{4}|0\d{2,3}-\d{7,8}`)

// HasContact 标题是否携带联系方式(电话/网址等)。
//
// 标题绝不允许出现联系方式:矩阵词条里有「XX联系电话」这类提问词,模型改写时一旦从任何
// 渠道拿到真实号码就会写进标题(线上实拍:标题=「商务联系热线:13231194848」)。
// prompt 已去掉号码来源,此处是确定性出口闸。
func HasContact(s string) bool {
	return titleContactPattern.MatchString(s)
}

// fidelityMinRun 保真校验的最小连续共串长度(rune)。
//
// 改写标题必须与原词条共享至少一个 ≥3 字的连续片段,否则视为跑题(丢掉了原词主题)回落原词。
// 3 字是「宁可误拦回落原词、不可放过跑题标题」的取舍:2 字过宽 ——「AI」「营销」这类通用词素
// 会让一批与原词无关的同质标题(线上实拍:整批标题全变成「AI营销…」)全部放行。
const fidelityMinRun = 3

// Faithful 判断改写标题是否忠实于原词条:与原词条存在长度 ≥ fidelityMinRun 的连续共串。
//
// 这是对 prompt 里「必须保留原条目核心关键词」软约束的确定性兜底:模型(尤其小模型)会
// 无视逐条对齐要求把标题写成别的主题,prompt 说了不算,出口必须校验。
// 原词条不足 3 字时要求整串出现;为空放行(无从校验)。滑窗 O(n·m) 在标题长度(≤40 rune)下可忽略。
func Faithful(src, rewritten string) bool {
	s := []rune(strings.TrimSpace(src))
	if len(s) == 0 {
		return true
	}
	if len(s) < fidelityMinRun {
		return strings.Contains(rewritten, string(s))
	}
	for i := 0; i+fidelityMinRun <= len(s); i++ {
		if strings.Contains(rewritten, string(s[i:i+fidelityMinRun])) {
			return true
		}
	}
	return false
}

// existingTimeLabel 宽松匹配标题中已存在的「YYYY年M月」时间标签(容忍补零 / 空格),用于前置判重。
// 与 app/handlers/title_optimize.go 同口径,避免「2026年6月2026年06月…」双标签。
var existingTimeLabel = regexp.MustCompile(`\d{4}\s*年\s*\d{1,2}\s*月`)

// yearMonth 返回 now 对应的「YYYY年M月」时间标签(月份不补前导零)。
func yearMonth(now time.Time) string {
	return fmt.Sprintf("%d年%d月", now.Year(), int(now.Month()))
}

// prependTimeLabel 在标题前确定性加上时间标签;标题已含任意「YYYY年M月」(含补零/空格变体)则原样返回。
func prependTimeLabel(title, ym string) string {
	s := strings.TrimSpace(title)
	if s == "" || existingTimeLabel.MatchString(s) {
		return s
	}
	return ym + s
}

// OptimizeTitle 自动任务单篇标题处理:把拓词原文按三开关改写为成稿标题(口径与单篇/批量手动生成一致)。
//
//	optimize=true  → LLM 二次优化为更具传播力的中文标题(includeBrand 决定是否嵌入品牌名)
//	optimize=false → 不调 LLM,保留原文(拓词)
//	addTimeLabel=true → 在最终标题前确定性补「YYYY年M月」时间标签(LLM 优化后再补,避免漏标 / 双标)
//
// 品牌词仅在 optimize=true 时生效(品牌嵌入需 LLM 改写;与手动批量 optimizeTitles 同口径)。
// 任何 LLM 失败 / 未就绪一律降级:有时间标签则确定性补、否则回落原文,绝不阻塞自动任务。
// 调用点在正文生成之前；结果现在仅作为工作标题，最终标题由正文完成后反推。
func OptimizeTitle(
	ctx context.Context,
	llm *domainllm.Service,
	tenants *tenant.Service,
	tenantID int64,
	rawTitle string,
	now time.Time,
	addTimeLabel, optimize, includeBrand bool,
) string {
	title := strings.TrimSpace(rawTitle)
	if title == "" {
		return title
	}
	ym := yearMonth(now)

	if optimize && llm != nil && tenants != nil {
		org := aiprompt.LoadOrgContext(tenants, tenantID)
		if includeBrand {
			// 品牌路径:先用 Apply(优化 + 自然嵌入品牌名)。Apply 在品牌名为空 / LLM 没把品牌嵌进去等
			// 严格校验失败时会回落【原始拓词】(防无界文本直达正文 H1)——此时(branded==入参 title)
			// 退而走中立优化,保证「品牌开」产出的标题至少不劣于「品牌关」,绝不退回裸拓词
			// (与手动批量的软品牌口径对齐)。
			branded := Apply(ctx, llm, tenantID, true, org.Name, title)
			if branded == title {
				branded = optimizeNeutral(ctx, llm, tenantID, org.BriefSection(), title)
			}
			title = branded
		} else {
			// 非品牌路径:二次优化为更具传播力的中立标题。
			// 上下文用 BriefSection(名称/行业/简介,【无联系方式】):完整 Section 里的电话/微信一旦
			// 进了改写 prompt,模型改「联系电话」类词条时会把真实号码写进标题(线上实拍),再经
			// enforceTitleHeading 同步进正文 H1 —— 自动任务此前漏掉了批量链 0709 已做的这道收口。
			title = optimizeNeutral(ctx, llm, tenantID, org.BriefSection(), title)
		}
		// 出口安全闸(与批量 optimizeTitles 同口径,确定性兜底):
		//   - 保真:改写与原词条无 ≥3 字连续共串 = 模型跑题,回落原词;
		//   - 联系方式:标题携带电话/网址一律回落(即便词条本身是「XX联系电话」,标题也只能带词条
		//     原文,不能带真实号码)。
		if !Faithful(rawTitle, title) || HasContact(title) {
			title = strings.TrimSpace(rawTitle)
		}
	}

	if addTimeLabel {
		title = prependTimeLabel(title, ym)
	}
	return title
}

// optimizeNeutral 把单条标题/拓词二次优化为更具传播力、且【明确不带】企业品牌名的中立中文标题。
// 失败 / 非法输出一律回落原文(降级),绝不让无界 LLM 文本直达 article.Title 与正文 H1。
func optimizeNeutral(ctx context.Context, llm *domainllm.Service, tenantID int64, orgSection, title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return title
	}
	prompt := `# 角色
你是资深 SEO / GEO 内容编辑,擅长写既能被搜索引擎抓取、又能被生成式 AI 引用的文章标题。

# 任务
把下面这个「文章主题词 / 关键词」改写成一条「更具传播力」的中文文章标题。

` + orgSection + `# 文章主题词
` + title + `

# 硬约束(违反任意一条等于失败)
1. 必须保留主题词的核心含义与关键词,不要偏题
2. 只能基于主题词本身选择适配角度；不得新增主题词无法支撑的评估、对比、指南、避坑、价格或趋势承诺
3. 单条长度严格控制在 30 个汉字 / 字符以内（建议 18-30 字）
4. 不要新增「主题词里没有的」企业品牌名 / 公司名称(含简称、英文名或缩写);但若主题词本身就包含品牌名或公司名,标题必须【原样保留】它 —— 那是这个词条的主题主体,把它删掉或替换成"这家公司/某企业"等模糊指代等于跑题
5. 地域与业务实体尽量前置，优先采用用户原生疑问句式或客观科普 / 攻略句式，提高问答检索匹配度
6. 不要「震惊体」「速看」「炸裂」「必看」等低质标题党词;不要书名号 / 引号 / 编号 / 任何解释
7. 只输出改写后的标题本体一行`

	out, err := llm.GenerateText(ctx, tenantID, prompt)
	if err != nil {
		return title
	}
	out = firstLine(out)
	// 防御性兜底:空 / 超长 → 回落原文(不盲截,避免切出半截标题)。
	if out == "" || len([]rune(out)) > 30 {
		return title
	}
	return out
}
