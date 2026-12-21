package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"fsmig/internal/engine"
)

// Config describes one orchestrated run.
type Config struct {
	Hosts       []Host
	PlanFile    string
	Command     string   // copy | sync | verify
	Args        []string // the command's own options (SRC/DST excluded)
	Src, Dst    string
	SSH         *SSH
	BinDir      string
	OutDir      string
	Retries     int
	RetryWait   time.Duration
	FinalSync   bool
	CheckOnly   bool
	Report      string
	ReportTitle string
	Progress    time.Duration
	Stdout      io.Writer
	RemoteDir   string // working dir on hosts; relative = under the ssh user's home
}

// Exit codes beyond the ones nexus-nas itself uses.
const (
	ExitNodeFailure = 4
	ExitTimeLimit   = 5 // a node stopped at -stop-at/-max-time; rerun to continue
)

type node struct {
	idx      int
	label    string
	host     Host
	plat     Platform
	exec     string // runnable remote binary
	src, dst string
	probe    *engine.ProbeResult
	prepErr  error
	exit     int
	runErr   error
	attempts int
	elapsed  time.Duration
	sum      *engine.Summary
}

type runner struct {
	cfg       *Config
	runID     string
	out       *printer
	plan      *engine.Plan
	idmapFile string // local path, if the command uses -idmap
	args      []string

	// Several plan nodes may be the same machine (one big host running
	// more than one node). Their uploads go to the same files, so
	// preparation is serialized per ssh target.
	targetMu sync.Map // target -> *sync.Mutex
}

func Run(ctx context.Context, cfg *Config) int {
	if cfg.Stdout == nil {
		cfg.Stdout = os.Stdout
	}
	r := &runner{cfg: cfg, runID: time.Now().Format("20060102-150405"), out: &printer{w: cfg.Stdout}}
	if cfg.RemoteDir == "" {
		cfg.RemoteDir = ".nexus-nas"
	}
	if cfg.OutDir == "" {
		cfg.OutDir = "nexus-nas-run-" + r.runID
	}
	if err := r.init(); err != nil {
		fmt.Fprintln(os.Stderr, "nexus-nas remote:", err)
		return 3
	}
	if err := os.MkdirAll(cfg.OutDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "nexus-nas remote:", err)
		return 3
	}
	start := time.Now()

	nodes := make([]*node, len(cfg.Hosts))
	for i, h := range cfg.Hosts {
		nodes[i] = &node{idx: i, label: fmt.Sprintf("n%d", i), host: h, src: or(h.Src, cfg.Src), dst: or(h.Dst, cfg.Dst)}
	}

	r.out.say("== preparing %d host(s): detect platform, deploy nexus-nas %s, check paths ==", len(nodes), engine.Version)
	each(nodes, func(n *node) { n.prepErr = r.prepare(ctx, n) })
	ok := r.printChecks(nodes)
	if !ok {
		r.out.say("aborted: fix the hosts above and run again (nothing was copied)")
		return ExitNodeFailure
	}
	if cfg.CheckOnly {
		r.out.say("all hosts ready")
		return 0
	}

	r.out.say("== running %s on %d node(s) (logs: %s) ==", cfg.Command, len(nodes), cfg.OutDir)
	each(nodes, func(n *node) { r.runNode(ctx, n, cfg.Command, r.plan != nil, n.label) })

	var final *node
	if cfg.FinalSync && cfg.Command != "verify" && r.plan != nil && ctx.Err() == nil && allFinished(nodes) {
		n0 := nodes[0]
		final = &node{idx: 0, label: "final", host: n0.host, plat: n0.plat, exec: n0.exec, src: n0.src, dst: n0.dst}
		r.out.say("== final sync from %s: settle shared directories ==", n0.host)
		r.runNode(ctx, final, "sync", false, "final")
	}

	sum := r.combine(nodes, final, start)
	r.printTable(nodes, final)
	sum.Print(cfg.Stdout)
	if b, err := json.MarshalIndent(sum, "", "  "); err == nil {
		os.WriteFile(filepath.Join(cfg.OutDir, "summary.json"), b, 0o644)
	}
	if cfg.Report != "" {
		if err := sum.WriteReport(cfg.Report); err != nil {
			fmt.Fprintln(os.Stderr, "nexus-nas remote: report:", err)
		} else {
			fmt.Fprintln(cfg.Stdout, "report :", cfg.Report)
		}
	}
	if ctx.Err() != nil {
		r.out.say("interrupted: remote processes stop at their next progress update; rerun the same command to resume")
		return 130
	}
	return exitCode(nodes, final)
}

