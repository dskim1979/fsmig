package engine

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBandwidthLimit(t *testing.T) {
	e := newEnv(t)
	e.write("big", strings.Repeat("b", 3<<20), 0o644, t0)
	start := time.Now()
	e.run("copy", func(o *Options) { o.QoS = NewQoS(Rates{BW: 2 << 20}, nil, nil) }) // 2 MiB/s
	if el := time.Since(start); el < 1200*time.Millisecond {
		t.Fatalf("3 MiB at 2 MiB/s finished in %v", el)
	}
	e.mustVerify(true)
}

func TestParseBytes(t *testing.T) {
	for in, want := range map[string]int64{"100": 100, "1K": 1024, "200M": 200 << 20, "1.5G": 3 << 29, "10MB": 10 << 20, "5MiB/s": 5 << 20} {
		if got, err := ParseBytes(in); err != nil || got != want {
			t.Errorf("%s: got %d %v want %d", in, got, err, want)
		}
	}
	if _, err := ParseBytes("fast"); err == nil {
		t.Error("expected error")
	}
}

func TestCaseCollisionOnCaseInsensitiveTarget(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("needs a case-sensitive source")
	}
	e := newEnv(t)
	e.write("Report.txt", "upper", 0o644, t0)
	e.write("report.txt", "lower", 0o644, t0)
	e.write("other.txt", "x", 0o644, t0)
	st, _ := e.run("copy", func(o *Options) { o.targetCI = true })
	if st.CaseCollisions.Load() != 1 || st.Errors.Load() != 1 {
		t.Fatalf("collisions=%d errors=%d", st.CaseCollisions.Load(), st.Errors.Load())
	}
	if st.Copied.Load() != 2 {
		t.Fatalf("copied %d, want 2 (one of the pair + other.txt)", st.Copied.Load())
	}
}

func TestWindowsNames(t *testing.T) {
	bad := []string{"a:b", "q?", "CON", "con.txt", "LPT1.log", "trail.", "trail ", "tab\tname", "x|y"}
	good := []string{"normal.txt", "CONSOLE", "con1", ".hidden", "한글 파일.docx"}
	for _, n := range bad {
		if windowsNameProblem(n) == "" {
			t.Errorf("%q should be rejected", n)
		}
	}
	for _, n := range good {
		if p := windowsNameProblem(n); p != "" {
			t.Errorf("%q rejected: %s", n, p)
		}
	}
}

func TestIDMapFileAndSDDL(t *testing.T) {
	f := filepath.Join(t.TempDir(), "map.txt")
	os.WriteFile(f, []byte(`
# migration map
uid 1001 2001
gid 100  500
uid *    65534
sid S-1-5-21-1-2-3-1105  S-1-5-21-7-8-9-2201
fallback-owner S-1-5-21-7-8-9-500
`), 0o644)
	m, err := LoadIDMap(f)
	if err != nil {
		t.Fatal(err)
	}
	if m.MapUID(1001) != 2001 || m.MapUID(42) != 65534 || m.MapGID(100) != 500 || m.MapGID(7) != 7 {
		t.Fatalf("uid/gid mapping wrong: %d %d %d %d", m.MapUID(1001), m.MapUID(42), m.MapGID(100), m.MapGID(7))
	}
	in := "O:S-1-5-21-1-2-3-1105G:DUD:AI(A;;FA;;;S-1-5-21-1-2-3-1105)(A;OICIID;0x1200a9;;;BU)"
	want := "O:S-1-5-21-7-8-9-2201G:DUD:AI(A;;FA;;;S-1-5-21-7-8-9-2201)(A;OICIID;0x1200a9;;;BU)"
	if got := m.MapSDDL(in); got != want {
		t.Fatalf("MapSDDL\n got %s\nwant %s", got, want)
	}
	// fallback owner replaces an unresolvable owner SID, keeps aliases
	unres := func(string) bool { return false }
	if got := replaceSDDLPart("O:S-1-5-21-9-9-9-1G:BAD:(A;;FA;;;SY)", "O:", "S-1-5-32-544", unres); got != "O:S-1-5-32-544G:BAD:(A;;FA;;;SY)" {
		t.Fatalf("fallback: %s", got)
	}
	if got := replaceSDDLPart("O:BAG:BA", "O:", "S-1-5-32-544", unres); got != "O:BAG:BA" {
		t.Fatalf("alias replaced: %s", got)
	}
	bad := filepath.Join(t.TempDir(), "bad.txt")
	os.WriteFile(bad, []byte("uid alice 10\n"), 0o644)
	if _, err := LoadIDMap(bad); err == nil {
		t.Fatal("non-numeric uid must be rejected")
	}
}

func posixACL(entries ...[3]uint32) []byte {
	b := make([]byte, 4, 4+8*len(entries))
	binary.LittleEndian.PutUint32(b, 2)
	for _, e := range entries {
		var x [8]byte
		binary.LittleEndian.PutUint16(x[0:], uint16(e[0]))
		binary.LittleEndian.PutUint16(x[2:], uint16(e[1]))
		binary.LittleEndian.PutUint32(x[4:], e[2])
		b = append(b, x[:]...)
	}
	return b
}

