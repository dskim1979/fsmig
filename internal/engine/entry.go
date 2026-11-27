package engine

import (
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Kind is the normalized file type used across all platforms.
type Kind uint8

const (
	KindFile Kind = iota
	KindDir
	KindSymlink
	KindOther // fifo, socket, device, junction, ...
)

func (k Kind) String() string {
	switch k {
	case KindFile:
		return "file"
	case KindDir:
		return "dir"
	case KindSymlink:
		return "symlink"
	default:
		return "other"
	}
}

// Sys holds platform-specific metadata. Fields that do not apply to the
// current OS are left zero.
type Sys struct {
	HasOwner bool   // unix: UID/GID valid
	UID, GID uint32 // unix
	Ino, Dev uint64 // unix: for hard link detection
	Nlink    uint64 // unix
	Blocks   int64  // unix: 512-byte blocks allocated (sparse detection), -1 if unknown
	ATime    time.Time
	BTime    time.Time // windows: creation time
	WinAttrs uint32    // windows: FILE_ATTRIBUTE_*
}

// Entry describes one file system object found by the walker.
type Entry struct {
	Rel   string // path relative to the walk root, OS separators; "" for the root
	Path  string // full path on the source side
	Kind  Kind
	Size  int64
	Mode  fs.FileMode
	MTime time.Time
	Link  string // symlink target
	Sys   Sys
}

func (e *Entry) atime() time.Time {
	if e.Sys.ATime.IsZero() {
		return e.MTime
	}
	return e.Sys.ATime
}

func statEntry(path, rel string) (*Entry, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	return entryFromInfo(path, rel, fi)
}

func entryFromInfo(path, rel string, fi fs.FileInfo) (*Entry, error) {
	e := &Entry{Rel: rel, Path: path, Size: fi.Size(), Mode: fi.Mode(), MTime: fi.ModTime()}
	m := fi.Mode()
	switch {
	case m.IsRegular():
		e.Kind = KindFile
	case m.IsDir():
		e.Kind = KindDir
		e.Size = 0
	case m&fs.ModeSymlink != 0:
		e.Kind = KindSymlink
		e.Size = 0
		l, err := os.Readlink(path)
		if err != nil {
			return nil, err
		}
		e.Link = l
	default:
		e.Kind = KindOther
		e.Size = 0
	}
	e.Sys = sysFromInfo(fi)
	return e, nil
}

// permBits keeps permission and special bits (setuid/setgid/sticky).
func permBits(m fs.FileMode) fs.FileMode {
	return m & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
}

func kindOf(fi fs.FileInfo) Kind {
	m := fi.Mode()
	switch {
	case m.IsRegular():
		return KindFile
	case m.IsDir():
		return KindDir
	case m&fs.ModeSymlink != 0:
		return KindSymlink
	}
	return KindOther
}

func timeEqual(a, b time.Time, window time.Duration) bool {
	d := a.Sub(b)
	if d < 0 {
		d = -d
	}
	return d <= window
}

// relSlash returns the relative path with forward slashes (for filters and reports).
func relSlash(rel string) string { return filepath.ToSlash(rel) }
