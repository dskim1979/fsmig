//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package engine

import (
	"time"

	"golang.org/x/sys/unix"
)

func lutimes(path string, atime, mtime time.Time) error {
	ts := []unix.Timespec{unix.NsecToTimespec(atime.UnixNano()), unix.NsecToTimespec(mtime.UnixNano())}
	return unix.UtimesNanoAt(unix.AT_FDCWD, path, ts, unix.AT_SYMLINK_NOFOLLOW)
}
