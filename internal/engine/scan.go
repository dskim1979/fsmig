package engine

import (
	"compress/gzip"
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Bucket is one histogram row.
type Bucket struct {
	Label string `json:"label"`
	Files int64  `json:"files"`
	Bytes int64  `json:"bytes"`
}

type NamedStat struct {
	Name  string `json:"name"`
	Files int64  `json:"files"`
	Bytes int64  `json:"bytes"`
}

type ScanResult struct {
	SizeHistogram []Bucket    `json:"size_histogram"`
	AgeHistogram  []Bucket    `json:"mtime_age_histogram"`
	TopFiles      []NamedStat `json:"largest_files"`
	TopDirs       []NamedStat `json:"top_level_dirs"`
	TopExt        []NamedStat `json:"top_extensions"`
	TopOwners     []NamedStat `json:"top_owners,omitempty"`
	MaxDepth      int64       `json:"max_depth"`
	LongestPath   int64       `json:"longest_path"`
	Hardlinked    int64       `json:"hardlinked_files"`
	Sparse        int64       `json:"sparse_files"`
	EmptyFiles    int64       `json:"empty_files"`
	CaseCollide   int64       `json:"case_collisions"`
	BadNames      int64       `json:"windows_incompatible_names"`
	Plan          *Plan       `json:"plan,omitempty"`
}

var sizeEdges = []struct {
	max   int64
	label string
}{
	{0, "0 B"}, {8 << 10, "< 8 KiB"}, {64 << 10, "8-64 KiB"}, {1 << 20, "64 KiB-1 MiB"},
	{10 << 20, "1-10 MiB"}, {100 << 20, "10-100 MiB"}, {1 << 30, "100 MiB-1 GiB"},
	{10 << 30, "1-10 GiB"}, {1<<63 - 1, ">= 10 GiB"},
}

var ageEdges = []struct {
	max   time.Duration
	label string
}{
	{24 * time.Hour, "< 1 day"}, {30 * 24 * time.Hour, "1-30 days"},
	{182 * 24 * time.Hour, "1-6 months"}, {365 * 24 * time.Hour, "6-12 months"},
	{2 * 365 * 24 * time.Hour, "1-2 years"}, {5 * 365 * 24 * time.Hour, "2-5 years"},
	{1<<63 - 1, "> 5 years"},
}

// Scanner gathers statistics about a tree without modifying anything.
type Scanner struct {
	opt *Options
	st  *Stats
	log *Logger
	f   *Filter
	now time.Time

	sizeN, sizeB [9]atomic.Int64
	ageN, ageB   [7]atomic.Int64
	maxDepth     atomic.Int64
	longest      atomic.Int64
	hardlinked   atomic.Int64
	sparse       atomic.Int64
	empty        atomic.Int64

	mu     sync.Mutex
	top    fileHeap
	dirs   map[string]*NamedStat
	exts   map[string]*NamedStat
	owners map[uint32]*NamedStat
	units  map[string]*NamedStat

	idxMu  sync.Mutex
	idx    *json.Encoder
	idxGz  *gzip.Writer
	idxF   *os.File
	Result *ScanResult
}

func NewScanner(opt *Options, st *Stats, log *Logger, f *Filter) *Scanner {
	log.conv = opt.nameConv
	return &Scanner{opt: opt, st: st, log: log, f: f, now: time.Now(),
		dirs: map[string]*NamedStat{}, exts: map[string]*NamedStat{}, owners: map[uint32]*NamedStat{}, units: map[string]*NamedStat{}}
}

type indexRec struct {
	P  string `json:"p"`
	T  string `json:"t"`
	S  int64  `json:"s,omitempty"`
	M  string `json:"m"`
	MT int64  `json:"mt"`
	U  uint32 `json:"u,omitempty"`
	G  uint32 `json:"g,omitempty"`
	L  string `json:"l,omitempty"`
}

func (s *Scanner) Run(ctx context.Context) error {
	if s.opt.Index != "" {
		f, err := os.Create(s.opt.Index)
		if err != nil {
			return err
		}
		s.idxF, s.idxGz = f, gzip.NewWriter(f)
		s.idx = json.NewEncoder(s.idxGz)
		defer func() { s.idxGz.Close(); s.idxF.Close() }()
	}
	w := &Walker{
		Root: s.opt.Src, Parallel: s.opt.Parallel, Filter: s.f, Stats: s.st, QoS: s.opt.QoS,
		FoldNames: true,
		Conv:      s.opt.nameConv,
		OnDir: func(ctx context.Context, d *Entry) error {
			s.observe(d)
			return nil
		},
		OnBatch: func(ctx context.Context, d *Entry, batch []*Entry, ds *DirState) []*Entry {
			s.checkNames(batch, ds)
			return batch
		},
		OnEntry: func(ctx context.Context, e *Entry) { s.observe(e) },
		OnError: func(rel string, err error) {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return
			}
			s.st.Errors.Add(1)
			s.log.Error(rel, err)
		},
	}
	err := w.Run(ctx)
	s.Result = s.result()
	if err == nil && s.opt.PlanN > 0 {
		s.mu.Lock()
		p := BuildPlan(s.opt.Src, s.opt.PlanD, s.opt.PlanN, s.units, time.Now().Format(time.RFC3339))
		s.mu.Unlock()
		s.Result.Plan = p
		if s.opt.PlanOut != "" {
			err = p.Write(s.opt.PlanOut)
		}
	}
	return err
}

