// seed_more.go 第二批 7 套行业模板:
//
//	lawfirm / consulting / ecommerce / beauty / healthcare / logistics / finance
//
// 每套都有自己独特的区块组合 + 文案口吻;不只是换颜色。
// 比如医美强调"项目+案例+医师"、物流强调"网络+查询+案例"、金融强调"合规+客户证言"。
package site

func lawfirmTemplate() TemplateSpec {
	return TemplateSpec{
		Code: "lawfirm", Name: "律所 · 专业稳重", Industry: "律所 / 法律", ThemeCode: "lawfirm",
		Description: "律所、法律顾问公司;dark Hero + 业务领域 + 律师团队 + 案例",
		Pages: []PageSpec{
			{Path: "/", Name: "首页", IsHome: true,
				Layout: []BlockNode{
					headerNav(""),
					{Type: "hero", Variant: "dark", Props: map[string]any{
						"title":     "以专业守护您的每一项权益",
						"subtitle":  "深耕法律服务 20 年 · 服务上市公司与高净值客户",
						"cta_label": "预约咨询", "cta_url": "/contact"}},
					{Type: "feature_grid", Props: map[string]any{
						"title": "核心业务领域", "columns": "3",
						"features": []any{
							map[string]any{"icon": "⚖️", "title": "公司商事", "desc": "并购重组 / 投融资 / IPO 法律服务"},
							map[string]any{"icon": "📜", "title": "诉讼仲裁", "desc": "复杂商事诉讼 / 国际仲裁"},
							map[string]any{"icon": "🏢", "title": "知识产权", "desc": "专利布局 / 商标维权 / 反不正当竞争"},
							map[string]any{"icon": "💼", "title": "劳动人事", "desc": "员工合规 / 用工风险 / 集体争议"},
							map[string]any{"icon": "🏠", "title": "房地产", "desc": "土地一级开发 / 建工纠纷"},
							map[string]any{"icon": "🌐", "title": "涉外业务", "desc": "跨境投资 / 国际贸易 / 反垄断"},
						}}},
					{Type: "stats_counter", Props: map[string]any{
						"title": "数字见证专业",
						"items": []any{
							map[string]any{"value": "20", "suffix": "年", "label": "执业经验"},
							map[string]any{"value": "5000", "suffix": "+", "label": "服务案件"},
							map[string]any{"value": "98", "suffix": "%", "label": "胜诉率"},
							map[string]any{"value": "50", "suffix": "+", "label": "执业律师"},
						}}},
					{Type: "team_grid", Props: map[string]any{
						"title": "合伙人团队", "subtitle": "30 年累计执业 + 全部具备高级合伙人资格",
						"columns": "4"}},
					{Type: "testimonial_list", Props: map[string]any{"title": "客户评价"}},
					{Type: "faq", Props: map[string]any{
						"title": "常见问题",
						"items": []any{
							map[string]any{"q": "如何收费?", "a": "按案件类型与复杂程度,可选固定费用或按小时计费,首次咨询免费。"},
							map[string]any{"q": "可以远程委托吗?", "a": "可以。我们提供线上沟通、电子签约、远程开庭等全流程数字化服务。"},
						}}},
					{Type: "cta", Props: map[string]any{"title": "面临法律困境?", "subtitle": "首次咨询免费,严格保密",
						"button_label": "立即咨询", "button_url": "/contact"}},
					footerBlock(),
				}},
			{Path: "/services", Name: "业务", Layout: []BlockNode{headerNav(""),
				{Type: "hero", Variant: "compact", Props: map[string]any{"title": "业务领域"}},
				{Type: "feature_grid", Props: map[string]any{"columns": "2"}},
				footerBlock()}},
			{Path: "/about", Name: "团队", Layout: []BlockNode{headerNav(""),
				{Type: "hero", Variant: "compact", Props: map[string]any{"title": "律师团队"}},
				{Type: "feature_split", Props: map[string]any{"title": "核心团队介绍"}},
				footerBlock()}},
			{Path: "/articles", Name: "观点", Layout: []BlockNode{headerNav(""),
				{Type: "hero", Variant: "compact", Props: map[string]any{"title": "法律观点"}},
				{Type: "article_list", Props: map[string]any{"layout": "list", "limit": float64(15)}},
				footerBlock()}},
			{Path: "/contact", Name: "联系", Layout: []BlockNode{headerNav(""), contactForm(0), footerBlock()}},
		},
	}
}

