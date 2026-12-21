package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Options controls every command. Not every field is used by every command.
type Options struct {
	Command  string
	Src, Dst string
	Parallel int
	Excludes []string

	ACL         bool // unix: xattrs incl. POSIX/NFSv4 ACLs; windows: security descriptors
	ADS         bool // windows: alternate data streams
	Owner       bool // unix: preserve uid/gid (auto-enabled when running as root)
	NoPerm      bool // do not apply/compare mode and ownership (cross-protocol targets)
	Delete      bool // sync: remove target entries that no longer exist in source
	NoData      bool // sync: metadata only, never copy file contents
	Checksum    bool // copy/sync: also compare contents when size and mtime match
	DryRun      bool
	Atime       bool // restore source atime after reading
	Window      time.Duration
	Data        bool // verify: full byte-by-byte comparison
	NoExtra     bool // verify: don't report entries that only exist in target
	BufSize     int
	TopN        int
	Index       string // scan: write a gzipped JSONL catalog
	LogFile     string
	ReportTitle string // free text shown at the top of the report
	Report      string // .json or .html
	Verbose     bool
	Progress    time.Duration

	BWLimit  int64      // bytes/s per process, 0 = unlimited
	IDMap    *IDMap     // uid/gid/SID translation
	Part     *Partition // distributed plan: this node's share
	PlanOut  string     // scan: write a plan for PlanNodes nodes
	PlanN    int
	PlanD    int
	QoS      *QoS
	targetCI bool // target file system is case-insensitive

	NameCharset string    // legacy charset of source names (cp949); target names become UTF-8
	nameConv    *NameConv // parsed NameCharset
}

// tmpPrefix marks in-flight files. They are renamed into place only after the
// data is fully written, so an interrupted run never leaves a partial file
// that looks complete.
// The prefix keeps the pre-1.4 name on purpose: leftovers of an interrupted older
// run must still be recognised, and older and newer builds may share a target.
const tmpPrefix = ".fsmig-tmp-"

func (o *Options) Validate(needDst bool) error {
	if o.Src == "" {
		return errors.New("source path is required")
	}
	if needDst && o.Dst == "" {
		return errors.New("target path is required")
	}
	if o.Parallel < 1 {
		o.Parallel = 1
	}
	if o.BufSize <= 0 {
		o.BufSize = 1 << 20
	}
	if o.TopN <= 0 {
		o.TopN = 20
	}
	if o.NameCharset != "" {
		c, err := NewNameConv(o.NameCharset)
		if err != nil {
			return err
		}
		o.nameConv = c
	}
	src, err := filepath.Abs(o.Src)
	if err != nil {
		return err
	}
	fi, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("source: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("source %s is not a directory", o.Src)
	}
	o.Src = src
	if needDst {
		dst, err := filepath.Abs(o.Dst)
		if err != nil {
			return err
		}
		o.Dst = dst
		if pathWithin(dst, src) || pathWithin(src, dst) {
			return fmt.Errorf("source and target must not overlap (%s, %s)", src, dst)
		}
	}
	return nil
}

func pathWithin(child, parent string) bool {
	c, p := filepath.Clean(child), filepath.Clean(parent)
	if caseInsensitivePaths {
		c, p = strings.ToLower(c), strings.ToLower(p)
	}
	if c == p {
		return true
	}
	if !strings.HasSuffix(p, string(filepath.Separator)) {
		p += string(filepath.Separator)
	}
	return strings.HasPrefix(c, p)
}
