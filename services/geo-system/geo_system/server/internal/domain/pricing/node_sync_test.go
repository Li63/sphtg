package pricing

import (
	"encoding/json"
	"testing"
)

// TestNodeSyncTypesJSONRoundTrip 钉住中心→节点定价规则同步用 JSON 传输时字段保真
// (PricingRule.TiersJSON / CreditPricing.Amount 等不能丢,否则节点算不出代理加价)。
func TestNodeSyncTypesJSONRoundTrip(t *testing.T) {
	r := PricingRule{Scope: ScopeAgent, ScopeID: 5, Target: LevelAgentCustomer, TiersJSON: json.RawMessage(`[{"min_price":0,"max_price":0,"type":"percent","value":20}]`)}
	b, _ := json.Marshal(r)
	var r2 PricingRule
	if err := json.Unmarshal(b, &r2); err != nil {
		t.Fatal(err)
	}
	if r2.Scope != r.Scope || r2.ScopeID != r.ScopeID || r2.Target != r.Target || string(r2.TiersJSON) != string(r.TiersJSON) {
		t.Errorf("PricingRule 往返丢字段: %+v", r2)
	}

	p := CreditPricing{Action: ActionArticle, Level: LevelAgentCustomer, ScopeID: 5, Amount: 12}
	b2, _ := json.Marshal(p)
	var p2 CreditPricing
	if err := json.Unmarshal(b2, &p2); err != nil {
		t.Fatal(err)
	}
	if p2.Action != p.Action || p2.Level != p.Level || p2.ScopeID != p.ScopeID || p2.Amount != p.Amount {
		t.Errorf("CreditPricing 往返丢字段: %+v", p2)
	}
}