func consultingTemplate() TemplateSpec {
	return TemplateSpec{
		Code: "consulting", Name: "咨询 · 商务深蓝", Industry: "咨询 / 智库", ThemeCode: "consulting",
		Description: "战略咨询 / 管理咨询 / 行业研究;dark Hero + 方法论 + 顾问团队",
		Pages: []PageSpec{
			{Path: "/", Name: "首页", IsHome: true,
				Layout: []BlockNode{
					headerNav(""),
					{Type: "hero", Variant: "dark", Props: map[string]any{
						"title":     "用数据与洞察,驱动决策",
						"subtitle":  "服务 500+ 行业头部客户 · 累计交付 2000+ 份战略报告",
						"cta_label": "获取定制方案", "cta_url": "/contact",
						"secondary_cta_label": "看研究观点", "secondary_cta_url": "/articles"}},
					{Type: "logo_cloud", Props: map[string]any{"title": "客户覆盖各行业头部企业"}},
					{Type: "feature_split", Props: map[string]any{
						"title":   "我们的方法论",
						"desc":    "MECE 拆解 · 数据穿透 · 假设验证 · 行动闭环",
						"bullets": []any{"跨行业 benchmark", "一手访谈 + 二手数据", "假设驱动 + 快速试错", "可执行的路线图"}}},
					{Type: "feature_grid", Props: map[string]any{
						"title": "服务方向", "columns": "4",
						"features": []any{
							map[string]any{"icon": "📊", "title": "战略咨询"},
							map[string]any{"icon": "🔍", "title": "行业研究"},
							map[string]any{"icon": "💡", "title": "数字化转型"},
							map[string]any{"icon": "🚀", "title": "并购支持"},
						}}},
					{Type: "stats_counter", Props: map[string]any{
						"items": []any{
							map[string]any{"value": "500", "suffix": "+", "label": "服务客户"},
							map[string]any{"value": "2000", "suffix": "+", "label": "交付报告"},
							map[string]any{"value": "15", "suffix": "+", "label": "行业领域"},
						}}},
					{Type: "team_grid", Props: map[string]any{
						"title": "顾问团队", "subtitle": "MBB/MBA 背景为主 + 平均 10 年行业经验",
						"columns": "4"}},
					{Type: "testimonial_list", Props: map[string]any{"title": "客户怎么说"}},
					{Type: "cta", Props: map[string]any{"title": "需要定制研究?", "button_label": "预约访谈", "button_url": "/contact"}},
					footerBlock(),
				}},
			{Path: "/services", Name: "服务", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "服务能力"}}, {Type: "feature_grid", Props: map[string]any{"columns": "2"}}, footerBlock()}},
			{Path: "/about", Name: "关于", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "关于我们"}}, {Type: "feature_split", Props: map[string]any{}}, footerBlock()}},
			{Path: "/articles", Name: "洞察", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "行业洞察"}}, {Type: "article_list", Props: map[string]any{"layout": "list", "limit": float64(15)}}, footerBlock()}},
			{Path: "/contact", Name: "联系", Layout: []BlockNode{headerNav(""), contactForm(0), footerBlock()}},
		},
	}
}

