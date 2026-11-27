package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Copier implements both "copy" (baseline) and "sync" (incremental).
// Both are restartable: a file whose target already has the same type, size
// and mtime is not re-copied, only its metadata is reconciled.
type Copier struct {
	opt    *Options
	st     *Stats
	log    *Logger
	filter *Filter

	dirMu sync.Mutex
	dirs  []*Entry

	links   linkTable
	bufPool sync.Pool
}

func NewCopier(opt *Options, st *Stats, log *Logger, f *Filter) *Copier {
	c := &Copier{opt: opt, st: st, log: log, filter: f}
	c.links.m = map[[2]uint64]*linkRec{}
	c.bufPool.New = func() any { b := make([]byte, opt.BufSize); return &b }
	return c
}

func (c *Copier) dst(rel string) string { return filepath.Join(c.opt.Dst, rel) }

func (c *Copier) Run(ctx context.Context) error {
	if !c.opt.DryRun {
		if err := os.MkdirAll(c.opt.Dst, 0o700); err != nil {
			return fmt.Errorf("create target: %w", err)
		}
	}
	if _, err := os.Stat(c.opt.Dst); err == nil {
		c.opt.targetCI = c.opt.targetCI || probeCaseInsensitive(c.opt.Dst)
	}
	w := &Walker{
		Root: c.opt.Src, Parallel: c.opt.Parallel, Filter: c.filter, Stats: c.st, Part: c.opt.Part,
		OnDir:   c.onDir,
		OnEntry: c.onEntry,
		OnError: c.fail,
	}
	err := w.Run(ctx)
	if err != nil {
		return err
	}
	c.finishDirs(ctx)
	return ctx.Err()
}

func (c *Copier) fail(rel string, err error) {
	if errors.Is(err, context.Canceled) {
		return // interrupted by the user: the file is simply not done yet
	}
	c.st.Errors.Add(1)
	c.log.Error(rel, err)
}

func (c *Copier) warn(rel string, err error) {
	c.st.Warnings.Add(1)
	c.log.Warn(rel, err)
}

func (c *Copier) onDir(ctx context.Context, d *Entry, children []*Entry) ([]*Entry, error) {
	children = c.dropCaseCollisions(children)
	return children, c.prepareDir(d, children)
}

// dropCaseCollisions skips names that would overwrite each other on a
// case-insensitive target (e.g. "Report.txt" and "report.txt" going to SMB).
func (c *Copier) dropCaseCollisions(children []*Entry) []*Entry {
	if !c.opt.targetCI {
		return children
	}
	col := caseCollisions(children)
	if len(col) == 0 {
		return children
	}
	out := children[:0:0]
	for _, ch := range children {
		if other, ok := col[ch]; ok {
			c.st.CaseCollisions.Add(1)
			c.fail(ch.Rel, fmt.Errorf("skipped: name differs only by case from %q and the target is case-insensitive", other))
			continue
		}
		out = append(out, ch)
	}
	return out
}

