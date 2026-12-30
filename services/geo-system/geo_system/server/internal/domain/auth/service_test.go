package auth

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/user"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func TestSessionMatches(t *testing.T) {
	current := &user.User{
		ID:             7,
		TenantID:       12,
		Role:           string(jwt.RoleOrgUser),
		Status:         1,
		SessionVersion: 4,
	}
	base := &jwt.GeoClaims{
		UserID:         7,
		TenantID:       12,
		Role:           string(jwt.RoleOrgUser),
		SessionVersion: 4,
	}
	if !sessionMatches(current, base) {
		t.Fatal("matching active session should be valid")
	}

	tests := []struct {
		name   string
		mutate func(*user.User, *jwt.GeoClaims)
	}{
		{name: "disabled", mutate: func(u *user.User, _ *jwt.GeoClaims) { u.Status = 0 }},
		{name: "tenant changed", mutate: func(_ *user.User, c *jwt.GeoClaims) { c.TenantID++ }},
		{name: "role changed", mutate: func(u *user.User, _ *jwt.GeoClaims) { u.Role = string(jwt.RoleOrgAdmin) }},
		{name: "version changed", mutate: func(u *user.User, _ *jwt.GeoClaims) { u.SessionVersion++ }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := *current
			c := *base
			tt.mutate(&u, &c)
			if sessionMatches(&u, &c) {
				t.Fatal("changed session should be invalid")
			}
		})
	}
}

func TestSessionMatchesLegacyVersionZero(t *testing.T) {
	current := &user.User{ID: 7, TenantID: 12, Role: string(jwt.RoleOrgUser), Status: 1}
	claims := &jwt.GeoClaims{UserID: 7, TenantID: 12, Role: string(jwt.RoleOrgUser)}
	if !sessionMatches(current, claims) {
		t.Fatal("legacy token should remain valid while database version is zero")
	}
	current.SessionVersion = 1
	if sessionMatches(current, claims) {
		t.Fatal("legacy token should be revoked after session version increments")
	}
}
