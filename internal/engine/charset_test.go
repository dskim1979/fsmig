//go:build linux

package engine

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/korean"
)

func euckr(t *testing.T, s string) string {
	t.Helper()
	b, err := korean.EUCKR.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNameConv(t *testing.T) {
	c, err := NewNameConv("EUC-KR")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewNameConv("sjis"); err == nil {
		t.Error("unsupported charset accepted")
	}
	for _, s := range []string{"회의록_최종.txt", "똠방각하.hwp", "견적서(2025).xlsx"} { // 똠: CP949 extension
		got, changed, ok := c.Name(euckr(t, s))
		if got != s || !changed || !ok {
			t.Errorf("Name(euc-kr %q) = %q %v %v", s, got, changed, ok)
		}
		if l, ok := c.Legacy(s); !ok || l != euckr(t, s) {
			t.Errorf("Legacy(%q) = %q %v", s, l, ok)
		}
	}
	if got, changed, ok := c.Name("이미_UTF8.txt"); got != "이미_UTF8.txt" || changed || !ok {
		t.Errorf("utf-8 name changed: %q", got)
	}
	if _, _, ok := c.Name("bad\xff\xfe.txt"); ok {
		t.Error("garbage bytes reported as convertible")
	}
	if _, ok := c.Legacy("plain.txt"); ok {
		t.Error("ASCII name has no separate legacy spelling")
	}
	rel := filepath.Join(euckr(t, "영업팀"), "2025", euckr(t, "계약서.pdf"))
	if got := c.Rel(rel); got != filepath.Join("영업팀", "2025", "계약서.pdf") {
		t.Errorf("Rel = %q", got)
	}
	if got := c.Link("../" + euckr(t, "문서") + "/a.txt"); got != "../문서/a.txt" {
		t.Errorf("Link = %q", got)
	}
	if got := escapeName("a\xb0\xa1.txt"); got != `a\xB0\xA1.txt` {
		t.Errorf("escapeName = %q", got)
	}
	long := strings.Repeat("가", 100) // 200 bytes in CP949, 300 in UTF-8
	if _, p, _ := c.check(euckr(t, long), nil); !strings.Contains(p, "300 bytes") {
		t.Errorf("long name problem = %q", p)
	}
}

// srcSnapshot records every name and its times and size in the source, to
// prove a run left the source untouched (names, contents, mtime and ctime).
func srcSnapshot(t *testing.T, root string) []string {
	var out []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		fi, _ := os.Lstat(p)
		st := fi.Sys().(*syscall.Stat_t)
		out = append(out, strings.Join([]string{escapeName(p), fi.Mode().String(), fi.ModTime().String(),
			time.Unix(st.Ctim.Sec, st.Ctim.Nsec).String(), time.Unix(int64(fi.Size()), 0).String()}, "|"))
		return nil
	})
	sort.Strings(out)
	return out
}

func targetNames(t *testing.T, root string) map[string]bool {
	m := map[string]bool{}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		r, _ := filepath.Rel(root, p)
		m[filepath.ToSlash(r)] = true
		return nil
	})
	return m
}

