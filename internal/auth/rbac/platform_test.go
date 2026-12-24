package rbac

import "testing"

func TestPlatformAllows(t *testing.T) {
	for _, perm := range PlatformPermissions {
		if PlatformAllows(false, true, perm) {
			t.Errorf("%s granted to a non-admin", perm)
		}
		if !PlatformAllows(true, true, perm) {
			t.Errorf("%s refused to the owner", perm)
		}
		want := perm == PermPlatformStorageView
		if got := PlatformAllows(true, false, perm); got != want {
			t.Errorf("%s for a system admin who is not the owner = %v, want %v", perm, got, want)
		}
	}
	if PlatformAllows(true, true, "platform.unknown") {
		t.Error("an unknown permission was granted")
	}
}
