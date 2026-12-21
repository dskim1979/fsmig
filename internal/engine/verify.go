package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Verifier compares a target tree against the source. It works on any pair
// of trees regardless of which tool produced the copy.
type Verifier struct {
	opt     *Options
	st      *Stats
	log     *Logger
	filter  *Filter
	bufPool sync.Pool
}

func NewVerifier(opt *Options, st *Stats, log *Logger, f *Filter) *Verifier {
	v := &Verifier{opt: opt, st: st, log: log, filter: f}
	log.conv = opt.nameConv
	v.bufPool.New = func() any { b := make([]byte, 2*opt.BufSize); return &b }
	return v
}

func (v *Verifier) Run(ctx context.Context) error {
	w := &Walker{
		Root: v.opt.Src, Parallel: v.opt.Parallel, Filter: v.filter, Stats: v.st, Part: v.opt.Part, QoS: v.opt.QoS,
		OnDir: v.checkDir, OnEntry: v.onEntry,
		OnError:    v.fail,
		TrackNames: !v.opt.NoExtra,
		Conv:       v.opt.nameConv,
	}
	if !v.opt.NoExtra {
		w.OnDirDone = v.checkExtras
	}
	if v.opt.nameConv != nil {
		w.OnBatch = v.checkNames
	}
	return w.Run(ctx)
}

// checkNames reports source names that copy skipped because they cannot be
// converted (-name-charset) as missing, with the reason.
func (v *Verifier) checkNames(ctx context.Context, d *Entry, batch []*Entry, ds *DirState) []*Entry {
	out := batch[:0]
	for _, e := range batch {
		if _, problem, _ := v.opt.nameConv.check(filepath.Base(e.Rel), ds.conv); problem != "" {
			v.st.Missing.Add(1)
			v.log.Diff(e.Rel, "missing", "name cannot be created on the target: "+problem)
			continue
		}
		out = append(out, e)
	}
	return out
}

func (v *Verifier) fail(rel string, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	v.st.Errors.Add(1)
	v.log.Error(rel, err)
}

func (v *Verifier) dst(rel string) string { return filepath.Join(v.opt.Dst, v.opt.dstRel(rel)) }

func (v *Verifier) checkDir(ctx context.Context, d *Entry) error {
	dst := v.dst(d.Rel)
	dfi, err := os.Lstat(dst)
	if errors.Is(err, fs.ErrNotExist) {
		v.st.Missing.Add(1)
		v.log.Diff(d.Rel, "missing", "directory not in target")
		return errSkipDir
	}
	if err != nil {
		return err
	}
	if !dfi.IsDir() {
		v.st.Mismatches.Add(1)
		v.log.Diff(d.Rel, "mismatch", "type: source dir, target "+kindOf(dfi).String())
		return errSkipDir
	}
	if !v.opt.Part.OwnsShared(d.Rel) {
		return nil // shared ancestor: node 0 checks it
	}
	var reasons []string
	if !timeEqual(dfi.ModTime(), d.MTime, v.opt.Window) && d.Rel != "" {
		reasons = append(reasons, "mtime")
	}
	reasons = append(reasons, metaDiff(d, dst, dfi, v.opt)...)
	v.result(d.Rel, reasons)
	return nil
}

// checkExtras reports target entries the source does not have; it reads
// the target directory in batches, so huge directories are fine.
func (v *Verifier) checkExtras(ctx context.Context, d *Entry, ds *DirState) {
	if !v.opt.Part.OwnsShared(d.Rel) {
		return
	}
	f, err := os.Open(v.dst(d.Rel))
	if err != nil {
		v.fail(d.Rel, err)
		return
	}
	defer f.Close()
	for {
		des, rerr := f.ReadDir(readBatch)
		for _, de := range des {
			if present, _ := ds.Has(de.Name()); present {
				continue
			}
			rel := filepath.Join(d.Rel, de.Name())
			if isTmpName(de.Name()) {
				// never part of a finished copy: left by an interrupted run
				// (or a copy is still running); sync -delete removes it
				v.st.Extra.Add(1)
				v.log.Diff(rel, "extra", "leftover nexus-nas temp file (interrupted run); sync -delete removes it")
				continue
			}
			if v.filter.Excluded(rel, de.IsDir()) {
				continue
			}
			if srcHas(d.Path, de.Name(), v.opt.nameConv) {
				continue // present in source (unreadable there, or not tracked)
			}
			v.st.Extra.Add(1)
			v.log.Diff(rel, "extra", "only in target")
		}
		if rerr != nil || len(des) == 0 {
			if rerr != nil && rerr != io.EOF {
				v.fail(d.Rel, rerr)
			}
			return
		}
	}
}

