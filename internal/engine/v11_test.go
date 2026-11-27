package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScheduleParseAndMatch(t *testing.T) {
	s, err := ParseSchedule("Mon-Fri 08:00-19:00=100M/2000; 월-금 12:00-13:00=pause; Sat,Sun 00:00-24:00=1G; 22:00-06:00=0; *=500M")
	if err != nil {
		t.Fatal(err)
	}
	loc := time.Local
	at := func(day, hh, mm int) Rates {
		// 2026-11-23 is a Monday
		r, _ := s.At(time.Date(2026, 11, 23+day, hh, mm, 0, 0, loc))
		return r
	}
	cases := []struct {
		name string
		got  Rates
		want Rates
	}{
		{"Mon 09:00", at(0, 9, 0), Rates{BW: 100 << 20, Ops: 2000}},
		{"Mon 12:30 (earlier rule wins)", at(0, 12, 30), Rates{BW: 100 << 20, Ops: 2000}},
		{"Mon 19:30 default", at(0, 19, 30), Rates{BW: 500 << 20}},
		{"Mon 23:00 night", at(0, 23, 0), Rates{}},
		{"Tue 03:00 after midnight", at(1, 3, 0), Rates{}},
		{"Sat 10:00", at(5, 10, 0), Rates{BW: 1 << 30}},
		{"Mon 07:59 night? no: 06:00 ended", at(0, 7, 59), Rates{BW: 500 << 20}},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: got %+v want %+v", c.name, c.got, c.want)
		}
	}
	// pause rule reachable when listed first
	p, _ := ParseSchedule("월-금 12:00-13:00=pause; *=0")
	if r, _ := p.At(time.Date(2026, 11, 25, 12, 15, 0, 0, loc)); !r.Paused {
		t.Error("lunch pause not matched")
	}
	for _, bad := range []string{"", "Mon 08:00=1M", "Xyz 08:00-09:00=1M", "08:00-25:00=1M", "08:00-09:00=fast", "08:00-08:00=1M"} {
		if _, err := ParseSchedule(bad); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
}

func TestStopAt(t *testing.T) {
	now := time.Date(2026, 11, 27, 20, 0, 0, 0, time.Local)
	if got, _ := ParseStopAt("07:30", now); !got.Equal(time.Date(2026, 11, 28, 7, 30, 0, 0, time.Local)) {
		t.Errorf("next 07:30: %v", got)
	}
	if got, _ := ParseStopAt("21:00", now); !got.Equal(time.Date(2026, 11, 27, 21, 0, 0, 0, time.Local)) {
		t.Errorf("today 21:00: %v", got)
	}
	if got, _ := ParseStopAt("2026-12-01 06:00", now); got.Day() != 1 {
		t.Errorf("absolute: %v", got)
	}
}

func TestQoSOpsAndPause(t *testing.T) {
	q := NewQoS(Rates{Ops: 200}, nil, nil)
	start := time.Now()
	for i := 0; i < 300; i++ {
		q.WaitOp(context.Background())
	}
	// burst 20, then 280 at 200/s ≈ 1.4s
	if el := time.Since(start); el < time.Second || el > 3*time.Second {
		t.Fatalf("300 ops at 200/s took %v", el)
	}

	// pause: blocks until the schedule (via fake clock) leaves the pause window
	old := pausePoll
	pausePoll = 20 * time.Millisecond
	defer func() { pausePoll = old }()
	sched, _ := ParseSchedule("10:00-11:00=pause; *=0")
	var msgs []string
	qp := NewQoS(Rates{}, sched, func(m string) { msgs = append(msgs, m) })
	clock := time.Date(2026, 11, 27, 10, 59, 0, 0, time.Local)
	qp.now = func() time.Time { return clock }
	done := make(chan struct{})
	go func() { qp.WaitBytes(context.Background(), 1); close(done) }()
	select {
	case <-done:
		t.Fatal("did not pause")
	case <-time.After(150 * time.Millisecond):
	}
	qp.mu.Lock()
	clock = time.Date(2026, 11, 27, 11, 0, 0, 0, time.Local)
	qp.nextCheck = time.Time{}
	qp.mu.Unlock()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("did not resume after the pause window")
	}
	if len(msgs) < 2 || !strings.Contains(msgs[0], "paused") {
		t.Fatalf("notifications: %q", msgs)
	}
	// context cancel while paused
	clock = time.Date(2026, 11, 27, 10, 30, 0, 0, time.Local)
	qp.nextCheck = time.Time{}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := qp.WaitOp(ctx); err == nil {
		t.Fatal("paused wait must return on cancel")
	}
}