func (r *runner) init() error {
	cfg := r.cfg
	switch cfg.Command {
	case "copy", "sync", "verify":
	default:
		return fmt.Errorf("remote supports copy, sync and verify, not %q", cfg.Command)
	}
	if len(cfg.Hosts) == 0 {
		return errors.New("no hosts")
	}
	if cfg.PlanFile != "" {
		p, err := engine.LoadPlan(cfg.PlanFile)
		if err != nil {
			return err
		}
		if p.Nodes != len(cfg.Hosts) {
			return fmt.Errorf("plan %s has %d nodes but %d hosts were given", cfg.PlanFile, p.Nodes, len(cfg.Hosts))
		}
		r.plan = p
	} else if len(cfg.Hosts) > 1 {
		return errors.New("several hosts need a plan: create one with 'nexus-nas scan -plan-nodes N' and pass -plan")
	}
	for i := 0; i < len(cfg.Args); i++ {
		a := cfg.Args[i]
		if strings.HasPrefix(a, "-") {
			name, val, hasVal := strings.Cut(strings.TrimLeft(a, "-"), "=")
			switch name {
			case "plan", "node", "report":
				return fmt.Errorf("-%s is set by remote itself; remove it from the command options", name)
			case "idmap":
				if !hasVal {
					if i+1 >= len(cfg.Args) {
						return errors.New("-idmap needs a file")
					}
					i++
					val = cfg.Args[i]
				}
				if _, err := os.Stat(val); err != nil {
					return fmt.Errorf("-idmap: %w", err)
				}
				r.idmapFile = val
				continue
			}
		}
		r.args = append(r.args, a)
	}
	return nil
}

// Per-node file names: nodes sharing a home directory never collide.
func (r *runner) remotePlan(n *node) string {
	return r.cfg.RemoteDir + "/plan-" + r.runID + "-n" + strconv.Itoa(n.idx) + ".json"
}
func (r *runner) remoteIDMap(n *node) string {
	return r.cfg.RemoteDir + "/idmap-" + r.runID + "-n" + strconv.Itoa(n.idx) + ".txt"
}
func (r *runner) remoteReport(label string) string {
	return r.cfg.RemoteDir + "/report-" + r.runID + "-" + label + ".json"
}

