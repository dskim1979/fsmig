#!/bin/sh
# nexus-nas acceptance test — runs on any Unix (Linux, AIX, Solaris, FreeBSD, macOS).
#
#   sh acceptance.sh ./nexus-nas-1.4.0-linux-amd64 [WORKDIR]
#
# Creates test data under WORKDIR (default ./nexus-nas-acceptance), runs the
# copy / sync / verify / QoS scenarios and prints PASS or FAIL for each.
# Only WORKDIR is touched; it is deleted at the start of every run.
# Run as root to also test ownership (chown) preservation.
#
# Optional: NEXUS_NAS_SSH_HOST=user@host  also runs a "remote -check" against
#           that host (key-based ssh must already work).

BIN=$1
WORK=${2:-./nexus-nas-acceptance}
if [ -z "$BIN" ] || [ ! -x "$BIN" ]; then
	echo "usage: sh $0 /path/to/nexus-nas-binary [WORKDIR]" >&2
	exit 3
fi
case $BIN in /*) ;; *) BIN=$(pwd)/$BIN ;; esac

SRC=$WORK/src
DST=$WORK/dst
LOG=$WORK/log
PASS=0
FAIL=0

rm -rf "$WORK"
mkdir -p "$SRC" "$DST" "$LOG" || exit 1

# expect NAME WANTED_EXIT_CODE nexus-nas-args...
expect() {
	name=$1 want=$2
	shift 2
	out=$LOG/$(echo "$name" | tr -c 'A-Za-z0-9\n' '_').log
	"$BIN" "$@" -progress 0 >"$out" 2>&1
	got=$?
	if [ "$got" = "$want" ]; then
		echo "PASS  $name"
		PASS=$((PASS + 1))
	else
		echo "FAIL  $name (exit $got, expected $want; see $out)"
		FAIL=$((FAIL + 1))
	fi
}

# check NAME shell-condition
check() {
	if eval "$2"; then
		echo "PASS  $1"
		PASS=$((PASS + 1))
	else
		echo "FAIL  $1"
		FAIL=$((FAIL + 1))
	fi
}

tmpleft() { find "$DST" -name '.fsmig-tmp-*' | wc -l | tr -d ' '; }

echo "== test data in $SRC"
i=0
while [ $i -lt 20 ]; do
	mkdir -p "$SRC/dir$i/sub"
	j=0
	while [ $j -lt 50 ]; do
		printf 'file %d/%d\n' $i $j >"$SRC/dir$i/f$j.txt"
		j=$((j + 1))
	done
	dd if=/dev/urandom of="$SRC/dir$i/sub/big.bin" bs=1024 count=256 2>/dev/null
	i=$((i + 1))
done
printf 'hello world 0001\n' >"$SRC/check.txt"
printf 'scratch\n' >"$SRC/skip.tmp"
chmod 600 "$SRC/dir1/f1.txt"
chmod 750 "$SRC/dir2"
ln -s dir0/f0.txt "$SRC/link-to-f0"
ln "$SRC/dir0/f1.txt" "$SRC/hardlink-f1"
mkdir "$SRC/empty-dir"
mkfifo "$SRC/a-fifo" 2>/dev/null   # special file: copy skips it with a warning
if [ "$(id -u)" = 0 ]; then
	chown 1234:5678 "$SRC/dir3/f3.txt"
fi
if command -v setfacl >/dev/null 2>&1; then
	setfacl -m u:nobody:r "$SRC/dir4/f4.txt" 2>/dev/null && HAVE_ACL=1
fi

echo "== 1. basic"
expect "version" 0 version
expect "scan" 0 scan -report "$WORK/scan.html" "$SRC"
check "scan report written" '[ -s "$WORK/scan.html" ]'
expect "copy -dry-run" 0 copy -dry-run "$SRC" "$DST"
check "dry-run changed nothing" '[ -z "$(ls -A "$DST")" ]'

echo "== 2. baseline copy and verification"
expect "copy" 0 copy -acl -exclude "*.tmp" -log "$WORK/copy.log" -report "$WORK/copy.html" "$SRC" "$DST"
expect "verify -data -acl (identical)" 0 verify -data -acl -exclude "*.tmp" "$SRC" "$DST"
check "excluded file not copied" '[ ! -e "$DST/skip.tmp" ]'
check "symlink kept as symlink" '[ -L "$DST/link-to-f0" ]'
check "file mode 600 kept" '[ "$(ls -l "$DST/dir1/f1.txt" | cut -c1-10)" = "-rw-------" ]'
check "hard link kept" '[ "$(ls -i "$DST/hardlink-f1" | awk "{print \$1}")" = "$(ls -i "$DST/dir0/f1.txt" | awk "{print \$1}")" ]'
check "empty directory copied" '[ -d "$DST/empty-dir" ]'
if [ "$(id -u)" = 0 ]; then
	check "owner 1234:5678 kept (root)" '[ "$(ls -n "$DST/dir3/f3.txt" | awk "{print \$3\":\"\$4}")" = "1234:5678" ]'
fi
if [ -n "$HAVE_ACL" ]; then
	check "POSIX ACL copied" 'getfacl -p "$DST/dir4/f4.txt" 2>/dev/null | grep -q "user:nobody:r"'
fi
expect "copy again (nothing to do)" 0 copy -acl -exclude "*.tmp" "$SRC" "$DST"
touch "$WORK/marker"
sleep 1
expect "sync -delete -dry-run" 0 sync -acl -delete -dry-run -exclude "*.tmp" "$SRC" "$DST"
check "dry-run did not touch the target root" '[ -z "$(find "$DST" -prune -newer "$WORK/marker")" ]'

echo "== 3. change detection and incremental sync"
sleep 1
printf 'changed\n' >>"$SRC/dir5/f5.txt"
printf 'new file\n' >"$SRC/dir6/new.txt"
rm "$SRC/dir7/f7.txt"
chmod 640 "$SRC/dir8/f8.txt"
expect "verify finds differences" 2 verify -exclude "*.tmp" "$SRC" "$DST"
expect "sync -delete" 0 sync -acl -delete -exclude "*.tmp" "$SRC" "$DST"
check "deleted file removed from target" '[ ! -e "$DST/dir7/f7.txt" ]'
check "new file copied" '[ -f "$DST/dir6/new.txt" ]'
expect "verify after sync" 0 verify -data -acl -exclude "*.tmp" "$SRC" "$DST"

echo "== 4. silent corruption: same size and mtime, different bytes"
printf 'HELLO world 0001\n' >"$DST/check.txt"
touch -r "$SRC/check.txt" "$DST/check.txt"
expect "metadata verify does not see it" 0 verify -exclude "*.tmp" "$SRC" "$DST"
expect "verify -data detects it" 2 verify -data -exclude "*.tmp" "$SRC" "$DST"
expect "sync -checksum repairs it" 0 sync -checksum -exclude "*.tmp" "$SRC" "$DST"
expect "verify -data after sync -checksum" 0 verify -data -exclude "*.tmp" "$SRC" "$DST"

echo "== 5. QoS: time limit, resume, pause"
rm -rf "$DST" && mkdir "$DST"
expect "copy stops at -max-time (exit 5)" 5 copy -files-per-sec 200 -max-time 2s "$SRC" "$DST"
check "no temp files left after stop" '[ "$(tmpleft)" = 0 ]'
check "only part was copied" '[ "$(find "$DST" -type f | wc -l)" -lt 1000 ]'
expect "rerun resumes and finishes" 0 copy "$SRC" "$DST"
expect "verify after resume" 0 verify -data "$SRC" "$DST"
rm -rf "$DST" && mkdir "$DST"
expect "schedule pause copies nothing (exit 5)" 5 copy -schedule "*=pause" -max-time 3s "$SRC" "$DST"
check "nothing copied while paused" '[ "$(find "$DST" -type f | wc -l)" -eq 0 ]'
expect "bwlimit copy" 0 copy -bwlimit 20M "$SRC" "$DST"
expect "invalid schedule is a usage error" 3 copy -schedule "Mon 08:00=1M" "$SRC" "$DST"

echo "== 6. distributed plan (2 nodes run one after another)"
rm -rf "$DST" && mkdir "$DST"
expect "scan -plan" 0 scan -plan-nodes 2 -plan-depth 1 -plan "$WORK/plan.json" "$SRC"
expect "node 0" 0 copy -plan "$WORK/plan.json" -node 0 "$SRC" "$DST"
expect "node 1" 0 copy -plan "$WORK/plan.json" -node 1 "$SRC" "$DST"
expect "final sync" 0 sync "$SRC" "$DST"
expect "verify distributed copy" 0 verify -data "$SRC" "$DST"

echo "== 7. leftover temp files after a crash (kill -9)"
mkdir -p "$WORK/crash/src"
dd if=/dev/urandom of="$WORK/crash/src/big.bin" bs=1024 count=8192 2>/dev/null
"$BIN" copy -bwlimit 1M -progress 0 "$WORK/crash/src" "$WORK/crash/dst" >/dev/null 2>&1 &
pid=$!
sleep 3
kill -9 $pid 2>/dev/null
wait $pid 2>/dev/null
check "kill -9 left a temp file" '[ "$(find "$WORK/crash/dst" -name ".fsmig-tmp-*" | wc -l)" -ge 1 ]'
sleep 6
expect "verify reports the leftover" 2 verify "$WORK/crash/src" "$WORK/crash/dst"
expect "sync -delete after crash" 0 sync -delete "$WORK/crash/src" "$WORK/crash/dst"
check "sync -delete removed the leftover" '[ "$(find "$WORK/crash/dst" -name ".fsmig-tmp-*" | wc -l)" -eq 0 ]'
expect "verify -data after crash recovery" 0 verify -data "$WORK/crash/src" "$WORK/crash/dst"

echo "== 8. EUC-KR (CP949) names -> UTF-8 target (-name-charset)"
E=$WORK/enc
K_DEPT=$(printf '\277\265\276\367\306\300')   # 영업팀 in EUC-KR
K_MEET=$(printf '\310\270\300\307\267\317')   # 회의록
K_TTOM=$(printf '\214\143')                   # 똠 (CP949 extension)
U_DEPT=$(printf '\354\230\201\354\227\205\355\214\200')
U_MEET=$(printf '\355\232\214\354\235\230\353\241\235')
U_TTOM=$(printf '\353\230\240')
mkdir -p "$E/src/$K_DEPT/$K_MEET" "$E/src/utf8"
k=0
while [ $k -lt 30 ]; do
	echo "minutes $k" >"$E/src/$K_DEPT/$K_MEET/$K_MEET$k.txt"
	k=$((k + 1))
done
echo x >"$E/src/$K_DEPT/$K_TTOM.txt"
echo u >"$E/src/utf8/$U_MEET.txt"
ln -s "$K_MEET" "$E/src/$K_DEPT/link"
chmod -R a-w "$E/src"
srcls() { (cd "$E/src" && ls -liR) 2>&1 | cksum; }
before=$(srcls)
expect "scan -name-charset" 0 scan -name-charset cp949 "$E/src"
expect "copy -name-charset cp949" 0 copy -name-charset cp949 "$E/src" "$E/dst"
check "target names are UTF-8" '[ -f "$E/dst/$U_DEPT/$U_MEET/${U_MEET}29.txt" ] && [ -f "$E/dst/$U_DEPT/$U_TTOM.txt" ] && [ -f "$E/dst/utf8/$U_MEET.txt" ]'
check "symlink target converted" '[ "$(ls -l "$E/dst/$U_DEPT/link" | sed "s/.* -> //")" = "$U_MEET" ]'   # no readlink on AIX
expect "verify -data -name-charset" 0 verify -data -name-charset cp949 "$E/src" "$E/dst"
expect "sync -delete -name-charset (nothing to do)" 0 sync -delete -name-charset cp949 "$E/src" "$E/dst"
check "sync deleted nothing" '[ "$(find "$E/dst" -type f | wc -l | tr -d " ")" = 32 ]'
expect "verify without -name-charset sees differences" 2 verify "$E/src" "$E/dst"
check "source unchanged (names, modes, sizes, mtimes)" '[ "$(srcls)" = "$before" ]'
chmod -R u+w "$E/src"
printf 'g\n' >"$E/src/utf8/$(printf 'bad\377\376').txt"   # neither UTF-8 nor CP949
expect "copy skips an unconvertible name (exit 1)" 1 copy -name-charset cp949 "$E/src" "$E/dst"
expect "verify reports it as missing (exit 2)" 2 verify -name-charset cp949 "$E/src" "$E/dst"

if [ -n "$HAVE_ACL" ]; then
	echo "== 9. -idmap translates POSIX ACL entries in every file"
	mkdir -p "$WORK/idm/src"
	k=0
	while [ $k -lt 20 ]; do
		echo $k >"$WORK/idm/src/f$k"
		k=$((k + 1))
	done
	setfacl -m u:1001:rwx "$WORK/idm/src"/f*
	printf 'uid 1001 2001\n' >"$WORK/idm/map.txt"
	expect "copy -acl -idmap" 0 copy -acl -idmap "$WORK/idm/map.txt" "$WORK/idm/src" "$WORK/idm/dst"
	check "all 20 ACL entries translated" '[ "$(getfacl -R -p -n "$WORK/idm/dst" 2>/dev/null | grep -c "user:2001:")" = 20 ]'
	expect "verify -acl -idmap" 0 verify -acl -idmap "$WORK/idm/map.txt" "$WORK/idm/src" "$WORK/idm/dst"
	expect "sync -acl -idmap (stable)" 0 sync -acl -idmap "$WORK/idm/map.txt" "$WORK/idm/src" "$WORK/idm/dst"
	check "ACL entries still translated after sync" '[ "$(getfacl -R -p -n "$WORK/idm/dst" 2>/dev/null | grep -c "user:2001:")" = 20 ]'
fi

NEXUS_NAS_SSH_HOST=${NEXUS_NAS_SSH_HOST:-$FSMIG_SSH_HOST} # old variable name still works
if [ -n "$NEXUS_NAS_SSH_HOST" ]; then
	echo "== 10. remote preflight on $NEXUS_NAS_SSH_HOST"
	expect "remote -check" 0 remote -hosts "$NEXUS_NAS_SSH_HOST" -bin-dir "$(dirname "$BIN")" -check copy "$SRC" "$DST"
fi

echo
echo "result: $PASS passed, $FAIL failed   (logs: $LOG)"
[ "$FAIL" = 0 ]
