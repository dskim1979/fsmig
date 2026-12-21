package engine

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// This file turns a Summary into the Korean view the HTML report shows.
// The JSON report and the console summary keep their English keys, so
// scripts that read them are unaffected.

type rptKV struct{ K, V, Hint string }

type rptCard struct {
	Label, Value, Sub, Class string
}

type rptCount struct {
	Key, Label string
	N          int64
	Pct        float64
	Class      string
}

type rptRow struct {
	Kind, KindKo, Path, Detail, DetailKo, Cat, CatKey string
}

type rptBucket struct {
	Label            string
	Files, Bytes     int64
	FilePct, BytePct float64
}

type rptCheck struct {
	Item, Value, Class, Note string
}

type rptNode struct {
	Label, Host, Platform, Status, StatusKo, Class string
	Elapsed, Main, Sub                             string
	Attempts                                       int
	Final                                          bool
}

type rptVerdict struct {
	Title, Class, ExitKo string
	Exit                 int
	Advice               []string
}

type reportView struct {
	Product   string
	S         *Summary
	Title     string
	CmdKo     string
	Verdict   rptVerdict
	Info      []rptKV
	Cards     []rptCard
	Counters  []rptKV
	DiffTitle string
	DiffKinds []rptCount
	Reasons   []rptCount
	Diffs     []rptRow
	ErrCats   []rptCount
	Errors    []rptRow
	Warnings  []rptRow
	Renames   []rptRow
	Charset   string
	Size, Age []rptBucket
	Checks    []rptCheck
	Nodes     []rptNode
	Options   []rptKV
	Notes     []string
	Generated string
}

var cmdKo = map[string]string{
	"scan": "사전 조사", "copy": "기준 복사", "sync": "증분 동기화", "verify": "정합성 검증",
}

// counter keys in display order with Korean labels
var counterKo = []struct{ key, label string }{
	{"files", "파일"}, {"dirs", "디렉터리"}, {"symlinks", "심볼릭 링크"},
	{"special", "특수 파일 (FIFO·소켓·장치)"}, {"source_bytes", "원본 파일 용량"},
	{"excluded", "제외됨 (-exclude)"},
	{"copied", "복사함"}, {"copied_bytes", "복사한 용량"}, {"dirs_created", "만든 디렉터리"},
	{"unchanged", "변경 없음 (건너뜀)"}, {"metadata_updated", "메타데이터만 갱신"},
	{"hardlinked", "하드링크로 연결"}, {"deleted", "삭제함 (-delete)"},
	{"final_sync_copied", "최종 sync에서 복사"},
	{"verified", "일치"}, {"mismatches", "불일치"}, {"missing_in_target", "대상에 없음"},
	{"extra_in_target", "대상에만 있음"}, {"data_bytes_compared", "내용 비교한 용량"},
	{"case_collisions", "대소문자만 다른 이름"}, {"windows_incompatible_names", "Windows 비호환 이름"},
	{"non_utf8_names", "UTF-8이 아닌 이름"}, {"names_converted", "UTF-8로 바꾼 이름"},
	{"name_problems", "변환할 수 없는 이름"},
	{"errors", "오류"}, {"warnings", "경고"},
}

var byteCounters = map[string]bool{"source_bytes": true, "copied_bytes": true, "data_bytes_compared": true}

var optionKo = []struct{ key, label string }{
	{"parallel", "동시 작업 수 (-parallel)"}, {"exclude", "제외 패턴 (-exclude)"},
	{"acl", "ACL·확장 속성 (-acl)"}, {"ads", "대체 데이터 스트림 (-ads)"},
	{"owner", "소유자 유지·비교"}, {"noperm", "권한 무시 (-noperm)"},
	{"delete", "원본에 없는 대상 삭제 (-delete)"}, {"nodata", "메타데이터만 (-nodata)"},
	{"checksum", "내용 비교 후 재복사 (-checksum)"}, {"data", "내용 비교 (-data)"},
	{"dry_run", "시험 실행 (-dry-run)"}, {"mtime_window", "수정 시각 허용 오차"},
	{"bwlimit", "대역폭 제한 (-bwlimit)"}, {"idmap_rules", "ID 변환 규칙 수 (-idmap)"},
	{"name_charset", "이름 문자셋 변환 (-name-charset)"},
	{"plan", "분산 계획"}, {"nodes", "노드 수"}, {"args", "노드 실행 인자"}, {"run_id", "실행 ID"},
}

var diffKindKo = map[string]string{
	"missing": "대상에 없음", "extra": "대상에만 있음", "mismatch": "불일치",
	"case-collision": "대소문자 충돌", "windows-name": "Windows 비호환 이름",
	"name-charset": "이름 변환 불가",
}

