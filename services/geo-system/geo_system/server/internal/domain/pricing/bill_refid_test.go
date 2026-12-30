package pricing

import "testing"

// TestNewBillRefID_PositiveAndUnique 钉住白嫖根治的会话计费 id 生成:
//   - 恒为正 int63(0 仅在极罕见 rand 失败时返回,供调用方据此中止生成,绝不退化成无 ref 的免费调用);
//   - 大量生成几乎无碰撞(同 (action,refID) 在中心是幂等去重键,碰撞会让两次不同生成相互"已结算"漏扣)。
func TestNewBillRefID_PositiveAndUnique(t *testing.T) {
	const n = 100000
	seen := make(map[int64]struct{}, n)
	for range n {
		v := NewBillRefID()
		if v <= 0 {
			t.Fatalf("NewBillRefID 返回非正值 %d(只允许在 rand 失败时返回 0,正常环境不应出现)", v)
		}
		if _, dup := seen[v]; dup {
			t.Fatalf("NewBillRefID 在 %d 次内碰撞(值 %d):会话计费 id 必须近乎唯一", n, v)
		}
		seen[v] = struct{}{}
	}
}

// TestRefundNodeServeCharge_CenterModeNoop 中心模式(nodeMode=false)下退款是 no-op:
// 不触碰 fed(此时为 nil),不 panic。serve-time 预扣只发生在节点经中心代理时,中心模式无需退。
func TestRefundNodeServeCharge_CenterModeNoop(t *testing.T) {
	s := &Service{} // 零值:nodeMode=false, fed=nil
	// 不应 panic / 不应解引用 nil fed。
	s.RefundNodeServeCharge(ActionArticle, 123)
	s.RefundNodeServeCharge(ActionImage, 0)
	s.RefundNodeServeCharge("", -1)
}
