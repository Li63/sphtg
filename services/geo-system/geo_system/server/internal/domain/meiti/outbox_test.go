package meiti

import (
	"encoding/json"
	"testing"
)

// TestNodeCallbackOutboxJSONContract 锁定 outbox → 节点 的 JSON 契约:
// 节点 FedClient.NodeCallbackEvent 按 id/local_order_id/event/status_code/detail 解码,
// 这些 tag 改了必须同步,否则回调转发会静默失效。delivered_at 绝不下发(json:"-")。
func TestNodeCallbackOutboxJSONContract(t *testing.T) {
	if (NodeCallbackOutbox{}).TableName() != "meiti_node_callback_outbox" {
		t.Fatalf("表名不符: %s", (NodeCallbackOutbox{}).TableName())
	}
	b, err := json.Marshal(NodeCallbackOutbox{ID: 7, LicenseID: 3, LocalOrderID: 5, Event: "receipt", StatusCode: 1002, Detail: "http://x"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "local_order_id", "event", "status_code", "detail"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("outbox JSON 缺少节点依赖的字段 %q: %s", k, b)
		}
	}
	if _, ok := m["delivered_at"]; ok {
		t.Fatalf("delivered_at 不应下发(应 json:\"-\"): %s", b)
	}
}
