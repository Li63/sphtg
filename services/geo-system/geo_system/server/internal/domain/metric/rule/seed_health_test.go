package rule

import "testing"

func TestBuiltinRulesUseCompositeHealthChecks(t *testing.T) {
	for _, item := range BuiltinRules() {
		hc, err := UnmarshalHealthCheck(item.HealthCheck)
		if err != nil {
			t.Fatalf("%s health_check parse: %v", item.PlatformCode, err)
		}
		if hc.URL == "" {
			t.Errorf("%s health_check has no URL", item.PlatformCode)
		}
		if hc.DSLEmpty() {
			t.Errorf("%s health_check still uses an unsafe single selector", item.PlatformCode)
		}
	}
}
