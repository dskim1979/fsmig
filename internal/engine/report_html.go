package engine

import (
	"fmt"
	"html/template"
)

var reportTmpl = template.Must(template.New("r").Funcs(template.FuncMap{
	"bytes":  humanBytes,
	"commas": commas,
	"pct":    pctStr,
	"w": func(p float64) string { // bar width
		if p > 0 && p < 0.5 {
			p = 0.5
		}
		return fmt.Sprintf("%.1f%%", p)
	},
	"share": func(part, total int64) float64 { return pctOf(part, total) },
	"ctr":   func(s *Summary, k string) int64 { return s.Counters[k] },
	"len64": func(x []rptRow) int64 { return int64(len(x)) },
}).Parse(reportHTML))

const reportHTML = `<!doctype html>
<html lang="ko"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="generator" content="{{.Product}} {{.S.Version}}">
<title>{{.Title}}</title>
<style>
:root{--bg:#f6f6f3;--fg:#1c1c1a;--mut:#6b6b65;--card:#fff;--line:#e2e1dc;--soft:#efeee9;
--acc:#2f6fb3;--acc2:#9bbbe0;--ok:#25734a;--okbg:#e7f4ec;--warn:#a1620b;--warnbg:#fbf1df;--bad:#b23a2a;--badbg:#fbe9e6}
@media (prefers-color-scheme:dark){:root{--bg:#161615;--fg:#ecebe6;--mut:#9b9a94;--card:#1f1f1d;--line:#34332f;--soft:#2a2a27;
--acc:#7fb0e6;--acc2:#3d5f86;--ok:#7cc79b;--okbg:#1c2d23;--warn:#e7b562;--warnbg:#2f2717;--bad:#ee8b78;--badbg:#341f1b}}
*{box-sizing:border-box}
body{background:var(--bg);color:var(--fg);font:14px/1.55 "Malgun Gothic","Apple SD Gothic Neo","Noto Sans KR","NanumGothic",system-ui,sans-serif;margin:0;padding:28px 16px 48px}
main{max-width:1080px;margin:auto}
h1{font-size:22px;margin:0 0 2px;letter-spacing:-.2px}
h2{font-size:16px;margin:32px 0 10px;padding-bottom:6px;border-bottom:2px solid var(--line)}
h3{font-size:14px;margin:16px 0 8px;color:var(--mut);font-weight:600}
.mut{color:var(--mut)}.small{font-size:12px}
.card{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:12px 16px;overflow-x:auto}
table{border-collapse:collapse;width:100%}
th{font-weight:600;color:var(--mut);font-size:12.5px;background:var(--soft)}
td,th{padding:6px 10px;border-bottom:1px solid var(--line);text-align:left;vertical-align:top}
tr:last-child td{border-bottom:0}
td.n,th.n{text-align:right;font-variant-numeric:tabular-nums;white-space:nowrap}
td.path{font-family:ui-monospace,Consolas,"D2Coding",monospace;font-size:12.5px;word-break:break-all}
.verdict{border-radius:10px;padding:16px 20px;margin:18px 0 6px;border:1px solid var(--line);border-left:6px solid var(--mut);background:var(--card)}
.verdict.ok{border-left-color:var(--ok);background:var(--okbg)}.verdict.warn{border-left-color:var(--warn);background:var(--warnbg)}.verdict.bad{border-left-color:var(--bad);background:var(--badbg)}
.verdict .t{font-size:19px;font-weight:700}.verdict.ok .t{color:var(--ok)}.verdict.warn .t{color:var(--warn)}.verdict.bad .t{color:var(--bad)}
.verdict ul{margin:8px 0 0;padding-left:20px}.verdict li{margin:2px 0}
.badge{display:inline-block;font-size:12px;font-weight:600;padding:1px 8px;border-radius:999px;border:1px solid currentColor;white-space:nowrap}
.badge.ok{color:var(--ok)}.badge.warn{color:var(--warn)}.badge.bad{color:var(--bad)}.badge.neutral{color:var(--mut)}
.info{display:grid;grid-template-columns:max-content 1fr;gap:4px 18px}
.info dt{color:var(--mut)}.info dd{margin:0;word-break:break-all}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(170px,1fr));gap:10px}
.kpi{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:10px 14px}
.kpi .l{color:var(--mut);font-size:12.5px}.kpi .v{font-size:21px;font-weight:700;font-variant-numeric:tabular-nums;margin:2px 0}
.kpi .s{color:var(--mut);font-size:12px}.kpi.ok .v{color:var(--ok)}.kpi.warn .v{color:var(--warn)}.kpi.bad .v{color:var(--bad)}
.kpi.bad{border-color:var(--bad)}
.bar{position:relative;height:10px;background:var(--soft);border-radius:3px;min-width:80px}
.bar i{position:absolute;left:0;top:0;bottom:0;background:var(--acc);border-radius:3px}
.bar.b2 i{background:var(--acc2)}.bar.bad i{background:var(--bad)}
.two{display:grid;grid-template-columns:repeat(auto-fit,minmax(320px,1fr));gap:12px}
.tools{display:flex;gap:8px;flex-wrap:wrap;margin:0 0 8px;align-items:center}
.tools input,.tools select{font:inherit;padding:4px 8px;border:1px solid var(--line);border-radius:6px;background:var(--card);color:var(--fg)}
.tools input{flex:1;min-width:180px}
.scroll{max-height:560px;overflow:auto}
.scroll th{position:sticky;top:0}
details summary{cursor:pointer;color:var(--acc);margin:6px 0}
.legend{display:inline-flex;align-items:center;gap:4px;margin-right:12px}.legend i{width:10px;height:10px;border-radius:2px;display:inline-block;background:var(--acc)}.legend i.b2{background:var(--acc2)}
footer{margin-top:36px;color:var(--mut);font-size:12px;border-top:1px solid var(--line);padding-top:10px}
@media print{body{background:#fff;padding:0;font-size:12px}.tools{display:none}.scroll{max-height:none;overflow:visible}
.card,.kpi,.verdict,table tr{break-inside:avoid}h2{break-after:avoid}details{display:block}details>*{display:block}}
</style></head><body><main>

<header>
<div class="mut small">{{.Product}} {{.S.Version}} · {{.CmdKo}} ({{.S.Command}}) 결과 보고서</div>
<h1>{{.Title}}</h1>
<div class="mut">{{.S.Source}}{{if .S.Target}} → {{.S.Target}}{{end}}</div>
</header>

<section class="verdict {{.Verdict.Class}}">
<div class="t">{{.Verdict.Title}}</div>
<div class="mut small">종료 코드 {{.Verdict.Exit}} ({{.Verdict.ExitKo}}) · 상태 값 "{{.S.Status}}"</div>
{{if .Verdict.Advice}}<ul>{{range .Verdict.Advice}}<li>{{.}}</li>{{end}}</ul>{{end}}
</section>

<h2>작업 정보</h2>
<div class="card"><dl class="info">{{range .Info}}<dt>{{.K}}</dt><dd>{{.V}}</dd>{{end}}</dl></div>

<h2>핵심 지표</h2>
<div class="grid">{{range .Cards}}<div class="kpi {{.Class}}"><div class="l">{{.Label}}</div><div class="v">{{.Value}}</div>{{if .Sub}}<div class="s">{{.Sub}}</div>{{end}}</div>{{end}}</div>

{{if .Nodes}}
<h2>노드별 결과 ({{len .Nodes}})</h2>
<div class="card"><table><tr><th>노드</th><th>호스트</th><th>상태</th><th class="n">소요</th><th class="n">시도</th><th>처리</th></tr>
{{range .Nodes}}<tr><td>{{.Label}}{{if .Final}} <span class="badge neutral">최종 sync</span>{{end}}</td><td>{{.Host}}{{if .Platform}}<div class="mut small">{{.Platform}}</div>{{end}}</td>
<td><span class="badge {{.Class}}">{{.StatusKo}}</span></td><td class="n">{{.Elapsed}}</td><td class="n">{{.Attempts}}</td><td>{{.Main}}<div class="mut small">{{.Sub}}</div></td></tr>{{end}}
</table></div>
{{end}}

{{if .Checks}}
<h2>이관 준비 점검</h2>
<div class="card"><table><tr><th>항목</th><th class="n">값</th><th>판정</th><th>설명</th></tr>
{{range .Checks}}<tr><td>{{.Item}}</td><td class="n">{{.Value}}</td><td><span class="badge {{if .Class}}{{.Class}}{{else}}neutral{{end}}">{{if eq .Class "ok"}}양호{{else if eq .Class "warn"}}주의{{else if eq .Class "bad"}}조치 필요{{else}}참고{{end}}</span></td><td>{{.Note}}</td></tr>{{end}}
</table></div>
{{end}}

{{with .S.Scan}}{{$tot := ctr $.S "source_bytes"}}
<h2>데이터 분포</h2>
<div class="mut small" style="margin-bottom:8px"><span class="legend"><i></i>파일 수 비율</span><span class="legend"><i class="b2"></i>용량 비율</span></div>
<div class="two">
<div class="card"><h3 style="margin-top:0">파일 크기별</h3><table><tr><th>크기</th><th class="n">파일 수</th><th class="n">용량</th><th style="width:34%">비율</th></tr>
{{range $.Size}}<tr><td>{{.Label}}</td><td class="n">{{commas .Files}}</td><td class="n">{{bytes .Bytes}}</td><td><div class="bar"><i style="width:{{w .FilePct}}"></i></div><div class="bar b2" style="margin-top:3px"><i style="width:{{w .BytePct}}"></i></div></td></tr>{{end}}</table></div>
<div class="card"><h3 style="margin-top:0">마지막 수정 시점별</h3><table><tr><th>수정</th><th class="n">파일 수</th><th class="n">용량</th><th style="width:34%">비율</th></tr>
{{range $.Age}}<tr><td>{{.Label}}</td><td class="n">{{commas .Files}}</td><td class="n">{{bytes .Bytes}}</td><td><div class="bar"><i style="width:{{w .FilePct}}"></i></div><div class="bar b2" style="margin-top:3px"><i style="width:{{w .BytePct}}"></i></div></td></tr>{{end}}</table></div>
</div>
<h2>용량이 큰 디렉터리 (최상위)</h2>
<div class="card"><table><tr><th>디렉터리</th><th class="n">파일 수</th><th class="n">용량</th><th class="n">비율</th><th style="width:28%"></th></tr>
{{range .TopDirs}}{{$p := share .Bytes $tot}}<tr><td class="path">{{.Name}}</td><td class="n">{{commas .Files}}</td><td class="n">{{bytes .Bytes}}</td><td class="n">{{pct $p}}</td><td><div class="bar b2"><i style="width:{{w $p}}"></i></div></td></tr>{{end}}</table></div>
<div class="two" style="margin-top:12px">
<div class="card"><h3 style="margin-top:0">확장자별</h3><table><tr><th>확장자</th><th class="n">파일 수</th><th class="n">용량</th></tr>
{{range .TopExt}}<tr><td>{{if .Name}}{{.Name}}{{else}}(없음){{end}}</td><td class="n">{{commas .Files}}</td><td class="n">{{bytes .Bytes}}</td></tr>{{end}}</table></div>
{{if .TopOwners}}<div class="card"><h3 style="margin-top:0">소유자별</h3><table><tr><th>소유자</th><th class="n">파일 수</th><th class="n">용량</th></tr>
{{range .TopOwners}}<tr><td>{{.Name}}</td><td class="n">{{commas .Files}}</td><td class="n">{{bytes .Bytes}}</td></tr>{{end}}</table></div>{{end}}
</div>
<h2>가장 큰 파일</h2>
<div class="card"><table><tr><th>경로</th><th class="n">크기</th></tr>
{{range .TopFiles}}<tr><td class="path">{{.Name}}</td><td class="n">{{bytes .Bytes}}</td></tr>{{end}}</table></div>
{{with .Plan}}<h2>분산 계획 — 노드 {{.Nodes}}개, 깊이 {{.Depth}}</h2>
<div class="card"><table><tr><th>노드</th><th class="n">작업 단위</th><th class="n">파일 수</th><th class="n">용량</th></tr>
{{range .Load}}<tr><td>n{{.Node}}</td><td class="n">{{.Units}}</td><td class="n">{{commas .Files}}</td><td class="n">{{bytes .Bytes}}</td></tr>{{end}}</table></div>{{end}}
{{end}}

{{if .Diffs}}
<h2>{{.DiffTitle}} — {{commas (len64 .Diffs)}}건</h2>
<div class="two">
<div class="card"><h3 style="margin-top:0">구분별</h3><table>{{range .DiffKinds}}<tr><td>{{.Label}}</td><td class="n">{{commas .N}}</td><td class="n">{{pct .Pct}}</td><td style="width:40%"><div class="bar bad"><i style="width:{{w .Pct}}"></i></div></td></tr>{{end}}</table></div>
<div class="card"><h3 style="margin-top:0">원인별 <span class="mut small">(한 항목에 원인이 여럿일 수 있음)</span></h3><table>{{range .Reasons}}<tr><td>{{.Label}}</td><td class="n">{{commas .N}}</td><td class="n">{{pct .Pct}}</td><td style="width:40%"><div class="bar bad"><i style="width:{{w .Pct}}"></i></div></td></tr>{{end}}</table></div>
</div>
<div class="card" style="margin-top:12px">
<div class="tools"><select data-filter="diffs" data-col="0"><option value="">구분: 전체</option>{{range .DiffKinds}}<option>{{.Label}}</option>{{end}}</select>
<input type="search" data-search="diffs" placeholder="경로·내용 검색"><span class="mut small" data-count="diffs"></span></div>
<div class="scroll"><table id="diffs"><thead><tr><th>구분</th><th>경로</th><th>내용</th></tr></thead><tbody>
{{range .Diffs}}<tr><td style="white-space:nowrap">{{.KindKo}}</td><td class="path">{{.Path}}</td><td>{{.DetailKo}}{{if ne .DetailKo .Detail}}<div class="mut small">{{.Detail}}</div>{{end}}</td></tr>
{{end}}</tbody></table></div></div>
{{end}}

{{if .Errors}}
<h2>오류 — {{commas (len64 .Errors)}}건</h2>
<div class="card"><table>{{range .ErrCats}}<tr><td>{{.Label}}</td><td class="n">{{commas .N}}</td><td class="n">{{pct .Pct}}</td><td style="width:40%"><div class="bar bad"><i style="width:{{w .Pct}}"></i></div></td></tr>{{end}}</table></div>
<div class="card" style="margin-top:12px">
<div class="tools"><select data-filter="errors" data-col="0"><option value="">유형: 전체</option>{{range .ErrCats}}<option>{{.Label}}</option>{{end}}</select>
<input type="search" data-search="errors" placeholder="경로·메시지 검색"><span class="mut small" data-count="errors"></span></div>
<div class="scroll"><table id="errors"><thead><tr><th>유형</th><th>경로</th><th>메시지</th></tr></thead><tbody>
{{range .Errors}}<tr><td style="white-space:nowrap">{{.Cat}}</td><td class="path">{{.Path}}</td><td class="small">{{.Detail}}</td></tr>
{{end}}</tbody></table></div></div>
{{end}}

{{if .Warnings}}
<h2>경고 — {{commas (len64 .Warnings)}}건</h2>
<details class="card"><summary>경고 목록 펼치기</summary>
<div class="scroll"><table><thead><tr><th>경로</th><th>내용</th></tr></thead><tbody>
{{range .Warnings}}<tr><td class="path">{{.Path}}</td><td>{{.DetailKo}}<div class="mut small">{{.Detail}}</div></td></tr>
{{end}}</tbody></table></div></details>
{{end}}

{{if .Renames}}
<h2>이름 변환 — {{commas (len64 .Renames)}}건 ({{.Charset}} → UTF-8)</h2>
<details class="card"><summary>원본 이름과 대상 이름 대응표 펼치기</summary>
<p class="mut small">원본 이름은 바꾸지 않았습니다. 원본 이름의 \xNN은 UTF-8이 아닌 바이트를 16진수로 표시한 것입니다. 전환 뒤 옛 이름을 찾을 때 이 표를 쓰세요.</p>
<div class="tools"><input type="search" data-search="renames" placeholder="이름 검색"><span class="mut small" data-count="renames"></span></div>
<div class="scroll"><table id="renames"><thead><tr><th>대상 경로 (UTF-8)</th><th>원본 이름 (바이트)</th></tr></thead><tbody>
{{range .Renames}}<tr><td class="path">{{.Path}}</td><td class="path mut">{{.Detail}}</td></tr>
{{end}}</tbody></table></div></details>
{{end}}

{{if .Notes}}
<h2>참고 사항</h2>
<div class="card"><ul style="margin:0;padding-left:20px">{{range .Notes}}<li>{{.}}</li>{{end}}</ul></div>
{{end}}

<h2>상세 집계와 실행 옵션</h2>
<div class="two">
<div class="card"><h3 style="margin-top:0">전체 집계</h3><table>{{range .Counters}}<tr><td>{{.K}}</td><td class="n">{{.V}}</td></tr>{{end}}</table></div>
<div class="card"><h3 style="margin-top:0">실행 옵션</h3><table>{{range .Options}}<tr><td>{{.K}}</td><td>{{.V}}</td></tr>{{end}}</table></div>
</div>

<footer>{{.Product}} {{.S.Version}}로 생성 · 보고서 작성 {{.Generated}} · 원본 데이터는 같은 실행의 -report 파일.json 으로도 저장할 수 있습니다 (nexus-nas report 로 다시 HTML 변환 가능)</footer>
</main>
<script>
(function(){
  function apply(id){
    var t=document.getElementById(id); if(!t) return;
    var sel=document.querySelector('[data-filter="'+id+'"]'), q=document.querySelector('[data-search="'+id+'"]');
    var cnt=document.querySelector('[data-count="'+id+'"]');
    var kv=sel?sel.value:'', qv=q?q.value.toLowerCase():'', shown=0, rows=t.tBodies[0].rows;
    for(var i=0;i<rows.length;i++){
      var r=rows[i], ok=(!kv||r.cells[0].textContent===kv)&&(!qv||r.textContent.toLowerCase().indexOf(qv)>=0);
      r.style.display=ok?'':'none'; if(ok) shown++;
    }
    if(cnt) cnt.textContent=shown+' / '+rows.length+'건 표시';
  }
  ['diffs','errors','renames'].forEach(function(id){
    var sel=document.querySelector('[data-filter="'+id+'"]'), q=document.querySelector('[data-search="'+id+'"]');
    if(sel) sel.addEventListener('change',function(){apply(id)});
    if(q) q.addEventListener('input',function(){apply(id)});
    apply(id);
  });
})();
</script>
</body></html>
`