// TestNameCharsetMigration runs the whole NFS flow on a tree whose names are
// partly EUC-KR: scan, copy, verify -data, sync -delete, verify again.
func TestNameCharsetMigration(t *testing.T) {
	e := newEnv(t)
	k := func(s string) string { return euckr(t, s) }
	e.write(filepath.Join(k("영업팀"), k("견적서_001.xlsx")), "quote", 0o644, t0)
	e.write(filepath.Join(k("영업팀"), "2025", k("계약서.pdf")), "contract", 0o644, t0)
	e.write(filepath.Join(k("공용"), k("똠방각하.hwp")), "ext hangul", 0o644, t0)
	e.write(filepath.Join(k("공용"), "이미_UTF8.txt"), "already utf8", 0o644, t0)
	e.write(filepath.Join(k("공용"), "readme.txt"), "ascii", 0o644, t0)
	// two source names that become one target name
	e.write(filepath.Join("dup", k("가.txt")), "from euc-kr", 0o644, t0)
	e.write(filepath.Join("dup", "가.txt"), "from utf-8", 0o644, t0)
	// neither UTF-8 nor CP949, and one too long after conversion
	e.write(filepath.Join("bad", "x\xff\xfe.txt"), "garbage name", 0o644, t0)
	e.write(filepath.Join("bad", k(strings.Repeat("가", 100))), "long", 0o644, t0)
	os.Symlink("../"+k("영업팀")+"/"+k("견적서_001.xlsx"), filepath.Join(e.src, k("공용"), k("바로가기")))
	os.Link(filepath.Join(e.src, k("공용"), k("똠방각하.hwp")), filepath.Join(e.src, k("공용"), k("사본.hwp")))
	for _, d := range []string{k("영업팀"), filepath.Join(k("영업팀"), "2025"), k("공용"), "dup", "bad"} {
		os.Chtimes(filepath.Join(e.src, d), t0, t0)
	}
	before := srcSnapshot(t, e.src)
	cs := func(o *Options) { o.NameCharset = "cp949" }

	// scan: counts and the problems, before anything is copied
	opt := &Options{Command: "scan", Src: e.src, Parallel: 4, NameCharset: "cp949"}
	if err := opt.Validate(false); err != nil {
		t.Fatal(err)
	}
	slog, _ := NewLogger("", false)
	sst := NewStats()
	f, _ := NewFilter(nil)
	sc := NewScanner(opt, sst, slog, f)
	if err := sc.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	// which of the two dup/가.txt names is skipped depends on directory order
	if sst.NonUTF8.Load() != 10 || sst.NameProblems.Load() != 3 || sst.Renamed.Load() < 7 || sst.Renamed.Load() > 8 {
		t.Errorf("scan: non-utf8 %d, problems %d, converted %d (want 10, 3, 7-8); %+v",
			sst.NonUTF8.Load(), sst.NameProblems.Load(), sst.Renamed.Load(), slog.diffs)
	}
	sum := BuildSummary(opt, sst, slog, sc.Result, nil, time.Now(), nil)
	v := buildView(sum, time.Now())
	if v.Charset != "CP949" || int64(len(v.Renames)) != sst.Renamed.Load() {
		t.Errorf("scan view: charset %q, renames %d", v.Charset, len(v.Renames))
	}

	// copy
	st, log := e.run("copy", cs)
	if st.Errors.Load() != 3 || st.NameProblems.Load() != 3 {
		t.Fatalf("copy: errors %d, name problems %d: %+v", st.Errors.Load(), st.NameProblems.Load(), log.errs)
	}
	got := targetNames(t, e.dst)
	for _, want := range []string{"영업팀/견적서_001.xlsx", "영업팀/2025/계약서.pdf", "공용/똠방각하.hwp",
		"공용/이미_UTF8.txt", "공용/readme.txt", "공용/바로가기", "공용/사본.hwp", "dup/가.txt"} {
		if !got[want] {
			t.Errorf("target lacks %s", want)
		}
	}
	for n := range got {
		if !utf8.ValidString(n) {
			t.Errorf("target has a non-UTF-8 name %q", escapeName(n))
		}
	}
	if l, _ := os.Readlink(filepath.Join(e.dst, "공용", "바로가기")); l != "../영업팀/견적서_001.xlsx" {
		t.Errorf("symlink target %q", escapeName(l))
	}
	if b, err := os.ReadFile(filepath.Join(e.dst, "공용", "바로가기")); err != nil || string(b) != "quote" {
		t.Errorf("symlink does not resolve on the target: %v", err)
	}
	a, _ := os.Stat(filepath.Join(e.dst, "공용", "똠방각하.hwp"))
	b, _ := os.Stat(filepath.Join(e.dst, "공용", "사본.hwp"))
	if !os.SameFile(a, b) {
		t.Error("hard link not kept")
	}
	if len(log.renames) == 0 || log.renames[0].Path == "" || !strings.Contains(log.renames[0].Detail, `\x`) {
		t.Errorf("renames not recorded: %+v", log.renames)
	}

	// verify: only the 3 names that could not be created
	st, log = e.run("verify", func(o *Options) { cs(o); o.Data = true })
	if st.Missing.Load() != 3 || st.Mismatches.Load() != 0 || st.Extra.Load() != 0 || st.Errors.Load() != 0 {
		t.Errorf("verify: missing %d mismatches %d extra %d errors %d: %+v", st.Missing.Load(),
			st.Mismatches.Load(), st.Extra.Load(), st.Errors.Load(), log.diffs)
	}
	for _, d := range log.diffs {
		if !strings.HasPrefix(d.Detail, "name cannot be created on the target") || !utf8.ValidString(d.Path) {
			t.Errorf("unexpected diff %+v", d)
		}
	}

	// sync -delete must not delete converted names, also when the source
	// directory is too big to track names in memory (falls back to lstat).
	old := maxTrackedNames
	maxTrackedNames = 1
	st, log = e.run("sync", func(o *Options) { cs(o); o.Delete = true })
	maxTrackedNames = old
	if st.Deleted.Load() != 0 || st.Copied.Load() != 0 {
		t.Errorf("sync deleted %d, copied %d: %+v", st.Deleted.Load(), st.Copied.Load(), log.errs)
	}
	// a change in the source reaches the converted target name
	e.write(filepath.Join(k("영업팀"), k("견적서_001.xlsx")), "quote v2", 0o644, t0.Add(time.Hour))
	os.Remove(filepath.Join(e.src, k("영업팀"), "2025", k("계약서.pdf")))
	before = srcSnapshot(t, e.src)
	st, _ = e.run("sync", func(o *Options) { cs(o); o.Delete = true })
	if st.Copied.Load() != 1 || st.Deleted.Load() != 1 {
		t.Errorf("second sync: copied %d deleted %d", st.Copied.Load(), st.Deleted.Load())
	}
	if b, _ := os.ReadFile(filepath.Join(e.dst, "영업팀", "견적서_001.xlsx")); string(b) != "quote v2" {
		t.Errorf("updated content not synced: %q", b)
	}
	st, _ = e.run("verify", func(o *Options) { cs(o); o.Data = true })
	if st.Missing.Load() != 3 || st.Mismatches.Load()+st.Extra.Load()+st.Errors.Load() != 0 {
		t.Errorf("final verify: missing %d, other %d", st.Missing.Load(), st.Mismatches.Load()+st.Extra.Load()+st.Errors.Load())
	}

	// the source was only read
	if after := srcSnapshot(t, e.src); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Error("source changed during the migration")
	}

	// without -name-charset, verify sees the converted names as different
	st, _ = e.run("verify", nil)
	if st.Missing.Load() == 0 || st.Extra.Load() == 0 {
		t.Error("verify without -name-charset should not match converted names")
	}
}

// A distributed plan over EUC-KR directories must assign them to the same
// nodes when read back: JSON cannot hold their raw bytes.
func TestPlanNonUTF8Units(t *testing.T) {
	names := []string{euckr(t, "영업팀"), euckr(t, "개발팀"), euckr(t, "디자인팀"), "공용"}
	units := map[string]*NamedStat{}
	for i, n := range names {
		units[n] = &NamedStat{Name: n, Files: 1, Bytes: int64(1000 * (i + 1))}
	}
	p := BuildPlan("/src", 1, 2, units, "now")
	file := filepath.Join(t.TempDir(), "plan.json")
	if err := p.Write(file); err != nil {
		t.Fatal(err)
	}
	seen := map[int]int{}
	for node := 0; node < 2; node++ {
		lp, err := LoadPlan(file)
		if err != nil {
			t.Fatal(err)
		}
		pt, err := NewPartition(lp, node)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			if pt.Includes(n, true) {
				seen[node]++
				if want := p.Units[escapeName(n)]; want != node {
					t.Errorf("%s: node %d includes it, plan says %d", escapeName(n), node, want)
				}
			}
		}
	}
	if seen[0]+seen[1] != len(names) {
		t.Errorf("units covered %v, want %d in total", seen, len(names))
	}
}