func ecommerceTemplate() TemplateSpec {
	return TemplateSpec{
		Code: "ecommerce", Name: "电商 · 活力橙红", Industry: "电商 / 零售", ThemeCode: "ecommerce",
		Description: "品牌官网型电商;fullbleed Hero + 商品网格 + 优惠 + 评价",
		Pages: []PageSpec{
			{Path: "/", Name: "首页", IsHome: true,
				Layout: []BlockNode{
					headerNav(""),
					{Type: "hero", Variant: "fullbleed", Props: map[string]any{
						"title":     "好物精选,品质生活",
						"subtitle":  "全场新品首发 · 限时折扣 · 顺丰包邮",
						"cta_label": "立即抢购", "cta_url": "#products",
						"secondary_cta_label": "领取新人券", "secondary_cta_url": "/contact"}},
					{Type: "product_grid", Props: map[string]any{
						"title": "本周热卖", "columns": "4",
						"products": []any{
							map[string]any{"name": "热销商品 1", "price": "199", "original_price": "299", "badge": "热卖", "tag": "新品"},
							map[string]any{"name": "热销商品 2", "price": "298", "original_price": "398", "badge": "5 折"},
							map[string]any{"name": "热销商品 3", "price": "159", "tag": "经典款"},
							map[string]any{"name": "热销商品 4", "price": "458", "badge": "限量"},
						}}},
					{Type: "feature_grid", Props: map[string]any{
						"title": "为什么买我们", "columns": "4",
						"features": []any{
							map[string]any{"icon": "🚚", "title": "全国包邮"},
							map[string]any{"icon": "✅", "title": "正品保障"},
							map[string]any{"icon": "↩", "title": "7 天无忧退"},
							map[string]any{"icon": "📞", "title": "7x24 客服"},
						}}},
					{Type: "testimonial_list", Props: map[string]any{"title": "买家好评"}},
					{Type: "stats_counter", Props: map[string]any{
						"items": []any{
							map[string]any{"value": "100", "suffix": "万", "label": "用户"},
							map[string]any{"value": "4.9", "label": "店铺评分"},
							map[string]any{"value": "98", "suffix": "%", "label": "复购率"},
						}}},
					{Type: "cta", Props: map[string]any{"title": "新人首单立减 50",
						"button_label": "注册领券", "button_url": "/contact"}},
					footerBlock(),
				}},
			{Path: "/services", Name: "商品", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "全部商品"}}, {Type: "feature_grid", Props: map[string]any{"columns": "3"}}, footerBlock()}},
			{Path: "/about", Name: "关于", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "品牌故事"}}, {Type: "feature_split", Props: map[string]any{}}, footerBlock()}},
			{Path: "/articles", Name: "资讯", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "新品 + 攻略"}}, {Type: "article_list", Props: map[string]any{"limit": float64(12)}}, footerBlock()}},
			{Path: "/contact", Name: "联系", Layout: []BlockNode{headerNav(""), contactForm(0), footerBlock()}},
		},
	}
}