var reasonKo = map[string]string{
	"size": "크기", "mtime": "수정 시각", "data": "내용", "mode": "권한(mode)",
	"uid": "소유자(uid)", "gid": "그룹(gid)", "acl/xattr": "ACL·확장 속성", "acl": "ACL",
	"attrs": "파일 속성", "ads": "대체 데이터 스트림", "link-target": "링크 대상", "type": "종류",
	"missing": "대상에 없음", "extra": "대상에만 있음", "temp": "중단된 실행의 임시 파일",
	"case-collision": "대소문자 충돌", "windows-name": "Windows 비호환 이름",
	"name-charset": "이름 변환 불가",
}

var kindKo = map[string]string{
	"file": "파일", "dir": "디렉터리", "symlink": "심볼릭 링크", "other": "특수 파일", "missing": "없음",
}

var bucketKo = map[string]string{
	"0 B": "0 B (빈 파일)", "< 8 KiB": "8 KiB 미만", "8-64 KiB": "8 ~ 64 KiB",
	"64 KiB-1 MiB": "64 KiB ~ 1 MiB", "1-10 MiB": "1 ~ 10 MiB", "10-100 MiB": "10 ~ 100 MiB",
	"100 MiB-1 GiB": "100 MiB ~ 1 GiB", "1-10 GiB": "1 ~ 10 GiB", ">= 10 GiB": "10 GiB 이상",
	"< 1 day": "1일 이내", "1-30 days": "1 ~ 30일", "1-6 months": "1 ~ 6개월",
	"6-12 months": "6 ~ 12개월", "1-2 years": "1 ~ 2년", "2-5 years": "2 ~ 5년", "> 5 years": "5년 초과",
}

// error categories: substring (lower case) -> key; first match wins
var errCats = []struct{ key, label, sub string }{
	{"enc", "이름 인코딩", "after conversion"},
	{"enc", "이름 인코딩", "not valid utf-8 and not valid"},
	{"enc", "이름 인코딩", "invalid or incomplete multibyte"},
	{"enc", "이름 인코딩", "illegal byte sequence"},
	{"case", "대소문자 충돌", "differs only by case"},
	{"perm", "권한 거부", "permission denied"},
	{"perm", "권한 거부", "access is denied"},
	{"perm", "권한 거부", "operation not permitted"},
	{"space", "공간 부족", "no space left"},
	{"space", "공간 부족", "disk quota"},
	{"space", "공간 부족", "not enough space"},
	{"gone", "작업 중 사라짐", "no such file"},
	{"gone", "작업 중 사라짐", "cannot find the"},
	{"io", "I/O 오류", "input/output error"},
	{"net", "네트워크·NFS", "stale"},
	{"net", "네트워크·NFS", "connection"},
	{"net", "네트워크·NFS", "network"},
	{"net", "네트워크·NFS", "timed out"},
	{"name", "이름·경로 길이", "name too long"},
	{"name", "이름·경로 길이", "invalid argument"},
	{"name", "이름·경로 길이", "filename, directory name"},
	{"ro", "읽기 전용", "read-only file system"},
	{"nosup", "지원하지 않는 기능", "not supported"},
	{"busy", "사용 중·잠김", "being used by another"},
	{"busy", "사용 중·잠김", "resource busy"},
	{"busy", "사용 중·잠김", "lock"},
	{"limit", "열린 파일 한도", "too many open files"},
}

var errAdvice = map[string]string{
	"perm":  "권한 거부: Unix는 root로, Windows는 관리자(또는 Backup Operators) 권한으로 실행했는지, 대상 공유의 쓰기 권한을 확인하세요.",
	"space": "공간 부족: 대상 볼륨 용량·쿼터를 늘린 뒤 같은 명령을 다시 실행하세요. 이미 복사된 파일은 건너뜁니다.",
	"gone":  "작업 중 사라짐: 원본이 사용 중이라 복사 도중 삭제·이동된 파일입니다. 전환 직전 최종 sync에서 정리됩니다.",
	"io":    "I/O 오류: 원본·대상 디스크나 스토리지 로그를 확인하세요.",
	"net":   "네트워크·NFS: 마운트와 네트워크 상태를 확인한 뒤 다시 실행하세요.",
	"enc":   "이름 인코딩: 원본 이름이 UTF-8이 아니어서 대상이 받아들이지 않았거나 변환할 수 없습니다. EUC-KR(CP949) 이름이면 -name-charset cp949로 다시 실행하세요. 변환할 수 없는 이름은 원본을 건드리지 말고 대상에 수동으로 만드세요.",
	"name":  "이름·경로 길이: 대상 파일시스템이 받아들이지 못하는 이름입니다. scan 보고서의 이름 점검 결과를 참고하세요. 원본 이름이 EUC-KR이면 -name-charset cp949로 다시 실행하세요.",
	"ro":    "읽기 전용: 대상이 읽기 전용으로 마운트되어 있지 않은지 확인하세요.",
	"nosup": "지원하지 않는 기능: 대상이 ACL·확장 속성 등을 지원하지 않습니다. -acl 없이 실행하거나 대상 설정을 확인하세요.",
	"busy":  "사용 중·잠김: 다른 프로그램이 파일을 잠그고 있습니다. 업무 외 시간에 다시 실행하세요.",
	"limit": "열린 파일 한도: ulimit -n 값을 늘리거나 -parallel 값을 줄이세요.",
	"case":  "대소문자 충돌: 대상이 대소문자를 구분하지 않아 건너뛴 파일입니다. 원본에서 이름을 바꾸거나 대소문자를 구분하는 대상을 쓰세요.",
}

