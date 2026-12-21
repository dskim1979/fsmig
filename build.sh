#!/bin/sh
# Cross-compile static binaries for every supported platform into dist/.
set -e
cd "$(dirname "$0")"
VERSION=${VERSION:-$(sed -n 's/^var Version = "\(.*\)"/\1/p' internal/engine/report.go)}
TARGETS=${TARGETS:-"linux/amd64 linux/arm64 linux/ppc64le linux/s390x windows/amd64 windows/arm64 darwin/amd64 darwin/arm64 freebsd/amd64 aix/ppc64 solaris/amd64 illumos/amd64"}
rm -rf dist && mkdir -p dist
for t in $TARGETS; do
	os=${t%/*}; arch=${t#*/}
	ext=""; [ "$os" = windows ] && ext=".exe"
	out="dist/nexus-nas-$VERSION-$os-$arch$ext"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
		-ldflags "-s -w -X fsmig/internal/engine.Version=$VERSION" -o "$out" .
	echo "built $out"
done
(cd dist && sha256sum * > SHA256SUMS)
