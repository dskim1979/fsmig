// MAKUS NEXUS NAS (nexus-nas, formerly fsmig) — cross-platform file system migration tool (scan / copy / sync / verify).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"fsmig/internal/engine"
	"fsmig/internal/remote"
)

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

const usageText = `MAKUS NEXUS NAS (nexus-nas) %s — file system migration tool (Unix / Windows)

usage:
  nexus-nas scan   [options] SOURCE
  nexus-nas copy   [options] SOURCE TARGET     baseline copy (restartable)
  nexus-nas sync   [options] SOURCE TARGET     incremental update after copy
  nexus-nas verify [options] SOURCE TARGET     compare target with source
  nexus-nas remote [remote options] copy|sync|verify [options] SOURCE TARGET
  nexus-nas probe  [-json] [-acl] SOURCE [TARGET]   check paths and privileges on this host
  nexus-nas report [-title T] IN.json OUT.html      turn a JSON report into the HTML report
  nexus-nas version

SOURCE/TARGET are directories: local paths, NFS mounts (/mnt/src),
or SMB shares (\\server\share\dir on Windows).

common options:
  -parallel N         concurrent workers (default CPUs x 2, 8-64; here %d)
  -exclude GLOB       skip matching entries, repeatable ("*.tmp", "logs/2020/*", "cache/")
  -log FILE           write per-file log
  -report FILE        write report: .html (Korean, for people) or .json (for scripts)
  -report-title TEXT  title shown at the top of the report, e.g. "1차 이관 - 영업팀 NAS"
  -progress DUR       progress interval, 0 = off (default 10s)
  -v                  print every action / difference

throttling and time limits (all commands; nexus-nas remote passes them to every node):
  -bwlimit RATE       bytes/s per process, e.g. 200M (not scan)
  -files-per-sec N    entries visited per second (protects NAS metadata performance)
  -schedule "RULES"   weekly QoS; first matching rule wins, rules separated by ';'
                      "Mon-Fri 08:00-19:00=100M/2000; 12:00-13:00=pause; *=0"
                      RATE = 100M (bytes/s) | 100M/2000 (+files/s) | /2000 | 0 (unlimited) | pause
                      days: Mon..Sun or 월..일, ranges/lists; times may cross midnight
  -stop-at HH:MM      stop cleanly at this local time ("YYYY-MM-DD HH:MM" also ok)
  -max-time DUR       stop cleanly after this long (e.g. 8h); rerun to continue

file names (scan, copy, sync, verify; nexus-nas remote passes it to every node):
  -name-charset CS    source names are in CS (cp949, also accepted as euc-kr):
                      create them on the target as UTF-8. Names already in UTF-8
                      stay as they are; the source is only read. Use the same
                      value for every copy, sync and verify of one migration.
                      scan with it to list names that cannot be converted, get
                      longer than 255 bytes, or collide after conversion.
                      SMB sources: mount with "mount -t cifs -o iocharset=utf8"
                      instead; names then already arrive as UTF-8.

copy, sync:
  -acl                copy ACLs: Unix xattrs incl. POSIX/NFSv4 ACLs; Windows owner/DACL/SACL
  -ads                copy NTFS alternate data streams (Windows)
  -noperm             don't preserve mode/ownership/attributes (cross-protocol targets)
  -noowner            don't preserve uid/gid even when running as root
  -preserve-atime     restore source access times after reading (this writes to
                      the source and changes its ctime; mount it ro,noatime instead
                      when the source must stay untouched)
  -mtime-window DUR   treat mtimes within DUR as equal (e.g. 2s for FAT/some SMB)
  -dry-run            show what would change, change nothing
  -idmap FILE         translate owners: uid/gid (incl. POSIX ACL entries) and Windows
                      SIDs (owner, group, every ACE), with fallback owner/group
  -plan FILE -node K  distributed run: handle only node K's share (see scan -plan-nodes)
sync only:
  -delete             remove target entries that no longer exist in source
  -nodata             reconcile metadata/ACLs only, never copy file contents
  -checksum           also compare contents of files whose size and mtime match,
                      and recopy those that differ (fixes "data" from verify -data;
                      reads both sides fully, as slow as verify -data)

verify:
  -data               compare file contents byte-by-byte (default: metadata only)
  -acl, -ads, -noperm, -noowner, -mtime-window, -preserve-atime   as above
  -noextra            don't report entries that exist only in target
  -idmap, -plan/-node                                             as above

scan:
  -index FILE         write a gzipped JSON-lines catalog of every entry
  -top N              size of top lists (default 20)
  -plan-nodes N       build a distributed plan balancing subtrees over N hosts
  -plan-depth D       split at this depth below SOURCE (default 1)
  -plan FILE          where to write the plan (default plan.json)
  scan also reports names that break on Windows/SMB (case-only collisions,
  reserved names, invalid characters).

remote (run on many hosts over ssh; uses your ssh config, keys and known_hosts):
  -hosts FILE|LIST    hosts file (one ssh target per plan node, optional src= dst= os= arch= bin=)
                      or a comma-separated list: user@a,user@b
  -plan FILE          plan from 'nexus-nas scan -plan-nodes N' (required for more than one host)
  -check              only detect, deploy and check every host, then stop
  -retries N          rerun a failed node N times; copies resume (default 2)
  -retry-wait DUR     pause between attempts (default 15s)
  -no-final-sync      skip the final single-host sync after a distributed copy/sync
  -bin-dir DIR        where nexus-nas-VERSION-OS-ARCH binaries are (default: this binary for the
                      same platform, else next to it or ./dist)
  -out DIR            node logs and reports (default nexus-nas-run-TIMESTAMP)
  -report FILE        merged report (.json or .html) with a per-node table
  -report-title TEXT  title shown at the top of the report
  -progress DUR       remote progress interval (default 15s)
  -remote-dir DIR     working dir on hosts for binary, plan, reports (default ~/.nexus-nas)
  -ssh CMD, -scp CMD  client programs (default ssh, scp)
  -ssh-opt "OPTS"     extra options for ssh and scp, repeatable ("-o Port=2222", "-i key")

exit status: 0 ok, 1 errors, 2 differences found (verify), 3 usage, 4 remote node failure,
             5 stopped by -stop-at/-max-time (rerun to continue), 130 interrupted
`

