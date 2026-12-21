package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReportKoreanHelpers(t *testing.T) {
	cases := []struct{ got, want string }{
		{detailKo("mismatch", "size(10!=2048),mtime,acl/xattr"), "크기 (원본 10 B, 대상 2.0 KiB), 수정 시각, ACL·확장 속성 다름"},
		{detailKo("mismatch", "data"), "내용 다름"},
		{detailKo("missing", "file not in target"), "대상에 없는 파일입니다"},
		{detailKo("missing", "directory not in target"), "대상에 없는 디렉터리입니다"},
		{detailKo("mismatch", "type: source file, target dir"), "종류가 다릅니다: 원본 파일, 대상 디렉터리"},
		{detailKo("extra", "only in target"), "원본에는 없고 대상에만 있습니다"},
		{durKo(0.2), "1초 미만"},
		{durKo(3725), "1시간 2분 5초"},
		{durKo(90000), "1일 1시간"},
		{noteKo("not running as root: file ownership (uid/gid) is not preserved"), "root가 아니어서 파일 소유자(uid/gid)는 유지하지 않았습니다. 소유자까지 옮기려면 root로 실행하세요."},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	if k, _ := errCategory("open /x: permission denied"); k != "perm" {
		t.Errorf("permission denied -> %s", k)
	}
	if k, _ := errCategory("write /x: no space left on device"); k != "space" {
		t.Errorf("no space -> %s", k)
	}
	if k, _ := errCategory("something odd"); k != "other" {
		t.Errorf("unknown -> %s", k)
	}
	if got := reasonKeys("mismatch", "size(1!=2),mtime"); strings.Join(got, ",") != "size,mtime" {
		t.Errorf("reasonKeys: %v", got)
	}
	for st, want := range map[string]int{"ok": 0, "completed with errors": 1, "differences found": 2, "node failure": 4,
		"aborted: time limit reached (-stop-at/-max-time); rerun the same command to continue": 5, "aborted: interrupted": 130} {
		if got := exitFor(&Summary{Status: st}); got != want {
			t.Errorf("exitFor(%q) = %d, want %d", st, got, want)
		}
	}
}

// TestReportHTML renders every command's report from real runs and checks
// the Korean sections, escaping, and the JSON round trip through LoadSummary.
func TestReportHTML(t *testing.T) {
	e := newEnv(t)
	e.write("a/한글.txt", "hello", 0o644, t0)
	e.write("b/<script>.txt", "x", 0o644, t0)
	e.run("copy", nil)
	os.WriteFile(filepath.Join(e.dst, "a", "한글.txt"), []byte("HELLO"), 0o644)
	os.Chtimes(filepath.Join(e.dst, "a", "한글.txt"), t0, t0)
	os.WriteFile(filepath.Join(e.dst, "extra.txt"), []byte("x"), 0o644)
	os.Remove(filepath.Join(e.dst, "b", "<script>.txt"))

	render := func(cmd string, mod func(*Options)) (*Summary, string) {
		opt := &Options{Command: cmd, Src: e.src, Dst: e.dst, Parallel: 4, ReportTitle: "시험 <이관>"}
		if cmd == "scan" {
			opt.Dst = ""
			opt.TopN = 5
		}
		if mod != nil {
			mod(opt)
		}
		opt.Validate(cmd != "scan")
		f, _ := NewFilter(nil)
		log, _ := NewLogger("", false)
		st := NewStats()
		start := time.Now()
		var scan *ScanResult
		var err error
		switch cmd {
		case "scan":
			sc := NewScanner(opt, st, log, f)
			err = sc.Run(t.Context())
			scan = sc.Result
		case "verify":
			err = NewVerifier(opt, st, log, f).Run(t.Context())
		default:
			err = NewCopier(opt, st, log, f).Run(t.Context())
		}
		sum := BuildSummary(opt, st, log, scan, nil, start, err)
		out := filepath.Join(t.TempDir(), cmd+".html")
		if err := sum.WriteReport(out); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(out)
		return sum, string(b)
	}

	_, h := render("verify", func(o *Options) { o.Data = true })
	for _, want := range []string{"<title>시험 &lt;이관&gt;</title>", "차이 발견 — 4건", "종료 코드 2", "일치율",
		"대상에만 있음", "내용 다름", "sync -checksum", "a/한글.txt", "&lt;script&gt;.txt"} {
		if !strings.Contains(h, want) {
			t.Errorf("verify report lacks %q", want)
		}
	}
	if strings.Contains(h, "<script>.txt") {
		t.Error("path not escaped")
	}

	sum, h := render("sync", func(o *Options) { o.Delete = true; o.Checksum = true })
	if sum.Status != "ok" || !strings.Contains(h, "증분 동기화 완료") || !strings.Contains(h, "삭제함") {
		t.Errorf("sync report: status %q", sum.Status)
	}
	_, h = render("verify", func(o *Options) { o.Data = true })
	if !strings.Contains(h, "검증 통과") || !strings.Contains(h, "100.0%") || !strings.Contains(h, "전환 승인") {
		t.Error("verify-ok report lacks the pass verdict")
	}
	_, h = render("scan", nil)
	for _, want := range []string{"사전 조사 완료", "이관 준비 점검", "파일 크기별", "마지막 수정 시점별", "가장 큰 파일"} {
		if !strings.Contains(h, want) {
			t.Errorf("scan report lacks %q", want)
		}
	}

	// JSON -> LoadSummary -> HTML (nexus-nas report)
	js := filepath.Join(t.TempDir(), "r.json")
	if err := sum.WriteReport(js); err != nil {
		t.Fatal(err)
	}
	back, err := LoadSummary(js)
	if err != nil || back.Command != "sync" || back.Title != "시험 <이관>" || back.Counters["deleted"] != 1 {
		t.Fatalf("LoadSummary: %v %+v", err, back)
	}
	if _, err := LoadSummary(filepath.Join(e.src, "a", "한글.txt")); err == nil {
		t.Error("LoadSummary accepted a non-report file")
	}
}

func TestReportRemoteNodes(t *testing.T) {
	s := &Summary{Tool: "nexus-nas", Version: Version, Command: "copy", Status: "node failure", Platform: "remote",
		Counters: map[string]int64{"copied": 10, "errors": 0},
		Notes:    []string{"n0 hostA: ok (1s, 1 attempt(s))", "n1 hostB: failed: ssh connection (0s, 3 attempt(s))"},
		Nodes: []NodeResult{
			{Label: "n0", Host: "hostA", Status: "ok", Seconds: 1, Attempts: 1, Counters: map[string]int64{"copied": 10}},
			{Label: "n1", Host: "hostB", Status: "failed: ssh connection", Attempts: 3},
		}}
	v := buildView(s, time.Now())
	if len(v.Nodes) != 2 || v.Nodes[1].Class != "bad" || !strings.HasPrefix(v.Nodes[1].StatusKo, "실패") {
		t.Fatalf("nodes: %+v", v.Nodes)
	}
	if len(v.Notes) != 0 {
		t.Errorf("node notes should be shown only in the node table: %q", v.Notes)
	}
	if v.Verdict.Exit != 4 || v.Verdict.Title != "일부 노드 실패" {
		t.Errorf("verdict: %+v", v.Verdict)
	}
}
