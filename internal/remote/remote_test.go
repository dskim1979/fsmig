package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"fsmig/internal/engine"
)

func TestQuoteUnix(t *testing.T) {
	for in, want := range map[string]string{
		"/mnt/src":    "/mnt/src",
		"*.tmp":       "'*.tmp'",
		"a b":         "'a b'",
		"it's":        `'it'\''s'`,
		"":            "''",
		"-acl":        "-acl",
		"$(rm -rf /)": "'$(rm -rf /)'",
		"x;reboot":    "'x;reboot'",
	} {
		if got := quoteUnix(in); got != want {
			t.Errorf("quoteUnix(%q) = %s, want %s", in, got, want)
		}
	}
	// round-trip through a real shell
	if runtime.GOOS != "windows" {
		args := []string{"a b", "it's", "*.tmp", "$(echo no)", `back\slash`, "tab\tx", ""}
		out, err := exec.Command("sh", "-c", "printf '%s\\n' "+Platform{OS: "linux"}.Join(args)).Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n"); strings.Join(got, "|") != strings.Join(args, "|") {
			t.Fatalf("shell round trip: %q", got)
		}
	}
}

func TestQuoteWindows(t *testing.T) {
	for in, want := range map[string]string{
		`C:\data`:            `C:\data`,
		`\\srv\share\dept x`: `"\\srv\share\dept x"`,
		`\\srv\d$`:           `\\srv\d$`,
		`C:\trailing dir\`:   `"C:\trailing dir\\"`,
		`say "hi"`:           `"say \"hi\""`,
		`a\"b c`:             `"a\\\"b c"`,
		"":                   `""`,
		"-idmap=x":           `"-idmap=x"`,
		"*.tmp":              "*.tmp",
		`R&D`:                `"R&D"`,
	} {
		if got := quoteWindows(in); got != want {
			t.Errorf("quoteWindows(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestParseUname(t *testing.T) {
	for in, want := range map[string]Platform{
		"Linux x86_64 x86_64":      {"linux", "amd64"},
		"Linux aarch64 unknown":    {"linux", "arm64"},
		"Linux ppc64le ppc64le":    {"linux", "ppc64le"},
		"Linux s390x s390x":        {"linux", "s390x"},
		"Darwin arm64 arm":         {"darwin", "arm64"},
		"AIX 00F84C0A4C00 powerpc": {"aix", "ppc64"},
		"SunOS i86pc i386":         {"solaris", "amd64"},
		"FreeBSD amd64 amd64":      {"freebsd", "amd64"},
	} {
		got, ok := parseUname(in)
		if !ok || got != want {
			t.Errorf("parseUname(%q) = %v %v, want %v", in, got, ok, want)
		}
	}
	if _, ok := parseUname("HP-UX ia64 ia64"); ok {
		t.Error("HP-UX should be unsupported")
	}
}

func TestParseHosts(t *testing.T) {
	f := filepath.Join(t.TempDir(), "hosts")
	os.WriteFile(f, []byte(`
# node 0
mig@nfs-a   src=/mnt/old dst=/mnt/new
mig@nfs-b                       # node 1
admin@winfs src=\\old\share dst=\\new\share os=windows arch=amd64
root@aix01  bin=/usr/local/bin/nexus-nas
`), 0o644)
	h, err := ParseHosts(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 4 || h[0].Src != "/mnt/old" || h[1].Target != "mig@nfs-b" || h[2].Dst != `\\new\share` ||
		h[2].OS != "windows" || h[3].Bin != "/usr/local/bin/nexus-nas" {
		t.Fatalf("%+v", h)
	}
	list, err := ParseHosts("a@x, b@y ,c")
	if err != nil || len(list) != 3 || list[1].Target != "b@y" {
		t.Fatalf("%+v %v", list, err)
	}
	os.WriteFile(f, []byte("host foo=bar\n"), 0o644)
	if _, err := ParseHosts(f); err == nil {
		t.Fatal("unknown key must be rejected")
	}
}

func TestInitArgs(t *testing.T) {
	idm := filepath.Join(t.TempDir(), "map")
	os.WriteFile(idm, []byte("uid 1 2\n"), 0o644)
	r := &runner{cfg: &Config{Command: "copy", Hosts: []Host{{Target: "h"}},
		Args: []string{"-acl", "-exclude", "*.tmp", "-idmap", idm, "-bwlimit=100M"}}}
	if err := r.init(); err != nil {
		t.Fatal(err)
	}
	if r.idmapFile != idm || strings.Join(r.args, " ") != "-acl -exclude *.tmp -bwlimit=100M" {
		t.Fatalf("args %q idmap %q", r.args, r.idmapFile)
	}
	for _, bad := range [][]string{{"-plan", "x"}, {"--node=1"}, {"-report", "r.json"}} {
		r := &runner{cfg: &Config{Command: "copy", Hosts: []Host{{Target: "h"}}, Args: bad}}
		if err := r.init(); err == nil {
			t.Errorf("%v must be rejected", bad)
		}
	}
	r = &runner{cfg: &Config{Command: "copy", Hosts: []Host{{Target: "a"}, {Target: "b"}}}}
	if err := r.init(); err == nil {
		t.Error("two hosts without a plan must be rejected")
	}
	r = &runner{cfg: &Config{Command: "scan", Hosts: []Host{{Target: "a"}}}}
	if err := r.init(); err == nil {
		t.Error("scan is not a remote command")
	}
}

func TestExitCode(t *testing.T) {
	n := func(code int) *node { return &node{exit: code} }
	cases := []struct {
		nodes []*node
		want  int
	}{
		{[]*node{n(0), n(0)}, 0},
		{[]*node{n(0), n(1)}, 1},
		{[]*node{n(2), n(0)}, 2},
		{[]*node{n(2), n(1)}, 1},
		{[]*node{n(0), n(255)}, ExitNodeFailure},
		{[]*node{n(1), n(130)}, ExitNodeFailure},
	}
	for i, c := range cases {
		if got := exitCode(c.nodes, nil); got != c.want {
			t.Errorf("case %d: got %d want %d", i, got, c.want)
		}
	}
	if !retryable(255, nil) || !retryable(1, nil) || retryable(2, nil) || retryable(0, nil) || retryable(3, nil) {
		t.Error("retryable classification wrong")
	}
}

// TestOrchestrationFakeSSH runs the whole remote flow with fake ssh/scp
// that execute locally, so it works in CI without an SSH server.
func TestOrchestrationFakeSSH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	tmp := t.TempDir()
	// build nexus-nas for this platform
	bin := filepath.Join(tmp, "bin", "nexus-nas")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Skipf("cannot build nexus-nas: %v %s", err, out)
	}
	// The test binary's engine.Version must match the built one; it does (same source).
	home := filepath.Join(tmp, "home")
	os.MkdirAll(home, 0o755)
	fakeSSH := filepath.Join(tmp, "fake-ssh")
	os.WriteFile(fakeSSH, []byte(`#!/bin/sh
# skip ssh options, then host, then run the command in the fake home
while [ $# -gt 0 ]; do case "$1" in -o) shift 2;; -*) shift;; *) break;; esac; done
shift
cd "`+home+`" && exec sh -c "$*"
`), 0o755)
	fakeSCP := filepath.Join(tmp, "fake-scp")
	os.WriteFile(fakeSCP, []byte(`#!/bin/sh
while [ $# -gt 2 ]; do case "$1" in -o) shift 2;; *) shift;; esac; done
src=${1#*:}; dst=${2#*:}
cd "`+home+`" && cp "$src" "$dst"
`), 0o755)

	src := filepath.Join(tmp, "src")
	for _, d := range []string{"a", "b", "c", "d"} {
		os.MkdirAll(filepath.Join(src, d, "x"), 0o755)
		for i := 0; i < 5; i++ {
			os.WriteFile(filepath.Join(src, d, "x", "f"+string(rune('0'+i))), bytes.Repeat([]byte(d), 1000*(i+1)), 0o644)
		}
	}
	units := map[string]*engine.NamedStat{}
	for _, d := range []string{"a", "b", "c", "d"} {
		units[d] = &engine.NamedStat{Name: d, Files: 5, Bytes: 15000}
	}
	plan := engine.BuildPlan(src, 1, 2, units, "test")
	planFile := filepath.Join(tmp, "plan.json")
	plan.Write(planFile)
	idm := filepath.Join(tmp, "idmap")
	os.WriteFile(idm, []byte("uid * 65534\n"), 0o644)

	dst := filepath.Join(tmp, "dst")
	var out bytes.Buffer
	cfg := &Config{
		Hosts:    []Host{{Target: "node-a"}, {Target: "node-b"}},
		PlanFile: planFile, Command: "copy", Args: []string{"-exclude", "*.none", "-idmap", idm},
		Src: src, Dst: dst, SSH: &SSH{SSHCmd: fakeSSH, SCPCmd: fakeSCP}, BinDir: filepath.Dir(bin),
		OutDir: filepath.Join(tmp, "out"), Retries: 1, RetryWait: time.Millisecond, FinalSync: true,
		Progress: time.Second, Stdout: &out, Report: filepath.Join(tmp, "merged.json"),
	}
	// force the upload path to use the freshly built binary rather than the test binary
	cfg.Hosts[0].OS, cfg.Hosts[0].Arch = runtime.GOOS, runtime.GOARCH
	code := Run(context.Background(), cfg)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
	b, _ := os.ReadFile(cfg.Report)
	var s engine.Summary
	json.Unmarshal(b, &s)
	if s.Counters["files"] != 20 || s.Counters["copied"] != 20 || s.Status != "ok" {
		t.Fatalf("merged counters %+v status %s\n%s", s.Counters, s.Status, out.String())
	}
	for _, d := range []string{"a", "b", "c", "d"} {
		if _, err := os.Stat(filepath.Join(dst, d, "x", "f4")); err != nil {
			t.Fatalf("missing %s: %v", d, err)
		}
	}
	if !strings.Contains(out.String(), "final") {
		t.Fatal("final sync did not run")
	}
	// remote verify on the same plan
	out.Reset()
	cfg.Command, cfg.Args, cfg.Report = "verify", []string{"-data"}, ""
	if code := Run(context.Background(), cfg); code != 0 {
		t.Fatalf("verify exit %d\n%s", code, out.String())
	}
}

// D4: user options come first, so they win over the built-in defaults.
func TestSSHUserOptsFirst(t *testing.T) {
	s := &SSH{Opts: []string{"-o", "ConnectTimeout=3"}}
	b := s.base()
	if b[0] != "-o" || b[1] != "ConnectTimeout=3" {
		t.Fatalf("user options must come first: %v", b)
	}
}