func defaultParallel() int {
	n := runtime.NumCPU() * 2
	if n < 8 {
		n = 8
	}
	if n > 64 {
		n = 64
	}
	return n
}

// invokedAs returns the program name for the version line. Scripts written for
// fsmig (up to 1.3.0) parse "fsmig VERSION OS/ARCH", so a copy or link that
// keeps the old name keeps answering with it.
func invokedAs(arg0 string) string {
	base := arg0[strings.LastIndexAny(arg0, `/\`)+1:]
	if strings.HasPrefix(strings.ToLower(base), engine.LegacyTool) {
		return engine.LegacyTool
	}
	return engine.Tool
}

func usage() { fmt.Fprintf(os.Stderr, usageText, engine.Version, defaultParallel()) }

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 {
		usage()
		return 3
	}
	cmd := args[0]
	switch cmd {
	case "version", "-version", "--version":
		line := fmt.Sprintf("%s %s %s/%s", invokedAs(os.Args[0]), engine.Version, runtime.GOOS, runtime.GOARCH)
		if len(args) > 1 && strings.TrimLeft(args[1], "-") == "hash" {
			exe, err := os.Executable()
			h, herr := engine.FileSHA256(exe)
			if err != nil || herr != nil {
				fmt.Fprintln(os.Stderr, "nexus-nas: cannot hash own binary:", err, herr)
				return 1
			}
			line += " sha256:" + h
		}
		fmt.Println(line)
		return 0
	case "help", "-h", "-help", "--help":
		usage()
		return 0
	case "remote":
		return runRemote(args[1:])
	case "probe":
		return runProbe(args[1:])
	case "report":
		return runReport(args[1:])
	case "scan", "copy", "sync", "verify":
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		usage()
		return 3
	}

	opt := &engine.Options{Command: cmd}
	var excludes multiFlag
	var noOwner bool
	var bw, idmapFile, planFile, schedule, stopAt string
	var filesPerSec int64
	var maxTime time.Duration
	node := -1
	fl := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fl.Usage = usage
	fl.IntVar(&opt.Parallel, "parallel", defaultParallel(), "")
	fl.Var(&excludes, "exclude", "")
	fl.StringVar(&opt.LogFile, "log", "", "")
	fl.StringVar(&opt.Report, "report", "", "")
	fl.StringVar(&opt.ReportTitle, "report-title", "", "")
	fl.DurationVar(&opt.Progress, "progress", 10*time.Second, "")
	fl.BoolVar(&opt.Verbose, "v", false, "")
	fl.Int64Var(&filesPerSec, "files-per-sec", 0, "")
	fl.StringVar(&schedule, "schedule", "", "")
	fl.StringVar(&stopAt, "stop-at", "", "")
	fl.DurationVar(&maxTime, "max-time", 0, "")
	fl.StringVar(&opt.NameCharset, "name-charset", "", "")
	if cmd != "scan" {
		fl.BoolVar(&opt.ACL, "acl", false, "")
		fl.BoolVar(&opt.ADS, "ads", false, "")
		fl.BoolVar(&opt.NoPerm, "noperm", false, "")
		fl.BoolVar(&noOwner, "noowner", false, "")
		fl.BoolVar(&opt.Atime, "preserve-atime", false, "")
		fl.DurationVar(&opt.Window, "mtime-window", 0, "")
		fl.StringVar(&bw, "bwlimit", "", "")
		fl.StringVar(&idmapFile, "idmap", "", "")
		fl.StringVar(&planFile, "plan", "", "")
		fl.IntVar(&node, "node", -1, "")
	}
	switch cmd {
	case "copy", "sync":
		fl.BoolVar(&opt.DryRun, "dry-run", false, "")
		if cmd == "sync" {
			fl.BoolVar(&opt.Delete, "delete", false, "")
			fl.BoolVar(&opt.NoData, "nodata", false, "")
			fl.BoolVar(&opt.Checksum, "checksum", false, "")
		}
	case "verify":
		fl.BoolVar(&opt.Data, "data", false, "")
		fl.BoolVar(&opt.NoExtra, "noextra", false, "")
	case "scan":
		fl.StringVar(&opt.Index, "index", "", "")
		fl.IntVar(&opt.TopN, "top", 20, "")
		fl.IntVar(&opt.PlanN, "plan-nodes", 0, "")
		fl.IntVar(&opt.PlanD, "plan-depth", 1, "")
		fl.StringVar(&opt.PlanOut, "plan", "plan.json", "")
	}

	pos, err := parseInterleaved(fl, args[1:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 3
	}
	opt.Excludes = excludes
	needDst := cmd != "scan"
	want := 2
	if !needDst {
		want = 1
	}
	if len(pos) != want {
		fmt.Fprintf(os.Stderr, "%s: expected %d path argument(s), got %d\n\n", cmd, want, len(pos))
		usage()
		return 3
	}
	opt.Src = pos[0]
	if needDst {
		opt.Dst = pos[1]
	}
	if err := opt.Validate(needDst); err != nil {
		fmt.Fprintln(os.Stderr, "nexus-nas:", err)
		return 3
	}
	// Ownership: preserving needs privilege; comparing does not.
	if cmd == "verify" {
		opt.Owner = !noOwner
	} else {
		opt.Owner = !noOwner && engine.IsPrivileged()
	}

	if bw != "" {
		n, err := engine.ParseBytes(bw)
		if err != nil {
			fmt.Fprintln(os.Stderr, "nexus-nas: -bwlimit:", err)
			return 3
		}
		opt.BWLimit = n
	}
	var sched *engine.Schedule
	if schedule != "" {
		if sched, err = engine.ParseSchedule(schedule); err != nil {
			fmt.Fprintln(os.Stderr, "nexus-nas: -schedule:", err)
			return 3
		}
	}
	if filesPerSec < 0 {
		fmt.Fprintln(os.Stderr, "nexus-nas: -files-per-sec must be >= 0")
		return 3
	}
	var deadline time.Time
	if stopAt != "" {
		if deadline, err = engine.ParseStopAt(stopAt, time.Now()); err != nil {
			fmt.Fprintln(os.Stderr, "nexus-nas:", err)
			return 3
		}
	}
	if maxTime > 0 {
		if d := time.Now().Add(maxTime); deadline.IsZero() || d.Before(deadline) {
			deadline = d
		}
	}
	if idmapFile != "" {
		m, err := engine.LoadIDMap(idmapFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "nexus-nas: -idmap:", err)
			return 3
		}
		opt.IDMap = m
	}
	if planFile != "" || node >= 0 {
		if planFile == "" || node < 0 {
			fmt.Fprintln(os.Stderr, "nexus-nas: -plan and -node must be given together")
			return 3
		}
		p, err := engine.LoadPlan(planFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "nexus-nas:", err)
			return 3
		}
		if opt.Part, err = engine.NewPartition(p, node); err != nil {
			fmt.Fprintln(os.Stderr, "nexus-nas:", err)
			return 3
		}
	}
	if cmd == "scan" && opt.PlanN < 0 || opt.PlanD < 1 && opt.PlanN > 0 {
		fmt.Fprintln(os.Stderr, "nexus-nas: -plan-nodes must be >= 1 and -plan-depth >= 1")
		return 3
	}

	filter, err := engine.NewFilter(opt.Excludes)
	if err != nil {
		fmt.Fprintln(os.Stderr, "nexus-nas: bad -exclude pattern:", err)
		return 3
	}
	log, err := engine.NewLogger(opt.LogFile, opt.Verbose)
	if err != nil {
		fmt.Fprintln(os.Stderr, "nexus-nas:", err)
		return 3
	}
	defer log.Close()

	notes := engine.Preflight(opt)
	if opt.Part != nil && cmd != "verify" {
		notes = append(notes, "distributed run: when all nodes are done, run one final 'nexus-nas sync' without -plan to settle shared directory times")
	}
	for _, n := range notes {
		fmt.Fprintln(os.Stderr, "note:", n)
		log.Info("note: %s", n)
	}
	log.Info("start %s %q -> %q parallel=%d", cmd, opt.Src, opt.Dst, opt.Parallel)
	opt.QoS = engine.NewQoS(engine.Rates{BW: opt.BWLimit, Ops: filesPerSec}, sched, func(msg string) {
		fmt.Fprintln(os.Stderr, msg)
		log.Info("%s", msg)
	})
	opt.QoS.Current() // announce the rates in force at start
	if !deadline.IsZero() {
		msg := "stop at " + deadline.Format("2006-01-02 15:04:05") + " (rerun to continue)"
		fmt.Fprintln(os.Stderr, "note:", msg)
		log.Info("%s", msg)
	}

	// SIGPIPE: the ssh session of "nexus-nas remote" went away. Stop like on
	// Ctrl+C (in-flight temp files are removed) instead of dying mid-write.
	base := context.Background()
	if !deadline.IsZero() {
		var cancelDL context.CancelFunc
		base, cancelDL = context.WithDeadline(base, deadline)
		defer cancelDL()
	}
	ctx, cancel := signal.NotifyContext(base, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
	defer cancel()

	st := engine.NewStats()
	stop := make(chan struct{})
	go engine.Progress(cmd, st, opt.Progress, stop)
	start := time.Now()

	var scanRes *engine.ScanResult
	switch cmd {
	case "scan":
		s := engine.NewScanner(opt, st, log, filter)
		err = s.Run(ctx)
		scanRes = s.Result
	case "copy", "sync":
		err = engine.NewCopier(opt, st, log, filter).Run(ctx)
	case "verify":
		err = engine.NewVerifier(opt, st, log, filter).Run(ctx)
	}
	close(stop)

	timeUp := errors.Is(ctx.Err(), context.DeadlineExceeded)
	interrupted := ctx.Err() != nil && !timeUp
	switch {
	case timeUp:
		err = errors.New("time limit reached (-stop-at/-max-time); rerun the same command to continue")
	case interrupted:
		err = errors.New("interrupted")
	}
	sum := engine.BuildSummary(opt, st, log, scanRes, notes, start, err)
	sum.Print(os.Stdout)
	log.Info("end %s: %s", cmd, sum.Status)
	if opt.Report != "" {
		if rerr := sum.WriteReport(opt.Report); rerr != nil {
			fmt.Fprintln(os.Stderr, "nexus-nas: report:", rerr)
		} else {
			fmt.Println("report :", opt.Report)
		}
	}
	if cmd == "scan" && opt.PlanN > 0 && err == nil {
		fmt.Println("plan   :", opt.PlanOut)
	}
	switch {
	case timeUp:
		return 5
	case interrupted:
		return 130
	case err != nil:
		fmt.Fprintln(os.Stderr, "nexus-nas:", err)
		return 1
	case sum.Counters["errors"] > 0:
		return 1
	case cmd == "verify" && sum.Status != "ok":
		return 2
	}
	return 0
}

// parseInterleaved allows options before and after positional arguments.
func parseInterleaved(fl *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fl.Parse(args); err != nil {
			return nil, err
		}
		rest := fl.Args()
		if len(rest) == 0 {
			return pos, nil
		}
		if rest[0] == "--" {
			return append(pos, rest[1:]...), nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

func runProbe(args []string) int {
	fl := flag.NewFlagSet("probe", flag.ContinueOnError)
	asJSON := fl.Bool("json", false, "")
	acl := fl.Bool("acl", false, "")
	pos, err := parseInterleaved(fl, args)
	if err != nil || len(pos) < 1 || len(pos) > 2 {
		fmt.Fprintln(os.Stderr, "usage: nexus-nas probe [-json] [-acl] SOURCE [TARGET]")
		return 3
	}
	dst := ""
	if len(pos) == 2 {
		dst = pos[1]
	}
	r := engine.Probe(pos[0], dst, *acl)
	if *asJSON {
		json.NewEncoder(os.Stdout).Encode(r)
	} else {
		fmt.Printf("nexus-nas %s on %s (%s/%s), privileged: %v\n", r.Version, r.Host, r.OS, r.Arch, r.Privileged)
		for _, c := range []engine.PathCheck{r.Src, r.Dst} {
			if c.Path != "" {
				fmt.Printf("  %-40s ok=%v exists=%v writable=%v %s\n", c.Path, c.OK, c.Exists, c.Writable, c.Error)
			}
		}
		for _, n := range r.Notes {
			fmt.Println("  note:", n)
		}
	}
	if !r.Src.OK || (dst != "" && !r.Dst.OK) {
		return 1
	}
	return 0
}

func runRemote(args []string) int {
	cfg := &remote.Config{SSH: &remote.SSH{}}
	var hosts string
	var sshOpts multiFlag
	var noFinal bool
	fl := flag.NewFlagSet("remote", flag.ContinueOnError)
	fl.Usage = usage
	fl.StringVar(&hosts, "hosts", "", "")
	fl.StringVar(&cfg.PlanFile, "plan", "", "")
	fl.BoolVar(&cfg.CheckOnly, "check", false, "")
	fl.IntVar(&cfg.Retries, "retries", 2, "")
	fl.DurationVar(&cfg.RetryWait, "retry-wait", 15*time.Second, "")
	fl.BoolVar(&noFinal, "no-final-sync", false, "")
	fl.StringVar(&cfg.BinDir, "bin-dir", "", "")
	fl.StringVar(&cfg.OutDir, "out", "", "")
	fl.StringVar(&cfg.Report, "report", "", "")
	fl.StringVar(&cfg.ReportTitle, "report-title", "", "")
	fl.DurationVar(&cfg.Progress, "progress", 15*time.Second, "")
	fl.StringVar(&cfg.SSH.SSHCmd, "ssh", "ssh", "")
	fl.StringVar(&cfg.SSH.SCPCmd, "scp", "scp", "")
	fl.Var(&sshOpts, "ssh-opt", "")
	fl.StringVar(&cfg.RemoteDir, "remote-dir", ".nexus-nas", "")
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 3
	}
	rest := fl.Args()
	if hosts == "" || len(rest) < 3 {
		fmt.Fprintln(os.Stderr, "usage: nexus-nas remote -hosts FILE [-plan plan.json] [remote options] copy|sync|verify [options] SOURCE TARGET")
		return 3
	}
	if cfg.Progress <= 0 {
		cfg.Progress = 15 * time.Second // remote processes notice a lost ssh session when they print
	}
	for _, o := range sshOpts {
		cfg.SSH.Opts = append(cfg.SSH.Opts, strings.Fields(o)...)
	}
	h, err := remote.ParseHosts(hosts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "nexus-nas remote: -hosts:", err)
		return 3
	}
	cfg.Hosts = h
	cfg.FinalSync = !noFinal
	cfg.Command = rest[0]
	cfg.Src, cfg.Dst = rest[len(rest)-2], rest[len(rest)-1]
	cfg.Args = rest[1 : len(rest)-2]

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return remote.Run(ctx, cfg)
}

// runReport converts a JSON report (from -report x.json, a remote node, or
// nexus-nas-run-*/summary.json) into the HTML report, or re-titles it.
func runReport(args []string) int {
	fl := flag.NewFlagSet("report", flag.ContinueOnError)
	fl.Usage = usage
	title := fl.String("title", "", "")
	pos, err := parseInterleaved(fl, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 3
	}
	if len(pos) != 2 {
		fmt.Fprintln(os.Stderr, "usage: nexus-nas report [-title TEXT] IN.json OUT.html|OUT.json")
		return 3
	}
	sum, err := engine.LoadSummary(pos[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "nexus-nas report:", err)
		return 1
	}
	if *title != "" {
		sum.Title = *title
	}
	if err := sum.WriteReport(pos[1]); err != nil {
		fmt.Fprintln(os.Stderr, "nexus-nas report:", err)
		return 1
	}
	fmt.Println("report :", pos[1])
	return 0
}
