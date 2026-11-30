package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// D2: temp files from a killed run are reported by verify and removed by
// sync -delete, even right after the crash; this run's own temp files are not.
func TestStaleTempFiles(t *testing.T) {
	e := newEnv(t)
	e.write("d/a", "aaa", 0o644, t0)
	e.run("copy", nil)
	stale := filepath.Join(e.dst, "d", tmpPrefix+"0123456789ab-a")
	os.WriteFile(stale, []byte("partial"), 0o600)
	old := time.Now().Add(-10 * time.Second)
	os.Chtimes(stale, old, old)
	own := filepath.Join(e.dst, "d", filepath.Base(tmpName(filepath.Join(e.dst, "d", "b"))))
	os.WriteFile(own, []byte("in flight"), 0o600)
	os.Chtimes(own, old, old)

	vst, log := e.run("verify", nil)
	if vst.Extra.Load() != 2 {
		t.Fatalf("verify must report leftover temp files: extra=%d %+v", vst.Extra.Load(), log.diffs)
	}
	st, _ := e.run("sync", func(o *Options) { o.Delete = true })
	if st.Deleted.Load() != 1 {
		t.Fatalf("deleted %d, want 1 (the stale one)", st.Deleted.Load())
	}
	if _, err := os.Lstat(stale); err == nil {
		t.Fatal("stale temp file still there")
	}
	if _, err := os.Lstat(own); err != nil {
		t.Fatal("this run's own temp file must be left alone")
	}
	// a fresh temp file of another run (possibly still writing) is kept
	fresh := filepath.Join(e.dst, "d", tmpPrefix+"ffffffffffff-a")
	os.WriteFile(fresh, nil, 0o600)
	e.run("sync", func(o *Options) { o.Delete = true })
	if _, err := os.Lstat(fresh); err != nil {
		t.Fatal("recently written temp file of another run must be kept")
	}
}

// D3: -dry-run writes nothing in the target, not even the case probe.
func TestDryRunDoesNotTouchTarget(t *testing.T) {
	e := newEnv(t)
	e.write("a", "a", 0o644, t0)
	for _, existing := range []bool{false, true} {
		os.RemoveAll(e.dst)
		os.MkdirAll(e.dst, 0o755)
		if existing {
			os.WriteFile(filepath.Join(e.dst, "Other.txt"), nil, 0o644)
		}
		os.Chtimes(e.dst, t0, t0)
		for _, cmd := range []string{"copy", "sync"} {
			e.run(cmd, func(o *Options) { o.DryRun = true; o.Delete = cmd == "sync" })
		}
		fi, _ := os.Stat(e.dst)
		if !fi.ModTime().Equal(t0) {
			t.Fatalf("dry-run changed the target root (existing entries: %v)", existing)
		}
	}
	if ci, ok := caseFromExisting(e.dst); !ok || ci != caseInsensitivePaths {
		t.Fatalf("read-only case detection: %v %v", ci, ok)
	}
}

// sync -checksum fixes content differences that size+mtime cannot see.
func TestSyncChecksum(t *testing.T) {
	e := newEnv(t)
	e.write("f", "hello world", 0o644, t0)
	e.write("g", "unchanged", 0o644, t0)
	e.run("copy", nil)
	d := filepath.Join(e.dst, "f")
	os.WriteFile(d, []byte("HELLO world"), 0o644)
	os.Chtimes(d, t0, t0)
	e.run("sync", nil)
	if vst, _ := e.run("verify", func(o *Options) { o.Data = true }); vst.Mismatches.Load() != 1 {
		t.Fatal("plain sync is expected to miss the content change")
	}
	st, _ := e.run("sync", func(o *Options) { o.Checksum = true })
	if st.Copied.Load() != 1 {
		t.Fatalf("checksum sync copied %d, want 1", st.Copied.Load())
	}
	e.mustVerify(true)
}
