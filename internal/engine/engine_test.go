package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type env struct {
	t        *testing.T
	src, dst string
}

func newEnv(t *testing.T) *env {
	d := t.TempDir()
	e := &env{t: t, src: filepath.Join(d, "src"), dst: filepath.Join(d, "dst")}
	os.MkdirAll(e.src, 0o755)
	return e
}

func (e *env) write(rel, data string, mode os.FileMode, mtime time.Time) {
	p := filepath.Join(e.src, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(data), mode); err != nil {
		e.t.Fatal(err)
	}
	os.Chmod(p, mode)
	os.Chtimes(p, mtime, mtime)
}

func (e *env) run(cmd string, mod func(*Options)) (*Stats, *Logger) {
	e.t.Helper()
	opt := &Options{Command: cmd, Src: e.src, Dst: e.dst, Parallel: 4, Owner: cmd == "verify"}
	if mod != nil {
		mod(opt)
	}
	if err := opt.Validate(true); err != nil {
		e.t.Fatal(err)
	}
	f, _ := NewFilter(opt.Excludes)
	log, _ := NewLogger("", false)
	st := NewStats()
	var err error
	switch cmd {
	case "copy", "sync":
		err = NewCopier(opt, st, log, f).Run(context.Background())
	case "verify":
		err = NewVerifier(opt, st, log, f).Run(context.Background())
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return st, log
}

func (e *env) mustVerify(data bool) {
	e.t.Helper()
	st, log := e.run("verify", func(o *Options) { o.Data = data })
	if n := st.Mismatches.Load() + st.Missing.Load() + st.Extra.Load() + st.Errors.Load(); n != 0 {
		e.t.Fatalf("verify found %d problems: %+v %+v", n, log.diffs, log.errs)
	}
}

var t0 = time.Date(2020, 5, 1, 12, 0, 0, 123456789, time.UTC)

func buildTree(e *env) {
	e.write("a.txt", "hello", 0o644, t0)
	e.write("empty", "", 0o600, t0)
	e.write("dir1/b.bin", strings.Repeat("x", 3<<20+17), 0o640, t0)
	e.write("dir1/sub/deep/c.txt", "deep", 0o755, t0)
	e.write("skip/me.tmp", "junk", 0o644, t0)
	e.write("keep.tmp", "excluded by glob", 0o644, t0)
	if runtime.GOOS != "windows" {
		os.Symlink("a.txt", filepath.Join(e.src, "link"))
		os.Link(filepath.Join(e.src, "a.txt"), filepath.Join(e.src, "dir1", "hard"))
		// sparse: 8 MiB with a few bytes at the end
		f, _ := os.Create(filepath.Join(e.src, "sparse.img"))
		f.WriteAt([]byte("end"), 8<<20)
		f.Close()
		os.Chtimes(filepath.Join(e.src, "sparse.img"), t0, t0)
		// read-only directory with content
		e.write("ro/inner.txt", "ro", 0o444, t0)
		os.Chmod(filepath.Join(e.src, "ro"), 0o555)
		e.t.Cleanup(func() { os.Chmod(filepath.Join(e.src, "ro"), 0o755); os.Chmod(filepath.Join(e.dst, "ro"), 0o755) })
	}
	os.Chtimes(filepath.Join(e.src, "dir1"), t0, t0)
}

func TestCopyVerifySync(t *testing.T) {
	e := newEnv(t)
	buildTree(e)

	st, log := e.run("copy", func(o *Options) { o.Excludes = []string{"skip/", "*.tmp"} })
	if st.Errors.Load() != 0 {
		t.Fatalf("copy errors: %+v", log.errs)
	}
	if _, err := os.Stat(filepath.Join(e.dst, "skip")); err == nil {
		t.Fatal("excluded dir was copied")
	}
	if _, err := os.Stat(filepath.Join(e.dst, "keep.tmp")); err == nil {
		t.Fatal("excluded file was copied")
	}
	got, _ := os.ReadFile(filepath.Join(e.dst, "dir1", "b.bin"))
	if len(got) != 3<<20+17 {
		t.Fatalf("b.bin size %d", len(got))
	}
	fi, _ := os.Stat(filepath.Join(e.dst, "dir1", "sub", "deep", "c.txt"))
	if !fi.ModTime().Equal(t0) {
		t.Fatalf("mtime not preserved: %v", fi.ModTime())
	}
	if runtime.GOOS != "windows" {
		if fi.Mode().Perm() != 0o755 {
			t.Fatalf("mode %v", fi.Mode())
		}
		a, _ := os.Stat(filepath.Join(e.dst, "a.txt"))
		h, _ := os.Stat(filepath.Join(e.dst, "dir1", "hard"))
		if !os.SameFile(a, h) {
			t.Fatal("hard link not preserved")
		}
		if l, _ := os.Readlink(filepath.Join(e.dst, "link")); l != "a.txt" {
			t.Fatalf("symlink %q", l)
		}
		sp, _ := os.Stat(filepath.Join(e.dst, "sparse.img"))
		if b := sysFromInfo(sp).Blocks * 512; b > 1<<20 {
			t.Fatalf("sparse file not sparse: %d bytes allocated", b)
		}
		ro, _ := os.Stat(filepath.Join(e.dst, "ro"))
		if ro.Mode().Perm() != 0o555 {
			t.Fatalf("ro dir mode %v", ro.Mode())
		}
		d1, _ := os.Stat(filepath.Join(e.dst, "dir1"))
		if !d1.ModTime().Equal(t0) {
			t.Fatalf("dir mtime not preserved: %v", d1.ModTime())
		}
	}
	excl := func(o *Options) { o.Excludes = []string{"skip/", "*.tmp"} }
	vst, vlog := e.run("verify", func(o *Options) { excl(o); o.Data = true })
	if vst.Mismatches.Load()+vst.Missing.Load()+vst.Extra.Load() != 0 {
		t.Fatalf("verify after copy: %+v", vlog.diffs)
	}

	// Second copy run is a no-op (restartable / idempotent).
	st, _ = e.run("copy", excl)
	if st.Copied.Load() != 0 {
		t.Fatalf("re-copy copied %d entries", st.Copied.Load())
	}

	// Change source: modify, add, delete, chmod.
	t1 := t0.Add(time.Hour)
	e.write("a.txt", "hello world", 0o644, t1)
	e.write("dir1/new.txt", "new", 0o644, t1)
	os.Remove(filepath.Join(e.src, "empty"))
	os.Chmod(filepath.Join(e.src, "dir1", "b.bin"), 0o600)

	vst, _ = e.run("verify", excl)
	if vst.Mismatches.Load() == 0 || vst.Missing.Load() == 0 || vst.Extra.Load() == 0 {
		t.Fatalf("verify should detect changes: mism=%d missing=%d extra=%d",
			vst.Mismatches.Load(), vst.Missing.Load(), vst.Extra.Load())
	}

	// Dry-run changes nothing.
	st, _ = e.run("sync", func(o *Options) { excl(o); o.Delete = true; o.DryRun = true })
	if st.Copied.Load() == 0 || st.Deleted.Load() != 1 {
		t.Fatalf("dry-run counts: copied=%d deleted=%d", st.Copied.Load(), st.Deleted.Load())
	}
	if _, err := os.Stat(filepath.Join(e.dst, "empty")); err != nil {
		t.Fatal("dry-run deleted a file")
	}

	st, log = e.run("sync", func(o *Options) { excl(o); o.Delete = true })
	if st.Errors.Load() != 0 {
		t.Fatalf("sync errors: %+v", log.errs)
	}
	if st.Deleted.Load() != 1 {
		t.Fatalf("deleted %d", st.Deleted.Load())
	}
	if runtime.GOOS != "windows" && st.MetaUpdated.Load() == 0 {
		t.Fatal("chmod not picked up as metadata update")
	}
	vst, vlog = e.run("verify", func(o *Options) { excl(o); o.Data = true })
	if vst.Mismatches.Load()+vst.Missing.Load()+vst.Extra.Load() != 0 {
		t.Fatalf("verify after sync: %+v", vlog.diffs)
	}
}

func TestVerifyDataDetectsSilentChange(t *testing.T) {
	e := newEnv(t)
	e.write("f", "AAAA", 0o644, t0)
	e.run("copy", nil)
	// same size + same mtime, different content
	p := filepath.Join(e.dst, "f")
	os.WriteFile(p, []byte("AAAB"), 0o644)
	os.Chtimes(p, t0, t0)
	st, _ := e.run("verify", nil)
	if st.Mismatches.Load() != 0 {
		t.Fatal("metadata verify should not see a difference")
	}
	st, _ = e.run("verify", func(o *Options) { o.Data = true })
	if st.Mismatches.Load() != 1 {
		t.Fatal("-data verify must detect content difference")
	}
}

func TestResumeIgnoresStaleTemp(t *testing.T) {
	e := newEnv(t)
	e.write("big", strings.Repeat("z", 1<<20), 0o644, t0)
	os.MkdirAll(e.dst, 0o755)
	// simulate an interrupted run: partial temp file left behind
	os.WriteFile(filepath.Join(e.dst, tmpPrefix+"abc-big"), []byte("partial"), 0o600)
	os.Chtimes(filepath.Join(e.dst, tmpPrefix+"abc-big"), t0, t0) // left by an earlier run
	e.run("copy", nil)
	got, _ := os.ReadFile(filepath.Join(e.dst, "big"))
	if !bytes.Equal(got, bytes.Repeat([]byte("z"), 1<<20)) {
		t.Fatal("content mismatch")
	}
	e.run("sync", func(o *Options) { o.Delete = true })
	if _, err := os.Stat(filepath.Join(e.dst, tmpPrefix+"abc-big")); err == nil {
		t.Fatal("stale temp file not cleaned by sync -delete")
	}
	e.mustVerify(true)
}

func TestTypeChange(t *testing.T) {
	e := newEnv(t)
	e.write("x/inner", "1", 0o644, t0)
	e.run("copy", nil)
	os.RemoveAll(filepath.Join(e.src, "x"))
	e.write("x", "now a file", 0o644, t0)
	st, log := e.run("sync", nil)
	if st.Errors.Load() != 0 {
		t.Fatalf("%+v", log.errs)
	}
	e.mustVerify(true)
}

func TestXattrACL(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	e := newEnv(t)
	e.write("f", "data", 0o644, t0)
	if err := setXattrForTest(filepath.Join(e.src, "f"), "user.project", "migration"); err != nil {
		t.Skipf("filesystem without user xattrs: %v", err)
	}
	st, log := e.run("copy", func(o *Options) { o.ACL = true })
	if st.Errors.Load()+st.Warnings.Load() != 0 {
		t.Fatalf("%+v", log.errs)
	}
	a, _ := secFingerprint(filepath.Join(e.src, "f"), nil)
	b, _ := secFingerprint(filepath.Join(e.dst, "f"), nil)
	if a != b {
		t.Fatal("xattrs not copied")
	}
	setXattrForTest(filepath.Join(e.src, "f"), "user.project", "changed")
	vst, _ := e.run("verify", func(o *Options) { o.ACL = true })
	if vst.Mismatches.Load() != 1 {
		t.Fatal("verify -acl must detect xattr change")
	}
	e.run("sync", func(o *Options) { o.ACL = true; o.NoData = true })
	vst, _ = e.run("verify", func(o *Options) { o.ACL = true })
	if vst.Mismatches.Load() != 0 {
		t.Fatal("sync -nodata -acl did not fix xattrs")
	}
}

func TestFilter(t *testing.T) {
	f, _ := NewFilter([]string{"*.log", "build/", "a/b/*"})
	cases := []struct {
		rel string
		dir bool
		ex  bool
	}{
		{"x.log", false, true}, {filepath.Join("d", "y.log"), false, true},
		{"build", true, true}, {"build", false, false},
		{filepath.Join("a", "b", "c"), false, true}, {filepath.Join("a", "c"), false, false},
		{tmpPrefix + "zz", false, true},
	}
	for _, c := range cases {
		if got := f.Excluded(c.rel, c.dir); got != c.ex {
			t.Errorf("%s dir=%v: got %v", c.rel, c.dir, got)
		}
	}
}