// prepare detects the platform, makes sure the right nexus-nas version is there,
// probes the paths and uploads plan/idmap files.
func (r *runner) prepare(ctx context.Context, n *node) error {
	m, _ := r.targetMu.LoadOrStore(n.host.Target, &sync.Mutex{})
	m.(*sync.Mutex).Lock()
	defer m.(*sync.Mutex).Unlock()
	s := r.cfg.SSH
	n.plat = Platform{OS: n.host.OS, Arch: n.host.Arch}
	if n.plat.OS == "" || n.plat.Arch == "" {
		p, err := Detect(ctx, s, n.host.Target)
		if err != nil {
			return err
		}
		n.plat = p
	}
	if _, code, err := s.Output(ctx, n.host.Target, n.plat.MkdirCmd(r.cfg.RemoteDir)); err != nil || code != 0 {
		return fmt.Errorf("create %s: exit %d %v", r.cfg.RemoteDir, code, err)
	}
	want := fmt.Sprintf("%s %s/%s", engine.Version, n.plat.OS, n.plat.Arch)
	if n.host.Bin != "" {
		n.exec = n.plat.Quote(n.host.Bin)
	} else {
		name := binaryName(n.plat)
		n.exec = n.plat.Exec(r.cfg.RemoteDir + "/" + name)
		local, err := r.findBinary(n.plat)
		if err != nil {
			return err
		}
		sum, err := engine.FileSHA256(local)
		if err != nil {
			return err
		}
		// same version string is not enough: rebuilt binaries must match exactly
		if v, _, _ := s.Output(ctx, n.host.Target, n.exec+" version -hash"); versionOf(v) != want+" sha256:"+sum {
			if err := s.Put(ctx, n.host.Target, local, r.cfg.RemoteDir+"/"+name); err != nil {
				return err
			}
			if !n.plat.Windows() {
				s.Output(ctx, n.host.Target, "chmod 755 "+quoteUnix(r.cfg.RemoteDir+"/"+name))
			}
			r.out.line(n.label, "uploaded "+name)
		}
	}
	v, code, err := s.Output(ctx, n.host.Target, n.exec+" version")
	if err != nil || code != 0 {
		return fmt.Errorf("run %s: exit %d %v", n.exec, code, err)
	}
	if versionOf(v) != want {
		return fmt.Errorf("version mismatch: remote reports %q, need %q", strings.TrimSpace(v), engine.Tool+" "+want)
	}

	probe := []string{"probe", "-json"}
	if hasFlag(r.args, "acl") {
		probe = append(probe, "-acl")
	}
	probe = append(probe, n.src, n.dst)
	pj, code, err := s.Output(ctx, n.host.Target, n.exec+" "+n.plat.Join(probe))
	if err != nil {
		return err
	}
	n.probe = &engine.ProbeResult{}
	if err := json.Unmarshal([]byte(pj), n.probe); err != nil {
		return fmt.Errorf("probe: exit %d, bad output %q", code, strings.TrimSpace(pj))
	}
	if !n.probe.Src.OK {
		return fmt.Errorf("source %s: %s", n.src, n.probe.Src.Error)
	}
	if r.cfg.Command != "verify" && !n.probe.Dst.OK {
		return fmt.Errorf("target %s: %s", n.dst, n.probe.Dst.Error)
	}
	if r.cfg.Command == "verify" && !n.probe.Dst.Exists {
		return fmt.Errorf("target %s does not exist", n.dst)
	}
	if r.plan != nil {
		if err := s.Put(ctx, n.host.Target, r.cfg.PlanFile, r.remotePlan(n)); err != nil {
			return err
		}
	}
	if r.idmapFile != "" {
		if err := s.Put(ctx, n.host.Target, r.idmapFile, r.remoteIDMap(n)); err != nil {
			return err
		}
	}
	return nil
}

// versionOf strips the program name from "nexus-nas version" output. A binary
// installed under its old name (bin=.../fsmig) reports itself as "fsmig ...".
func versionOf(out string) string {
	out = strings.TrimSpace(out)
	for _, t := range []string{engine.Tool, engine.LegacyTool} {
		if v, ok := strings.CutPrefix(out, t+" "); ok {
			return v
		}
	}
	return out
}

func binaryName(p Platform) string {
	ext := ""
	if p.Windows() {
		ext = ".exe"
	}
	return fmt.Sprintf("%s-%s-%s-%s%s", engine.Tool, engine.Version, p.OS, p.Arch, ext)
}

