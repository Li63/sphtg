// prompts.go 场景化 prompt 配方。
//
// 两个场景对 prompt 的要求差异很大,共用一个 system prompt 反而出图变形:
//   - gallery:用户自由描述,要"忠于原意 + 五要素扩写",任何题材都可能
//   - article_cover:固定横版 16:9 商务/编辑风,不能含文字,要融入企业行业氛围
//
// LLM 调用失败时,worker 用 raw prompt 兜底,保证生图链路不被 LLM 失败卡死。
package imagejob

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/aiprompt"
	domainllm "github.com/yuanxujie/geo-system/internal/domain/llm"
)

// enhanceGalleryPrompt 给图库通用 AI 生图用。
//
// 设计:
//   - 五要素:主体 + 构图 + 色调 + 光线 + 镜头/风格
//   - 中英混合允许保留 cinematic / soft light 等英文术语,文生图模型对此更敏感
//   - 根据企业真实行业注入视觉氛围(由 org 的行业字段动态适配,不预设任何具体行业示例)
//   - 失败重试 3 次,仍失败返回原文
func enhanceGalleryPrompt(ctx context.Context, llm *domainllm.Service, tenantID int64, raw string, org aiprompt.OrgContext, kb string) string {
	if llm == nil || strings.TrimSpace(raw) == "" {
		return raw
	}
	system := `# 角色
你是一位资深的"文生图 prompt 工程师",熟悉 GPT-Image / SDXL / Midjourney 等主流模型的语言习惯。

# 任务
把下方"原始中文描述"重写成一条更具表现力、更易被文生图模型理解的 prompt。

` + org.Section() + kb + `
【原始描述】
` + raw + `

# 五要素扩写(必须覆盖,但行文要自然不要 1234 罗列)
1. 主体:画面里有什么人/物/场景
2. 构图:景别、视角、比例(例如"中景、俯视 30°、横版 16:9")
3. 色调:主导色 + 辅助色,情绪基调(冷暖/明暗)
4. 光线:自然光/影棚光/逆光/柔光,时间(清晨/正午/黄昏)
5. 镜头与风格:焦段(35mm/85mm)、风格(cinematic / editorial / minimal / illustration)

# 硬约束
1. 输出单行 / 一段,**80-180 中文字**(可夹少量必要英文关键词)
2. 不要出现敏感词(医疗、色情、暴力、政治人物等)
3. 不要重复堆砌形容词;不要把"原 prompt"原样照抄一遍再补
4. 如果上方企业资料里有行业,就把**该行业特有**的视觉氛围自然融入(由企业行业字段与内容主题智能判断,不套用任何预设行业模板)
5. **只输出最终 prompt,不要任何解释、引号、前后空话**`
	return retryLLM(ctx, llm, tenantID, system, raw)
}

// enhanceArticleCoverPrompt 给文章封面图用。
//
// 与 gallery 的区别:
//   - 强制横版 16:9 商务现代
//   - 严禁出现任何文字水印(平台编辑器会另外渲染标题)
//   - 长度更短(80-150 字),封面图不需要太多细节描述
func enhanceArticleCoverPrompt(ctx context.Context, llm *domainllm.Service, tenantID int64, title string, keywords []string, org aiprompt.OrgContext) string {
	if llm == nil || strings.TrimSpace(title) == "" {
		return title
	}
	kwLine := ""
	if len(keywords) > 0 {
		n := len(keywords)
		if n > 6 {
			n = 6
		}
		kwLine = "关键词:" + strings.Join(keywords[:n], "、")
	}
	system := `# 角色
你是文生图 prompt 工程师,专精把"中文文章主题"翻译成横版封面图 prompt(适合 GPT-Image / SDXL)。

# 任务
读下方文章信息,产出一段 80-150 字的中文配图 prompt,涵盖:主体 + 构图 + 色调 + 光线 + 风格。

` + org.Section() + `
【文章】
- 标题:` + title + `
` + kwLine + `

# 硬约束
1. 必须是横版 16:9,商务现代风,主体清晰,留白适中
2. **不含任何文字或水印**(因为平台编辑器会把标题另外渲染)
3. 不要医疗、色情、政治敏感元素
4. 不要照搬"封面图"三个字
5. 若上方企业资料行业明确,就把**该行业特有**的视觉氛围自然融入(由企业行业字段自动识别,不套用任何预设行业模板)

**只输出最终 prompt 一段,不要任何前缀。**`
	return retryLLM(ctx, llm, tenantID, system, title)
}

// appendLogoHint 若参考图首张是企业 Logo,在 enhanced prompt 末尾追加"第 1 张是 XX Logo"提示。
// 目的:防止模型把 Logo 形态错当成主体扭曲,但允许 Logo 自然融入产品包装/招牌/品牌墙等场景。
func appendLogoHint(prompt, brandName string) string {
	brand := strings.TrimSpace(brandName)
	if brand == "" {
		brand = "企业"
	}
	return prompt + fmt.Sprintf(
		"\n\n[Reference] 第 1 张参考图是「%s」的品牌 Logo。如画面需要(产品包装、招牌、屏幕、海报、品牌墙等场景),可以把 Logo 自然地放进画面里;但请保持 Logo 的形状、配色、比例,不要变形、不要重新设计、不要把它当成画面主体来填充整张图。",
		brand)
}

// retryLLM 调用 LLM 改写,失败 3 次后用 raw 兜底。
func retryLLM(ctx context.Context, llm *domainllm.Service, tenantID int64, system, raw string) string {
	for attempt := 1; attempt <= 3; attempt++ {
		text, err := llm.GenerateText(ctx, tenantID, system)
		if err == nil {
			s := strings.TrimSpace(text)
			s = strings.Trim(s, "`")
			s = strings.TrimSpace(s)
			if s != "" {
				return s
			}
		}
		// 上下文已取消(任务被 cancel / 进程退出)时立即返回,不要再睡。
		select {
		case <-ctx.Done():
			return raw
		case <-time.After(time.Duration(attempt*400) * time.Millisecond):
		}
	}
	return raw
}
