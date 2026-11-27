//go:build linux

package engine

import "golang.org/x/sys/unix"

func setXattrForTest(path, name, val string) error {
	return unix.Lsetxattr(path, name, []byte(val), 0)
}