// findBinary locates the local build for a remote platform: this executable
// when the platform matches, otherwise nexus-nas-VERSION-OS-ARCH in -bin-dir,
// next to this executable, or in ./dist.
func (r *runner) findBinary(p Platform) (string, error) {
	exe, _ := os.Executable()
	name := binaryName(p)
	legacy := engine.LegacyTool + strings.TrimPrefix(name, engine.Tool)
	if r.cfg.BinDir != "" { // an explicit -bin-dir wins
		for _, n := range []string{name, legacy, engine.Tool, engine.LegacyTool} {
			f := filepath.Join(r.cfg.BinDir, n)
			if (n == engine.Tool || n == engine.LegacyTool) && (p.OS != runtime.GOOS || p.Arch != runtime.GOARCH) {
				continue
			}
			if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() {
				return f, nil
			}
		}
	}
	if p.OS == runtime.GOOS && p.Arch == runtime.GOARCH && exe != "" {
		return exe, nil
	}
	var dirs []string
	if r.cfg.BinDir != "" {
		dirs = append(dirs, r.cfg.BinDir)
	}
	if exe != "" {
		d := filepath.Dir(exe)
		dirs = append(dirs, d, filepath.Join(d, "dist"), filepath.Join(d, "..", "share", engine.Tool, "dist"),
			filepath.Join(d, "..", "share", engine.LegacyTool, "dist"))
	}
	dirs = append(dirs, "dist")
	for _, d := range dirs {
		for _, n := range []string{name, legacy} {
			f := filepath.Join(d, n)
			if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() {
				return f, nil
			}
		}
	}
	return "", fmt.Errorf("no local binary %s for %s/%s (searched %s; build with ./build.sh or pass -bin-dir)",
		name, p.OS, p.Arch, strings.Join(dirs, ", "))
}

func (r *runner) commandLine(n *node, cmd string, withPlan bool, label string) string {
	a := []string{cmd}
	a = append(a, r.args...)
	if r.idmapFile != "" {
		a = append(a, "-idmap", r.remoteIDMap(n))
	}
	if withPlan {
		a = append(a, "-plan", r.remotePlan(n), "-node", strconv.Itoa(n.idx))
	}
	a = append(a, "-report", r.remoteReport(label), "-progress", r.cfg.Progress.String(), n.src, n.dst)
	return n.exec + " " + n.plat.Join(a)
}

