package llm

import "testing"

func TestResolveMaxTokensHonorsProviderCeiling(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		requested, provider, want int
	}{
		{"provider caps request", 6964, 4096, 4096},
		{"request used without provider cap", 6964, 0, 6964},
		{"provider default used", 0, 8192, 8192},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveMaxTokens(tc.requested, tc.provider); got != tc.want {
				t.Fatalf("resolveMaxTokens(%d, %d)=%d want %d", tc.requested, tc.provider, got, tc.want)
			}
		})
	}
}
