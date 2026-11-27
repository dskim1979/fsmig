package engine

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Rates is the throughput allowed at one moment. Zero means unlimited.
type Rates struct {
	BW     int64 // bytes per second
	Ops    int64 // file system entries per second (metadata load)
	Paused bool
}

func (r Rates) String() string {
	if r.Paused {
		return "paused"
	}
	bw, ops := "unlimited", "unlimited"
	if r.BW > 0 {
		bw = humanBytes(r.BW) + "/s"
	}
	if r.Ops > 0 {
		ops = fmt.Sprintf("%d files/s", r.Ops)
	}
	return "bandwidth " + bw + ", " + ops
}

// QoS throttles one process: bytes moved (copy and verify -data) and
// entries visited (every command). Rates can follow a weekly schedule and
// change while the run is in progress. A nil *QoS never blocks.
type QoS struct {
	base   Rates
	sched  *Schedule
	notify func(string)
	now    func() time.Time

	mu        sync.Mutex
	cur       Rates
	nextCheck time.Time
	started   bool
	bytes     bucket
	ops       bucket
}

func NewQoS(base Rates, sched *Schedule, notify func(string)) *QoS {
	if base == (Rates{}) && sched == nil {
		return nil
	}
	return &QoS{base: base, sched: sched, notify: notify, now: time.Now}
}

