//go:build solaris || illumos || aix

package engine

import "time"

// Symlink timestamps are not settable portably here; the link itself is still copied.
func lutimes(path string, atime, mtime time.Time) error { return nil }