func errCategory(detail string) (key, label string) {
	d := strings.ToLower(detail)
	for _, c := range errCats {
		if strings.Contains(d, c.sub) {
			return c.key, c.label
		}
	}
	return "other", "기타"
}

var sizeRe = regexp.MustCompile(`^size\((\d+)!=(\d+)\)$`)
var typeRe = regexp.MustCompile(`^type: source (\w+), target (\w+)$`)

// reasonKeys splits a mismatch detail ("size(1!=2),mtime,acl/xattr") into keys.
func reasonKeys(kind, detail string) []string {
	switch kind {
	case "missing", "extra":
		if strings.Contains(detail, "temp file") {
			return []string{"temp"}
		}
		return []string{kind}
	case "mismatch":
		if strings.HasPrefix(detail, "type:") {
			return []string{"type"}
		}
		var out []string
		for _, r := range strings.Split(detail, ",") {
			r = strings.TrimSpace(r)
			if i := strings.IndexByte(r, '('); i > 0 {
				r = r[:i]
			}
			if r != "" {
				out = append(out, r)
			}
		}
		return out
	}
	return []string{kind}
}

func detailKo(kind, detail string) string {
	switch {
	case detail == "only in target":
		return "원본에는 없고 대상에만 있습니다"
	case strings.Contains(detail, "leftover nexus-nas temp file"), strings.Contains(detail, "leftover fsmig temp file"):
		return "중단된 실행이 남긴 임시 파일입니다. sync -delete로 정리됩니다"
	case strings.HasSuffix(detail, " not in target"):
		k := strings.TrimSuffix(detail, " not in target")
		if k == "directory" {
			k = "dir"
		}
		return "대상에 없는 " + or2(kindKo[k], k) + "입니다"
	case typeRe.MatchString(detail):
		m := typeRe.FindStringSubmatch(detail)
		return fmt.Sprintf("종류가 다릅니다: 원본 %s, 대상 %s", or2(kindKo[m[1]], m[1]), or2(kindKo[m[2]], m[2]))
	case strings.HasPrefix(detail, "differs only by case from "):
		return "대소문자만 다른 이름이 이미 있습니다: " + strings.TrimPrefix(detail, "differs only by case from ")
	case detail == "not valid UTF-8":
		return "이름이 UTF-8이 아닙니다 (EUC-KR이면 -name-charset cp949)"
	case strings.HasPrefix(detail, "not valid UTF-8 and not valid "):
		return "UTF-8도 " + strings.TrimPrefix(detail, "not valid UTF-8 and not valid ") + "도 아닌 이름이라 변환할 수 없습니다"
	case strings.HasPrefix(detail, "source name ") && strings.Contains(detail, " becomes the same name as "):
		a, b, _ := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(detail, "source name "), " after conversion"), " becomes the same name as ")
		return fmt.Sprintf("원본 이름 %s을(를) 변환하면 같은 폴더의 %s와(과) 같아집니다", a, b)
	case strings.Contains(detail, "bytes after conversion to UTF-8"):
		var n int
		fmt.Sscanf(detail, "name is %d bytes", &n)
		return fmt.Sprintf("UTF-8로 바꾸면 %d바이트가 되어 이름 길이 한도(255바이트)를 넘습니다", n)
	case strings.HasPrefix(detail, "name cannot be created on the target: "):
		return "대상에 만들 수 없는 이름이라 복사하지 않았습니다: " + detailKo(kind, strings.TrimPrefix(detail, "name cannot be created on the target: "))
	case detail == "contains a character not allowed on Windows":
		return `Windows에서 쓸 수 없는 문자(< > : " \ | ? * 또는 제어 문자)가 있습니다`
	case detail == "ends with a dot or space":
		return "이름이 마침표나 공백으로 끝납니다"
	case detail == "reserved device name on Windows":
		return "Windows 예약 이름(CON, NUL, COM1 등)입니다"
	}
	if kind != "mismatch" {
		return detail
	}
	var parts []string
	for _, r := range strings.Split(detail, ",") {
		r = strings.TrimSpace(r)
		if m := sizeRe.FindStringSubmatch(r); m != nil {
			var a, b int64
			fmt.Sscan(m[1], &a)
			fmt.Sscan(m[2], &b)
			parts = append(parts, fmt.Sprintf("크기 (원본 %s, 대상 %s)", humanBytes(a), humanBytes(b)))
			continue
		}
		parts = append(parts, or2(reasonKo[r], r))
	}
	return strings.Join(parts, ", ") + " 다름"
}

