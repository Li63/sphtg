package tenant

import "testing"

func TestNormalizeMetricAccountSource(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "legacy empty defaults tenant", input: "", want: MetricAccountSourceTenant},
		{name: "tenant", input: " tenant ", want: MetricAccountSourceTenant},
		{name: "platform", input: "PLATFORM", want: MetricAccountSourcePlatform},
		{name: "reject mixed", input: "auto", wantErr: true},
		{name: "reject arbitrary", input: "public", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeMetricAccountSource(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("NormalizeMetricAccountSource(%q) expected error", tt.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeMetricAccountSource(%q): %v", tt.input, err)
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}
