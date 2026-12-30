package selfmedia

import (
	"regexp"
	"testing"
)

func TestDryRunInspectionScopedToTenantAndOwner(t *testing.T) {
	id, err := newDryRunInspectionID()
	if err != nil || !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id) {
		t.Fatalf("inspection id: %q, %v", id, err)
	}
	svc := &Service{}
	if err := svc.registerDryRunInspection(id, 7, 11, func(bool) {}); err != nil {
		t.Fatal(err)
	}
	defer svc.inspections[id].timer.Stop()
	for _, tc := range []struct {
		name     string
		tenantID int64
		userID   int64
		admin    bool
		allowed  bool
	}{
		{"owner", 7, 11, false, true},
		{"other member", 7, 12, false, false},
		{"tenant admin", 7, 12, true, true},
		{"other tenant admin", 8, 12, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := svc.CanViewDryRunInspection(tc.tenantID, tc.userID, tc.admin, id); got != tc.allowed {
				t.Fatalf("view allowed=%t, want %t", got, tc.allowed)
			}
		})
	}
}