var noteRules = []struct {
	prefix, ko string
}{
	{"not running as root", "root가 아니어서 파일 소유자(uid/gid)는 유지하지 않았습니다. 소유자까지 옮기려면 root로 실행하세요."},
	{"-ads: alternate data streams exist only on Windows", "-ads: 대체 데이터 스트림은 Windows에만 있어 무시했습니다."},
	{"SeBackupPrivilege not held", "SeBackupPrivilege가 없어 읽기 권한이 없는 파일은 실패합니다. 관리자 또는 Backup Operators로 실행하세요."},
	{"SeRestorePrivilege not held", "SeRestorePrivilege가 없어 파일 소유자를 유지하지 않습니다."},
	{"SeSecurityPrivilege not held", "SeSecurityPrivilege가 없어 감사 ACL(SACL)은 복사하지 않습니다."},
	{"distributed run: when all nodes are done", "분산 실행: 모든 노드가 끝나면 -plan 없이 'nexus-nas sync'를 한 번 더 실행해 공유 디렉터리 시각을 맞추세요."},
}

func noteKo(n string) string {
	for _, r := range noteRules {
		if strings.HasPrefix(n, r.prefix) {
			return r.ko
		}
	}
	if strings.HasPrefix(n, "-acl: extended attributes/ACLs are not supported on ") {
		return "-acl: 이 운영체제(" + strings.TrimSuffix(strings.TrimPrefix(n, "-acl: extended attributes/ACLs are not supported on "), " in this version") + ")에서는 이 버전이 ACL·확장 속성을 지원하지 않습니다."
	}
	if strings.HasPrefix(n, "privileges: ") {
		return "Windows 권한: " + strings.TrimPrefix(n, "privileges: ")
	}
	return n
}

func statusKo(st string) (label, class string) {
	switch {
	case st == "ok":
		return "정상", "ok"
	case st == "completed with errors":
		return "오류 포함 완료", "bad"
	case st == "differences found":
		return "차이 발견", "bad"
	case st == "node failure":
		return "노드 실패", "bad"
	case strings.Contains(st, "time limit"):
		return "시간 제한으로 중지", "warn"
	case strings.HasSuffix(st, "interrupted"):
		return "사용자 중단", "warn"
	case strings.HasPrefix(st, "failed: "):
		return "실패: " + strings.TrimPrefix(st, "failed: "), "bad"
	case strings.HasPrefix(st, "aborted: "):
		return "중단: " + strings.TrimPrefix(st, "aborted: "), "bad"
	}
	return st, "warn"
}

// exitFor maps a status to the process exit code nexus-nas returns for it.
func exitFor(s *Summary) int {
	st := s.Status
	switch {
	case st == "ok":
		return 0
	case st == "differences found":
		return 2
	case st == "node failure":
		return 4
	case strings.Contains(st, "time limit"):
		return 5
	case strings.HasSuffix(st, "interrupted"):
		return 130
	}
	return 1
}

var exitKo = map[int]string{0: "정상", 1: "오류", 2: "차이 발견", 4: "원격 노드 실패", 5: "시간 제한 중지 (재실행하면 이어서 진행)", 130: "중단됨"}

// durKo formats seconds as "1시간 2분 3초".
func durKo(sec float64) string {
	if sec < 1 {
		return "1초 미만"
	}
	if sec < 60 {
		return fmt.Sprintf("%.1f초", sec)
	}
	d := time.Duration(sec * float64(time.Second)).Round(time.Second)
	h, m, s := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	var b strings.Builder
	if h >= 24 {
		fmt.Fprintf(&b, "%d일 ", h/24)
		h %= 24
	}
	if h > 0 {
		fmt.Fprintf(&b, "%d시간 ", h)
	}
	if m > 0 {
		fmt.Fprintf(&b, "%d분 ", m)
	}
	if s > 0 || b.Len() == 0 {
		fmt.Fprintf(&b, "%d초", s)
	}
	return strings.TrimSpace(b.String())
}

func pctOf(part, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return float64(part) * 100 / float64(total)
}

func pctStr(p float64) string {
	switch {
	case p == 0:
		return "0%"
	case p >= 99.95 && p < 100:
		return "99.9%"
	case p < 0.1:
		return "<0.1%"
	}
	return fmt.Sprintf("%.1f%%", p)
}

func rate(n int64, sec float64) float64 {
	if sec <= 0 {
		return 0
	}
	return float64(n) / sec
}

