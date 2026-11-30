package engine

import (
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"os"
	"runtime"
	"strings"
	"time"
)

var Version = "1.1.1"

// Summary is the machine-readable result of a run.
type Summary struct {
	Tool      string            `json:"tool"`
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
	Truncated bool              `json:"records_truncated,omitempty"`
}

func BuildSummary(opt *Options, st *Stats, log *Logger, scan *ScanResult, notes []string, start time.Time, runErr error) *Summary {
	host, _ := os.Hostname()
	end := time.Now()
	s := &Summary{Tool: "fsmig", Version: Version, Command: opt.Command, Host: host,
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
		"dry_run": fmt.Sprint(opt.DryRun), "data": fmt.Sprint(opt.Data),
		"mtime_window": opt.Window.String(), "bwlimit": humanBytes(opt.BWLimit) + "/s",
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
	s.Truncated = log.errsTrunc || log.diffTrunc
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
	fmt.Fprintf(w, "\n== fsmig %s: %s ==\n", s.Command, s.Status)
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

func (s *Summary) WriteReport(path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if strings.HasSuffix(strings.ToLower(path), ".html") || strings.HasSuffix(strings.ToLower(path), ".htm") {
		return reportTmpl.Execute(f, s)
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	return enc.Encode(s)
}

var reportTmpl = template.Must(template.New("r").Funcs(template.FuncMap{
	"bytes":  humanBytes,
	"commas": commas,
	"pct": func(part, total int64) string {
		if total == 0 {
			return "0"
		}
		return fmt.Sprintf("%.1f", float64(part)*100/float64(total))
	},
}).Parse(`<!doctype html>
<html lang="ko"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>fsmig {{.Command}} report</title>
<style>
:root{--bg:#f7f7f5;--fg:#1d1d1b;--mut:#6b6b66;--card:#fff;--line:#e3e2dd;--acc:#2f6fb3;--bad:#b3412f;--ok:#2e7d4f}
@media (prefers-color-scheme:dark){:root{--bg:#161615;--fg:#ecebe6;--mut:#9a9993;--card:#1f1f1d;--line:#33332f;--acc:#7fb0e6;--bad:#e88a78;--ok:#7cc79b}}
body{background:var(--bg);color:var(--fg);font:14px/1.5 system-ui,sans-serif;margin:0;padding:24px 16px}
main{max-width:1000px;margin:auto}h1{font-size:20px;margin:0 0 4px}h2{font-size:15px;margin:28px 0 8px}
.mut{color:var(--mut)}.card{background:var(--card);border:1px solid var(--line);border-radius:8px;padding:12px 16px;overflow-x:auto}
table{border-collapse:collapse;width:100%}td,th{padding:4px 8px;border-bottom:1px solid var(--line);text-align:left;white-space:nowrap}
td.n,th.n{text-align:right;font-variant-numeric:tabular-nums}.bar{background:var(--acc);height:8px;border-radius:2px;min-width:1px}
.st{font-weight:600}.st.ok{color:var(--ok)}.st.bad{color:var(--bad)}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:8px}.kpi b{display:block;font-size:18px}
</style></head><body><main>
<h1>fsmig {{.Command}} <span class="st {{if eq .Status "ok"}}ok{{else}}bad{{end}}">{{.Status}}</span></h1>
<div class="mut">{{.Source}}{{if .Target}} → {{.Target}}{{end}}<br>{{.Start.Format "2006-01-02 15:04:05"}} · {{printf "%.1f" .Seconds}}s · {{.Host}} ({{.Platform}}) · v{{.Version}}</div>
<h2>요약</h2><div class="grid">
{{range $k, $v := .Counters}}<div class="card kpi"><span class="mut">{{$k}}</span><b>{{if or (eq $k "source_bytes") (eq $k "copied_bytes") (eq $k "data_bytes_compared")}}{{bytes $v}}{{else}}{{commas $v}}{{end}}</b></div>{{end}}
</div>
{{with .Scan}}{{$tot := index $.Counters "files"}}
<h2>파일 크기 분포</h2><div class="card"><table><tr><th>크기</th><th class="n">파일 수</th><th class="n">용량</th><th>비율</th></tr>
{{range .SizeHistogram}}<tr><td>{{.Label}}</td><td class="n">{{commas .Files}}</td><td class="n">{{bytes .Bytes}}</td><td style="width:40%"><div class="bar" style="width:{{pct .Files $tot}}%"></div></td></tr>{{end}}</table></div>
<h2>최종 수정 시각 분포</h2><div class="card"><table><tr><th>수정</th><th class="n">파일 수</th><th class="n">용량</th><th>비율</th></tr>
{{range .AgeHistogram}}<tr><td>{{.Label}}</td><td class="n">{{commas .Files}}</td><td class="n">{{bytes .Bytes}}</td><td style="width:40%"><div class="bar" style="width:{{pct .Files $tot}}%"></div></td></tr>{{end}}</table></div>
<h2>최상위 디렉터리</h2><div class="card"><table><tr><th>이름</th><th class="n">파일 수</th><th class="n">용량</th></tr>
{{range .TopDirs}}<tr><td>{{.Name}}</td><td class="n">{{commas .Files}}</td><td class="n">{{bytes .Bytes}}</td></tr>{{end}}</table></div>
<h2>확장자</h2><div class="card"><table><tr><th>확장자</th><th class="n">파일 수</th><th class="n">용량</th></tr>
{{range .TopExt}}<tr><td>{{.Name}}</td><td class="n">{{commas .Files}}</td><td class="n">{{bytes .Bytes}}</td></tr>{{end}}</table></div>
{{if .TopOwners}}<h2>소유자</h2><div class="card"><table><tr><th>소유자</th><th class="n">파일 수</th><th class="n">용량</th></tr>
{{range .TopOwners}}<tr><td>{{.Name}}</td><td class="n">{{commas .Files}}</td><td class="n">{{bytes .Bytes}}</td></tr>{{end}}</table></div>{{end}}
<h2>가장 큰 파일</h2><div class="card"><table><tr><th>경로</th><th class="n">크기</th></tr>
{{range .TopFiles}}<tr><td>{{.Name}}</td><td class="n">{{bytes .Bytes}}</td></tr>{{end}}</table></div>
{{with .Plan}}<h2>분산 계획 ({{.Nodes}}개 노드, 깊이 {{.Depth}})</h2><div class="card"><table><tr><th>노드</th><th class="n">단위</th><th class="n">파일 수</th><th class="n">용량</th></tr>
{{range .Load}}<tr><td>{{.Node}}</td><td class="n">{{.Units}}</td><td class="n">{{commas .Files}}</td><td class="n">{{bytes .Bytes}}</td></tr>{{end}}</table></div>{{end}}
<p class="mut">Windows/SMB 이전 준비: 대소문자 충돌 {{commas .CaseCollide}} · 비호환 이름 {{commas .BadNames}}</p>
<p class="mut">최대 깊이 {{.MaxDepth}} · 최장 경로 {{.LongestPath}}자 · 하드링크 {{commas .Hardlinked}} · sparse {{commas .Sparse}} · 빈 파일 {{commas .EmptyFiles}}</p>
{{end}}
{{if .Diffs}}<h2>차이점 ({{len .Diffs}})</h2><div class="card"><table><tr><th>구분</th><th>경로</th><th>내용</th></tr>
{{range .Diffs}}<tr><td>{{.Kind}}</td><td>{{.Path}}</td><td>{{.Detail}}</td></tr>{{end}}</table></div>{{end}}
{{if .Errors}}<h2>오류 ({{len .Errors}})</h2><div class="card"><table><tr><th>경로</th><th>내용</th></tr>
{{range .Errors}}<tr><td>{{.Path}}</td><td>{{.Detail}}</td></tr>{{end}}</table></div>{{end}}
{{if .Truncated}}<p class="mut">기록이 많아 일부만 표시했습니다. 전체 내용은 로그 파일을 확인하세요.</p>{{end}}
{{if .Notes}}<h2>참고</h2><div class="card">{{range .Notes}}<div>{{.}}</div>{{end}}</div>{{end}}
<h2>옵션</h2><div class="card"><table>{{range $k, $v := .Options}}<tr><td>{{$k}}</td><td>{{$v}}</td></tr>{{end}}</table></div>
</main></body></html>
`))
