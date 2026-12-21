package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"
)

var Version = "1.4.0"

const (
	// Product is the brand name shown in reports.
	Product = "MAKUS NEXUS NAS"
	// Tool is the executable name; it is also written to plans and JSON reports.
	Tool = "nexus-nas"
	// LegacyTool is the name used up to 1.3.0. Plans, JSON reports, binaries
	// and temp files carrying it are still accepted.
	LegacyTool = "fsmig"
)

// Summary is the machine-readable result of a run.
type Summary struct {
	Tool      string            `json:"tool"`
	Title     string            `json:"title,omitempty"`
	Version   string            `json:"version"`
	Command   string            `json:"command"`
	Host      string            `json:"host"`
	Platform  string            `json:"platform"`
	Source    string            `json:"source"`
	Target    string            `json:"target,omitempty"`
	Start     time.Time         `json:"start"`
	End       time.Time         `json:"end"`
	Seconds   float64           `json:"elapsed_seconds"`
	Status    string            `json:"status"`
	Counters  map[string]int64  `json:"counters"`
	Options   map[string]string `json:"options"`
	Notes     []string          `json:"notes,omitempty"`
	Scan      *ScanResult       `json:"scan,omitempty"`
	Diffs     []Record          `json:"differences,omitempty"`
	Errors    []Record          `json:"errors,omitempty"`
	Warnings  []Record          `json:"warnings_list,omitempty"`
	Renames   []Record          `json:"renamed_names,omitempty"` // -name-charset: path = target name, detail = source name
	Nodes     []NodeResult      `json:"nodes,omitempty"`
	Truncated bool              `json:"records_truncated,omitempty"`
}

// NodeResult is one host's part of a remote (multi-node) run.
type NodeResult struct {
	Label    string           `json:"label"`
	Host     string           `json:"host"`
	Platform string           `json:"platform,omitempty"`
	Status   string           `json:"status"`
	Seconds  float64          `json:"elapsed_seconds"`
	Attempts int              `json:"attempts"`
	Final    bool             `json:"final_sync,omitempty"`
	Counters map[string]int64 `json:"counters,omitempty"`
}

func BuildSummary(opt *Options, st *Stats, log *Logger, scan *ScanResult, notes []string, start time.Time, runErr error) *Summary {
	host, _ := os.Hostname()
	end := time.Now()
	s := &Summary{Tool: Tool, Title: opt.ReportTitle, Version: Version, Command: opt.Command, Host: host,
		Platform: runtime.GOOS + "/" + runtime.GOARCH, Source: opt.Src, Target: opt.Dst,
		Start: start, End: end, Seconds: end.Sub(start).Seconds(), Scan: scan, Notes: notes}
	c := map[string]int64{
		"dirs": st.Dirs.Load(), "files": st.Files.Load(), "symlinks": st.Symlinks.Load(),
		"special": st.Others.Load(), "source_bytes": st.SourceBytes.Load(),
		"excluded": st.Excluded.Load(), "errors": st.Errors.Load(), "warnings": st.Warnings.Load(),
	}
	if n := st.CaseCollisions.Load(); n > 0 || opt.Command == "scan" {
		c["case_collisions"] = n
	}
	if opt.Command == "scan" {
		c["windows_incompatible_names"] = st.BadNames.Load()
		c["non_utf8_names"] = st.NonUTF8.Load()
	}
	if opt.nameConv != nil && opt.Command != "verify" {
		c["names_converted"] = st.Renamed.Load()
		c["name_problems"] = st.NameProblems.Load()
	}
	switch opt.Command {
	case "copy", "sync":
		c["copied"] = st.Copied.Load()
		c["copied_bytes"] = st.CopiedBytes.Load()
		c["dirs_created"] = st.DirsCreated.Load()
		c["unchanged"] = st.Skipped.Load()
		c["metadata_updated"] = st.MetaUpdated.Load()
		c["hardlinked"] = st.Linked.Load()
		c["deleted"] = st.Deleted.Load()
	case "verify":
		c["verified"] = st.Verified.Load()
		c["mismatches"] = st.Mismatches.Load()
		c["missing_in_target"] = st.Missing.Load()
		c["extra_in_target"] = st.Extra.Load()
		c["data_bytes_compared"] = st.DataBytesCompared.Load()
	}
	s.Counters = c
	s.Options = map[string]string{
		"parallel": fmt.Sprint(opt.Parallel), "exclude": strings.Join(opt.Excludes, " "),
		"acl": fmt.Sprint(opt.ACL), "ads": fmt.Sprint(opt.ADS), "owner": fmt.Sprint(opt.Owner),
		"noperm": fmt.Sprint(opt.NoPerm), "delete": fmt.Sprint(opt.Delete), "nodata": fmt.Sprint(opt.NoData),
		"dry_run": fmt.Sprint(opt.DryRun), "data": fmt.Sprint(opt.Data), "checksum": fmt.Sprint(opt.Checksum),
		"mtime_window": opt.Window.String(), "bwlimit": humanBytes(opt.BWLimit) + "/s",
	}
	if opt.nameConv != nil {
		s.Options["name_charset"] = opt.nameConv.Charset + " -> utf-8"
	}
	if opt.IDMap != nil {
		s.Options["idmap_rules"] = fmt.Sprint(opt.IDMap.Rules)
	}
	if opt.Part != nil {
		s.Options["plan"] = fmt.Sprintf("node %d of %d (depth %d)", opt.Part.node, opt.Part.plan.Nodes, opt.Part.plan.Depth)
	}
	log.mu.Lock()
	s.Diffs = append([]Record(nil), log.diffs...)
	s.Errors = append([]Record(nil), log.errs...)
	s.Warnings = append([]Record(nil), log.warns...)
	s.Renames = append([]Record(nil), log.renames...)
	s.Truncated = log.errsTrunc || log.diffTrunc || log.warnTrunc || log.renTrunc
	log.mu.Unlock()

	switch {
	case runErr != nil:
		s.Status = "aborted: " + runErr.Error()
	case st.Errors.Load() > 0:
		s.Status = "completed with errors"
	case opt.Command == "verify" && st.Mismatches.Load()+st.Missing.Load()+st.Extra.Load() > 0:
		s.Status = "differences found"
	default:
		s.Status = "ok"
	}
	return s
}

