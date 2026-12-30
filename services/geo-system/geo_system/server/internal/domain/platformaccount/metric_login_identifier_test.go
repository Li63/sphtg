package platformaccount

import "testing"

func TestMetricLoginIdentifierDoesNotExposeLegacyCookieDomain(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want string
	}{
		{in: ".doubao.com", want: ""},
		{in: " .deepseek.com ", want: ""},
		{in: "13800138000", want: "13800138000"},
		{in: "user@example.com", want: "user@example.com"},
		{in: "平台用户甲", want: "平台用户甲"},
	} {
		if got := MetricLoginIdentifier(tt.in); got != tt.want {
			t.Errorf("MetricLoginIdentifier(%q)=%q, want %q", tt.in, got, tt.want)
		}
	}
}
