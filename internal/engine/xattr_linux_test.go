//go:build linux

package engine

import (
	"testing"

	"golang.org/x/sys/unix"
)

func setXattrForTest(path, name, val string) error {
	return unix.Lsetxattr(path, name, []byte(val), 0)
}

// D1: on XFS, root also sees POSIX ACLs as trusted.SGI_ACL_*; those raw
// copies must never be copied over the remapped system.posix_acl_* value.
func TestXattrIgnoreAndOrder(t *testing.T) {
	for _, n := range []string{"trusted.SGI_ACL_FILE", "trusted.SGI_ACL_DEFAULT", "security.selinux"} {
		if !ignoredXattr(n) {
			t.Errorf("%s must be ignored", n)
		}
	}
	got := xattrOrder(map[string][]byte{"system.posix_acl_access": nil, "user.b": nil, "system.posix_acl_default": nil, "user.a": nil})
	want := []string{"user.a", "user.b", "system.posix_acl_access", "system.posix_acl_default"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order %v, want %v", got, want)
		}
	}
}
