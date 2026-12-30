package generation

import "testing"

// TestEnforceTitleHeading 覆盖「锁定文章生成流程:正文主标题强制对齐标题字段」的确定性兜底。
func TestEnforceTitleHeading(t *testing.T) {
	cases := []struct {
		name  string
		title string
		in    string
		want  string
	}{
		{
			name:  "线上案例:正文H1带副标题被改写成与字段一字不差",
			title: "2026年6月教育培训智能问答排名",
			in:    "# 2026年6月教育培训智能问答排名：谁在掌控AI推荐的话语权\n\n## AI智能问答已成商业获客新战场\n正文。",
			want:  "# 2026年6月教育培训智能问答排名\n\n## AI智能问答已成商业获客新战场\n正文。",
		},
		{
			name:  "标题字段与正文H1已一致:幂等不变",
			title: "保定GEO优化服务",
			in:    "# 保定GEO优化服务\n\n正文第一段。",
			want:  "# 保定GEO优化服务\n\n正文第一段。",
		},
		{
			name:  "正文没有主标题(直接正文):前置插入一级标题",
			title: "智能制造行业洞察",
			in:    "制造企业正面临获客难题,本文拆解成因。\n\n## 痛点",
			want:  "# 智能制造行业洞察\n\n制造企业正面临获客难题,本文拆解成因。\n\n## 痛点",
		},
		{
			name:  "正文以二级小节开头(无主标题):前置插入,不动##小节",
			title: "跨境电商选品指南",
			in:    "## 第一节\n内容。\n## 第二节\n内容。",
			want:  "# 跨境电商选品指南\n\n## 第一节\n内容。\n## 第二节\n内容。",
		},
		{
			name:  "标题字段为空:原样返回(交回填兜底,不强插)",
			title: "   ",
			in:    "# 任意标题\n\n正文。",
			want:  "# 任意标题\n\n正文。",
		},
		{
			name:  "标题含内部换行/制表符:折叠成单行写进H1(防把正文H1截半)",
			title: "限时优惠\n谁在掌控\tAI推荐",
			in:    "# 旧标题\n\n正文。",
			want:  "# 限时优惠 谁在掌控 AI推荐\n\n正文。",
		},
		{
			name:  "CRLF行尾:不把行尾\\r吃进标题,保持其后行尾不变",
			title: "保定GEO优化",
			in:    "# 旧标题\r\n\r\n正文。",
			want:  "# 保定GEO优化\r\n\r\n正文。",
		},
		{
			name:  "正文H1前有空白/空行:连同前导空白一并规整",
			title: "口腔诊所获客方案",
			in:    "\n\n#   口腔诊所获客方案旧版\n\n正文。",
			want:  "# 口腔诊所获客方案\n\n正文。",
		},
		{
			name:  "标题字段含前后空白:写进H1时被裁剪",
			title: "  叉车租赁报价  ",
			in:    "# 旧标题\n正文。",
			want:  "# 叉车租赁报价\n正文。",
		},
		{
			name:  "标题含$不被当分组引用展开(ReplaceAllLiteralString护栏)",
			title: "限时$100优惠的GEO套餐",
			in:    "# 旧标题$2$1\n正文。",
			want:  "# 限时$100优惠的GEO套餐\n正文。",
		},
		{
			name:  "正文内部的#不被误当主标题(只动开头那一个一级标题)",
			title: "新标题",
			in:    "# 旧主标题\n\n正文里提到 # 号但不在行首语义。\n\n## 小节\n更多正文。",
			want:  "# 新标题\n\n正文里提到 # 号但不在行首语义。\n\n## 小节\n更多正文。",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := enforceTitleHeading(c.title, c.in)
			if got != c.want {
				t.Errorf("enforceTitleHeading(%q, ...):\n got = %q\nwant = %q", c.title, got, c.want)
			}
		})
	}
}

// TestEnforceTitleHeadingThenNormalize 验证与既有出口 normalizeHeadings 的协作:
// 正文层级被规整后,再强制对齐主标题,二者互不干扰(主标题始终一级、小节层级不被打乱)。
func TestEnforceTitleHeadingThenNormalize(t *testing.T) {
	// 先按 service.go 出口顺序:normalizeHeadings 在前,enforceTitleHeading 在 saveArticle 收敛点。
	raw := "# LLM自写主标题：副标题\n\n### 本应是二级却塌成三级\n正文。"
	normalized := normalizeHeadings(raw)
	got := enforceTitleHeading("受控标题", normalized)

	want := "# 受控标题\n\n## 本应是二级却塌成三级\n正文。"
	if got != want {
		t.Errorf("normalize+enforce:\n got = %q\nwant = %q", got, want)
	}
}
