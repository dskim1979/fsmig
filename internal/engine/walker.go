package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// Walker traverses a tree in parallel.
//
// Directories are read by Parallel workers from a LIFO queue (depth-first
// keeps memory bounded on huge trees); non-directory entries are handed to a
// second pool of Parallel workers. OnDir for a directory always runs before
// any of its children are processed, so a copier can create target
// directories there.
type Walker struct {
	Root     string
	Parallel int
	Filter   *Filter
	Stats    *Stats
	Part     *Partition // only visit this node's share of a distributed plan

	// OnDir is called for every directory (including the root) with its
	// non-excluded children. Returning an error skips the subtree.
	OnDir func(ctx context.Context, d *Entry, children []*Entry) ([]*Entry, error)
	// OnEntry is called for every non-directory entry.
	OnEntry func(ctx context.Context, e *Entry)
	OnError func(rel string, err error)
}

var errSkipDir = errors.New("skip directory")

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
				if ctx.Err() == nil {
					w.OnEntry(ctx, e)
				}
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
	if w.Stats != nil && w.Part.OwnsShared(d.Rel) {
		w.Stats.count(d) // shared ancestors are counted by node 0 only
	}
	children, err := w.readDir(d)
	if err != nil {
		w.OnError(d.Rel, err)
		return
	}
	if w.OnDir != nil {
		children, err = w.OnDir(ctx, d, children)
		if err != nil {
			if !errors.Is(err, errSkipDir) {
				w.OnError(d.Rel, err)
			}
			return
		}
	}
	for _, c := range children {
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

func (w *Walker) readDir(d *Entry) ([]*Entry, error) {
	des, err := os.ReadDir(d.Path)
	if err != nil {
		return nil, err
	}
	out := make([]*Entry, 0, len(des))
	for _, de := range des {
		rel := filepath.Join(d.Rel, de.Name())
		if w.Filter.Excluded(rel, de.IsDir()) {
			if w.Stats != nil && !isTmpName(de.Name()) {
				w.Stats.Excluded.Add(1)
			}
			continue
		}
		if !w.Part.Includes(rel, de.IsDir()) {
			continue
		}
		p := filepath.Join(d.Path, de.Name())
		fi, err := de.Info()
		if err != nil {
			w.OnError(rel, err)
			continue
		}
		e, err := entryFromInfo(p, rel, fi)
		if err != nil {
			w.OnError(rel, err)
			continue
		}
		out = append(out, e)
	}
	return out, nil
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
