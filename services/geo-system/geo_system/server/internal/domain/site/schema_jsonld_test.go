package site

import (
	"strings"
	"testing"
)

func TestValidateSchemaJSONLD(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{"empty ok", "", false},
		{"whitespace ok", "   \n ", false},
		{"object with context", `{"@context":"https://schema.org","@type":"Organization","name":"X"}`, false},
		{"graph form", `{"@context":"https://schema.org","@graph":[{"@type":"Organization"}]}`, false},
		{"array of objects with context", `[{"@context":"https://schema.org","@type":"WebPage"}]`, false},
		{"object missing context", `{"@type":"Organization","name":"X"}`, true},
		{"not json", `{not json`, true},
		{"array missing context", `[{"@type":"Organization"}]`, true},
		{"scalar", `"hello"`, true},
		{"empty array", `[]`, true},
		{"too large", `{"@context":"https://schema.org","x":"` + strings.Repeat("a", MaxSchemaJSONLDBytes) + `"}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateSchemaJSONLD([]byte(tc.raw))
			if tc.wantErr && err == nil {
				t.Errorf("expected error for %q, got nil", tc.raw)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("expected no error for %q, got %v", tc.raw, err)
			}
		})
	}
}