func or2(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func buildView(s *Summary, now time.Time) *reportView {
	c := s.Counters
	if c == nil {
		c = map[string]int64{}
	}
	v := &reportView{Product: Product, S: s, CmdKo: or2(cmdKo[s.Command], s.Command), Generated: now.Format("2006-01-02 15:04:05")}
	v.Title = s.Title
	if v.Title == "" {
		v.Title = Product + " " + v.CmdKo + " 보고서"
	}
	dry := s.Options["dry_run"] == "true"
	remote := len(s.Nodes) > 0 || s.Platform == "remote"

	// --- basic information
	v.Info = []rptKV{{K: "작업", V: v.CmdKo + " (" + s.Command + ")"}, {K: "원본", V: s.Source}}
	if s.Target != "" {
		v.Info = append(v.Info, rptKV{K: "대상", V: s.Target})
	}
	v.Info = append(v.Info,
		rptKV{K: "시작", V: s.Start.Format("2006-01-02 15:04:05")},
		rptKV{K: "종료", V: s.End.Format("2006-01-02 15:04:05")},
		rptKV{K: "소요 시간", V: durKo(s.Seconds)},
		rptKV{K: "실행 호스트", V: s.Host + " (" + s.Platform + ")"},
		rptKV{K: Product + " 버전", V: s.Version})
	if dry {
		v.Info = append(v.Info, rptKV{K: "모드", V: "시험 실행(-dry-run): 대상은 바뀌지 않았습니다"})
	}

	// --- differences
	kindN := map[string]int64{}
	reasonN := map[string]int64{}
	for _, d := range s.Diffs {
		kindN[d.Kind]++
		for _, r := range reasonKeys(d.Kind, d.Detail) {
			reasonN[r]++
		}
		v.Diffs = append(v.Diffs, rptRow{Kind: d.Kind, KindKo: or2(diffKindKo[d.Kind], d.Kind), Path: d.Path,
			Detail: d.Detail, DetailKo: detailKo(d.Kind, d.Detail)})
	}
	v.DiffKinds = sortedCounts(kindN, diffKindKo, int64(len(s.Diffs)))
	v.Reasons = sortedCounts(reasonN, reasonKo, int64(len(s.Diffs)))
	v.DiffTitle = "차이 목록"
	if s.Command == "scan" {
		v.DiffTitle = "이름 점검 목록"
	}

	// --- errors and warnings
	catN := map[string]int64{}
	catLabel := map[string]string{}
	for _, e := range s.Errors {
		k, l := errCategory(e.Detail)
		catN[k]++
		catLabel[k] = l
		v.Errors = append(v.Errors, rptRow{Path: e.Path, Detail: e.Detail, Cat: l, CatKey: k})
	}
	v.ErrCats = sortedCounts(catN, catLabel, int64(len(s.Errors)))
	for _, w := range s.Warnings {
		v.Warnings = append(v.Warnings, rptRow{Path: w.Path, Detail: w.Detail, DetailKo: warnKo(w.Detail)})
	}
	for _, r := range s.Renames {
		v.Renames = append(v.Renames, rptRow{Path: r.Path, Detail: r.Detail})
	}
	if cs := s.Options["name_charset"]; cs != "" {
		v.Charset = strings.ToUpper(strings.TrimSuffix(cs, " -> utf-8"))
	}

	// --- verdict
	label, class := statusKo(s.Status)
	v.Verdict = rptVerdict{Class: class, Exit: exitFor(s)}
	v.Verdict.ExitKo = exitKo[v.Verdict.Exit]
	adv := &v.Verdict.Advice
	switch {
	case s.Status == "ok":
		switch s.Command {
		case "scan":
			v.Verdict.Title = "사전 조사 완료"
			*adv = append(*adv, "아래 '이관 준비 점검'에서 주의 항목을 확인한 뒤 copy를 계획하세요.")
		case "copy", "sync":
			v.Verdict.Title = map[string]string{"copy": "기준 복사 완료", "sync": "증분 동기화 완료"}[s.Command] + " — 오류 없음"
			if dry {
				v.Verdict.Title = "시험 실행 완료 — 실제로 바뀐 것은 없습니다"
			} else {
				*adv = append(*adv, "다음 단계: verify -data -acl 로 원본과 대상이 같은지 확인하세요.")
			}
		case "verify":
			v.Verdict.Title = "검증 통과 — 원본과 대상이 일치합니다"
			if s.Options["data"] != "true" && !remote {
				*adv = append(*adv, "이번 검증은 메타데이터(크기·시각·권한) 기준입니다. 파일 내용까지 비교하려면 -data 를 붙이세요.")
			} else if s.Options["data"] == "true" {
				*adv = append(*adv, "모든 파일의 내용까지 바이트 단위로 비교했습니다. 이 보고서를 이관 완료(전환 승인) 근거로 보관하세요.")
			}
		default:
			v.Verdict.Title = "완료"
		}
	case s.Status == "differences found":
		n := c["mismatches"] + c["missing_in_target"] + c["extra_in_target"]
		v.Verdict.Title = fmt.Sprintf("차이 발견 — %s건", commas(n))
		if c["missing_in_target"]+c["mismatches"] > 0 {
			*adv = append(*adv, "sync 를 실행해 대상을 원본에 맞춘 뒤 verify 를 다시 실행하세요.")
		}
		if reasonN["data"] > 0 {
			*adv = append(*adv, "'내용' 차이는 크기·시각이 같아 일반 sync가 건너뜁니다. sync -checksum 으로 고치세요.")
		}
		if reasonN["extra"] > 0 {
			*adv = append(*adv, "'대상에만 있음'은 원본에서 지워진 항목입니다. 지우려면 sync -delete 를, 보고하지 않으려면 verify -noextra 를 쓰세요.")
		}
		if reasonN["temp"] > 0 {
			*adv = append(*adv, "중단된 실행의 임시 파일은 sync -delete 가 정리합니다.")
		}
		if reasonN["uid"]+reasonN["gid"] > 0 {
			*adv = append(*adv, "소유자 차이는 root(관리자)로 sync 해야 고쳐집니다. ID 체계가 다르면 -idmap 을 쓰세요.")
		}
	case s.Status == "completed with errors":
		v.Verdict.Title = fmt.Sprintf("%s 완료 — 오류 %s건", v.CmdKo, commas(c["errors"]))
		*adv = append(*adv, "같은 명령을 다시 실행하면 이미 끝난 항목은 건너뛰고 실패한 항목만 다시 시도합니다.")
	case strings.Contains(s.Status, "time limit"):
		v.Verdict.Title = "시간 제한(-stop-at / -max-time)으로 중지"
		*adv = append(*adv, "같은 명령을 다시 실행하면 이어서 진행합니다. 중지 시점의 임시 파일은 남지 않습니다.")
	case strings.HasSuffix(s.Status, "interrupted"):
		v.Verdict.Title = "사용자가 중단함"
		*adv = append(*adv, "같은 명령을 다시 실행하면 이어서 진행합니다.")
	case s.Status == "node failure":
		v.Verdict.Title = "일부 노드 실패"
		*adv = append(*adv, "아래 노드 표에서 실패한 노드를 확인하고, 원인을 고친 뒤 같은 remote 명령을 다시 실행하세요. 복사는 이어서 진행됩니다.")
	default:
		v.Verdict.Title = label
	}
	if v.Verdict.Title == "" {
		v.Verdict.Title = label
	}
	for _, ec := range v.ErrCats {
		if a, ok := errAdvice[ec.Key]; ok {
			*adv = append(*adv, a)
		}
	}
	if s.Truncated {
		*adv = append(*adv, fmt.Sprintf("기록이 많아 목록은 종류별 최대 %s건까지만 담았습니다. 전체는 -log 파일을 확인하세요.", commas(maxRecords)))
	}

	// --- key cards
	card := func(label, value, sub, class string) {
		v.Cards = append(v.Cards, rptCard{label, value, sub, class})
	}
	entries := c["files"] + c["dirs"] + c["symlinks"] + c["special"]
	switch s.Command {
	case "scan":
		card("파일", commas(c["files"]), "총 "+humanBytes(c["source_bytes"]), "")
		card("디렉터리", commas(c["dirs"]), "", "")
		avg := int64(0)
		if c["files"] > 0 {
			avg = c["source_bytes"] / c["files"]
		}
		card("평균 파일 크기", humanBytes(avg), "", "")
		if s.Scan != nil {
			var old, all int64
			for i, b := range s.Scan.AgeHistogram {
				all += b.Bytes
				if i >= 4 { // 1년 이상
					old += b.Bytes
				}
			}
			card("1년 넘게 안 바뀐 데이터", pctStr(pctOf(old, all)), humanBytes(old), "")
		}
		card("조사 속도 (항목/초)", commas(int64(rate(entries, s.Seconds))), durKo(s.Seconds), "")
		card("오류", commas(c["errors"]), "읽지 못한 항목", clsIf(c["errors"] > 0, "bad"))
	case "copy", "sync":
		card("복사함", commas(c["copied"]), humanBytes(c["copied_bytes"]), "")
		card("평균 전송 속도", humanBytes(int64(rate(c["copied_bytes"], s.Seconds)))+"/s", durKo(s.Seconds), "")
		card("처리 속도 (항목/초)", commas(int64(rate(entries, s.Seconds))), "원본 "+commas(entries)+"개 항목", "")
		card("변경 없음", commas(c["unchanged"]), "이미 같아 건너뜀", "")
		if c["metadata_updated"] > 0 || s.Command == "sync" {
			card("메타데이터만 갱신", commas(c["metadata_updated"]), "권한·소유자·시각·ACL", "")
		}
		if s.Options["delete"] == "true" || c["deleted"] > 0 {
			card("삭제함", commas(c["deleted"]), "-delete", "")
		}
		if c["final_sync_copied"] > 0 {
			card("최종 sync 복사", commas(c["final_sync_copied"]), "", "")
		}
		card("오류", commas(c["errors"]), "", clsIf(c["errors"] > 0, "bad"))
		card("경고", commas(c["warnings"]), "", clsIf(c["warnings"] > 0, "warn"))
	case "verify":
		checked := c["verified"] + c["mismatches"] + c["missing_in_target"]
		card("일치율", pctStr(pctOf(c["verified"], checked)), commas(c["verified"])+" / "+commas(checked)+" 항목", clsIf(c["verified"] < checked, "bad", "ok"))
		card("불일치", commas(c["mismatches"]), "", clsIf(c["mismatches"] > 0, "bad"))
		card("대상에 없음", commas(c["missing_in_target"]), "", clsIf(c["missing_in_target"] > 0, "bad"))
		card("대상에만 있음", commas(c["extra_in_target"]), "", clsIf(c["extra_in_target"] > 0, "bad"))
		if c["data_bytes_compared"] > 0 {
			card("내용 비교", humanBytes(c["data_bytes_compared"]), humanBytes(int64(rate(c["data_bytes_compared"], s.Seconds)))+"/s", "")
		} else if !remote {
			card("내용 비교", "안 함", "-data 를 붙이면 비교", "warn")
		}
		card("오류", commas(c["errors"]), "", clsIf(c["errors"] > 0, "bad"))
		card("경고", commas(c["warnings"]), "", clsIf(c["warnings"] > 0, "warn"))
	}

	// --- all counters in a fixed order
	seen := map[string]bool{}
	addC := func(k, label string) {
		val, ok := c[k]
		if !ok {
			return
		}
		seen[k] = true
		vs := commas(val)
		if byteCounters[k] {
			vs = humanBytes(val) + " (" + commas(val) + " B)"
		}
		v.Counters = append(v.Counters, rptKV{K: label, V: vs})
	}
	for _, kl := range counterKo {
		addC(kl.key, kl.label)
	}
	var rest []string
	for k := range c {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		addC(k, k)
	}

	// --- scan details
	if sc := s.Scan; sc != nil {
		var tf, tb int64
		for _, b := range sc.SizeHistogram {
			tf += b.Files
			tb += b.Bytes
		}
		for _, b := range sc.SizeHistogram {
			v.Size = append(v.Size, rptBucket{or2(bucketKo[b.Label], b.Label), b.Files, b.Bytes, pctOf(b.Files, tf), pctOf(b.Bytes, tb)})
		}
		tf, tb = 0, 0
		for _, b := range sc.AgeHistogram {
			tf += b.Files
			tb += b.Bytes
		}
		for _, b := range sc.AgeHistogram {
			v.Age = append(v.Age, rptBucket{or2(bucketKo[b.Label], b.Label), b.Files, b.Bytes, pctOf(b.Files, tf), pctOf(b.Bytes, tb)})
		}
		chk := func(item, value string, bad bool, badCls, okNote, badNote string) {
			cl, note := "ok", okNote
			if bad {
				cl, note = badCls, badNote
			}
			v.Checks = append(v.Checks, rptCheck{item, value, cl, note})
		}
		chk("읽기 오류", commas(c["errors"]), c["errors"] > 0, "bad", "모든 항목을 읽었습니다.",
			"읽지 못한 항목은 copy에서도 실패합니다. 오류 목록을 보고 권한을 확인하세요.")
		chk("대소문자만 다른 이름", commas(sc.CaseCollide), sc.CaseCollide > 0, "warn", "없음.",
			"Windows·SMB·macOS 대상에서는 둘 중 하나만 남습니다. 대상이 Unix(NFS)면 문제없습니다.")
		chk("Windows 비호환 이름", commas(sc.BadNames), sc.BadNames > 0, "warn", "없음.",
			"Windows·SMB 대상에서는 복사에 실패합니다. 아래 이름 점검 목록을 보고 이름을 바꾸세요.")
		if c["non_utf8_names"] > 0 || v.Charset != "" {
			chk("UTF-8이 아닌 이름", commas(c["non_utf8_names"]), c["non_utf8_names"] > 0 && v.Charset == "", "warn", "모든 이름이 UTF-8입니다.",
				"EUC-KR 등 옛 문자셋 이름입니다. UTF-8만 받는 대상(최신 NAS)에는 그대로 만들 수 없습니다. NFS면 -name-charset cp949로 조사·복사하고, SMB면 원본을 iocharset=utf8로 마운트하세요.")
		}
		if v.Charset != "" {
			if c["non_utf8_names"] > 0 {
				v.Checks[len(v.Checks)-1].Note = fmt.Sprintf("%s 이름을 UTF-8로 바꿔 만듭니다. 원본 이름은 바꾸지 않습니다.", v.Charset)
			}
			chk("변환할 수 없는 이름", commas(c["name_problems"]), c["name_problems"] > 0, "bad", "모든 이름을 UTF-8로 바꿀 수 있습니다.",
				"변환이 안 되거나, 255바이트를 넘거나, 다른 이름과 같아지는 항목입니다. copy에서 건너뛰고 오류로 남습니다. 아래 이름 점검 목록을 보고 대상에 만들 이름을 정하세요.")
		}
		chk("최장 경로", commas(sc.LongestPath)+"자", sc.LongestPath >= 260, "warn", "Windows 기본 경로 한도(260자) 안입니다.",
			"Windows 기본 경로 한도(260자)를 넘습니다. 대상이 Windows면 긴 경로 지원을 켜야 합니다.")
		chk("최대 디렉터리 깊이", fmt.Sprint(sc.MaxDepth), sc.MaxDepth > 64, "warn", "", "매우 깊은 트리입니다. 일부 도구·백업 소프트웨어가 처리하지 못할 수 있습니다.")
		chk("특수 파일 (FIFO·소켓·장치)", commas(c["special"]), c["special"] > 0, "warn", "없음.",
			Product+"는 특수 파일을 복사하지 않고 경고로 남깁니다. 필요하면 대상에서 다시 만드세요.")
		chk("sparse 파일", commas(sc.Sparse), sc.Sparse > 0, "warn", "없음.",
			"대상에서는 논리 크기만큼 공간을 차지할 수 있습니다. 대상 용량을 여유 있게 잡으세요.")
		chk("하드링크된 파일", commas(sc.Hardlinked), false, "", "copy가 같은 실행 안에서 하드링크를 유지합니다.", "")
		chk("빈 파일", commas(sc.EmptyFiles), false, "", "그대로 복사됩니다.", "")
		if c["excluded"] > 0 {
			chk("제외된 항목 (-exclude)", commas(c["excluded"]), false, "", "조사·복사 대상에서 빠집니다.", "")
		}
	}

	// --- remote nodes
	for _, n := range s.Nodes {
		lab, cl := statusKo(n.Status)
		rn := rptNode{Label: n.Label, Host: n.Host, Platform: n.Platform, Status: n.Status, StatusKo: lab, Class: cl,
			Elapsed: durKo(n.Seconds), Attempts: n.Attempts, Final: n.Final}
		nc := n.Counters
		switch s.Command {
		case "verify":
			rn.Main = commas(nc["verified"]) + " 일치"
			rn.Sub = fmt.Sprintf("불일치 %s · 없음 %s · 대상에만 %s", commas(nc["mismatches"]), commas(nc["missing_in_target"]), commas(nc["extra_in_target"]))
		default:
			rn.Main = commas(nc["copied"]) + "개 (" + humanBytes(nc["copied_bytes"]) + ")"
			rn.Sub = fmt.Sprintf("변경 없음 %s · 오류 %s", commas(nc["unchanged"]), commas(nc["errors"]))
		}
		v.Nodes = append(v.Nodes, rn)
	}

	// --- options
	oseen := map[string]bool{}
	for _, o := range optionKo {
		val, ok := s.Options[o.key]
		if !ok {
			continue
		}
		oseen[o.key] = true
		v.Options = append(v.Options, rptKV{K: o.label, V: optValueKo(o.key, val)})
	}
	var orest []string
	for k := range s.Options {
		if !oseen[k] {
			orest = append(orest, k)
		}
	}
	sort.Strings(orest)
	for _, k := range orest {
		v.Options = append(v.Options, rptKV{K: k, V: s.Options[k]})
	}

	nodeNote := map[string]bool{}
	for _, n := range s.Nodes { // remote runs also keep one English note per node; the table shows them
		nodeNote[n.Label] = true
	}
	for _, n := range s.Notes {
		if i := strings.IndexByte(n, ' '); i > 0 && nodeNote[n[:i]] && strings.Contains(n, "attempt(s)") {
			continue
		}
		v.Notes = append(v.Notes, noteKo(n))
	}
	return v
}

func warnKo(d string) string {
	switch {
	case strings.HasPrefix(d, "special file"):
		return "특수 파일(FIFO·소켓·장치)이라 복사하지 않았습니다"
	case strings.HasPrefix(d, "not present in target, skipped (-nodata)"):
		return "-nodata: 대상에 없는 파일이라 건너뛰었습니다"
	}
	_, l := errCategory(d)
	return "메타데이터(권한·소유자·ACL·시각) 적용 실패 — " + l
}

func optValueKo(k, v string) string {
	switch v {
	case "true":
		return "예"
	case "false":
		return "아니오"
	case "":
		return "없음"
	}
	switch {
	case k == "bwlimit" && strings.HasPrefix(v, "0 B"):
		return "제한 없음"
	case k == "mtime_window" && v == "0s":
		return "없음 (정확히 같아야 함)"
	}
	return v
}

func clsIf(cond bool, yes string, no ...string) string {
	if cond {
		return yes
	}
	if len(no) > 0 {
		return no[0]
	}
	return ""
}

func sortedCounts(m map[string]int64, labels map[string]string, total int64) []rptCount {
	out := make([]rptCount, 0, len(m))
	for k, n := range m {
		out = append(out, rptCount{Key: k, Label: or2(labels[k], k), N: n, Pct: pctOf(n, total)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].N != out[j].N {
			return out[i].N > out[j].N
		}
		return out[i].Key < out[j].Key
	})
	return out
}