func (v *Verifier) onEntry(ctx context.Context, e *Entry) {
	dst := v.dst(e.Rel)
	dfi, err := os.Lstat(dst)
	if errors.Is(err, fs.ErrNotExist) && e.Kind == KindOther {
		// copy/sync skip fifos, sockets and device files with a warning;
		// report them the same way instead of as a difference
		v.st.Warnings.Add(1)
		v.log.Warn(e.Rel, errors.New("special file (fifo/socket/device) not copied by nexus-nas"))
		return
	}
	if errors.Is(err, fs.ErrNotExist) {
		v.st.Missing.Add(1)
		v.log.Diff(e.Rel, "missing", e.Kind.String()+" not in target")
		return
	}
	if err != nil {
		v.fail(e.Rel, err)
		return
	}
	if k := kindOf(dfi); k != e.Kind {
		v.st.Mismatches.Add(1)
		v.log.Diff(e.Rel, "mismatch", fmt.Sprintf("type: source %s, target %s", e.Kind, k))
		return
	}
	var reasons []string
	switch e.Kind {
	case KindFile:
		if dfi.Size() != e.Size {
			reasons = append(reasons, fmt.Sprintf("size(%d!=%d)", e.Size, dfi.Size()))
		}
		if !timeEqual(dfi.ModTime(), e.MTime, v.opt.Window) {
			reasons = append(reasons, "mtime")
		}
	case KindSymlink:
		if l, _ := os.Readlink(dst); l != v.opt.nameConv.Link(e.Link) {
			reasons = append(reasons, "link-target")
		}
	}
	reasons = append(reasons, metaDiff(e, dst, dfi, v.opt)...)
	if v.opt.Data && e.Kind == KindFile && dfi.Size() == e.Size {
		same, err := v.compareData(ctx, e, dst)
		if err != nil {
			v.fail(e.Rel, fmt.Errorf("data compare: %w", err))
			return
		}
		if !same {
			reasons = append(reasons, "data")
		}
	}
	v.result(e.Rel, reasons)
}

func (v *Verifier) result(rel string, reasons []string) {
	if len(reasons) == 0 {
		v.st.Verified.Add(1)
		return
	}
	v.st.Mismatches.Add(1)
	v.log.Diff(rel, "mismatch", strings.Join(reasons, ","))
}

func (v *Verifier) compareData(ctx context.Context, e *Entry, dst string) (bool, error) {
	a, err := openSrc(e.Path)
	if err != nil {
		return false, err
	}
	defer a.Close()
	b, err := openSrc(dst)
	if err != nil {
		return false, err
	}
	defer b.Close()
	if v.opt.Atime {
		defer restoreAtime(e)
	}
	bp := v.bufPool.Get().(*[]byte)
	defer v.bufPool.Put(bp)
	half := len(*bp) / 2
	ba, bb := (*bp)[:half], (*bp)[half:]
	for {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		na, ea := io.ReadFull(a, ba)
		nb, eb := io.ReadFull(b, bb)
		if err := v.opt.QoS.WaitBytes(ctx, na+nb); err != nil {
			return false, err
		}
		v.st.transferred.Add(int64(na))
		v.st.DataBytesCompared.Add(int64(na))
		if na != nb || !bytes.Equal(ba[:na], bb[:nb]) {
			return false, nil
		}
		endA := ea == io.EOF || ea == io.ErrUnexpectedEOF
		endB := eb == io.EOF || eb == io.ErrUnexpectedEOF
		if ea != nil && !endA {
			return false, ea
		}
		if eb != nil && !endB {
			return false, eb
		}
		if endA || endB {
			return endA == endB, nil
		}
	}
}
