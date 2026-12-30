package platformaccount

import "testing"

func TestValidStatus(t *testing.T) {
	for _, status := range []string{StatusUnknown, StatusHealthy, StatusExpired, StatusBanned} {
		if !validStatus(status) {
			t.Fatalf("expected %q to be valid", status)
		}
	}
	for _, status := range []string{"", "disabled", "HEALTHY", " healthy "} {
		if validStatus(status) {
			t.Fatalf("expected %q to be invalid", status)
		}
	}
}
