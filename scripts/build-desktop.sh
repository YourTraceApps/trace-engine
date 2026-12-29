#!/bin/sh
# Builds Trace Engine for Windows and Linux into dist/. The windows use the
# system web view, which needs a C compiler per system, so the build runs in
# Docker (packaging/desktop-build). Needs Docker running.
#
#   ./scripts/build-desktop.sh
set -eu
cd "$(dirname "$0")/.."
VERSION=${VERSION:-$(sed -n 's/.*Version = "\(.*\)"/\1/p' internal/brand/brand.go)}
IMAGE=trace-engine-desktop-build
docker info >/dev/null 2>&1 || { echo "build-desktop: start Docker first" >&2; exit 1; }
docker build -q -t $IMAGE packaging/desktop-build >/dev/null
docker build -q --platform linux/amd64 -t $IMAGE-amd64 packaging/desktop-build >/dev/null
MOD=$(go env GOMODCACHE)
# A Mac's tar would add its own file details, which Linux complains about.
PLAIN=
tar --version | grep -q bsdtar && PLAIN="--no-xattrs --no-mac-metadata"
# The combining runtime (llama.cpp), pinned in packaging/llamacpp.sums.
LTAG=$(./scripts/llamacpp-fetch.sh tag)
LCOMMIT=$(./scripts/llamacpp-fetch.sh commit)
# Only the Windows and Linux outputs: dist/mac holds the signed Mac release.
rm -rf dist/TraceEngine-* dist/trace-engine-* && mkdir -p dist

# Windows (x64; Windows on ARM runs it through its built-in emulation).
W=dist/TraceEngine-windows-amd64
mkdir -p "$W"
docker run --rm -v "$(pwd)":/src -v "$MOD":/go/pkg/mod $IMAGE sh -c "
  CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CC=x86_64-w64-mingw32-gcc CXX=x86_64-w64-mingw32-g++ \
    CGO_CXXFLAGS=-I/src/packaging/desktop-build/shim \
    go build -trimpath -ldflags '-H=windowsgui -extldflags=-static' -o $W/TraceEngine.exe ./cmd/traceengine"
cp packaging/windows/README.txt LICENSE NOTICE THIRD_PARTY_NOTICES.md THIRD_PARTY_LICENSES.txt "$W/"
# llama.cpp's Vulkan release in llama/ beside TraceEngine.exe: the server
# and RPC worker, with the libraries they load (every ggml backend, as the
# CPU one is picked at run time, but not the other tools' libraries).
LZIP=$(./scripts/llamacpp-fetch.sh "llama-$LTAG-bin-win-vulkan-x64.zip")
LX=$(mktemp -d)
unzip -q "$LZIP" -d "$LX"
mkdir -p "$W/llama"
for f in "$LX"/llama-server.exe "$LX"/ggml-rpc-server.exe "$LX"/*.dll; do
	case "$(basename "$f")" in llama-server-impl.dll) ;; llama-*-impl.dll) continue ;; esac
	cp "$f" "$W/llama/"
done
cp "$LX"/LICENSE-* "$W/llama/" 2>/dev/null || true
cp packaging/llamacpp-LICENSE "$W/llama/LICENSE"
rm -rf "$LX"
(cd dist && zip -qr "TraceEngine-$VERSION-windows.zip" "TraceEngine-windows-amd64")

# Linux, both chip types.
for arch in arm64 amd64; do
	L=dist/trace-engine-linux-$arch
	mkdir -p "$L"
	img=$IMAGE; plat=linux/arm64
	[ $arch = amd64 ] && img=$IMAGE-amd64 && plat=linux/amd64
	docker run --rm --platform $plat -v "$(pwd)":/src -v "$MOD":/go/pkg/mod $img sh -c "
	  export CGO_ENABLED=1 CGO_CXXFLAGS='-O2 -g -include /src/packaging/desktop-build/shim-linux/webkit_name.h'
	  go build -trimpath -o $L/traceengine-webkit40 ./cmd/traceengine
	  # Its own cache: Go would otherwise reuse the 4.0 build, as it does not
	  # notice that the library behind the same name changed.
	  GOCACHE=/tmp/webkit41 PKG_CONFIG_PATH=/opt/webkit41 go build -trimpath -o $L/traceengine-webkit41 ./cmd/traceengine
	  readelf -d $L/traceengine-webkit40 | grep -q libwebkit2gtk-4.0 && readelf -d $L/traceengine-webkit41 | grep -q libwebkit2gtk-4.1 || {
	    echo 'build-desktop: a Linux build uses the wrong WebKitGTK' >&2; exit 1; }"
	cp packaging/linux/install.sh packaging/linux/trace-engine.desktop LICENSE NOTICE THIRD_PARTY_NOTICES.md THIRD_PARTY_LICENSES.txt "$L/"
	# llama.cpp built from the pinned tag (its commit checked) with RPC and
	# Vulkan, linked statically and for any CPU of the type, into llama/.
	# Built once per tag and chip type, then reused from build/.
	LB=build/llamacpp-linux-$arch-$LTAG
	if [ ! -f "$LB/.complete" ]; then
		rm -rf "$LB" && mkdir -p "$LB"
		docker run --rm --platform $plat -v "$(pwd)/$LB":/out $img sh -c "
		  set -e
		  git init -q /tmp/llama && cd /tmp/llama
		  git fetch -q --depth 1 https://github.com/ggml-org/llama.cpp refs/tags/$LTAG
		  git checkout -q FETCH_HEAD
		  [ \"\$(git rev-parse HEAD)\" = $LCOMMIT ] || { echo 'llama.cpp $LTAG is not commit $LCOMMIT' >&2; exit 1; }
		  cmake -S . -B b -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF -DGGML_NATIVE=OFF -DGGML_OPENMP=OFF \\
		    -DGGML_RPC=ON -DGGML_VULKAN=ON -DLLAMA_BUILD_TESTS=OFF -DLLAMA_BUILD_EXAMPLES=OFF \\
		    -DLLAMA_USE_PREBUILT_UI=OFF -DLLAMA_BUILD_UI=OFF -DLLAMA_OPENSSL=OFF \\
		    -DVulkan_INCLUDE_DIR=/usr/local/include >/out/cmake.log 2>&1
		  cmake --build b -j \$(nproc) --target llama-server ggml-rpc-server >/out/build.log 2>&1
		  cp b/bin/llama-server b/bin/ggml-rpc-server /out/"
		touch "$LB/.complete"
	fi
	mkdir -p "$L/llama"
	cp "$LB/llama-server" "$LB/ggml-rpc-server" "$L/llama/"
	cp packaging/llamacpp-LICENSE "$L/llama/LICENSE"
	cp internal/desktop/icons/icon-256.png "$L/trace-engine.png"
	(cd dist && COPYFILE_DISABLE=1 tar $PLAIN -czf "trace-engine-$VERSION-linux-$arch.tar.gz" "trace-engine-linux-$arch")
done
ls -lh dist/*.zip dist/*.tar.gz