func beautyTemplate() TemplateSpec {
	return TemplateSpec{
		Code: "beauty", Name: "医美 · 优雅粉金", Industry: "医美 / 美业", ThemeCode: "beauty",
		Description: "医美机构 / 美容会所 / SPA;split Hero + 案例画廊 + 医师团队 + 流程步骤",
		Pages: []PageSpec{
			{Path: "/", Name: "首页", IsHome: true,
				Layout: []BlockNode{
					headerNav(""),
					{Type: "hero", Variant: "split", Props: map[string]any{
						"title":     "由内而外,绽放美好自己",
						"subtitle":  "30+ 项专业医美项目 · 国际认证医师团队 · 服务超 10 万顾客",
						"cta_label": "预约面诊", "cta_url": "/contact",
						"secondary_cta_label": "查看案例", "secondary_cta_url": "#cases"}},
					{Type: "feature_grid", Props: map[string]any{
						"title": "热门项目", "columns": "4",
						"features": []any{
							map[string]any{"icon": "✨", "title": "皮肤管理", "desc": "微针 / 光子嫩肤"},
							map[string]any{"icon": "💉", "title": "微整形", "desc": "注射 / 线雕"},
							map[string]any{"icon": "👁", "title": "眼综合", "desc": "双眼皮 / 开眼角"},
							map[string]any{"icon": "👃", "title": "鼻综合", "desc": "鼻基底 / 鼻尖塑形"},
						}}},
					{Type: "case_gallery", Props: map[string]any{
						"title": "真实案例", "subtitle": "经顾客授权展示,效果因人而异",
						"columns": "3"}},
					{Type: "team_grid", Props: map[string]any{
						"title": "医师团队", "subtitle": "全部具备执业医师资格 + 海外进修背景",
						"columns": "4"}},
					{Type: "process_steps", Variant: "horizontal", Props: map[string]any{
						"title": "到店流程", "orientation": "horizontal",
						"steps": []any{
							map[string]any{"title": "在线预约", "desc": "提交需求,1 对 1 顾问回访"},
							map[string]any{"title": "面诊评估", "desc": "医师评估方案与可行性"},
							map[string]any{"title": "定制方案", "desc": "确认效果预期与价格"},
							map[string]any{"title": "术后跟踪", "desc": "30 天全程回访"},
						}}},
					{Type: "faq", Props: map[string]any{"title": "你可能想问"}},
					{Type: "cta", Props: map[string]any{"title": "首次到店免费面诊",
						"button_label": "预约我的专属医师", "button_url": "/contact"}},
					footerBlock(),
				}},
			{Path: "/services", Name: "项目", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "项目全览"}}, {Type: "feature_grid", Props: map[string]any{"columns": "3"}}, footerBlock()}},
			{Path: "/about", Name: "关于", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "我们的医师"}}, {Type: "testimonial_list", Props: map[string]any{}}, footerBlock()}},
			{Path: "/articles", Name: "知识", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "变美攻略"}}, {Type: "article_list", Props: map[string]any{"limit": float64(12)}}, footerBlock()}},
			{Path: "/contact", Name: "预约", Layout: []BlockNode{headerNav(""), contactForm(0), footerBlock()}},
		},
	}
}

func healthcareTemplate() TemplateSpec {
	return TemplateSpec{
		Code: "healthcare", Name: "医疗 · 洁净蓝白", Industry: "医疗 / 健康", ThemeCode: "healthcare",
		Description: "诊所 / 体检中心 / 健康管理;centered Hero + 科室 + 专家团队",
		Pages: []PageSpec{
			{Path: "/", Name: "首页", IsHome: true,
				Layout: []BlockNode{
					headerNav(""),
					{Type: "hero", Variant: "centered", Props: map[string]any{
						"title":     "用心守护,从每一次诊疗开始",
						"subtitle":  "国家三级医院标准 · JCI 国际认证 · 7x24 急诊",
						"cta_label": "在线预约", "cta_url": "/contact",
						"secondary_cta_label": "了解科室", "secondary_cta_url": "/services"}},
					{Type: "feature_grid", Props: map[string]any{
						"title": "重点科室", "columns": "4",
						"features": []any{
							map[string]any{"icon": "❤️", "title": "心血管科"},
							map[string]any{"icon": "🧠", "title": "神经内科"},
							map[string]any{"icon": "🦴", "title": "骨科"},
							map[string]any{"icon": "👶", "title": "妇儿科"},
							map[string]any{"icon": "👀", "title": "眼科"},
							map[string]any{"icon": "🦷", "title": "口腔科"},
							map[string]any{"icon": "🔬", "title": "检验科"},
							map[string]any{"icon": "🩺", "title": "全科"},
						}}},
					{Type: "team_grid", Props: map[string]any{
						"title":    "专家团队",
						"subtitle": "全部主治及以上职称 · 三甲医院背景",
						"columns":  "4"}},
					{Type: "stats_counter", Props: map[string]any{
						"items": []any{
							map[string]any{"value": "20", "suffix": "+", "label": "科室"},
							map[string]any{"value": "100", "suffix": "+", "label": "医师"},
							map[string]any{"value": "50", "suffix": "万", "label": "年门诊量"},
							map[string]any{"value": "98", "suffix": "%", "label": "患者满意度"},
						}}},
					{Type: "faq", Props: map[string]any{"title": "就诊须知"}},
					{Type: "cta", Props: map[string]any{"title": "预约挂号", "subtitle": "线上预约,免排队",
						"button_label": "立即预约", "button_url": "/contact"}},
					footerBlock(),
				}},
			{Path: "/services", Name: "科室", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "科室与专家"}}, {Type: "feature_grid", Props: map[string]any{"columns": "3"}}, footerBlock()}},
			{Path: "/about", Name: "关于", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "关于我们"}}, {Type: "feature_split", Props: map[string]any{}}, footerBlock()}},
			{Path: "/articles", Name: "健康", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "健康科普"}}, {Type: "article_list", Props: map[string]any{"limit": float64(12)}}, footerBlock()}},
			{Path: "/contact", Name: "预约", Layout: []BlockNode{headerNav(""), contactForm(0), footerBlock()}},
		},
	}
}