func TestDeadlineStopAndResume(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 40; i++ {
		e.write(fmt.Sprintf("d%02d/f", i), strings.Repeat("x", 64<<10), 0o644, t0)
	}
	opt := &Options{Command: "copy", Src: e.src, Dst: e.dst, Parallel: 2,
		QoS: NewQoS(Rates{Ops: 40}, nil, nil)} // ~1s for 80 entries
	opt.Validate(true)
	f, _ := NewFilter(nil)
	log, _ := NewLogger("", false)
	st := NewStats()
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	err := NewCopier(opt, st, log, f).Run(ctx)
	if err == nil || st.Errors.Load() != 0 {
		t.Fatalf("expected a clean deadline stop, err=%v errors=%d %+v", err, st.Errors.Load(), log.errs)
	}
	if n := st.Copied.Load(); n == 0 || n >= 40 {
		t.Fatalf("copied %d before the deadline", n)
	}
	tmp := 0
	filepath.WalkDir(e.dst, func(p string, d os.DirEntry, _ error) error {
		if d != nil && isTmpName(d.Name()) {
			tmp++
		}
		return nil
	})
	if tmp != 0 {
		t.Fatalf("%d temp files left after a deadline stop", tmp)
	}
	e.run("copy", nil)
	e.mustVerify(true)
}

// TestHugeDirectory shrinks the batch/tracking limits so the large-directory
// code paths (batched reads, parallel stat, untracked names, disk spill)
// run on a small tree.
func TestHugeDirectory(t *testing.T) {
	oldB, oldP, oldC, oldT, oldS := readBatch, parallelStatMin, statChunk, maxTrackedNames, dirSpillAt
	readBatch, parallelStatMin, statChunk, maxTrackedNames, dirSpillAt = 50, 20, 7, 120, 10
	defer func() {
		readBatch, parallelStatMin, statChunk, maxTrackedNames, dirSpillAt = oldB, oldP, oldC, oldT, oldS
	}()

	e := newEnv(t)
	for i := 0; i < 400; i++ { // one wide directory: 8 batches, names overflow tracking
		e.write(fmt.Sprintf("wide/f%04d", i), fmt.Sprint(i), 0o644, t0)
	}
	for i := 0; i < 30; i++ { // many dirs: directory list spills to disk
		e.write(fmt.Sprintf("tree/d%02d/sub/x", i), "x", 0o644, t0)
		os.Chtimes(filepath.Join(e.src, "tree", fmt.Sprintf("d%02d", i)), t0, t0)
	}
	os.Chtimes(filepath.Join(e.src, "wide"), t0, t0)

	st, log := e.run("copy", nil)
	if st.Errors.Load() != 0 || st.Copied.Load() != 430 {
		t.Fatalf("copied %d errors %d %+v", st.Copied.Load(), st.Errors.Load(), log.errs)
	}
	e.mustVerify(true) // includes directory mtimes applied from the spilled list

	// deletions in the wide directory (names not tracked: source is checked)
	for i := 0; i < 400; i += 10 {
		os.Remove(filepath.Join(e.src, "wide", fmt.Sprintf("f%04d", i)))
	}
	os.WriteFile(filepath.Join(e.dst, "wide", "extra-in-target"), []byte("x"), 0o644)
	vst, _ := e.run("verify", nil)
	if vst.Extra.Load() != 41 {
		t.Fatalf("extra in target: %d, want 41", vst.Extra.Load())
	}
	st, _ = e.run("sync", func(o *Options) { o.Delete = true })
	if st.Deleted.Load() != 41 {
		t.Fatalf("deleted %d, want 41", st.Deleted.Load())
	}
	e.mustVerify(true)

	// case collisions are found across batches
	opt := &Options{Command: "scan", Src: e.src, Parallel: 4}
	opt.Validate(false)
	e.write("wide/F0001", "upper", 0o644, t0)
	f, _ := NewFilter(nil)
	lg, _ := NewLogger("", false)
	sst := NewStats()
	NewScanner(opt, sst, lg, f).Run(context.Background())
	if sst.CaseCollisions.Load() != 1 {
		t.Fatalf("case collisions across batches: %d", sst.CaseCollisions.Load())
	}
}

func TestDirStoreSpill(t *testing.T) {
	old := dirSpillAt
	dirSpillAt = 3
	defer func() { dirSpillAt = old }()
	s := newDirStore()
	defer s.cleanup()
	for _, r := range []string{"", "a", filepath.Join("a", "b"), "c", filepath.Join("a", "b", "c"), filepath.Join("c", "d")} {
		s.add(&Entry{Rel: r, MTime: t0, Mode: 0o755 | os.ModeDir, Sys: Sys{UID: 7}})
	}
	if !s.spilled() {
		t.Fatal("expected spill")
	}
	var order []string
	s.eachLevel(func(lvl int, ch <-chan *Entry) {
		for e := range ch {
			if e.Sys.UID != 7 || !e.MTime.Equal(t0) {
				t.Errorf("round trip lost data: %+v", e)
			}
			order = append(order, fmt.Sprintf("%d:%s", lvl, relSlash(e.Rel)))
		}
	})
	if got := strings.Join(order, " "); !strings.HasPrefix(got, "3:a/b/c") || !strings.HasSuffix(got, "0:") || len(order) != 6 {
		t.Fatalf("level order: %s", got)
	}
}