// checkNames reports names that will not survive a move to Windows/SMB:
// case-only differences and characters or names NTFS rejects.
func (s *Scanner) checkNames(batch []*Entry, ds *DirState) {
	names := make([]string, len(batch))
	for i, e := range batch {
		names[i] = filepath.Base(e.Rel)
		if !utf8.ValidString(names[i]) {
			s.st.NonUTF8.Add(1)
		}
		if conv := s.opt.nameConv; conv != nil {
			t, problem, changed := conv.check(names[i], ds.conv)
			switch {
			case problem != "":
				s.st.NameProblems.Add(1)
				s.log.Diff(e.Rel, "name-charset", problem)
			case changed:
				s.st.Renamed.Add(1)
				s.log.Rename(e.Rel, names[i])
			}
			names[i] = t
		}
	}
	for i, e := range batch {
		if other, ok := ds.Collision(names[i]); ok {
			s.st.CaseCollisions.Add(1)
			s.log.Diff(e.Rel, "case-collision", "differs only by case from "+escapeName(other))
		}
	}
	for i, e := range batch {
		if p := windowsNameProblem(names[i]); p != "" {
			s.st.BadNames.Add(1)
			s.log.Diff(e.Rel, "windows-name", p)
		}
	}
}

func storeMax(a *atomic.Int64, v int64) {
	for {
		cur := a.Load()
		if v <= cur || a.CompareAndSwap(cur, v) {
			return
		}
	}
}

func (s *Scanner) observe(e *Entry) {
	storeMax(&s.maxDepth, int64(depth(e.Rel)))
	storeMax(&s.longest, int64(len(e.Path)))
	if s.idx != nil {
		r := indexRec{P: relSlash(e.Rel), T: e.Kind.String(), S: e.Size, M: e.Mode.String(),
			MT: e.MTime.Unix(), U: e.Sys.UID, G: e.Sys.GID, L: e.Link}
		s.idxMu.Lock()
		s.idx.Encode(&r)
		s.idxMu.Unlock()
	}
	if s.opt.PlanN > 0 {
		if k := unitKey(e.Rel, s.opt.PlanD); k != "" {
			s.mu.Lock()
			add(s.units, k, e.Size)
			s.mu.Unlock()
		}
	}
	if e.Kind != KindFile {
		return
	}
	for i, b := range sizeEdges {
		if e.Size <= b.max {
			s.sizeN[i].Add(1)
			s.sizeB[i].Add(e.Size)
			break
		}
	}
	age := s.now.Sub(e.MTime)
	for i, b := range ageEdges {
		if age < b.max {
			s.ageN[i].Add(1)
			s.ageB[i].Add(e.Size)
			break
		}
	}
	if e.Size == 0 {
		s.empty.Add(1)
	}
	if e.Sys.Nlink > 1 {
		s.hardlinked.Add(1)
	}
	if sparseCandidate(e) {
		s.sparse.Add(1)
	}

	top := "."
	if i := strings.IndexRune(e.Rel, filepath.Separator); i > 0 {
		top = e.Rel[:i]
	}
	ext := strings.ToLower(filepath.Ext(e.Rel))
	if ext == "" {
		ext = "(none)"
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	add(s.dirs, s.log.disp(top), e.Size)
	add(s.exts, escapeName(ext), e.Size)
	if e.Sys.HasOwner {
		o := s.owners[e.Sys.UID]
		if o == nil {
			o = &NamedStat{Name: uidName(e.Sys.UID)}
			s.owners[e.Sys.UID] = o
		}
		o.Files++
		o.Bytes += e.Size
	}
	if len(s.top) < s.opt.TopN {
		heap.Push(&s.top, NamedStat{Name: s.log.disp(e.Rel), Files: 1, Bytes: e.Size})
	} else if e.Size > s.top[0].Bytes {
		s.top[0] = NamedStat{Name: s.log.disp(e.Rel), Files: 1, Bytes: e.Size}
		heap.Fix(&s.top, 0)
	}
}

func add(m map[string]*NamedStat, k string, size int64) {
	n := m[k]
	if n == nil {
		n = &NamedStat{Name: k}
		m[k] = n
	}
	n.Files++
	n.Bytes += size
}

func topN(m map[string]*NamedStat, n int) []NamedStat {
	out := make([]NamedStat, 0, len(m))
	for _, v := range m {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bytes > out[j].Bytes })
	if len(out) > n {
		out = out[:n]
	}
	return out
}

func (s *Scanner) result() *ScanResult {
	r := &ScanResult{MaxDepth: s.maxDepth.Load(), LongestPath: s.longest.Load(),
		Hardlinked: s.hardlinked.Load(), Sparse: s.sparse.Load(), EmptyFiles: s.empty.Load(),
		CaseCollide: s.st.CaseCollisions.Load(), BadNames: s.st.BadNames.Load()}
	for i, b := range sizeEdges {
		r.SizeHistogram = append(r.SizeHistogram, Bucket{b.label, s.sizeN[i].Load(), s.sizeB[i].Load()})
	}
	for i, b := range ageEdges {
		r.AgeHistogram = append(r.AgeHistogram, Bucket{b.label, s.ageN[i].Load(), s.ageB[i].Load()})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r.TopFiles = append([]NamedStat(nil), s.top...)
	sort.Slice(r.TopFiles, func(i, j int) bool { return r.TopFiles[i].Bytes > r.TopFiles[j].Bytes })
	r.TopDirs = topN(s.dirs, s.opt.TopN)
	r.TopExt = topN(s.exts, s.opt.TopN)
	om := map[string]*NamedStat{}
	for _, v := range s.owners {
		om[v.Name] = v
	}
	r.TopOwners = topN(om, 10)
	return r
}

type fileHeap []NamedStat

func (h fileHeap) Len() int           { return len(h) }
func (h fileHeap) Less(i, j int) bool { return h[i].Bytes < h[j].Bytes }
func (h fileHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *fileHeap) Push(x any)        { *h = append(*h, x.(NamedStat)) }
func (h *fileHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}