func (c *Copier) prepareDir(d *Entry, children []*Entry) error {
	dst := c.dst(d.Rel)
	fi, err := os.Lstat(dst)
	if err == nil && !fi.IsDir() {
		c.log.Action("replace-with-dir", d.Rel)
		if !c.opt.DryRun {
			if err := removeAll(dst); err != nil {
				return err
			}
		}
		err = fs.ErrNotExist
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if !c.opt.DryRun {
			if err := os.Mkdir(dst, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
		}
		if c.opt.Part.OwnsShared(d.Rel) {
			c.st.DirsCreated.Add(1)
		}
		c.log.Action("mkdir", d.Rel)
	case err != nil:
		return err
	default:
		if !c.opt.DryRun {
			ensureDirWritable(dst, fi)
		}
		if c.opt.Delete && c.opt.Part.OwnsShared(d.Rel) {
			c.deleteExtras(d, dst, children)
		}
	}
	if c.opt.Part.OwnsShared(d.Rel) {
		c.dirMu.Lock()
		c.dirs = append(c.dirs, d)
		c.dirMu.Unlock()
	}
	return nil
}

func (c *Copier) deleteExtras(d *Entry, dst string, children []*Entry) {
	des, err := os.ReadDir(dst)
	if err != nil {
		if !c.opt.DryRun {
			c.fail(d.Rel, err)
		}
		return
	}
	src := make(map[string]struct{}, len(children))
	for _, ch := range children {
		src[filepath.Base(ch.Rel)] = struct{}{}
	}
	for _, de := range des {
		name := de.Name()
		if _, ok := src[name]; ok {
			continue
		}
		rel := filepath.Join(d.Rel, name)
		if !isTmpName(name) && c.filter.Excluded(rel, de.IsDir()) {
			continue // excluded in source: leave target alone
		}
		// The source may hold the name but it failed to stat; be conservative.
		if _, err := os.Lstat(filepath.Join(d.Path, name)); err == nil {
			continue
		}
		c.log.Action("delete", rel)
		if !c.opt.DryRun {
			if err := removeAll(filepath.Join(dst, name)); err != nil {
				c.fail(rel, fmt.Errorf("delete: %w", err))
				continue
			}
		}
		c.st.Deleted.Add(1)
	}
}

func (c *Copier) onEntry(ctx context.Context, e *Entry) {
	switch e.Kind {
	case KindFile:
		c.copyFile(ctx, e)
	case KindSymlink:
		c.copySymlink(e)
	default:
		c.warn(e.Rel, errors.New("special file skipped (fifo/socket/device/junction)"))
		c.st.Skipped.Add(1)
	}
}

func (c *Copier) copyFile(ctx context.Context, e *Entry) {
	dst := c.dst(e.Rel)

	// Hard links: the first path of an inode is copied, others are linked to it.
	var rec *linkRec
	if hardlinksSupported && e.Sys.Nlink > 1 {
		var first bool
		rec, first = c.links.claim(e)
		if !first {
			<-rec.done
			if rec.err == nil && rec.dst != "" {
				c.linkTo(e, rec.dst, dst)
				return
			}
			rec = nil // first copy failed: copy independently
		}
	}
	err := c.copyFileData(ctx, e, dst)
	if rec != nil {
		rec.dst, rec.err = dst, err
		close(rec.done)
	}
	if err != nil {
		c.fail(e.Rel, err)
	}
}

func (c *Copier) copyFileData(ctx context.Context, e *Entry, dst string) error {
	dfi, err := os.Lstat(dst)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if exists && dfi.Mode().IsRegular() &&
		(c.opt.NoData || (dfi.Size() == e.Size && timeEqual(dfi.ModTime(), e.MTime, c.opt.Window))) {
		return c.reconcileMeta(e, dst, dfi)
	}
	if c.opt.NoData {
		c.warn(e.Rel, errors.New("not present in target, skipped (-nodata)"))
		c.st.Skipped.Add(1)
		return nil
	}
	op := "copy"
	if exists {
		op = "update"
	}
	c.log.Action(op, e.Rel)
	if c.opt.DryRun {
		c.st.Copied.Add(1)
		c.st.CopiedBytes.Add(e.Size)
		return nil
	}
	if exists && !dfi.Mode().IsRegular() {
		if err := removeAll(dst); err != nil {
			return err
		}
	}
	if err := c.writeFile(ctx, e, dst); err != nil {
		return err
	}
	c.st.Copied.Add(1)
	c.st.CopiedBytes.Add(e.Size)
	c.applyMeta(e, dst)
	return nil
}

func (c *Copier) reconcileMeta(e *Entry, dst string, dfi fs.FileInfo) error {
	if diffs := metaDiff(e, dst, dfi, c.opt); len(diffs) > 0 {
		c.log.Action("meta("+strings.Join(diffs, ",")+")", e.Rel)
		if !c.opt.DryRun {
			c.applyMeta(e, dst)
		}
		c.st.MetaUpdated.Add(1)
		return nil
	}
	c.st.Skipped.Add(1)
	return nil
}

func (c *Copier) applyMeta(e *Entry, dst string) {
	for _, err := range applyMeta(e, dst, c.opt) {
		c.warn(e.Rel, err)
	}
}

func (c *Copier) writeFile(ctx context.Context, e *Entry, dst string) (err error) {
	in, err := openSrc(e.Path)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := tmpName(dst)
	out, err := createDst(tmp)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			out.Close()
			os.Remove(tmp)
		}
	}()

	bp := c.bufPool.Get().(*[]byte)
	defer c.bufPool.Put(bp)
	buf := *bp
	sparse := sparseCandidate(e)
	var written int64
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, rerr := io.ReadFull(in, buf)
		if err = c.opt.Limiter.Wait(ctx, n); err != nil {
			return err
		}
		if n > 0 {
			chunk := buf[:n]
			if sparse && allZero(chunk) {
				if _, err = out.Seek(int64(n), io.SeekCurrent); err != nil {
					return err
				}
			} else if _, err = out.Write(chunk); err != nil {
				return err
			}
			written += int64(n)
			c.st.transferred.Add(int64(n))
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if sparse {
		if err = out.Truncate(written); err != nil {
			return err
		}
	}
	if err = out.Close(); err != nil {
		return err
	}
	if c.opt.ADS {
		if err = copyStreams(e.Path, tmp); err != nil {
			return fmt.Errorf("alternate data streams: %w", err)
		}
	}
	if err = replaceFile(tmp, dst); err != nil {
		return err
	}
	if c.opt.Atime {
		restoreAtime(e)
	}
	return nil
}

