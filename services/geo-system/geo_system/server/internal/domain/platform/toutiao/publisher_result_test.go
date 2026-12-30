package toutiao

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

func allowTestFinalSubmit() platform.PublishOpts {
	return platform.PublishOpts{BeforeFinalSubmit: func(_, _ string) error { return nil }}
}

func TestPostIDFromURL(t *testing.T) {
	tests := map[string]string{
		"https://www.toutiao.com/item/123456789/":                     "123456789",
		"https://mp.toutiao.com/profile_v4/graphic/preview?pgc_id=42": "42",
		"https://mp.toutiao.com/profile_v4/graphic/articles":          "",
	}
	for raw, want := range tests {
		if got := postIDFromURL(raw); got != want {
			t.Errorf("postIDFromURL(%q)=%q, want %q", raw, got, want)
		}
	}
}