func logisticsTemplate() TemplateSpec {
	return TemplateSpec{
		Code: "logistics", Name: "物流 · 高效灰蓝", Industry: "物流 / 仓储", ThemeCode: "logistics",
		Description: "快递 / 干线物流 / 海外仓 / 供应链;强调网络 + 时效 + 案例",
		Pages: []PageSpec{
			{Path: "/", Name: "首页", IsHome: true,
				Layout: []BlockNode{
					headerNav(""),
					{Type: "hero", Props: map[string]any{
						"title":     "全链路物流,触达每一处",
						"subtitle":  "覆盖国内 2800+ 城市 · 出口全球 200+ 国家",
						"cta_label": "获取报价", "cta_url": "/contact"}},
					{Type: "feature_grid", Props: map[string]any{
						"title": "核心服务", "columns": "4",
						"features": []any{
							map[string]any{"icon": "📦", "title": "电商小包"},
							map[string]any{"icon": "🚚", "title": "整车零担"},
							map[string]any{"icon": "🌐", "title": "跨境专线"},
							map[string]any{"icon": "🏬", "title": "海外仓储"},
						}}},
					{Type: "stats_counter", Props: map[string]any{
						"title": "网络覆盖",
						"items": []any{
							map[string]any{"value": "2800", "suffix": "+", "label": "国内城市"},
							map[string]any{"value": "200", "suffix": "+", "label": "出口国家"},
							map[string]any{"value": "1000", "suffix": "+", "label": "干线车辆"},
							map[string]any{"value": "99.2", "suffix": "%", "label": "准时率"},
						}}},
					{Type: "feature_split", Props: map[string]any{
						"title":   "API + 系统集成",
						"desc":    "完整的开发文档与 SDK,与企业 ERP / 电商平台一键对接",
						"bullets": []any{"RESTful + Webhook 双向通信", "实时轨迹推送", "异常预警 + 自动改派"}}},
					{Type: "testimonial_list", Props: map[string]any{"title": "合作伙伴"}},
					{Type: "cta", Props: map[string]any{"title": "需要专属报价?",
						"button_label": "联系销售", "button_url": "/contact"}},
					footerBlock(),
				}},
			{Path: "/services", Name: "服务", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "服务能力"}}, {Type: "feature_grid", Props: map[string]any{"columns": "2"}}, footerBlock()}},
			{Path: "/about", Name: "关于", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "关于我们"}}, {Type: "feature_split", Props: map[string]any{}}, footerBlock()}},
			{Path: "/articles", Name: "动态", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "行业动态"}}, {Type: "article_list", Props: map[string]any{"layout": "list", "limit": float64(12)}}, footerBlock()}},
			{Path: "/contact", Name: "联系", Layout: []BlockNode{headerNav(""), contactForm(0), footerBlock()}},
		},
	}
}

