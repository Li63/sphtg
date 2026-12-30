package origin

import "testing"

func TestParse(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
		bad  bool
	}{
		{name: "https", in: "https://Portal.Example.com/", want: "https://portal.example.com"},
		{name: "plain http", in: "http://example.com", bad: true},
		{name: "credentials", in: "https://user:pass@example.com", bad: true},
		{name: "path", in: "https://example.com/portal", bad: true},
		{name: "query", in: "https://example.com?tenant=1", bad: true},
		{name: "relative", in: "example.com", bad: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			u, err := Parse(test.in)
			if test.bad {
				if err == nil {
					t.Fatalf("Parse(%q) unexpectedly succeeded: %s", test.in, u)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse(%q): %v", test.in, err)
			}
			if got := u.String(); got != test.want {
				t.Fatalf("Parse(%q)=%q want %q", test.in, got, test.want)
			}
		})
	}
}
