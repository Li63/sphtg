package selfmedia

import (
	"errors"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

func TestAccountStatusFromHealthReport(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "healthy", in: "healthy", want: platformaccount.StatusHealthy},
		{name: "expired", in: "expired", want: platformaccount.StatusExpired},
		{name: "login required", in: "login_required", want: platformaccount.StatusExpired},
		{name: "banned", in: "banned", want: platformaccount.StatusBanned},
		{name: "account banned", in: "account_banned", want: platformaccount.StatusBanned},
		{name: "normalizes whitespace and case", in: " Account_Banned ", want: platformaccount.StatusBanned},
		{name: "unknown value", in: "rate_limit", want: platformaccount.StatusUnknown},
		{name: "empty", in: "", want: platformaccount.StatusUnknown},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := accountStatusFromHealthReport(tt.in); got != tt.want {
				t.Fatalf("accountStatusFromHealthReport(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestTransportAmbiguousPlatformErrorPreservesSentinel(t *testing.T) {
	err := &transportAmbiguousPlatformError{err: platform.ErrPlatformDown}
	if !isTransportAmbiguousPlatformError(err) {
		t.Fatal("expected transport ambiguity marker")
	}
	if !errors.Is(err, platform.ErrPlatformDown) {
		t.Fatal("expected wrapped platform sentinel to remain visible")
	}
	if isTransportAmbiguousPlatformError(platform.ErrPlatformDown) {
		t.Fatal("plain platform-down error must not retain the account guard")
	}
}