func financeTemplate() TemplateSpec {
	return TemplateSpec{
		Code: "finance", Name: "金融 · 沉稳藏蓝金", Industry: "金融 / 投资", ThemeCode: "finance",
		Description: "财富管理 / 私募 / 投资顾问;强调合规 + 业绩 + 客户证言",
		Pages: []PageSpec{
			{Path: "/", Name: "首页", IsHome: true,
				Layout: []BlockNode{
					headerNav(""),
					{Type: "hero", Variant: "dark", Props: map[string]any{
						"title":     "财富之道,稳健而长远",
						"subtitle":  "持牌金融机构 · 服务高净值客户 15 年 · 管理规模 200 亿",
						"cta_label": "预约私享顾问", "cta_url": "/contact"}},
					{Type: "stats_counter", Props: map[string]any{
						"items": []any{
							map[string]any{"value": "200", "suffix": "亿", "label": "管理规模"},
							map[string]any{"value": "15", "suffix": "年", "label": "经营历史"},
							map[string]any{"value": "10000", "suffix": "+", "label": "服务客户"},
							map[string]any{"value": "A+", "label": "监管评级"},
						}}},
					{Type: "feature_grid", Props: map[string]any{
						"title": "服务体系", "columns": "3",
						"features": []any{
							map[string]any{"icon": "📈", "title": "资产配置", "desc": "权益 + 固收 + 另类组合"},
							map[string]any{"icon": "🏛️", "title": "家族办公室", "desc": "传承 / 信托 / 慈善"},
							map[string]any{"icon": "🌐", "title": "跨境配置", "desc": "海外保险 / 房产 / 教育"},
						}}},
					{Type: "feature_split", Props: map[string]any{
						"title":   "为什么选我们",
						"desc":    "持牌经营 + 独立第三方 · 与客户利益对齐",
						"bullets": []any{"基金销售牌照 + 投顾资质", "完全独立第三方,不卖自家产品", "服务费透明,绝不收取隐性费用", "7x24 应急响应"}}},
					{Type: "team_grid", Props: map[string]any{
						"title": "投资顾问团队", "subtitle": "全部具备投顾资质 + 平均从业 10 年以上",
						"columns": "4"}},
					{Type: "testimonial_list", Props: map[string]any{"title": "客户评价"}},
					{Type: "faq", Props: map[string]any{
						"title": "重要风险提示",
						"items": []any{
							map[string]any{"q": "投资有风险吗?", "a": "任何投资均存在本金损失风险。我们会基于您的风险承受能力,提供匹配的产品建议。"},
							map[string]any{"q": "如何收费?", "a": "顾问服务费按管理资产规模年化收取,具体费率因服务类型而异。所有费用公开透明。"},
						}}},
					{Type: "cta", Props: map[string]any{"title": "需要专属财富方案?", "subtitle": "首次咨询免费,严格保密",
						"button_label": "预约 1V1 顾问", "button_url": "/contact"}},
					footerBlock(),
				}},
			{Path: "/services", Name: "服务", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "服务体系"}}, {Type: "feature_grid", Props: map[string]any{"columns": "2"}}, footerBlock()}},
			{Path: "/about", Name: "关于", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "关于我们"}}, {Type: "feature_split", Props: map[string]any{}}, footerBlock()}},
			{Path: "/articles", Name: "研究", Layout: []BlockNode{headerNav(""), {Type: "hero", Variant: "compact", Props: map[string]any{"title": "市场研究"}}, {Type: "article_list", Props: map[string]any{"layout": "list", "limit": float64(15)}}, footerBlock()}},
			{Path: "/contact", Name: "联系", Layout: []BlockNode{headerNav(""), contactForm(0), footerBlock()}},
		},
	}
}
