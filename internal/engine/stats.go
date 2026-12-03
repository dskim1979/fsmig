package engine

import (
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Stats are updated concurrently by workers.
type Stats struct {
	Dirs, Files, Symlinks, Others atomic.Int64
	SourceBytes                   atomic.Int64

	Copied, CopiedBytes, DirsCreated atomic.Int64
	Skipped, MetaUpdated, Linked     atomic.Int64
	Deleted, Excluded                atomic.Int64
	Errors, Warnings                 atomic.Int64

	Verified, Mismatches, Missing, Extra atomic.Int64
	DataBytesCompared                    atomic.Int64
	CaseCollisions, BadNames             atomic.Int64
	NonUTF8, Renamed, NameProblems       atomic.Int64 // -name-charset

	transferred atomic.Int64 // bytes moved, live (for throughput)
	start       time.Time
}

func (s *Stats) Scanned() int64 {
	return s.Dirs.Load() + s.Files.Load() + s.Symlinks.Load() + s.Others.Load()
}

func (s *Stats) count(e *Entry) {
	switch e.Kind {
	case KindDir:
		s.Dirs.Add(1)
	case KindFile:
		s.Files.Add(1)
		s.SourceBytes.Add(e.Size)
	case KindSymlink:
		s.Symlinks.Add(1)
	default:
		s.Others.Add(1)
	}
}

// Record is one error or mismatch kept for the report.
type Record struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

// Logger writes per-file events to an optional log file and keeps a bounded
// list of errors and mismatches for the report.
type Logger struct {
	mu        sync.Mutex
	file      io.WriteCloser
	verbose   bool
	errs      []Record
	diffs     []Record
	warns     []Record
	renames   []Record
	conv      *NameConv // shows target spellings of converted names
	errsTrunc bool
	diffTrunc bool
	warnTrunc bool
	renTrunc  bool
	stderrN   int
}

const (
	maxRecords   = 10000
	maxStderrErr = 50
)

func NewLogger(path string, verbose bool) (*Logger, error) {
	l := &Logger{verbose: verbose}
	if path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, err
		}
		l.file = f
	}
	return l, nil
}

func (l *Logger) Close() {
	if l.file != nil {
		l.file.Close()
	}
}

func (l *Logger) write(level, msg string) {
	if l.file != nil {
		fmt.Fprintf(l.file, "%s %-5s %s\n", time.Now().Format("2006-01-02T15:04:05.000"), level, msg)
	}
}

// Action logs a successful operation (shown on stdout with -v).
func (l *Logger) Action(op, rel string) {
	msg := op + " " + l.disp(rel)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.write("INFO", msg)
	if l.verbose {
		fmt.Println(msg)
	}
}

func (l *Logger) Info(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.write("INFO", fmt.Sprintf(format, a...))
}

func (l *Logger) Warn(rel string, err error) {
	msg := fmt.Sprintf("%s: %v", l.disp(rel), err)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.write("WARN", msg)
	if l.verbose {
		fmt.Fprintln(os.Stderr, "warning:", msg)
	}
	if len(l.warns) < maxRecords {
		l.warns = append(l.warns, Record{Path: l.disp(rel), Kind: "warning", Detail: err.Error()})
	} else {
		l.warnTrunc = true
	}
}

func (l *Logger) Error(rel string, err error) {
	msg := fmt.Sprintf("%s: %v", l.disp(rel), err)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.write("ERROR", msg)
	if l.stderrN < maxStderrErr {
		fmt.Fprintln(os.Stderr, "error:", msg)
	} else if l.stderrN == maxStderrErr {
		fmt.Fprintln(os.Stderr, "error: (further errors only in log/report)")
	}
	l.stderrN++
	if len(l.errs) < maxRecords {
		l.errs = append(l.errs, Record{Path: l.disp(rel), Kind: "error", Detail: err.Error()})
	} else {
		l.errsTrunc = true
	}
}

func (l *Logger) Diff(rel, kind, detail string) {
	msg := fmt.Sprintf("%s %s: %s", kind, l.disp(rel), detail)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.write("DIFF", msg)
	if l.verbose {
		fmt.Println(msg)
	}
	if len(l.diffs) < maxRecords {
		l.diffs = append(l.diffs, Record{Path: l.disp(rel), Kind: kind, Detail: detail})
	} else {
		l.diffTrunc = true
	}
}

func displayRel(rel string) string {
	if rel == "" {
		return "."
	}
	return escapeName(relSlash(rel))
}

// disp shows rel as the target spelling when names are converted
// (-name-charset), and with any non-UTF-8 bytes escaped as \xNN.
func (l *Logger) disp(rel string) string { return displayRel(l.conv.Rel(rel)) }

// Rename records that the entry at rel gets a new (UTF-8) name on the
// target; original is the source name as stored.
func (l *Logger) Rename(rel, original string) {
	to := l.disp(rel)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.write("NAME", fmt.Sprintf("%s <- %s", to, escapeName(original)))
	if len(l.renames) < maxRecords {
		l.renames = append(l.renames, Record{Path: to, Kind: "renamed", Detail: escapeName(original)})
	} else {
		l.renTrunc = true
	}
}

// progress prints a status line periodically until stop is closed.
func progress(cmd string, st *Stats, every time.Duration, stop <-chan struct{}) {
	if every <= 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	var last int64
	lastT := time.Now()
	for {
		select {
		case <-stop:
			return
		case now := <-t.C:
			cur := st.transferred.Load()
			rate := float64(cur-last) / now.Sub(lastT).Seconds()
			last, lastT = cur, now
			fmt.Fprintf(os.Stderr, "%s %s: scanned %s | %s | %s/s | errors %d\n",
				now.Format("15:04:05"), cmd, commas(st.Scanned()), progressDetail(cmd, st),
				humanBytes(int64(rate)), st.Errors.Load())
		}
	}
}

func progressDetail(cmd string, st *Stats) string {
	switch cmd {
	case "scan":
		return fmt.Sprintf("%s in files", humanBytes(st.SourceBytes.Load()))
	case "verify":
		return fmt.Sprintf("verified %s, mismatches %d", commas(st.Verified.Load()), st.Mismatches.Load()+st.Missing.Load())
	default:
		return fmt.Sprintf("copied %s (%s), skipped %s", commas(st.Copied.Load()),
			humanBytes(st.CopiedBytes.Load()), commas(st.Skipped.Load()))
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 5; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func commas(n int64) string {
	s := fmt.Sprintf("%d", n)
	if n < 0 {
		return s
	}
	out := make([]byte, 0, len(s)+len(s)/3)
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	return string(out)
}

func NewStats() *Stats { return &Stats{start: time.Now()} }

// Progress is exported for the CLI.
func Progress(cmd string, st *Stats, every time.Duration, stop <-chan struct{}) {
	progress(cmd, st, every, stop)
}