// Current returns the rates in force now.
func (q *QoS) Current() Rates {
	if q == nil {
		return Rates{}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.ratesLocked(q.now())
}

func (q *QoS) ratesLocked(now time.Time) Rates {
	if q.started && now.Before(q.nextCheck) {
		return q.cur
	}
	r := q.base
	if q.sched != nil {
		if sr, ok := q.sched.At(now); ok {
			r = sr
		}
	}
	if !q.started || r != q.cur {
		if q.notify != nil {
			q.notify(fmt.Sprintf("qos %s: %s", now.Format("15:04"), r))
		}
		q.cur = r
	}
	q.started = true
	q.nextCheck = now.Add(time.Second)
	return r
}

func (q *QoS) WaitBytes(ctx context.Context, n int) error {
	if q == nil || n <= 0 {
		return nil
	}
	return q.wait(ctx, false, float64(n))
}

func (q *QoS) WaitOp(ctx context.Context) error {
	if q == nil {
		return nil
	}
	return q.wait(ctx, true, 1)
}

var pausePoll = 5 * time.Second

func (q *QoS) wait(ctx context.Context, op bool, n float64) error {
	for {
		q.mu.Lock()
		now := q.now()
		r := q.ratesLocked(now)
		if r.Paused {
			q.mu.Unlock()
			if err := sleepCtx(ctx, pausePoll); err != nil {
				return err
			}
			continue
		}
		var d time.Duration
		if op {
			q.ops.setRate(float64(r.Ops), 0.1, 1)
			d = q.ops.reserve(now, n)
		} else {
			q.bytes.setRate(float64(r.BW), 0.25, 64<<10)
			d = q.bytes.reserve(now, n)
		}
		q.mu.Unlock()
		return sleepCtx(ctx, d)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// bucket is a token bucket whose rate can change at any time.
type bucket struct {
	rate, burst, tokens float64
	last                time.Time
}

func (b *bucket) setRate(rate, burstFrac, minBurst float64) {
	if rate == b.rate {
		return
	}
	b.rate = rate
	b.burst = rate * burstFrac
	if b.burst < minBurst {
		b.burst = minBurst
	}
	if b.tokens > b.burst {
		b.tokens = b.burst
	}
	if b.tokens < -b.burst*4 { // don't carry a huge debt from a slower period
		b.tokens = -b.burst * 4
	}
}

func (b *bucket) reserve(now time.Time, n float64) time.Duration {
	if b.rate <= 0 {
		b.last = now
		return 0
	}
	if !b.last.IsZero() {
		b.tokens += now.Sub(b.last).Seconds() * b.rate
		if b.tokens > b.burst {
			b.tokens = b.burst
		}
	} else {
		b.tokens = b.burst
	}
	b.last = now
	b.tokens -= n
	if b.tokens >= 0 {
		return 0
	}
	return time.Duration(-b.tokens / b.rate * float64(time.Second))
}

// ---- weekly schedule ----

// Schedule is a list of rules; the first rule matching the local time wins,
// "*" is the fallback. Syntax (rules separated by ';'):
//
//	Mon-Fri 08:00-19:00=100M/2000    weekdays, office hours: 100 MiB/s, 2000 files/s
//	Sat,Sun 00:00-24:00=1G
//	22:00-06:00=0                    every day, crosses midnight, unlimited
//	Mon-Fri 12:00-13:00=pause
//	*=500M
//
// Rates: SIZE (bytes/s), SIZE/N (bytes/s and files/s), /N (files/s only),
// 0 or "unlimited", "pause". Days: Mon..Sun or 월..일, ranges and lists.
type Schedule struct {
	rules []schedRule
	def   *Rates
	src   string
}

type schedRule struct {
	days       [7]bool
	start, end int // minutes since midnight; end may be <= start (crosses midnight)
	rates      Rates
}

func (s *Schedule) String() string { return s.src }

func (s *Schedule) At(t time.Time) (Rates, bool) {
	m := t.Hour()*60 + t.Minute()
	wd := int(t.Weekday())
	prev := (wd + 6) % 7
	for _, r := range s.rules {
		if r.start < r.end {
			if r.days[wd] && m >= r.start && m < r.end {
				return r.rates, true
			}
		} else if (r.days[wd] && m >= r.start) || (r.days[prev] && m < r.end) {
			return r.rates, true
		}
	}
	if s.def != nil {
		return *s.def, true
	}
	return Rates{}, false
}

var dayNames = map[string]int{
	"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
	"일": 0, "월": 1, "화": 2, "수": 3, "목": 4, "금": 5, "토": 6,
}

func ParseSchedule(spec string) (*Schedule, error) {
	s := &Schedule{src: spec}
	for _, part := range strings.Split(spec, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lhs, rhs, ok := strings.Cut(part, "=")
		if !ok {
			return nil, fmt.Errorf("schedule rule %q: expected WHEN=RATE", part)
		}
		rates, err := parseRates(strings.TrimSpace(rhs))
		if err != nil {
			return nil, fmt.Errorf("schedule rule %q: %w", part, err)
		}
		lhs = strings.TrimSpace(lhs)
		if lhs == "*" {
			s.def = &rates
			continue
		}
		f := strings.Fields(lhs)
		r := schedRule{rates: rates}
		var times string
		switch len(f) {
		case 1:
			times = f[0]
			for i := range r.days {
				r.days[i] = true
			}
		case 2:
			if r.days, err = parseDays(f[0]); err != nil {
				return nil, fmt.Errorf("schedule rule %q: %w", part, err)
			}
			times = f[1]
		default:
			return nil, fmt.Errorf("schedule rule %q: expected [DAYS] HH:MM-HH:MM=RATE", part)
		}
		a, b, ok := strings.Cut(times, "-")
		if !ok {
			return nil, fmt.Errorf("schedule rule %q: time range must be HH:MM-HH:MM", part)
		}
		if r.start, err = parseClock(a); err != nil {
			return nil, err
		}
		if r.end, err = parseClock(b); err != nil {
			return nil, err
		}
		if r.start == r.end {
			return nil, fmt.Errorf("schedule rule %q: empty time range", part)
		}
		s.rules = append(s.rules, r)
	}
	if len(s.rules) == 0 && s.def == nil {
		return nil, fmt.Errorf("empty schedule")
	}
	return s, nil
}

func parseDays(v string) ([7]bool, error) {
	var d [7]bool
	for _, item := range strings.Split(v, ",") {
		a, b, isRange := strings.Cut(strings.ToLower(strings.TrimSpace(item)), "-")
		ai, ok := dayNames[a]
		if !ok {
			return d, fmt.Errorf("unknown day %q (Mon..Sun or 월..일)", a)
		}
		if !isRange {
			d[ai] = true
			continue
		}
		bi, ok := dayNames[b]
		if !ok {
			return d, fmt.Errorf("unknown day %q", b)
		}
		for i := ai; ; i = (i + 1) % 7 {
			d[i] = true
			if i == bi {
				break
			}
		}
	}
	return d, nil
}

func parseClock(v string) (int, error) {
	h, m, ok := strings.Cut(strings.TrimSpace(v), ":")
	hi, err1 := strconv.Atoi(h)
	mi, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || hi < 0 || hi > 24 || mi < 0 || mi > 59 || (hi == 24 && mi != 0) {
		return 0, fmt.Errorf("invalid time %q (HH:MM, 00:00-24:00)", v)
	}
	return hi*60 + mi, nil
}

func parseRates(v string) (Rates, error) {
	switch strings.ToLower(v) {
	case "pause", "stop", "정지":
		return Rates{Paused: true}, nil
	case "0", "unlimited", "off", "무제한":
		return Rates{}, nil
	}
	var r Rates
	bw, ops, hasOps := strings.Cut(v, "/")
	if bw != "" && bw != "0" {
		n, err := ParseBytes(bw)
		if err != nil {
			return r, err
		}
		r.BW = n
	}
	if hasOps && ops != "" {
		n, err := strconv.ParseInt(strings.TrimSpace(ops), 10, 64)
		if err != nil || n < 0 {
			return r, fmt.Errorf("invalid files/s %q", ops)
		}
		r.Ops = n
	}
	return r, nil
}

// ---- time limits ----

// ParseStopAt turns "07:30" (next occurrence) or "2026-11-28 07:30" into a time.
func ParseStopAt(v string, now time.Time) (time.Time, error) {
	v = strings.TrimSpace(v)
	if t, err := time.ParseInLocation("2006-01-02 15:04", v, now.Location()); err == nil {
		return t, nil
	}
	m, err := parseClock(v)
	if err != nil {
		return time.Time{}, fmt.Errorf("-stop-at: use HH:MM or \"YYYY-MM-DD HH:MM\": %w", err)
	}
	t := time.Date(now.Year(), now.Month(), now.Day(), m/60, m%60, 0, 0, now.Location())
	if !t.After(now) {
		t = t.AddDate(0, 0, 1)
	}
	return t, nil
}
