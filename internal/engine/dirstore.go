package engine

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// dirStore keeps the directories whose metadata is applied after the copy.
// Up to spillAt entries stay in memory; beyond that everything moves to one
// JSON-lines file per depth in a temp directory, so memory stays flat even
// with tens of millions of directories. Set TMPDIR (Unix) or TMP (Windows)
// to choose where the files go.
type dirStore struct {
	mu       sync.Mutex
	spillAt  int
	mem      map[int][]*Entry
	n        int
	maxDepth int
	tmp      string
	files    map[int]*spillFile
	err      error
}

type spillFile struct {
	f   *os.File
	w   *bufio.Writer
	enc *json.Encoder
}

var dirSpillAt = 200000

func newDirStore() *dirStore {
	return &dirStore{spillAt: dirSpillAt, mem: map[int][]*Entry{}}
}

func (s *dirStore) add(e *Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := depth(e.Rel)
	if d > s.maxDepth {
		s.maxDepth = d
	}
	s.n++
	if s.files == nil && s.n <= s.spillAt {
		s.mem[d] = append(s.mem[d], e)
		return
	}
	if s.files == nil {
		if err := s.spill(); err != nil {
			s.err = err
			s.mem[d] = append(s.mem[d], e) // keep working in memory
			return
		}
	}
	if s.files == nil {
		s.mem[d] = append(s.mem[d], e)
		return
	}
	s.write(d, e)
}

func (s *dirStore) spill() error {
	tmp, err := os.MkdirTemp("", "nexus-nas-dirs-")
	if err != nil {
		return fmt.Errorf("spill directory list: %w", err)
	}
	s.tmp = tmp
	s.files = map[int]*spillFile{}
	for d, list := range s.mem {
		for _, e := range list {
			s.write(d, e)
		}
	}
	s.mem = nil
	return s.err
}

func (s *dirStore) write(d int, e *Entry) {
	sf := s.files[d]
	if sf == nil {
		f, err := os.Create(filepath.Join(s.tmp, fmt.Sprintf("depth-%06d.jsonl", d)))
		if err != nil {
			s.err = err
			return
		}
		w := bufio.NewWriterSize(f, 256<<10)
		sf = &spillFile{f: f, w: w, enc: json.NewEncoder(w)}
		s.files[d] = sf
	}
	if err := sf.enc.Encode(e); err != nil {
		s.err = err
	}
}

func (s *dirStore) spilled() bool { return s.files != nil }

// eachLevel calls fn for every depth from the deepest to 0 with a channel of
// that level's directories.
func (s *dirStore) eachLevel(fn func(level int, dirs <-chan *Entry)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sf := range s.files {
		sf.w.Flush()
		sf.f.Close()
	}
	for lvl := s.maxDepth; lvl >= 0; lvl-- {
		ch := make(chan *Entry, 1024)
		var ferr error
		go func() {
			defer close(ch)
			for _, e := range s.mem[lvl] {
				ch <- e
			}
			if s.files == nil || s.files[lvl] == nil {
				return
			}
			f, err := os.Open(s.files[lvl].f.Name())
			if err != nil {
				ferr = err
				return
			}
			defer f.Close()
			dec := json.NewDecoder(bufio.NewReaderSize(f, 256<<10))
			for dec.More() {
				e := &Entry{}
				if err := dec.Decode(e); err != nil {
					ferr = err
					return
				}
				ch <- e
			}
		}()
		fn(lvl, ch)
		if ferr != nil {
			return ferr
		}
	}
	return s.err
}

func (s *dirStore) cleanup() {
	if s.tmp != "" {
		os.RemoveAll(s.tmp)
	}
}
