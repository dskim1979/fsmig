package engine

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Walker traverses a tree in parallel.
//
// Directories are read by Parallel workers from a LIFO queue (depth-first
// keeps memory bounded on huge trees); non-directory entries are handed to a
// second pool of Parallel workers. Each directory is read in batches, and
// the lstat calls of a large batch run in parallel, so a single directory
// with millions of entries is neither held in memory nor stat'ed serially.
//
// Callback order for one directory d:
//
//	OnDir(d)                      before anything inside d is processed
//	OnBatch(d, batch, state) ...  for each batch of children (may filter)
//	OnDirDone(d, state)           after d was listed completely
//
// Children may be processed concurrently with later batches and OnDirDone.
type Walker struct {
	Root     string
	Parallel int
	Filter   *Filter
	Stats    *Stats
	Part     *Partition // only visit this node's share of a distributed plan
	QoS      *QoS       // files/s limit and pause windows apply to every entry

	OnDir     func(ctx context.Context, d *Entry) error // errSkipDir skips the subtree
	OnBatch   func(ctx context.Context, d *Entry, batch []*Entry, ds *DirState) []*Entry
	OnDirDone func(ctx context.Context, d *Entry, ds *DirState)
	OnEntry   func(ctx context.Context, e *Entry)
	OnError   func(rel string, err error)

	TrackNames bool // keep child names in DirState (for extra-entry checks)
	FoldNames  bool // detect case-only name collisions in DirState

	// Conv converts legacy-charset names: DirState then tracks the target
	// spellings, and exclude patterns match either spelling.
	Conv *NameConv
}

var errSkipDir = errors.New("skip directory")

// Tunables (variables so tests can shrink them).
var (
	readBatch       = 10000   // directory entries read at a time
	parallelStatMin = 512     // batches at least this large are stat'ed in parallel
	statChunk       = 256     // entries per parallel stat task
	maxTrackedNames = 200000  // beyond this, DirState.Has makes callers check the source
	maxFoldedNames  = 1000000 // beyond this, case collisions are not checked in that dir
)

// DirState carries per-directory information across batches.
type DirState struct {
	mu           sync.Mutex
	Count        int
	names        map[string]struct{}
	namesOver    bool
	fold         map[string]string
	FoldOverflow bool
	conv         *convState
}

// Has reports whether the source directory listed name. known is false
// when the directory was too large to track names; callers then check the
// source directly.
func (ds *DirState) Has(name string) (present, known bool) {
	if ds == nil || ds.names == nil || ds.namesOver {
		return false, false
	}
	_, ok := ds.names[name]
	return ok, true
}

// Collision returns the earlier name that name collides with by case.
func (ds *DirState) Collision(name string) (string, bool) {
	if ds == nil || ds.fold == nil {
		return "", false
	}
	ds.mu.Lock()
	defer ds.mu.Unlock()
	k := strings.ToUpper(strings.ToLower(name))
	if prev, ok := ds.fold[k]; ok && prev != name {
		return prev, true
	}
	if len(ds.fold) >= maxFoldedNames {
		ds.FoldOverflow = true
		return "", false
	}
	ds.fold[k] = name
	return "", false
}

func (w *Walker) Run(ctx context.Context) error {
	root, err := statEntry(w.Root, "")
	if err != nil {
		return err
	}
	if root.Kind != KindDir {
		return errors.New(w.Root + " is not a directory")
	}

	files := make(chan *Entry, w.Parallel*64)
	var fileWG sync.WaitGroup
	for i := 0; i < w.Parallel; i++ {
		fileWG.Add(1)
		go func() {
			defer fileWG.Done()
			for e := range files {
				if ctx.Err() != nil || w.QoS.WaitOp(ctx) != nil {
					continue
				}
				w.OnEntry(ctx, e)
			}
		}()
	}

	q := newDirQueue()
	stopWatch := context.AfterFunc(ctx, q.close)
	defer stopWatch()

	q.push(root)
	var dirWG sync.WaitGroup
	for i := 0; i < w.Parallel; i++ {
		dirWG.Add(1)
		go func() {
			defer dirWG.Done()
			for {
				d, ok := q.pop()
				if !ok {
					return
				}
				w.visit(ctx, d, q, files)
				q.done()
			}
		}()
	}
	dirWG.Wait()
	close(files)
	fileWG.Wait()
	return ctx.Err()
}

