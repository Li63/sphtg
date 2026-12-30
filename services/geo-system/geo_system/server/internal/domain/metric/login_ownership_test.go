package metric

import "testing"

func TestActorCanReloginAccount(t *testing.T) {
	tests := []struct {
		name       string
		userID     int64
		tenantWide bool
		createdBy  int64
		want       bool
	}{
		{name: "admin may relogin tenant account", userID: 10, tenantWide: true, createdBy: 20, want: true},
		{name: "member may relogin own account", userID: 10, createdBy: 10, want: true},
		{name: "member may not relogin another account", userID: 10, createdBy: 20, want: false},
		{name: "missing actor is rejected", userID: 0, tenantWide: true, createdBy: 20, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := actorCanReloginAccount(tt.userID, tt.tenantWide, tt.createdBy); got != tt.want {
				t.Fatalf("actorCanReloginAccount()=%v want %v", got, tt.want)
			}
		})
	}
}
