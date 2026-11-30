//go:build unix

package engine

import (
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

// Special files are skipped by copy with a warning; verify must not fail on them.
func TestVerifySpecialFileIsWarning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no fifos")
	}
	e := newEnv(t)
	e.write("a", "a", 0o644, t0)
	if err := syscall.Mkfifo(filepath.Join(e.src, "pipe"), 0o644); err != nil {
		t.Skip(err)
	}
	e.run("copy", nil)
	vst, log := e.run("verify", nil)
	if vst.Missing.Load() != 0 || vst.Warnings.Load() != 1 {
		t.Fatalf("missing=%d warnings=%d %+v", vst.Missing.Load(), vst.Warnings.Load(), log.diffs)
	}
}