func TestPosixACLRemap(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	const undef = 0xffffffff
	acl := posixACL(
		[3]uint32{0x01, 6, undef},   // USER_OBJ
		[3]uint32{aclUser, 4, 1234}, // user:1234:r
		[3]uint32{0x04, 4, undef},   // GROUP_OBJ
		[3]uint32{aclGroup, 4, 77},  // group:77:r
		[3]uint32{0x10, 4, undef},   // MASK
		[3]uint32{0x20, 0, undef},   // OTHER
	)
	e := newEnv(t)
	e.write("f", "data", 0o640, t0)
	if err := setXattrForTest(filepath.Join(e.src, "f"), "system.posix_acl_access", string(acl)); err != nil {
		t.Skipf("filesystem without POSIX ACLs: %v", err)
	}
	m := &IDMap{UID: map[uint32]uint32{1234: 4321}, GID: map[uint32]uint32{77: 88}, Rules: 2}
	st, log := e.run("copy", func(o *Options) { o.ACL = true; o.IDMap = m })
	if st.Errors.Load()+st.Warnings.Load() != 0 {
		t.Fatalf("%+v %+v", log.errs, st.Warnings.Load())
	}
	x, err := listXattrs(filepath.Join(e.dst, "f"))
	if err != nil {
		t.Fatal(err)
	}
	got := x["system.posix_acl_access"]
	ids := map[uint16]uint32{}
	for off := 4; off+8 <= len(got); off += 8 {
		ids[binary.LittleEndian.Uint16(got[off:])] = binary.LittleEndian.Uint32(got[off+4:])
	}
	if ids[aclUser] != 4321 || ids[aclGroup] != 88 {
		t.Fatalf("ACL ids not remapped: %v", ids)
	}
	// verify with the same map sees no difference; without it, it does
	vst, _ := e.run("verify", func(o *Options) { o.ACL = true; o.IDMap = m; o.Owner = false })
	if vst.Mismatches.Load() != 0 {
		t.Fatal("verify with idmap should match")
	}
	vst, _ = e.run("verify", func(o *Options) { o.ACL = true; o.Owner = false })
	if vst.Mismatches.Load() == 0 {
		t.Fatal("verify without idmap should see the remapped ACL as different")
	}
}

func TestDistributedPlan(t *testing.T) {
	e := newEnv(t)
	sizes := map[string]int{"big": 6, "mid": 3, "small1": 1, "small2": 1, "small3": 1}
	for d, n := range sizes {
		for i := 0; i < n; i++ {
			e.write(filepath.Join(d, "sub", "f"+string(rune('a'+i))), strings.Repeat("d", 200<<10), 0o644, t0)
		}
		os.Chtimes(filepath.Join(e.src, d), t0, t0)
	}
	e.write("root-file.txt", "at root", 0o644, t0)

	// scan builds the plan
	opt := &Options{Command: "scan", Src: e.src, Parallel: 4, PlanN: 2, PlanD: 1}
	opt.Validate(false)
	f, _ := NewFilter(nil)
	log, _ := NewLogger("", false)
	sc := NewScanner(opt, NewStats(), log, f)
	if err := sc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	p := sc.Result.Plan
	// 5 dirs + the root-level file: everything at depth 1 is a unit
	if len(p.Units) != 6 || p.Units["big"] == p.Units["mid"] {
		t.Fatalf("bad plan: %+v", p.Units)
	}
	if d := p.Load[0].Bytes - p.Load[1].Bytes; d > 1<<20 || d < -(1<<20) {
		t.Fatalf("unbalanced: %+v", p.Load)
	}
	planFile := filepath.Join(t.TempDir(), "plan.json")
	if err := p.Write(planFile); err != nil {
		t.Fatal(err)
	}
	lp, err := LoadPlan(planFile)
	if err != nil {
		t.Fatal(err)
	}

	for node := 0; node < 2; node++ {
		part, _ := NewPartition(lp, node)
		st, log := e.run("copy", func(o *Options) { o.Part = part })
		if st.Errors.Load() != 0 {
			t.Fatalf("node %d: %+v", node, log.errs)
		}
		for unit, owner := range lp.Units {
			_, err := os.Stat(filepath.Join(e.dst, unit))
			if owner <= node && err != nil {
				t.Fatalf("unit %s (node %d) missing after node %d", unit, owner, node)
			}
			if owner > node && err == nil {
				t.Fatalf("unit %s (node %d) copied by node %d", unit, owner, node)
			}
		}
		// each node verifies only its share
		vst, vlog := e.run("verify", func(o *Options) { o.Part = part; o.Data = true })
		if n := vst.Mismatches.Load() + vst.Missing.Load() + vst.Extra.Load(); n != 0 {
			t.Fatalf("node %d share verify: %+v", node, vlog.diffs)
		}
	}
	e.run("sync", nil) // final settle pass recommended after distributed runs
	e.mustVerify(true)
}
