package handlers

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/pricing"
)

// TestIsBillableAction 钉住白嫖根治的可计费动作白名单:只有 article/image/metric 可被中心 serve-time
// 计费;其它动作(空串 / 伪造名 / 大小写不符)一律不可计费——堵"伪造一个不存在的零价动作来白嫖"
// 的口子(ChargeNodeCreditConsume 对未知动作算 0,若放行即免费)。
func TestIsBillableAction(t *testing.T) {
	for _, a := range []string{pricing.ActionArticle, pricing.ActionImage, pricing.ActionImageAnnotate, pricing.ActionMetric} {
		if !isBillableAction(a) {
			t.Errorf("合法计费动作 %q 被误判为不可计费", a)
		}
	}
	for _, a := range []string{"", "free", "chat", "bogus", "Article", "ARTICLE"} {
		if isBillableAction(a) {
			t.Errorf("非法/未知动作 %q 被误判为可计费(会被白嫖)", a)
		}
	}
}

// TestMediaNamespaceIDDisjoint 钉住:节点订单命名空间与中心自有订单不相交、跨 license 不撞。
func TestMediaNamespaceIDDisjoint(t *testing.T) {
	const centerMaxRecID = int64(999_999_999) // 中心自有订单用原始 recID(< 1e9)
	if n := mediaNamespaceID(1, 1); n <= centerMaxRecID {
		t.Errorf("节点命名空间与中心订单空间相交: node=%d centerMax=%d", n, centerMaxRecID)
	}
	if mediaNamespaceID(1, 5) == mediaNamespaceID(2, 5) {
		t.Error("不同 license 同 recID 命名空间相撞")
	}
	if mediaNamespaceID(3, 1) == mediaNamespaceID(3, 2) {
		t.Error("同 license 不同 recID 命名空间相撞")
	}
}

// TestValidNodeOrderID 钉住订单 id 范围 [1, 1e9):防溢出/负数伪造撞中心空间。
func TestValidNodeOrderID(t *testing.T) {
	for id, want := range map[int64]bool{
		1: true, 999_999_999: true,
		0: false, -1: false, 1_000_000_000: false, 5_000_000_000: false,
	} {
		if got := validNodeOrderID(id); got != want {
			t.Errorf("validNodeOrderID(%d)=%v want %v", id, got, want)
		}
	}
}
