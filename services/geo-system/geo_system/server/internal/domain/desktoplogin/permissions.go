package desktoplogin

const (
	RoleOrgAdmin = "org_admin"
	RoleOrgUser  = "org_user"
)

// CanRegisterDevice allows every authenticated enterprise member to register
// or replace the tenant's single active desktop device. Tenant status,
// identity and device proof are enforced by the handler/middleware layers.
func CanRegisterDevice(role string) bool {
	return role == RoleOrgAdmin || role == RoleOrgUser
}

// CanReloginAccount is the shared account-ownership rule for desktop login.
// Administrators may refresh any private account in their tenant; ordinary
// members may refresh only accounts they created. Public-pool accounts and
// cross-tenant targets are always rejected.
func CanReloginAccount(role string, actorTenantID, actorUserID, accountTenantID, createdBy int64, isPublicPool bool) bool {
	if actorTenantID <= 0 || actorUserID <= 0 || accountTenantID != actorTenantID || isPublicPool {
		return false
	}
	switch role {
	case RoleOrgAdmin:
		return true
	case RoleOrgUser:
		return createdBy > 0 && createdBy == actorUserID
	default:
		return false
	}
}

// CanOpenAccount allows every authenticated enterprise member to open a
// public-pool credential. Private-account ownership remains unchanged.
func CanOpenAccount(role string, actorTenantID, actorUserID, accountTenantID, createdBy int64, isPublicPool bool) bool {
	if actorTenantID <= 0 || actorUserID <= 0 || (role != RoleOrgAdmin && role != RoleOrgUser) {
		return false
	}
	if isPublicPool {
		return accountTenantID == 0
	}
	return CanReloginAccount(role, actorTenantID, actorUserID, accountTenantID, createdBy, false)
}

// CanManageAccount covers non-secret account operations such as checking and
// renaming. Every enterprise member can operate private accounts in the same
// tenant; public-pool and cross-tenant accounts remain outside the desktop API.
func CanManageAccount(role string, actorTenantID, actorUserID, accountTenantID int64, isPublicPool bool) bool {
	if actorTenantID <= 0 || actorUserID <= 0 || accountTenantID != actorTenantID || isPublicPool {
		return false
	}
	return role == RoleOrgAdmin || role == RoleOrgUser
}

func CanDeleteAccount(role string, actorTenantID, actorUserID, accountTenantID int64, isPublicPool bool) bool {
	return role == RoleOrgAdmin && CanManageAccount(role, actorTenantID, actorUserID, accountTenantID, isPublicPool)
}
