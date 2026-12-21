#!/bin/sh
# Build a release: run tests, cross-compile every platform, and assemble one
# folder (plus .zip / .tar.gz of it) that is used as-is — nothing to install.
set -e
cd "$(dirname "$0")"
VERSION=$(sed -n 's/^var Version = "\(.*\)"/\1/p' internal/engine/report.go)
NAME=nexus-nas-$VERSION
OUT=release/$NAME

echo "== test"
go vet ./...
go test -count=1 ./...

echo "== build"
./build.sh

echo "== package $OUT"
rm -rf "release/$NAME" "release/$NAME.zip" "release/$NAME.tar.gz"
mkdir -p "$OUT/examples"
cp dist/nexus-nas-"$VERSION"-* "$OUT/"
cp README.md USER_GUIDE.md CHANGES.md "$OUT/"
cp examples/* "$OUT/examples/"
mkdir -p "$OUT/test" && cp test/acceptance.sh "$OUT/test/"
(cd "$OUT" && sha256sum nexus-nas-* > SHA256SUMS)

(cd release && tar czf "$NAME.tar.gz" "$NAME")
python3 - "$NAME" <<'EOF'
import os, sys, zipfile
name = sys.argv[1]
os.chdir("release")
with zipfile.ZipFile(name + ".zip", "w", zipfile.ZIP_DEFLATED) as z:
    for root, _, files in os.walk(name):
        for f in sorted(files):
            p = os.path.join(root, f)
            info = zipfile.ZipInfo.from_file(p)
            if f.startswith("nexus-nas-") and not f.endswith(".exe"):
                info.external_attr = 0o100755 << 16  # keep Unix binaries executable
            with open(p, "rb") as fh:
                z.writestr(info, fh.read(), zipfile.ZIP_DEFLATED)
EOF
(cd release && sha256sum "$NAME.tar.gz" "$NAME.zip" > "$NAME.archives.sha256")
ls -l release
