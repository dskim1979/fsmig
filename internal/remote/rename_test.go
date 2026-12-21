package remote

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"fsmig/internal/engine"
)

func TestVersionOf(t *testing.T) {
	for in, want := range map[string]string{
		"nexus-nas 1.4.0 linux/amd64\n": "1.4.0 linux/amd64", "fsmig 1.4.0 linux/amd64\r\n": "1.4.0 linux/amd64",
		"other 1.4.0 linux/amd64": "other 1.4.0 linux/amd64", "": "",
	} {
		if got := versionOf(in); got != want {
			t.Errorf("versionOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFindBinaryLegacyName(t *testing.T) {
	dir := t.TempDir()
	r := &runner{cfg: &Config{BinDir: dir}}
	here := Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
	aix := Platform{OS: "aix", Arch: "ppc64"}
	check := func(p Platform, want string) {
		t.Helper()
		if got, err := r.findBinary(p); err != nil || filepath.Base(got) != want {
			t.Errorf("%v: got %q %v, want %q", p, got, err, want)
		}
	}
	touch := func(name string) { os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o755) }
	touch("fsmig")
	touch("fsmig-" + engine.Version + "-aix-ppc64")
	check(here, "fsmig")
	check(aix, "fsmig-"+engine.Version+"-aix-ppc64")
	touch("nexus-nas")
	touch("nexus-nas-" + engine.Version + "-aix-ppc64")
	check(here, "nexus-nas")
	check(aix, "nexus-nas-"+engine.Version+"-aix-ppc64")
}
