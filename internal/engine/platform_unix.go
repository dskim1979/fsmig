//go:build unix

package engine

import (
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"runtime"
	"strconv"
	"sync"
	"syscall"
)

const (
	hardlinksSupported   = true
	sparseSupported      = true
	caseInsensitivePaths = false
)

func sysFromInfo(fi fs.FileInfo) Sys {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return Sys{Blocks: -1}
	}
	return Sys{
		HasOwner: true,
		UID:      st.Uid,
		GID:      st.Gid,
		Ino:      uint64(st.Ino),
		Dev:      uint64(st.Dev),
		Nlink:    uint64(st.Nlink),
		Blocks:   int64(st.Blocks),
		ATime:    statAtime(st),
	}
}

func openSrc(path string) (*os.File, error) { return os.Open(path) }

func createDst(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
}

func makeWritable(path string) {
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&fs.ModeSymlink == 0 {
		os.Chmod(path, fi.Mode().Perm()|0o200)
	}
}

// ensureDirWritable lets a non-root re-run write into directories that a
// previous run already made read-only; finishDirs restores the mode.
func ensureDirWritable(path string, fi fs.FileInfo) {
	if fi.Mode().Perm()&0o700 != 0o700 {
		os.Chmod(path, permBits(fi.Mode())|0o700)
	}
}

func restoreAtime(e *Entry) {
	if !e.Sys.ATime.IsZero() {
		os.Chtimes(e.Path, e.Sys.ATime, e.MTime)
	}
}

func copyStreams(src, dst string) error { return nil }

func applyMeta(e *Entry, dst string, opt *Options) []error {
	var errs []error
	if !opt.NoPerm && opt.Owner && e.Sys.HasOwner {
		if err := os.Lchown(dst, int(opt.IDMap.MapUID(e.Sys.UID)), int(opt.IDMap.MapGID(e.Sys.GID))); err != nil {
			errs = append(errs, fmt.Errorf("chown: %w", err))
		}
	}
	if !opt.NoPerm && e.Kind != KindSymlink {
		// after chown: chown clears setuid/setgid bits
		if err := os.Chmod(dst, permBits(e.Mode)); err != nil {
			errs = append(errs, fmt.Errorf("chmod: %w", err))
		}
	}
	if opt.ACL && e.Kind != KindSymlink {
		errs = append(errs, copyXattrs(e.Path, dst, opt.IDMap)...)
	}
	var err error
	if e.Kind == KindSymlink {
		err = lutimes(dst, e.atime(), e.MTime)
	} else {
		err = os.Chtimes(dst, e.atime(), e.MTime)
	}
	if err != nil {
		errs = append(errs, fmt.Errorf("set times: %w", err))
	}
	return errs
}

func metaDiff(e *Entry, dst string, dfi fs.FileInfo, opt *Options) []string {
	var d []string
	if !opt.NoPerm {
		if e.Kind != KindSymlink && permBits(dfi.Mode()) != permBits(e.Mode) {
			d = append(d, "mode")
		}
		if opt.Owner && e.Sys.HasOwner {
			ds := sysFromInfo(dfi)
			if ds.UID != opt.IDMap.MapUID(e.Sys.UID) {
				d = append(d, "uid")
			}
			if ds.GID != opt.IDMap.MapGID(e.Sys.GID) {
				d = append(d, "gid")
			}
		}
	}
	if opt.ACL && e.Kind != KindSymlink {
		a, err1 := secFingerprint(e.Path, opt.IDMap)
		b, err2 := secFingerprint(dst, nil)
		if err1 == nil && err2 == nil && a != b {
			d = append(d, "acl/xattr")
		}
	}
	return d
}

func IsPrivileged() bool { return os.Geteuid() == 0 }

// Preflight reports what this process can and cannot preserve.
func Preflight(opt *Options) []string {
	var notes []string
	if opt.Command == "copy" || opt.Command == "sync" {
		if !opt.NoPerm && !opt.Owner {
			notes = append(notes, "not running as root: file ownership (uid/gid) is not preserved")
		}
	}
	if opt.ACL && !xattrSupported {
		notes = append(notes, "-acl: extended attributes/ACLs are not supported on "+runtime.GOOS+" in this version")
	}
	if opt.ADS {
		notes = append(notes, "-ads: alternate data streams exist only on Windows; ignored")
	}
	return notes
}

var (
	uidMu    sync.Mutex
	uidCache = map[uint32]string{}
)

func uidName(uid uint32) string {
	uidMu.Lock()
	defer uidMu.Unlock()
	if n, ok := uidCache[uid]; ok {
		return n
	}
	n := strconv.Itoa(int(uid))
	if u, err := user.LookupId(n); err == nil {
		n = u.Username + " (" + n + ")"
	}
	uidCache[uid] = n
	return n
}

func lookupUnixName(kind, name string) (uint32, error) {
	var id string
	if kind == "user" {
		u, err := user.Lookup(name)
		if err != nil {
			return 0, err
		}
		id = u.Uid
	} else {
		g, err := user.LookupGroup(name)
		if err != nil {
			return 0, err
		}
		id = g.Gid
	}
	n, err := strconv.ParseUint(id, 10, 32)
	return uint32(n), err
}

func lookupAccountSID(name string) (string, error) {
	return "", fmt.Errorf("account name %q can only be resolved on Windows; use the SID", name)
}

func sidResolvable(sid string) bool { return true }
