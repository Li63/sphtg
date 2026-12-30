// Package aiprompt 集中存放 AI 调用前要拼装的"企业上下文"与公共 prompt 片段。
//
// 设计理由:
//   - 关键词矩阵 / 转化目标 / 提示词模板 / 生图 / 文章自动配图 5 个入口都要往 prompt
//     里塞"企业是干嘛的"——只有把这段抽出来,各处才能保持一致,不至于一个 prompt 写
//     得很细另一个 prompt 一句话带过。
//   - 知识库片段统一截断 + 标记,LLM 才能稳定识别"上下文段落"与"指令段落"的边界。
package aiprompt

import (
	"context"
	"fmt"
	"strings"

	"github.com/yuanxujie/geo-system/internal/domain/knowledge"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

// OrgContext 一个企业在 AI prompt 里要披露的全部信息。
//
// 所有字段都可能为空字符串,prompt 拼装时按 NonEmpty 跳过。
//
// ContactPhone / Wechat / ContactEmail / Address 用于"转化目标 / 文章末尾 CTA"
// 这种必须落到真实联系方式的场景:不暴露给 LLM 它就只能瞎编一个号码。
type OrgContext struct {
	Name         string // 中文展示名
	Industry     string // 行业
	Description  string // 自我介绍
	LogoURL      string // 可作生图参考
	ContactPhone string // 联系电话
	Wechat       string // 微信号
	ContactEmail string // 邮箱
	Address      string // 联系地址
}

// LoadOrgContext 取企业资料。tenant.Service 可为 nil(测试场景),此时返回零值。
func LoadOrgContext(svc *tenant.Service, tenantID int64) OrgContext {
	if svc == nil || tenantID <= 0 {
		return OrgContext{}
	}
	o, err := svc.Get(tenantID)
	if err != nil {
		return OrgContext{}
	}
	return OrgContext{
		Name:         firstNonEmpty(o.DisplayName, o.Name),
		Industry:     o.Industry,
		Description:  o.Description,
		LogoURL:      o.LogoURL,
		ContactPhone: o.ContactPhone,
		Wechat:       o.Wechat,
		ContactEmail: o.ContactEmail,
		Address:      o.Address,
	}
}

// HasAnyContact 企业是否填了任意一个联系类字段。用于判断"是否可以让 AI 自动拼联系结果"。
func (c OrgContext) HasAnyContact() bool {
	return c.ContactPhone != "" || c.Wechat != "" || c.ContactEmail != "" || c.Address != ""
}

// Section 把企业上下文格式化成 prompt 段落。
//
// 总长 ≤ 300 字,放在 prompt 开头让 LLM 形成基线认知。
// 若全空,返回空串(caller 用占位 fallback)。
//
// 联系类字段(电话/微信/邮箱/地址)若有则原样附在末尾;
// 这是文章 CTA、转化目标等场景"杜绝瞎编联系方式"的关键。
func (c OrgContext) Section() string {
	if c.Name == "" && c.Industry == "" && c.Description == "" && !c.HasAnyContact() {
		return ""
	}
	var b strings.Builder
	b.WriteString("【企业资料】\n")
	if c.Name != "" {
		b.WriteString("- 名称:" + c.Name + "\n")
	}
	if c.Industry != "" {
		b.WriteString("- 行业:" + c.Industry + "\n")
	}
	if c.Description != "" {
		b.WriteString("- 简介:" + truncateRune(c.Description, 200) + "\n")
	}
	if c.HasAnyContact() {
		b.WriteString("- 联系方式(只能从下方原样引用,不许新造):\n")
		if c.ContactPhone != "" {
			b.WriteString("  · 电话:" + c.ContactPhone + "\n")
		}
		if c.Wechat != "" {
			b.WriteString("  · 微信:" + c.Wechat + "\n")
		}
		if c.ContactEmail != "" {
			b.WriteString("  · 邮箱:" + c.ContactEmail + "\n")
		}
		if c.Address != "" {
			b.WriteString("  · 地址:" + truncateRune(c.Address, 80) + "\n")
		}
	}
	return b.String()
}

// BriefSection 企业上下文的【无联系方式】精简段(名称/行业/简介)。
//
// 供「标题生成」类 prompt 使用:标题只需要业务语境,绝不需要联系方式 ——
// 完整 Section 里的电话/微信一旦进了标题 prompt,模型改写「联系电话」类词条时
// 会把真实号码写进标题(线上实拍:标题=「商务联系热线:13231194848」)。
func (c OrgContext) BriefSection() string {
	if c.Name == "" && c.Industry == "" && c.Description == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("【企业资料(仅供语境参考)】\n")
	if c.Name != "" {
		b.WriteString("- 名称:" + c.Name + "\n")
	}
	if c.Industry != "" {
		b.WriteString("- 行业:" + c.Industry + "\n")
	}
	if c.Description != "" {
		b.WriteString("- 简介:" + truncateRune(c.Description, 200) + "\n")
	}
	return b.String()
}

// LoadKnowledgeSnippets 用 query 在知识库捞 topK 片段,按"-" 列表拼成 markdown。
//
// kn 可为 nil;query 空或检索失败,返回空串。
// 每段截断 280 字符,避免 prompt 过长。
//
// v2:MinScore=0.20 过滤低相关片段、同 item 去重(每篇最多 2 段),
// 防止 prompt 被同一篇资料的相邻段重复占位。
func LoadKnowledgeSnippets(ctx context.Context, kn *knowledge.Service, tenantID int64, query string, topK int) string {
	if kn == nil || tenantID <= 0 || strings.TrimSpace(query) == "" {
		return ""
	}
	if topK <= 0 {
		topK = 5
	}
	hits, err := kn.SearchWithOptions(ctx, tenantID, query, knowledge.SearchOptions{
		TopK:                topK,
		MinScore:            0.20,
		DedupByItem:         true,
		MaxPerItem:          2,
		CandidateMultiplier: 3,
	})
	if err != nil || len(hits) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("【知识库相关片段】\n")
	for i, hit := range hits {
		b.WriteString(fmt.Sprintf("- 片段 %d:%s\n", i+1, truncateRune(hit.Content, 280)))
	}
	return b.String()
}

// HintLine 把"企业线索"格式化成 prompt 段落。
//
// hint 是用户在界面上输入的"业务线索";空则返回空串。
func HintLine(hint string) string {
	hint = strings.TrimSpace(hint)
	if hint == "" {
		return ""
	}
	return "【用户输入的业务线索】\n" + truncateRune(hint, 600) + "\n"
}

// JSONStrictTail 几乎所有 AI 生成都需要严格 JSON 输出,统一一段尾巴。
const JSONStrictTail = `
【输出格式硬约束(必须严格遵守)】
- 只输出一个 JSON 对象/数组,不要任何解释、不要前后空话、不要 markdown 代码围栏(例如不要 ` + "```json" + `)
- 字段名严格按下方 schema 拼写;不要新增字段
- 中文字符串用双引号;不要尾随逗号
- 输出之后立刻结束,不要追加任何额外字符
`

// truncateRune 按 rune 截断中文友好。
func truncateRune(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "..."
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
