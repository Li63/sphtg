package platformaccount

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

func TestMetricCredentialPresent(t *testing.T) {
	tests := []struct {
		name   string
		bundle *platform.CookieBundle
		want   bool
	}{
		{name: "nil", bundle: nil, want: false},
		{name: "metadata only", bundle: &platform.CookieBundle{Domain: "https://example.com"}, want: false},
		{name: "cookie", bundle: &platform.CookieBundle{Cookies: []platform.Cookie{{Name: "sid", Value: "x"}}}, want: true},
		{name: "root storage", bundle: &platform.CookieBundle{LocalStorage: map[string]string{"token": "x"}}, want: true},
		{name: "origin storage", bundle: &platform.CookieBundle{Origins: []platform.StorageOrigin{{Origin: "https://example.com", SessionStorage: map[string]string{"token": "x"}}}}, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := metricCredentialPresent(test.bundle); got != test.want {
				t.Fatalf("metricCredentialPresent() = %v, want %v", got, test.want)
			}
		})
	}
}