func (w *Walker) visit(ctx context.Context, d *Entry, q *dirQueue, files chan<- *Entry) {
	if w.QoS.WaitOp(ctx) != nil {
		return
	}
	if w.Stats != nil && w.Part.OwnsShared(d.Rel) {
		w.Stats.count(d) // shared ancestors are counted by node 0 only
	}
	if w.OnDir != nil {
		if err := w.OnDir(ctx, d); err != nil {
			if !errors.Is(err, errSkipDir) {
				w.OnError(d.Rel, err)
			}
			return
		}
	}
	f, err := os.Open(d.Path)
	if err != nil {
		w.OnError(d.Rel, err)
		return
	}
	defer f.Close()

	ds := &DirState{}
	if w.TrackNames {
		ds.names = map[string]struct{}{}
	}
	if w.FoldNames {
		ds.fold = map[string]string{}
	}
	if w.Conv != nil {
		ds.conv = &convState{seen: map[string]string{}}
	}
	for {
		des, rerr := f.ReadDir(readBatch)
		if len(des) > 0 {
			batch := w.statBatch(d, des)
			ds.Count += len(batch)
			if ds.names != nil {
				for _, c := range batch {
					n, _, _ := w.Conv.Name(filepath.Base(c.Rel))
					ds.names[n] = struct{}{}
				}
				if len(ds.names) > maxTrackedNames {
					ds.namesOver, ds.names = true, nil
				}
			}
			if w.OnBatch != nil {
				batch = w.OnBatch(ctx, d, batch, ds)
			}
			for _, c := range batch {
				if c.Kind == KindDir {
					q.push(c)
					continue
				}
				if w.Stats != nil {
					w.Stats.count(c)
				}
				select {
				case files <- c:
				case <-ctx.Done():
					return
				}
			}
		}
		if rerr == io.EOF || (rerr == nil && len(des) == 0) {
			break
		}
		if rerr != nil {
			// incomplete listing: never run OnDirDone (it may delete "extras")
			w.OnError(d.Rel, rerr)
			return
		}
		if ctx.Err() != nil {
			return
		}
	}
	if w.OnDirDone != nil && ctx.Err() == nil {
		w.OnDirDone(ctx, d, ds)
	}
}

// statBatch filters a batch and lstat's it, in parallel for large batches.
func (w *Walker) statBatch(d *Entry, des []os.DirEntry) []*Entry {
	keep := des[:0:0]
	for _, de := range des {
		rel := filepath.Join(d.Rel, de.Name())
		if w.Filter.Excluded(rel, de.IsDir()) || (w.Conv != nil && w.Filter.Excluded(w.Conv.Rel(rel), de.IsDir())) {
			if w.Stats != nil && !isTmpName(de.Name()) {
				w.Stats.Excluded.Add(1)
			}
			continue
		}
		if !w.Part.Includes(rel, de.IsDir()) {
			continue
		}
		keep = append(keep, de)
	}
	out := make([]*Entry, len(keep))
	stat := func(i int) {
		de := keep[i]
		rel := filepath.Join(d.Rel, de.Name())
		fi, err := de.Info()
		if err != nil {
			w.OnError(rel, err)
			return
		}
		e, err := entryFromInfo(filepath.Join(d.Path, de.Name()), rel, fi)
		if err != nil {
			w.OnError(rel, err)
			return
		}
		out[i] = e
	}
	if len(keep) >= parallelStatMin && w.Parallel > 1 {
		var wg sync.WaitGroup
		sem := make(chan struct{}, w.Parallel)
		for lo := 0; lo < len(keep); lo += statChunk {
			hi := min(lo+statChunk, len(keep))
			wg.Add(1)
			sem <- struct{}{}
			go func(lo, hi int) {
				defer wg.Done()
				defer func() { <-sem }()
				for i := lo; i < hi; i++ {
					stat(i)
				}
			}(lo, hi)
		}
		wg.Wait()
	} else {
		for i := range keep {
			stat(i)
		}
	}
	res := out[:0]
	for _, e := range out {
		if e != nil {
			res = append(res, e)
		}
	}
	return res
}

// dirQueue is an unbounded LIFO with a pending counter so workers know when
// the whole tree is done.
type dirQueue struct {
	mu      sync.Mutex
	cond    *sync.Cond
	items   []*Entry
	pending int
	closed  bool
}

func newDirQueue() *dirQueue {
	q := &dirQueue{}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *dirQueue) push(e *Entry) {
	q.mu.Lock()
	q.items = append(q.items, e)
	q.pending++
	q.mu.Unlock()
	q.cond.Signal()
}

func (q *dirQueue) pop() (*Entry, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.items) == 0 && q.pending > 0 && !q.closed {
		q.cond.Wait()
	}
	if q.closed || len(q.items) == 0 {
		return nil, false
	}
	n := len(q.items) - 1
	e := q.items[n]
	q.items[n] = nil
	q.items = q.items[:n]
	return e, true
}

func (q *dirQueue) done() {
	q.mu.Lock()
	q.pending--
	if q.pending == 0 {
		q.cond.Broadcast()
	}
	q.mu.Unlock()
}

func (q *dirQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.cond.Broadcast()
}
