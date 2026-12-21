#!/bin/sh
# Builds the sample reports in docs/samples from a synthetic department share.
#
#   sh docs/samples/make-samples.sh ./nexus-nas [WORKDIR]
#
# The tree has Korean names and the usual migration problems (unreadable
# folder, Windows-incompatible names, case-only collisions, a FIFO, a sparse
# file, hard links, a long path). It then runs scan, copy, verify (with
# planted differences), sync, verify again and a 2-node remote copy, and
# writes each report as JSON and as Korean HTML. Paths and the host name are
# replaced with neutral ones (/mnt/old_nas/dept, fileserver01) by
# re-rendering the JSON with "nexus-nas report".
# Run as a normal user (the unreadable-folder error needs that).

BIN=$1
WORK=${2:-./nexus-nas-samples-work}
OUT=$(cd "$(dirname "$0")" && pwd)
if [ -z "$BIN" ] || [ ! -x "$BIN" ]; then
	echo "usage: sh $0 /path/to/nexus-nas [WORKDIR]" >&2
	exit 3
fi
case $BIN in /*) ;; *) BIN=$(pwd)/$BIN ;; esac
rm -rf "$WORK"
mkdir -p "$WORK" || exit 1
WORK=$(cd "$WORK" && pwd)
SRC=$WORK/src
DST=$WORK/dst
J=$WORK/json
mkdir -p "$SRC" "$DST" "$J"

now=$(date +%s)
day=86400
# mk PATH BYTES AGE_DAYS: file with random content and an old mtime
mk() {
	mkdir -p "$(dirname "$1")"
	head -c "$2" /dev/urandom >"$1"
	touch -d "@$((now - $3 * day))" "$1"
}

echo "== building sample tree in $SRC"
i=0
while [ $i -lt 120 ]; do
	y=$((2019 + i % 7))
	mk "$SRC/영업팀/$y/견적서/견적서_$(printf %03d $i).xlsx" $((20000 + i * 900)) $(((2026 - y) * 365 + i % 300))
	mk "$SRC/영업팀/$y/계약서/계약서_$(printf %03d $i).pdf" $((150000 + i * 4000)) $(((2026 - y) * 365 + i % 200))
	i=$((i + 1))
done
i=0
while [ $i -lt 400 ]; do
	mk "$SRC/개발팀/src/모듈$((i % 12))/file_$i.go" $((800 + i * 37 % 9000)) $((i % 90))
	i=$((i + 1))
done
i=0
while [ $i -lt 25 ]; do
	mk "$SRC/개발팀/빌드산출물/release-$i.tar.gz" $((1500000 + i * 200000)) $((30 + i * 20))
	i=$((i + 1))
done
i=0
while [ $i -lt 30 ]; do
	mk "$SRC/디자인팀/원본/시안_$i.psd" $((2000000 + i * 150000)) $((200 + i * 30))
	mk "$SRC/디자인팀/내보내기/시안_$i.png" $((300000 + i * 10000)) $((150 + i * 30))
	i=$((i + 1))
done
mk "$SRC/공용/교육자료/신입사원_교육.mp4" 24000000 900
mk "$SRC/공용/교육자료/보안교육_2025.mp4" 18000000 400
i=0
while [ $i -lt 600 ]; do
	mk "$SRC/공용/문서/$((i % 20))/회의록_$i.docx" $((5000 + i * 91 % 60000)) $((i * 5 % 3000))
	i=$((i + 1))
done
i=0
while [ $i -lt 40 ]; do
	mk "$SRC/인사팀/급여/2025-$(printf %02d $((i % 12 + 1)))_$i.xlsx" 45000 $((i * 9))
	i=$((i + 1))
done
mkdir -p "$SRC/공용/빈폴더" "$SRC/개발팀/run" "$SRC/개발팀/vm"
: >"$SRC/공용/문서/빈파일.txt"
# migration problems
printf 'x\n' >"$SRC/공용/회의록:최종.txt"   # ':' is invalid on Windows
printf 'x\n' >"$SRC/공용/CON.txt"           # reserved device name
printf 'x\n' >"$SRC/공용/메모."             # trailing dot
printf 'a\n' >"$SRC/공용/Readme.txt"
printf 'b\n' >"$SRC/공용/README.txt"        # differs only by case
mkfifo "$SRC/개발팀/run/app.pipe"
truncate -s 64M "$SRC/개발팀/vm/disk.img"  # sparse
ln "$SRC/영업팀/2025/계약서/계약서_006.pdf" "$SRC/공용/계약서_사본.pdf"
deep="$SRC/공용/프로젝트_아카이브_2019년_상반기_고객사_요구사항_정리"
deep="$deep/고객사별_세부_요구사항_및_회의_결과_정리본_최종/설계_검토_회의록_및_첨부자료_보관용_폴더"
mk "$deep/최종_승인본_검토의견_반영_완료_버전_보관용.docx" 12000 1200
mkdir -p "$SRC/인사팀/급여(잠김)"
printf 'secret\n' >"$SRC/인사팀/급여(잠김)/연봉표.xlsx"

# neutral paths in the published samples
render() { # render NAME TITLE
	sed -e "s#$SRC#/mnt/old_nas/dept#g" -e "s#$WORK/dst2#/mnt/new_nas/dept#g" -e "s#$DST#/mnt/new_nas/dept#g" \
		-e "s#$WORK#/opt/nexus-nas#g" -e "s#^  \"host\": \"[^\"]*\"#  \"host\": \"fileserver01\"#" \
		-e "s#\"$(id -un) (#\"fileadm (#g" \
		"$J/$1.json" >"$OUT/$1.json"
	"$BIN" report -title "$2" "$OUT/$1.json" "$OUT/$1.html" >/dev/null
	echo "   -> $OUT/$1.html"
}
run() { # run NAME nexus-nas-args...
	n=$1
	shift
	"$BIN" "$@" -progress 0 -report "$J/$n.json" >"$WORK/$n.out" 2>&1
	echo "== $n: exit $?"
}

run scan scan -plan-nodes 2 -plan "$WORK/plan.json" "$SRC"
render scan "영업·개발·디자인 공유 이관 — 사전 조사"

chmod 000 "$SRC/인사팀/급여(잠김)"
run copy copy -acl "$SRC" "$DST"
chmod 755 "$SRC/인사팀/급여(잠김)"
chmod 755 "$DST/인사팀/급여(잠김)" 2>/dev/null # copied with the source's 000 mode
render copy "1차 기준 복사 — 부서 공유"

# plant differences
sleep 1
printf 'X' | dd of="$DST/영업팀/2024/견적서/견적서_005.xlsx" bs=1 seek=100 conv=notrunc 2>/dev/null
touch -r "$SRC/영업팀/2024/견적서/견적서_005.xlsx" "$DST/영업팀/2024/견적서/견적서_005.xlsx"
rm "$DST/공용/문서/3/회의록_63.docx"
chmod 600 "$DST/개발팀/src/모듈1/file_1.go"
printf 'old\n' >"$DST/공용/문서/옛날_메모.txt"
printf 'new\n' >>"$SRC/개발팀/src/모듈2/file_2.go"
mk "$SRC/영업팀/2025/견적서/견적서_신규.xlsx" 30000 0
run verify-diff verify -data -acl "$SRC" "$DST"
render verify-diff "1차 정합성 검증 — 차이 발견"

run sync sync -acl -delete -checksum "$SRC" "$DST"
render sync "증분 동기화 — 전환 직전"

run verify-ok verify -data -acl "$SRC" "$DST"
render verify-ok "최종 정합성 검증 — 전환 승인용"

# 2-node remote copy through a fake ssh that runs "remote" commands locally
home=$WORK/home
mkdir -p "$home"
cat >"$WORK/fake-ssh" <<EOF
#!/bin/sh
while [ \$# -gt 0 ]; do case "\$1" in -o) shift 2;; -*) shift;; *) break;; esac; done
shift
cd "$home" && exec sh -c "\$*"
EOF
cat >"$WORK/fake-scp" <<EOF
#!/bin/sh
while [ \$# -gt 2 ]; do case "\$1" in -o) shift 2;; *) shift;; esac; done
src=\${1#*:}; dst=\${2#*:}
cd "$home" && cp "\$src" "\$dst"
EOF
chmod +x "$WORK/fake-ssh" "$WORK/fake-scp"
"$BIN" remote -hosts migr01,migr02 -plan "$WORK/plan.json" -ssh "$WORK/fake-ssh" -scp "$WORK/fake-scp" \
	-out "$WORK/run" -report "$J/remote.json" -progress 1h copy -acl "$SRC" "$WORK/dst2" >"$WORK/remote.out" 2>&1
echo "== remote: exit $?"
render remote "분산 복사 — 노드 2대"
