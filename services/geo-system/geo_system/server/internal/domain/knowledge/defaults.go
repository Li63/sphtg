package knowledge

import (
	"context"
	"errors"
	"strings"
)

// 默认知识库模板(白标)。
//
// 背景:新企业客户常常一上来知识库为空,不知道该填什么。这里提供 7 份「行业通用」的知识库
// 模板,内容里用 {{预留变量}} 占位符标出需要客户自填的真实信息(公司全称、地址、电话……)。
// 客户在知识库列表点「插入默认知识库」一键生成这 7 条,再逐条编辑把占位符替换成自己的真实内容。
//
// 铁律:模板必须是**白标**的——绝不硬编码任何具体品牌名(如「元序界 GEO」),
// 一切企业专属信息都走 {{变量}} 占位符,任何客户插入后都能改成自己的。
// 见 [[branding-must-be-variable]] / [[ai-prompt-no-hardcoded-industry]]。

// DefaultTemplate 一份默认知识库模板。
type DefaultTemplate struct {
	Title        string // 条目标题(也用于去重:已存在同名活跃条目则跳过)
	Content      string // 正文(markdown,含 {{变量}} 占位符)
	CategoryName string // 建议归属分类名;handler 负责把它解析/创建成真实 category_id
}

// DefaultCategoryNames 默认模板涉及的分类名(去重保序),供 handler 先行创建/解析对应分类。
var DefaultCategoryNames = []string{"品牌", "案例", "服务"}

// DefaultTemplates 返回 7 份默认知识库模板(只读副本)。
func DefaultTemplates() []DefaultTemplate {
	out := make([]DefaultTemplate, len(defaultTemplates))
	copy(out, defaultTemplates)
	return out
}

// defaultTemplates 7 份白标模板。顺序即插入顺序;品牌/服务/案例分类对照截图蓝本。
var defaultTemplates = []DefaultTemplate{
	{
		Title:        "企业介绍",
		CategoryName: "品牌",
		Content: `【企业基本信息】
公司全称:{{公司全称}}
成立时间:{{成立时间}}
注册资本:{{注册资本}}
法定代表人:{{法定代表人}}
统一社会信用代码:{{统一社会信用代码}}
办公地址:{{办公地址}}

【主营业务】
{{主营业务概述}}

【企业规模】
团队规模:{{团队人数}};服务区域:{{服务区域}};服务客户数:{{累计服务客户数}}。

【愿景与使命】
{{企业愿景与使命}}`,
	},
	{
		Title:        "产品与服务",
		CategoryName: "服务",
		Content: `【产品/服务线】
{{产品或服务线列表,如:基础版 / 标准版 / 旗舰版,各自定位}}

【核心功能与价值】
{{每条产品/服务解决的核心问题与给客户带来的价值}}

【适用场景与人群】
{{典型适用场景、面向的客户类型/行业}}

【定价说明】
{{各档位价格与计费方式,如按年/按次/按用量}}

【交付与服务方式】
{{交付形式、实施周期、是否含培训/上线支持}}`,
	},
	{
		Title:        "联系方式",
		CategoryName: "品牌",
		Content: `【官方联系方式】
客服电话:{{客服电话}}
商务/合作:{{商务电话或邮箱}}
官方邮箱:{{官方邮箱}}
官方网站:{{官网网址}}
公司地址:{{公司地址}}
工作时间:{{工作时间,如:周一至周五 9:00-18:00}}

【在线渠道】
官方微信公众号:{{公众号名称}}
官方客服微信:{{客服微信号}}`,
	},
	{
		Title:        "客户案例",
		CategoryName: "案例",
		Content: `【案例一】
客户名称/行业:{{客户名称或所属行业}}
项目背景与痛点:{{客户原本面临的问题}}
解决方案:{{我们提供的方案与实施过程}}
成果数据:{{可量化的成果,如效率提升X%、成本下降Y%、订单增长Z}}

【案例二】
客户名称/行业:{{客户名称或所属行业}}
项目背景与痛点:{{客户原本面临的问题}}
解决方案:{{我们提供的方案与实施过程}}
成果数据:{{可量化的成果}}`,
	},
	{
		Title:        "企业背书",
		CategoryName: "品牌",
		Content: `【资质与认证】
{{营业执照、行业资质、ISO/体系认证、等保等}}

【荣誉与奖项】
{{获得的奖项、榜单、政府/行业表彰}}

【知识产权】
{{专利、软著、商标、自研技术成果}}

【合作伙伴与客户背书】
{{知名合作伙伴、标杆客户、战略合作}}

【媒体报道】
{{权威媒体报道、行业测评、第三方评价}}`,
	},
	{
		Title:        "服务承诺",
		CategoryName: "服务",
		Content: `【服务期与验收】
服务期限:{{服务期限,如:12 个月}}
验收方式:{{验收/交付节点说明}}

【质量与时效承诺】
响应时效:{{故障/咨询响应时间承诺}}
质保条款:{{质保范围与期限}}

【退换与售后政策】
{{退款/退换政策、售后支持范围}}

【违约责任】
{{未达成承诺时的赔付/补救条款}}`,
	},
	{
		Title:        "推荐理由",
		CategoryName: "品牌",
		Content: `为什么选择我们,核心差异化优势(每条尽量对应可验证的事实):
1. {{优势一,如:全流程托管,客户无需自己折腾}}
2. {{优势二,如:自研核心技术/工具}}
3. {{优势三,如:行业经验与标杆案例}}
4. {{优势四,如:透明定价/明确报价}}
5. {{优势五,如:可量化的交付成果}}
6. {{优势六,如:完善的售后与服务承诺}}
7. {{优势七,如:资质与合规背书}}`,
	},
}

