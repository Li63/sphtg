package contacts

import "testing"

// TestAdjacentNumbers 验证 \b 边界修复:相邻同类号码两个都能抽到(消费式正则会漏第二个)。
func TestAdjacentNumbers(t *testing.T) {
	r := Extract("13800138000和13900139000都行")
	if len(r.Phones) != 2 {
		t.Fatalf("相邻两手机号应抽到 2 个,实际 %d: %v", len(r.Phones), r.Phones)
	}
	// 长数字串(订单号)仍不应被误抽
	if !Extract("订单号 12345678901234567890").Empty() {
		t.Error("长数字串不应抽出联系方式")
	}
}

func TestExtract(t *testing.T) {
	cases := []struct {
		name        string
		in          string
		wantPhone   string
		wantEmail   string
		wantWechat  string
		wantNoPhone bool
	}{
		{name: "裸手机号", in: "13231194848 给我回电话", wantPhone: "13231194848"},
		{name: "句中手机号", in: "我的电话是13800138000,有空联系", wantPhone: "13800138000"},
		{name: "邮箱", in: "发我邮箱 abc@example.com 谢谢", wantEmail: "abc@example.com"},
		{name: "带标签微信", in: "加我微信:zhang_san123", wantWechat: "zhang_san123"},
		{name: "400电话", in: "客服热线 400-123-4567", wantPhone: "400-123-4567"},
		{name: "座机", in: "座机 010-12345678", wantPhone: "010-12345678"},
		{name: "订单号不误判", in: "订单号 12345678901234567890", wantNoPhone: true},
		{name: "相邻两手机号取首个", in: "13800138000和13900139000", wantPhone: "13800138000"},
		{name: "无联系方式", in: "你们好,介绍下产品", wantNoPhone: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Extract(c.in)
			if c.wantPhone != "" && First(r.Phones) != c.wantPhone {
				t.Errorf("phone = %q, want %q (all=%v)", First(r.Phones), c.wantPhone, r.Phones)
			}
			if c.wantEmail != "" && First(r.Emails) != c.wantEmail {
				t.Errorf("email = %q, want %q", First(r.Emails), c.wantEmail)
			}
			if c.wantWechat != "" && First(r.Wechats) != c.wantWechat {
				t.Errorf("wechat = %q, want %q", First(r.Wechats), c.wantWechat)
			}
			if c.wantNoPhone && len(r.Phones) > 0 {
				t.Errorf("expected no phone, got %v", r.Phones)
			}
			// HasContact 与 Extract 一致性
			if got := HasContact(c.in); got != !r.Empty() {
				t.Errorf("HasContact=%v but Empty=%v", got, r.Empty())
			}
		})
	}
}
