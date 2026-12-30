package browserengine

import "testing"

type stubSettings map[string]string

func (s stubSettings) String(category, key string) string { return s[category+"."+key] }
func (s stubSettings) Bool(category, key string) bool     { return s[category+"."+key] == "true" }

type countingHealth struct {
	healthy bool
	calls   int
}

func (h *countingHealth) Healthy() bool {
	h.calls++
	return h.healthy
}

func TestWantsPythonIgnoresTransientHealthFailure(t *testing.T) {
	health := &countingHealth{healthy: false}
	r := &Resolver{
		settings: stubSettings{Category + "." + KeyMetricDefault: EnginePython},
		py:       health,
	}

	if !r.WantsPython(ActionMetric, 1, "deepseek") {
		t.Fatal("configured Python metric route was not retained")
	}
	if health.calls != 0 {
		t.Fatalf("WantsPython performed a transient health probe: calls=%d", health.calls)
	}
	if r.UsePython(ActionMetric, 1, "deepseek") {
		t.Fatal("historical health-gated route unexpectedly accepted unhealthy Python")
	}
	if health.calls != 1 {
		t.Fatalf("UsePython health probes=%d, want 1", health.calls)
	}
}

func TestWantsPythonHonorsMostSpecificOverride(t *testing.T) {
	r := &Resolver{settings: stubSettings{
		Category + "." + KeyMetricDefault:        EngineGo,
		Category + "." + KeyMetricPlatform:       `{"deepseek":"python"}`,
		Category + "." + KeyMetricTenantPlatform: `{"7:deepseek":"go","8:deepseek":"python"}`,
	}}

	if r.WantsPython(ActionMetric, 7, "deepseek") {
		t.Fatal("tenant-platform Go override was ignored")
	}
	if !r.WantsPython(ActionMetric, 8, "deepseek") {
		t.Fatal("tenant-platform Python override was ignored")
	}
	if r.WantsPython(ActionMetric, 8, "kimi") {
		t.Fatal("unconfigured platform inherited Python unexpectedly")
	}
}