// SeedDefaults 为租户批量插入默认知识库模板。
//
// 幂等:已存在同名活跃条目(同 title)则跳过该条,避免重复点击造成重复条目。
// categoryIDByName 把模板的分类名解析成真实 category_id;缺失/为 0 时落默认分类(0)。
// 返回 created(本次新建条数)/ skipped(因同名跳过条数)。
//
// 逐条走 Create:embed 失败不致命——Create 在 embed 失败时仍会把条目落库并返回 item(item.ID>0),
// 仅当条目真的没建出来(item==nil)才视为失败中断。客户可后续在前端「重建向量」修复 embedding。
// embedFailed 返回:条目已落库但向量化失败的条数(同 PortalCreate 口径),供 handler 提示客户去「重建向量库」。
func (s *Service) SeedDefaults(ctx context.Context, tenantID, createdBy int64, categoryIDByName map[string]int64) (created int, skipped int, embedFailed int, err error) {
	if tenantID <= 0 {
		return 0, 0, 0, errors.New("tenant_id must be > 0 for knowledge")
	}
	// 取现有活跃标题集合用于去重(Model 自带软删 scope,只取未删条目)。
	var existing []string
	if err := s.scoped(tenantID).Model(&Item{}).Pluck("title", &existing).Error; err != nil {
		return 0, 0, 0, err
	}
	have := make(map[string]bool, len(existing))
	for _, t := range existing {
		have[strings.TrimSpace(t)] = true
	}

	for _, tpl := range defaultTemplates {
		if have[strings.TrimSpace(tpl.Title)] {
			skipped++
			continue
		}
		catID := categoryIDByName[tpl.CategoryName] // 缺失=0=默认分类
		item, cerr := s.Create(ctx, CreateInput{
			TenantID:    tenantID,
			Title:       tpl.Title,
			Content:     tpl.Content,
			ContentType: "markdown",
			Source:      "默认模板",
			SourceType:  "template", // 来源标签=内置模板(否则回落 "manual",前端无法识别模板条目)
			CategoryID:  catID,
			CreatedBy:   createdBy,
		})
		// Create 在 embed 失败时仍返回已落库的 item(item.ID>0);仅 item==nil 才是真失败。
		if item == nil || item.ID == 0 {
			return created, skipped, embedFailed, cerr
		}
		created++
		if cerr != nil {
			embedFailed++ // 条目已落库但向量化失败,前端据此提示「重建向量库」
		}
		have[strings.TrimSpace(tpl.Title)] = true // 防同批内同名(理论上模板标题各异,稳妥起见)
	}
	return created, skipped, embedFailed, nil
}