func (s *Summary) Print(w io.Writer) {
	fmt.Fprintf(w, "\n== %s %s: %s ==\n", Tool, s.Command, s.Status)
	fmt.Fprintf(w, "source : %s\n", s.Source)
	if s.Target != "" {
		fmt.Fprintf(w, "target : %s\n", s.Target)
	}
	el := time.Duration(s.Seconds * float64(time.Second)).Round(time.Millisecond)
	fmt.Fprintf(w, "elapsed: %s\n", el)
	c := s.Counters
	fmt.Fprintf(w, "scanned: %s dirs, %s files (%s), %s symlinks, %s special, %s excluded\n",
		commas(c["dirs"]), commas(c["files"]), humanBytes(c["source_bytes"]), commas(c["symlinks"]),
		commas(c["special"]), commas(c["excluded"]))
	switch s.Command {
	case "copy", "sync":
		rate := ""
		if s.Seconds > 0 {
			rate = fmt.Sprintf(", %s/s", humanBytes(int64(float64(c["copied_bytes"])/s.Seconds)))
		}
		fmt.Fprintf(w, "copied : %s entries (%s%s), %s dirs created, %s hardlinked\n",
			commas(c["copied"]), humanBytes(c["copied_bytes"]), rate, commas(c["dirs_created"]), commas(c["hardlinked"]))
		fmt.Fprintf(w, "other  : %s unchanged, %s metadata updated, %s deleted\n",
			commas(c["unchanged"]), commas(c["metadata_updated"]), commas(c["deleted"]))
	case "verify":
		fmt.Fprintf(w, "verify : %s ok, %s mismatched, %s missing in target, %s extra in target\n",
			commas(c["verified"]), commas(c["mismatches"]), commas(c["missing_in_target"]), commas(c["extra_in_target"]))
		if c["data_bytes_compared"] > 0 {
			fmt.Fprintf(w, "data   : %s compared byte-by-byte\n", humanBytes(c["data_bytes_compared"]))
		}
	case "scan":
		if s.Scan != nil {
			fmt.Fprintf(w, "\n%-16s %14s %12s\n", "size", "files", "bytes")
			for _, b := range s.Scan.SizeHistogram {
				fmt.Fprintf(w, "%-16s %14s %12s\n", b.Label, commas(b.Files), humanBytes(b.Bytes))
			}
			fmt.Fprintf(w, "\n%-16s %14s %12s\n", "modified", "files", "bytes")
			for _, b := range s.Scan.AgeHistogram {
				fmt.Fprintf(w, "%-16s %14s %12s\n", b.Label, commas(b.Files), humanBytes(b.Bytes))
			}
			fmt.Fprintf(w, "\ntop-level dirs by size:\n")
			for _, d := range s.Scan.TopDirs {
				fmt.Fprintf(w, "  %12s %12s files  %s\n", humanBytes(d.Bytes), commas(d.Files), d.Name)
			}
			fmt.Fprintf(w, "\nlargest files:\n")
			for i, f := range s.Scan.TopFiles {
				if i >= 10 {
					break
				}
				fmt.Fprintf(w, "  %12s  %s\n", humanBytes(f.Bytes), f.Name)
			}
			fmt.Fprintf(w, "\nmax depth %d, longest path %d chars, %s hardlinked, %s sparse, %s empty files\n",
				s.Scan.MaxDepth, s.Scan.LongestPath, commas(s.Scan.Hardlinked), commas(s.Scan.Sparse), commas(s.Scan.EmptyFiles))
			fmt.Fprintf(w, "windows/SMB readiness: %s case-only name collisions, %s incompatible names\n",
				commas(s.Scan.CaseCollide), commas(s.Scan.BadNames))
			if p := s.Scan.Plan; p != nil {
				fmt.Fprintf(w, "\nplan: %d units at depth %d over %d nodes\n", len(p.Units), p.Depth, p.Nodes)
				for _, l := range p.Load {
					fmt.Fprintf(w, "  node %d: %5d units %12s files %12s\n", l.Node, l.Units, commas(l.Files), humanBytes(l.Bytes))
				}
			}
		}
	}
	fmt.Fprintf(w, "errors : %s, warnings: %s\n", commas(c["errors"]), commas(c["warnings"]))
	for _, n := range s.Notes {
		fmt.Fprintf(w, "note   : %s\n", n)
	}
}

// WriteReport writes the summary as HTML (.html/.htm, in Korean) or JSON.
func (s *Summary) WriteReport(path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	lp := strings.ToLower(path)
	if strings.HasSuffix(lp, ".html") || strings.HasSuffix(lp, ".htm") {
		err = reportTmpl.Execute(f, buildView(s, time.Now()))
	} else {
		enc := json.NewEncoder(f)
		enc.SetIndent("", "  ")
		err = enc.Encode(s)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// LoadSummary reads a JSON report written by -report FILE.json.
func LoadSummary(path string) (*Summary, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s := &Summary{}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("%s: not a nexus-nas JSON report: %w", path, err)
	}
	if (s.Tool != Tool && s.Tool != LegacyTool) || s.Command == "" {
		return nil, fmt.Errorf("%s: not a nexus-nas JSON report", path)
	}
	return s, nil
}
