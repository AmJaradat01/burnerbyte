package rbac

// Platform-level permissions. They are not held by an organization or team
// role: they follow from being a system admin and from being the platform
// owner (the single account in platform_owner).
const (
	// PermPlatformStorageView reads storage providers, their status and
	// usage, and who the owner is. Every system admin holds it.
	PermPlatformStorageView = "platform.storage.view"
	// PermPlatformStorageManage adds, edits, tests, activates and removes
	// storage providers. Only the owner holds it.
	PermPlatformStorageManage = "platform.storage.manage"
	// PermPlatformStorageMigrate starts, pauses, resumes and cancels moves of
	// stored files between providers. Only the owner holds it.
	PermPlatformStorageMigrate = "platform.storage.migrate"
	// PermPlatformOwnerTransfer hands the owner role to another system
	// admin. Only the owner holds it.
	PermPlatformOwnerTransfer = "platform.owner.transfer"
)

// PlatformPermissions lists every platform-level permission.
var PlatformPermissions = []string{
	PermPlatformStorageView, PermPlatformStorageManage, PermPlatformStorageMigrate, PermPlatformOwnerTransfer,
}

// PlatformAllows reports whether an account with the given flags holds a
// platform-level permission. Unknown permissions are refused.
func PlatformAllows(isSystemAdmin, isOwner bool, perm string) bool {
	if !isSystemAdmin {
		return false
	}
	switch perm {
	case PermPlatformStorageView:
		return true
	case PermPlatformStorageManage, PermPlatformStorageMigrate, PermPlatformOwnerTransfer:
		return isOwner
	}
	return false
}