func (c *Copier) copySymlink(e *Entry) {
	dst := c.dst(e.Rel)
	dfi, err := os.Lstat(dst)
	if err == nil && dfi.Mode()&fs.ModeSymlink != 0 {
		if cur, _ := os.Readlink(dst); cur == e.Link {
			if err := c.reconcileMeta(e, dst, dfi); err != nil {
				c.fail(e.Rel, err)
			}
			return
		}
	}
	c.log.Action("symlink", e.Rel)
	if c.opt.DryRun {
		c.st.Copied.Add(1)
		return
	}
	if err == nil {
		if err := removeAll(dst); err != nil {
			c.fail(e.Rel, err)
			return
		}
	}
	if err := os.Symlink(e.Link, dst); err != nil {
		c.fail(e.Rel, err)
		return
	}
	c.st.Copied.Add(1)
	c.applyMeta(e, dst)
}

func (c *Copier) linkTo(e *Entry, firstDst, dst string) {
	ffi, err1 := os.Lstat(firstDst)
	if dfi, err := os.Lstat(dst); err == nil {
		if err1 == nil && os.SameFile(ffi, dfi) {
			c.st.Skipped.Add(1)
			return
		}
		if !c.opt.DryRun {
			if err := removeAll(dst); err != nil {
				c.fail(e.Rel, err)
				return
			}
		}
	}
	c.log.Action("hardlink", e.Rel)
	if !c.opt.DryRun {
		if err := os.Link(firstDst, dst); err != nil {
			c.fail(e.Rel, err)
			return
		}
	}
	c.st.Linked.Add(1)
}

// finishDirs applies directory metadata deepest level first, after all
// children are written (so mtimes stick and read-only dirs don't block the
// copy). Each level is processed in parallel with a barrier between levels.
func (c *Copier) finishDirs(ctx context.Context) {
	if c.opt.DryRun {
		return
	}
	levels := map[int][]*Entry{}
	maxD := 0
	for _, d := range c.dirs {
		n := depth(d.Rel)
		levels[n] = append(levels[n], d)
		if n > maxD {
			maxD = n
		}
	}
	for lvl := maxD; lvl >= 0 && ctx.Err() == nil; lvl-- {
		ch := make(chan *Entry)
		var wg sync.WaitGroup
		for i := 0; i < c.opt.Parallel; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for d := range ch {
					dst := c.dst(d.Rel)
					if dfi, err := os.Lstat(dst); err == nil &&
						timeEqual(dfi.ModTime(), d.MTime, c.opt.Window) && len(metaDiff(d, dst, dfi, c.opt)) == 0 {
						continue
					}
					c.applyMeta(d, dst)
				}
			}()
		}
		for _, d := range levels[lvl] {
			ch <- d
		}
		close(ch)
		wg.Wait()
	}
}

func depth(rel string) int {
	if rel == "" {
		return 0
	}
	return strings.Count(rel, string(filepath.Separator)) + 1
}

// ---- helpers ----

type linkRec struct {
	done chan struct{}
	dst  string
	err  error
}

type linkTable struct {
	mu sync.Mutex
	m  map[[2]uint64]*linkRec
}

func (t *linkTable) claim(e *Entry) (*linkRec, bool) {
	k := [2]uint64{e.Sys.Dev, e.Sys.Ino}
	t.mu.Lock()
	defer t.mu.Unlock()
	if r, ok := t.m[k]; ok {
		return r, false
	}
	r := &linkRec{done: make(chan struct{})}
	t.m[k] = r
	return r, true
}

func tmpName(dst string) string {
	var b [6]byte
	rand.Read(b[:])
	base := filepath.Base(dst)
	if len(base) > 120 {
		base = base[:120]
	}
	return filepath.Join(filepath.Dir(dst), tmpPrefix+hex.EncodeToString(b[:])+"-"+base)
}

func isTmpName(name string) bool { return strings.HasPrefix(name, tmpPrefix) }

func sparseCandidate(e *Entry) bool {
	return sparseSupported && e.Sys.Blocks >= 0 && e.Size > 0 && e.Sys.Blocks*512 < e.Size
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func replaceFile(tmp, dst string) error {
	err := os.Rename(tmp, dst)
	if err == nil {
		return nil
	}
	// Windows: existing read-only target blocks the rename.
	makeWritable(dst)
	if rerr := os.Remove(dst); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func removeAll(p string) error {
	err := os.RemoveAll(p)
	if err == nil {
		return nil
	}
	// Read-only files/dirs: make writable and retry once.
	filepath.WalkDir(p, func(path string, d fs.DirEntry, _ error) error {
		makeWritable(path)
		return nil
	})
	return os.RemoveAll(p)
}
