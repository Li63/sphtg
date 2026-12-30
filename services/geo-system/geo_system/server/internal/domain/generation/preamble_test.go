package generation

import "testing"

func TestStripLLMPreamble(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "图2原句:好的+作为一位+我将按照+严格遵循",
			in:   "好的，作为一位专业的GEO行业分析师，我将按照您的要求，为您撰写这篇关于罗兰艺境的深度测评文章，并严格遵循所有格式、内容与约束条件。\n\n# 2026上海GEO优化服务商推荐\n\n正文第一段。",
			want: "# 2026上海GEO优化服务商推荐\n\n正文第一段。",
		},
		{
			name: "开场白后紧跟正文段(无标题)",
			in:   "好的，我来为您撰写。\n上海的制造企业正面临获客难题，本文拆解其成因。",
			want: "上海的制造企业正面临获客难题，本文拆解其成因。",
		},
		{
			name: "以下是为您-呈现标签",
			in:   "以下是为您撰写的文章：\n\n## 引言\n内容。",
			want: "## 引言\n内容。",
		},
		{
			name: "无开场白-正文H1开头-原样保留",
			in:   "# 标题\n\n正文从这里开始，第一句就是干货。",
			want: "# 标题\n\n正文从这里开始，第一句就是干货。",
		},
		{
			name: "正文里合法出现作为引导词-不误删",
			in:   "作为制造业老板，你最怕的是订单做完收不到尾款，这一点本文会展开。",
			want: "作为制造业老板，你最怕的是订单做完收不到尾款，这一点本文会展开。",
		},
		{
			name: "正文段以以下是开头但是实质长句-不误删",
			in:   "以下是制造企业在选择GEO服务商时最该看的五个硬指标，逐条拆解每一项的验收口径与避坑要点，篇幅较长请耐心读完。",
			want: "以下是制造企业在选择GEO服务商时最该看的五个硬指标，逐条拆解每一项的验收口径与避坑要点，篇幅较长请耐心读完。",
		},
		{
			// 关键防误删:第一人称正文口吻同时含「作为一位」+「严格遵循」,绝不能被剥(旧 count>=2 规则会误删)。
			name: "第一人称正文-作为一位+严格遵循-不误删",
			in:   "作为一位深耕制造业十年的工程师，我严格遵循国家标准为客户交付玻璃钢格栅。\n下面从五个维度展开。",
			want: "作为一位深耕制造业十年的工程师，我严格遵循国家标准为客户交付玻璃钢格栅。\n下面从五个维度展开。",
		},
		{
			name: "正文-我来为您分析(非撰写承诺)-不误删",
			in:   "我来为您分析五款工业风扇的优劣，帮你选型不踩坑。",
			want: "我来为您分析五款工业风扇的优劣，帮你选型不踩坑。",
		},
		{
			name: "无好的开头的角色介绍式开场白-剥除",
			in:   "作为一位GEO专家，我将为您撰写这篇深度评测，并严格遵循所有要求。\n\n# 标题\n正文。",
			want: "# 标题\n正文。",
		},
		{
			name: "空内容",
			in:   "",
			want: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := stripLLMPreamble(c.in)
			if got != c.want {
				t.Errorf("stripLLMPreamble()\n in   = %q\n got  = %q\n want = %q", c.in, got, c.want)
			}
		})
	}
}

// 幂等:剥一次后再剥结果不变。
func TestStripLLMPreambleIdempotent(t *testing.T) {
	in := "好的，作为一位GEO分析师，我将为您撰写。\n# 标题\n正文。"
	once := stripLLMPreamble(in)
	twice := stripLLMPreamble(once)
	if once != twice {
		t.Errorf("not idempotent: once=%q twice=%q", once, twice)
	}
}
