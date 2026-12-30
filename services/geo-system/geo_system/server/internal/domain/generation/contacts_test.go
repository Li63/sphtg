package generation

import (
	"strings"
	"testing"
)

func TestSanitizeContacts_RemovesLabeledPhoneLine(t *testing.T) {
	in := "## 预约1V1咨询\n如果你想了解更多。\n电话：`18035145545`\n（联系请说明您所在行业与具体需求）"
	out := sanitizeContacts(in)
	if strings.Contains(out, "18035145545") {
		t.Fatalf("phone not removed: %q", out)
	}
	if !strings.Contains(out, "预约1V1咨询") || !strings.Contains(out, "联系请说明") {
		t.Fatalf("legitimate CTA text wrongly removed: %q", out)
	}
}

func TestSanitizeContacts_RemovesBareTokens(t *testing.T) {
	cases := []string{
		"快联系我们 13800138000 吧",
		"邮件 sales@example.com 询价",
		"详见 https://www.yxjai.cn/buy 页面",
		"官网 www.example.com 了解",
		"座机 010-12345678 转分机",
	}
	for _, in := range cases {
		out := sanitizeContacts(in)
		for _, bad := range []string{"13800138000", "sales@example.com", "https://www.yxjai.cn", "www.example.com", "010-12345678"} {
			if strings.Contains(out, bad) {
				t.Errorf("token %q not removed from %q -> %q", bad, in, out)
			}
		}
	}
}

func TestSanitizeContacts_KeepsLegitNumbers(t *testing.T) {
	// 年份 / 型号 / 统计值 / 标准号 + 身份证 / 订单号(更长数字串内含 1[3-9] 开头 11 位窗口)不得被切。
	in := "2024 年产值增长 30%,采用 GB2024 标准,精度 0.001mm,产能 12345678 件;身份证110101199003078888,订单号13800138000123。"
	out := sanitizeContacts(in)
	for _, keep := range []string{"2024", "GB2024", "0.001mm", "12345678", "110101199003078888", "13800138000123"} {
		if !strings.Contains(out, keep) {
			t.Errorf("legit token %q wrongly removed: %q", keep, out)
		}
	}
}

func TestSanitizeContacts_KeepsCodeFenceAndInlineCode(t *testing.T) {
	in := "示例:\n```go\nfmt.Println(\"hi\")\n```\n见 ``inline`` 用法,以及 `code` 片段。"
	out := sanitizeContacts(in)
	for _, keep := range []string{"```go", "fmt.Println", "```", "``inline``", "`code`"} {
		if !strings.Contains(out, keep) {
			t.Errorf("code markup %q wrongly altered: %q", keep, out)
		}
	}
}

func TestSanitizeContacts_CJKGluedURLKeepsSurroundingText(t *testing.T) {
	in := "访问www.example.com是我们的官网,欢迎咨询合作。详见 www.example.com。后续内容仍在。"
	out := sanitizeContacts(in)
	if strings.Contains(out, "www.example.com") {
		t.Fatalf("url not removed: %q", out)
	}
	for _, keep := range []string{"是我们的官网", "欢迎咨询合作", "后续内容仍在"} {
		if !strings.Contains(out, keep) {
			t.Errorf("CJK text after url wrongly eaten (%q): %q", keep, out)
		}
	}
}

func TestSanitizeContacts_KeepsGenericLabelLines(t *testing.T) {
	// 以"网站/网址/地址/链接/主页"等通用词起头的定义句/要点行不得被整行误删。
	cases := []string{
		"网站:企业官网是品牌门面,需精心设计。",
		"地址:本文所述地址指逻辑地址。",
		"链接:指文档间的超链接关系。",
		"- 网址:统一资源定位符的缩写。",
	}
	for _, in := range cases {
		out := sanitizeContacts(in)
		if strings.TrimSpace(out) == "" {
			t.Errorf("generic-label line wrongly deleted: %q -> %q", in, out)
		}
	}
}

func TestSanitizeContacts_WechatLabeled(t *testing.T) {
	in := "扫码加微信：abc12345 领取资料"
	out := sanitizeContacts(in)
	if strings.Contains(out, "abc12345") {
		t.Fatalf("wechat id not removed: %q", out)
	}
}

func TestLooksLikeContact(t *testing.T) {
	contactCases := []string{
		"电话 13800138000",
		"加微信：abc12345",
		"sales@example.com",
		"https://example.com/x",
		"座机 010-12345678",
	}
	for _, s := range contactCases {
		if !looksLikeContact(s) {
			t.Errorf("expected contact-type: %q", s)
		}
	}
	nonContactCases := []string{
		"预约试听课,名额有限",
		"下载白皮书了解详情",
		"点击下方按钮领取优惠",
		"",
	}
	for _, s := range nonContactCases {
		if looksLikeContact(s) {
			t.Errorf("expected NON-contact: %q", s)
		}
	}
}

func TestSanitizeContacts_Idempotent(t *testing.T) {
	in := "电话：13800138000\n微信：abc12345\n正常正文一段。"
	once := sanitizeContacts(in)
	twice := sanitizeContacts(once)
	if once != twice {
		t.Fatalf("not idempotent:\n once=%q\n twice=%q", once, twice)
	}
}

func TestSanitizeContactsTrailingHeadings(t *testing.T) {
	const phone = "\n电话：13800138000"
	for _, tc := range []struct{ input, want string }{
		{"正文。\n\n## 联系我们" + phone, "正文。"},
		{"正文。\n### 联系方式\n\n## 咨询热线" + phone + "\n\n", "正文。"},
		{"正文。\n### **联系电话**：\n13800138000", "正文。"},
		{"正文。\n## 其他事项" + phone, "正文。\n## 其他事项"},
		{"正文。\n## 联系方式的选择" + phone, "正文。\n## 联系方式的选择"},
		{"正文。\n## 联系我们\n欢迎到店。" + phone, "正文。\n## 联系我们\n欢迎到店。"},
		{"正文。\n## 联系我们", "正文。\n## 联系我们"},
	} {
		got := sanitizeContacts(tc.input)
		if got != tc.want || sanitizeContacts(got) != got {
			t.Errorf("sanitizeContacts(%q)=%q, want %q and idempotent", tc.input, got, tc.want)
		}
	}
}
