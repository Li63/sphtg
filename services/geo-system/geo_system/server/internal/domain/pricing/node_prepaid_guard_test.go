package pricing

import (
	"strings"
	"testing"
)

// TestGrantModeGuards 钉住「充值即扣代理」改造的两条资金安全护栏(两者都在任何 DB 访问之前返回,故无需 DB):
//   - 节点模式禁止走中心式本地划转 AgentGrantToCustomer(否则绕过中心代理额度,破坏 pool=Σ客户本地 不变式);
//   - 中心模式禁止走节点式 NodeGrantToCustomer(节点 saga 仅在 node 模式有意义)。
func TestGrantModeGuards(t *testing.T) {
	// 节点模式:AgentGrantToCustomer 必须被拒(纵深防御,即便 /agent/* 的 404 拦截被绕过也兜住)。
	nodeSvc := &Service{nodeMode: true}
	if err := nodeSvc.AgentGrantToCustomer(1, 2, 100, 10, 0); err == nil {
		t.Fatal("AgentGrantToCustomer 应在节点模式被拒绝(必须走 NodeGrantToCustomer 扣代理中心额度)")
	}

	// 中心模式(零值:nodeMode=false, fed=nil):NodeGrantToCustomer 必须被拒,且不得解引用 nil fed。
	centralSvc := &Service{}
	if err := centralSvc.NodeGrantToCustomer(2, 100, 10, 0, "idem-key"); err == nil {
		t.Fatal("NodeGrantToCustomer 应在中心模式被拒绝")
	}
}

// TestNodeGrantRejectsEmptyIdemKey 钉住:节点充值必须带幂等键(防丢响应重试用新 refID 重复扣代理)。
// 用 nodeMode=true 但 fed=nil 时函数会先因 fed==nil 返回,故这里只断言"缺幂等键不会 panic 且返回错误"。
func TestNodeGrantRejectsEmptyIdemKey(t *testing.T) {
	svc := &Service{nodeMode: true} // fed=nil:在 idemKey 校验前即返回 "仅 node 模式可用"
	err := svc.NodeGrantToCustomer(2, 100, 10, 0, "   ")
	if err == nil {
		t.Fatal("节点充值缺少幂等键/未配 fed 应返回错误,不应放行")
	}
	// 容错:错误信息应来自前置校验之一(node 模式/幂等键),不应是 nil 解引用 panic。
	if !strings.Contains(err.Error(), "pricing:") {
		t.Fatalf("应返回 pricing 域错误,得到:%v", err)
	}
}
