#!/bin/sh
# Builds "Trace Engine.app" (unsigned, ad-hoc signed for this Mac) into build/.
# The gateway is bundled inside it and started by the app.
set -eu
cd "$(dirname "$0")/.."
ROOT=$(pwd)
APP="$ROOT/build/Trace Engine.app"

(cd app && swift build -c release --product TraceEngine && swift build -c release --product TraceEngineWindowApp)
BIN=$(cd app && swift build -c release --product TraceEngine --show-bin-path)

rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
cp "$BIN/TraceEngine" "$APP/Contents/MacOS/TraceEngine"
# What an app on another computer is shown by, as an app of its own.
mkdir -p "$APP/Contents/Helpers"
cp "$BIN/TraceEngineWindowApp" "$APP/Contents/Helpers/"
# Sparkle (updates) lives in Contents/Frameworks.
mkdir -p "$APP/Contents/Frameworks"
cp -R "$BIN/Sparkle.framework" "$APP/Contents/Frameworks/"
install_name_tool -add_rpath "@executable_path/../Frameworks" "$APP/Contents/MacOS/TraceEngine" 2>/dev/null || true
cp "$ROOT/app/Resources/AppIcon.icns" "$APP/Contents/Resources/AppIcon.icns"
# The fonts and other resources of the UI target.
cp -R "$BIN/TraceEngineApp_TraceEngineUI.bundle" "$APP/Contents/Resources/"
# cgo stays on (also when cross-building an arch) so the gateway reads idle
# time, full screen and battery through CoreGraphics and IOKit.
CGO_ENABLED=1 go build -trimpath -o "$APP/Contents/MacOS/gatewayd" ./cmd/gatewayd

# The combining runtime: llama.cpp's server and RPC worker from the pinned
# macOS arm64 release (checked against packaging/llamacpp.sums), with only
# the libraries they load, in Contents/Helpers/llama/. Symlinked library
# names are copied as plain files, so nothing in the bundle is a link.
LLAMA_TGZ=$(./scripts/llamacpp-fetch.sh "llama-$(./scripts/llamacpp-fetch.sh tag)-bin-macos-arm64.tar.gz")
LX=$(mktemp -d)
tar -xzf "$LLAMA_TGZ" -C "$LX"
LSRC=$(find "$LX" -maxdepth 2 -name llama-server -type f -exec dirname {} \;)
[ -n "$LSRC" ] || { echo "build-app: llama-server is not in $LLAMA_TGZ" >&2; exit 1; }
H="$APP/Contents/Helpers/llama"
mkdir -p "$H"
todo="llama-server ggml-rpc-server"
while [ -n "$todo" ]; do
	set -- $todo; f=$1; shift; todo="$*"
	[ -e "$H/$f" ] && continue
	[ -e "$LSRC/$f" ] || { echo "build-app: $f is missing from the llama.cpp release" >&2; exit 1; }
	cp -L "$LSRC/$f" "$H/$f"
	for dep in $(otool -L "$LSRC/$f" | awk '/@rpath\//{sub("@rpath/","",$1); print $1}'); do
		[ "$dep" = "$f" ] || todo="$todo $dep"
	done
done
cp "$LSRC/LICENSE" "$APP/Contents/Resources/llama.cpp-LICENSE"
for f in LICENSE NOTICE THIRD_PARTY_NOTICES.md THIRD_PARTY_LICENSES.txt; do cp "$ROOT/$f" "$APP/Contents/Resources/"; done
rm -rf "$LX"
xattr -cr "$H"

cat > "$APP/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key><string>Trace Engine</string>
	<key>CFBundleDisplayName</key><string>Trace Engine</string>
	<key>CFBundleIdentifier</key><string>com.thomaspeel.traceengine</string>
	<key>CFBundleExecutable</key><string>TraceEngine</string>
	<key>CFBundleIconFile</key><string>AppIcon</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleShortVersionString</key><string>${VERSION:-$(sed -n 's/.*Version = "\(.*\)"/\1/p' internal/brand/brand.go)}</string>
	<key>CFBundleVersion</key><string>${BUILD:-1}</string>
	<key>LSMinimumSystemVersion</key><string>26.0</string>
	<key>LSUIElement</key><true/>
	<key>NSMicrophoneUsageDescription</key><string>An app you run on another of your computers can hear you while it is recording.</string>
	<key>NSLocalNetworkUsageDescription</key><string>Trace Engine looks for your other computers on this network so you can connect them.</string>
	<key>CFBundleURLTypes</key>
	<array><dict>
		<key>CFBundleURLName</key><string>com.thomaspeel.traceengine</string>
		<key>CFBundleURLSchemes</key><array><string>traceengine</string></array>
	</dict><dict>
		<key>CFBundleURLName</key><string>Web page</string>
		<key>CFBundleTypeRole</key><string>Viewer</string>
		<key>CFBundleURLSchemes</key><array><string>http</string><string>https</string></array>
	</dict></array>
</dict>
</plist>
PLIST

# Ad-hoc signature for running on this Mac. A release build re-signs
# with the Developer ID for other Macs.
for f in "$H"/*.dylib "$H/ggml-rpc-server" "$H/llama-server"; do codesign --force --sign - "$f"; done
codesign --force --sign - "$APP/Contents/MacOS/gatewayd"
codesign --force --sign - "$APP/Contents/Helpers/TraceEngineWindowApp"
codesign --force --deep --sign - "$APP"
echo "Built $APP"
