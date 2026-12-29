#!/bin/sh
# Builds Trace Engine for Linux computers with no screen into dist/server/:
# one program with no libraries to install, for Intel/AMD and ARM chips.
set -eu
cd "$(dirname "$0")/.."
VERSION=${VERSION:-$(sed -n 's/.*Version = "\(.*\)"/\1/p' internal/brand/brand.go)}
OUT=dist/server
mkdir -p $OUT
# A Mac's tar would add its own file details, which Linux complains about.
PLAIN=
tar --version | grep -q bsdtar && PLAIN="--no-xattrs --no-mac-metadata"
for arch in amd64 arm64; do
	D=$OUT/trace-engine-server-linux-$arch
	rm -rf "$D" && mkdir -p "$D"
	CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags '-s -w' -o "$D/trace-engine" ./cmd/gatewayd
	cp packaging/server/install.sh LICENSE NOTICE THIRD_PARTY_NOTICES.md THIRD_PARTY_LICENSES.txt "$D/"
	COPYFILE_DISABLE=1 tar $PLAIN -C $OUT -czf "$OUT/trace-engine-server-$VERSION-linux-$arch.tar.gz" "trace-engine-server-linux-$arch"
done
ls -lh $OUT/*.tar.gz
