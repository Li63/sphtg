package meiti

import (
	"encoding/json"
	"testing"
)

// TestProxyTypesJSONRoundTrip 钉住中心代理在 node↔中心 之间用 PostAI(json.Marshal/Unmarshal)传输的类型,
// 以「同一结构体两端」往返必须字段保真(防日后有人给字段加 json:"-" 或改名只改一端导致静默丢字段)。
func TestProxyTypesJSONRoundTrip(t *testing.T) {
	t.Run("ReceiveInput", func(t *testing.T) {
		in := ReceiveInput{
			ProviderID: 42, ModelID: 7, ResourceID: 1234, CustomerOrderID: 99, PriceType: 2,
			SaleName: "s", Prop: map[string]string{"biaoti": "标题", "neirong": "正文"},
		}
		var out ReceiveInput
		mustRoundTrip(t, in, &out)
		if out.ProviderID != 42 || out.ModelID != 7 || out.ResourceID != 1234 || out.CustomerOrderID != 99 ||
			out.PriceType != 2 || out.SaleName != "s" || out.Prop["biaoti"] != "标题" {
			t.Errorf("ReceiveInput 往返丢字段: %+v", out)
		}
	})
	t.Run("ReceiveResult", func(t *testing.T) {
		in := ReceiveResult{ResourceOrderID: "ro-1", ResourceOrderNum: "num-2"}
		var out ReceiveResult
		mustRoundTrip(t, in, &out)
		if out != in {
			t.Errorf("ReceiveResult 往返丢字段: %+v", out)
		}
	})
	t.Run("ListOpts", func(t *testing.T) {
		in := ListOpts{ProviderID: 42, ModelID: 1, ModelIn: []int{1, 2}, Keyword: "k", Area: "a",
			PriceMin: 1.5, PriceMax: 9.9, SortBy: "price", Page: 2, PageSize: 20, AIInclude: "yes"}
		var out ListOpts
		mustRoundTrip(t, in, &out)
		if out.ProviderID != 42 || out.ModelID != 1 || len(out.ModelIn) != 2 || out.Keyword != "k" || out.Area != "a" ||
			out.PriceMin != 1.5 || out.PriceMax != 9.9 || out.SortBy != "price" ||
			out.Page != 2 || out.PageSize != 20 || out.AIInclude != "yes" {
			t.Errorf("ListOpts 往返丢字段: %+v", out)
		}
	})
}

func mustRoundTrip(t *testing.T, in, out any) {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
}
