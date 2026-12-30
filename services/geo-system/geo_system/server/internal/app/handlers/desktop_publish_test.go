package handlers

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

func TestPrepareDesktopDryRunRequiresCredentialOwnership(t *testing.T) {
	owner := middleware.DesktopActor{TenantID: 42, UserID: 7, Role: desktoplogin.RoleOrgUser}
	private := &platformaccount.Account{TenantID: 42, CreatedBy: 7, CookiesCipher: "encrypted"}
	if !canPrepareDesktopDryRun(owner, private) {
		t.Fatal("owner with a stored credential was denied")
	}
	peer := owner
	peer.UserID = 8
	if canPrepareDesktopDryRun(peer, private) {
		t.Fatal("another enterprise member inherited the owner's credential")
	}
	admin := peer
	admin.Role = desktoplogin.RoleOrgAdmin
	if !canPrepareDesktopDryRun(admin, private) {
		t.Fatal("tenant administrator was denied their tenant's account")
	}
	otherTenant := *private
	otherTenant.TenantID = 43
	if canPrepareDesktopDryRun(admin, &otherTenant) {
		t.Fatal("cross-tenant credential was accepted")
	}
	missing := *private
	missing.CookiesCipher = "  "
	if canPrepareDesktopDryRun(owner, &missing) {
		t.Fatal("account without a login credential was accepted")
	}
	public := &platformaccount.Account{TenantID: 0, IsPublicPool: 1, CookiesCipher: "encrypted"}
	if !canPrepareDesktopDryRun(owner, public) {
		t.Fatal("public-pool credential should follow the established account-open policy")
	}
}
