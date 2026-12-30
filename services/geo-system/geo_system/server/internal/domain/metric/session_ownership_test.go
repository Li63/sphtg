package metric

import "testing"

func TestLoginSessionOwnedByRequiresTenantAndCreator(t *testing.T) {
	sess := &LoginSession{TenantID: 41, CreatedBy: 73}
	tests := []struct {
		name     string
		sess     *LoginSession
		tenantID int64
		userID   int64
		want     bool
	}{
		{name: "creator in tenant", sess: sess, tenantID: 41, userID: 73, want: true},
		{name: "peer in same tenant", sess: sess, tenantID: 41, userID: 74},
		{name: "creator id in another tenant", sess: sess, tenantID: 42, userID: 73},
		{name: "missing tenant", sess: sess, userID: 73},
		{name: "missing user", sess: sess, tenantID: 41},
		{name: "nil session", tenantID: 41, userID: 73},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := loginSessionOwnedBy(tt.sess, tt.tenantID, tt.userID); got != tt.want {
				t.Fatalf("loginSessionOwnedBy() = %v, want %v", got, tt.want)
			}
		})
	}
}