// runNode runs the command (restartable, so retries resume where the last
// attempt stopped), streams output and fetches the node's report.
func (r *runner) runNode(ctx context.Context, n *node, cmd string, withPlan bool, label string) {
	logf, err := os.Create(filepath.Join(r.cfg.OutDir, label+".log"))
	if err != nil {
		n.runErr = err
		return
	}
	defer logf.Close()
	line := r.commandLine(n, cmd, withPlan, label)
	fmt.Fprintf(logf, "# %s: %s\n", n.host.Target, line)
	stdout := &lineWriter{p: r.out, prefix: label, log: logf}
	stderr := &lineWriter{p: r.out, prefix: label, log: logf}
	start := time.Now()
	for {
		n.attempts++
		n.exit, n.runErr = r.cfg.SSH.Run(ctx, n.host.Target, line, stdout, stderr)
		stdout.flush()
		stderr.flush()
		if ctx.Err() != nil || !retryable(n.exit, n.runErr) || n.attempts > r.cfg.Retries {
			break
		}
		r.out.line(label, fmt.Sprintf("exit %d; retrying in %s (attempt %d of %d) — completed files are skipped",
			n.exit, r.cfg.RetryWait, n.attempts+1, r.cfg.Retries+1))
		select {
		case <-time.After(r.cfg.RetryWait):
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
	}
	n.elapsed = time.Since(start)
	if ctx.Err() != nil {
		return
	}
	local := filepath.Join(r.cfg.OutDir, "report-"+label+".json")
	if err := r.cfg.SSH.Get(context.Background(), n.host.Target, r.remoteReport(label), local); err != nil {
		r.out.line(label, "could not fetch report: "+err.Error())
		return
	}
	b, err := os.ReadFile(local)
	if err == nil {
		s := &engine.Summary{}
		if json.Unmarshal(b, s) == nil {
			n.sum = s
		}
	}
}

// Exit 2 (verify differences), 3 (usage) and 5 (time limit) won't change on a retry.
func retryable(code int, err error) bool {
	return err != nil || (code != 0 && code != 2 && code != 3 && code != ExitTimeLimit)
}

func allFinished(nodes []*node) bool {
	for _, n := range nodes {
		if n.runErr != nil || (n.exit != 0 && n.exit != 1) {
			return false
		}
	}
	return true
}

func exitCode(nodes []*node, final *node) int {
	all := nodes
	if final != nil {
		all = append(append([]*node(nil), nodes...), final)
	}
	code, timeUp := 0, false
	for _, n := range all {
		c := n.exit
		if n.runErr != nil || c == sshFailure || c < 0 || c == 130 || c == 3 {
			return ExitNodeFailure
		}
		switch c {
		case ExitTimeLimit:
			timeUp = true
		case 1:
			code = 1
		case 2:
			if code == 0 {
				code = 2
			}
		}
	}
	if timeUp {
		return ExitTimeLimit
	}
	return code
}

func (r *runner) combine(nodes []*node, final *node, start time.Time) *engine.Summary {
	host, _ := os.Hostname()
	end := time.Now()
	s := &engine.Summary{Tool: engine.Tool, Title: r.cfg.ReportTitle, Version: engine.Version, Command: r.cfg.Command,
		Host: fmt.Sprintf("%s (controller, %d nodes)", host, len(nodes)), Platform: "remote",
		Source: r.cfg.Src, Target: r.cfg.Dst, Start: start, End: end, Seconds: end.Sub(start).Seconds(),
		Counters: map[string]int64{}, Options: map[string]string{"nodes": fmt.Sprint(len(nodes)),
			"plan": r.cfg.PlanFile, "args": strings.Join(r.cfg.Args, " "), "run_id": r.runID}}
	worst := "ok"
	add := func(n *node, count bool) {
		st := nodeStatus(n)
		s.Notes = append(s.Notes, fmt.Sprintf("%s %s: %s (%s, %d attempt(s))", n.label, n.host.Target, st,
			n.elapsed.Round(time.Second), n.attempts))
		nr := engine.NodeResult{Label: n.label, Host: n.host.Target, Status: st, Seconds: n.elapsed.Seconds(),
			Attempts: n.attempts, Final: !count}
		if n.plat.OS != "" {
			nr.Platform = n.plat.OS + "/" + n.plat.Arch
		}
		if n.sum != nil {
			nr.Counters = n.sum.Counters
			for _, w := range n.sum.Warnings {
				w.Path = n.label + ":" + w.Path
				s.Warnings = append(s.Warnings, w)
			}
		}
		s.Nodes = append(s.Nodes, nr)
		if st != "ok" && worst == "ok" || strings.HasPrefix(st, "failed") {
			worst = st
		}
		if n.sum == nil {
			return
		}
		if count {
			for k, v := range n.sum.Counters {
				s.Counters[k] += v
			}
		} else {
			s.Counters["final_sync_copied"] += n.sum.Counters["copied"]
			s.Counters["errors"] += n.sum.Counters["errors"]
		}
		for _, e := range n.sum.Errors {
			e.Path = n.label + ":" + e.Path
			s.Errors = append(s.Errors, e)
		}
		for _, d := range n.sum.Diffs {
			d.Path = n.label + ":" + d.Path
			s.Diffs = append(s.Diffs, d)
		}
		s.Truncated = s.Truncated || n.sum.Truncated
	}
	for _, n := range nodes {
		add(n, true)
	}
	if final != nil {
		add(final, false)
	}
	switch {
	case strings.HasPrefix(worst, "failed"):
		s.Status = "node failure"
	case s.Counters["errors"] > 0:
		s.Status = "completed with errors"
	case r.cfg.Command == "verify" && s.Counters["mismatches"]+s.Counters["missing_in_target"]+s.Counters["extra_in_target"] > 0:
		s.Status = "differences found"
	default:
		s.Status = "ok"
	}
	return s
}

func nodeStatus(n *node) string {
	switch {
	case n.runErr != nil:
		return "failed: " + n.runErr.Error()
	case n.exit == sshFailure:
		return "failed: ssh connection"
	case n.exit != 0 && n.sum != nil:
		return n.sum.Status
	case n.exit != 0:
		return fmt.Sprintf("failed: exit %d", n.exit)
	case n.sum != nil:
		return n.sum.Status
	}
	return "ok"
}

func (r *runner) printChecks(nodes []*node) bool {
	tw := tabwriter.NewWriter(r.cfg.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NODE\tHOST\tPLATFORM\tPRIVILEGED\tSOURCE\tTARGET\tSTATUS")
	ok := true
	for _, n := range nodes {
		st := "ready"
		if n.prepErr != nil {
			st, ok = "ERROR: "+n.prepErr.Error(), false
		}
		priv := "-"
		if n.probe != nil {
			priv = fmt.Sprint(n.probe.Privileged)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s/%s\t%s\t%s\t%s\t%s\n", n.label, n.host.Target, or(n.plat.OS, "?"), or(n.plat.Arch, "?"),
			priv, n.src, n.dst, st)
	}
	tw.Flush()
	for _, n := range nodes {
		if n.probe != nil {
			for _, note := range n.probe.Notes {
				r.out.line(n.label, "note: "+note)
			}
		}
	}
	return ok
}

func (r *runner) printTable(nodes []*node, final *node) {
	fmt.Fprintln(r.cfg.Stdout)
	tw := tabwriter.NewWriter(r.cfg.Stdout, 2, 4, 2, ' ', tabwriter.AlignRight)
	cnt := "copied"
	if r.cfg.Command == "verify" {
		cnt = "verified"
	}
	fmt.Fprintf(tw, "NODE\tHOST\tSTATUS\tELAPSED\tSCANNED\t%s\tBYTES\tERRORS\t\n", strings.ToUpper(cnt))
	all := nodes
	if final != nil {
		all = append(append([]*node(nil), nodes...), final)
	}
	for _, n := range all {
		var scanned, c, b, e int64
		if n.sum != nil {
			k := n.sum.Counters
			scanned = k["dirs"] + k["files"] + k["symlinks"] + k["special"]
			c, e = k[cnt], k["errors"]
			b = k["copied_bytes"]
			if cnt == "verified" {
				b = k["data_bytes_compared"]
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t\n", n.label, n.host.Target, nodeStatus(n),
			n.elapsed.Round(100*time.Millisecond), engine.Commas(scanned), engine.Commas(c), engine.HumanBytes(b), engine.Commas(e))
	}
	tw.Flush()
}

// ---- helpers ----

func each(nodes []*node, f func(*node)) {
	var wg sync.WaitGroup
	for _, n := range nodes {
		wg.Add(1)
		go func(n *node) { defer wg.Done(); f(n) }(n)
	}
	wg.Wait()
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func hasFlag(args []string, name string) bool {
	for _, a := range args {
		n, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if strings.HasPrefix(a, "-") && n == name {
			return true
		}
	}
	return false
}

type printer struct {
	mu sync.Mutex
	w  io.Writer
}

func (p *printer) say(format string, a ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprintf(p.w, format+"\n", a...)
}

func (p *printer) line(prefix, s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprintf(p.w, "[%s] %s\n", prefix, s)
}

// lineWriter prefixes complete lines with the node label and tees them to
// the node's log file.
type lineWriter struct {
	p      *printer
	prefix string
	log    io.Writer
	mu     sync.Mutex
	buf    bytes.Buffer
}

func (w *lineWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(b)
	for {
		i := bytes.IndexByte(w.buf.Bytes(), '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(w.buf.Next(i+1)), "\r\n")
		w.emit(line)
	}
	return len(b), nil
}

func (w *lineWriter) emit(line string) {
	// preflight notes were already shown in the check table
	if !strings.HasPrefix(line, "note") {
		w.p.line(w.prefix, line)
	}
	fmt.Fprintln(w.log, line)
}

func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.buf.Len() > 0 {
		w.emit(strings.TrimRight(w.buf.String(), "\r\n"))
		w.buf.Reset()
	}
}
