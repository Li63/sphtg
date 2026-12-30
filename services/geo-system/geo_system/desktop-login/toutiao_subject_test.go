package main

import "testing"

func TestToutiaoSubjectMissing(t *testing.T) {
	tests := []struct {
		name     string
		platform string
		missing  []string
		want     bool
	}{
		{"toutiao identity", "toutiao", []string{"platform_subject"}, true},
		{"toutiao credentials", "toutiao", []string{"auth"}, false},
		{"other platform", "zhihu", []string{"platform_subject"}, false},
		{"additional missing", "toutiao", []string{"platform_subject", "auth"}, false},
		{"complete", "toutiao", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := toutiaoSubjectMissing(tt.platform, tt.missing); got != tt.want {
				t.Fatalf("toutiaoSubjectMissing(%q, %v) = %v, want %v", tt.platform, tt.missing, got, tt.want)
			}
		})
	}
}
