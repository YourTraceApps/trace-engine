#!/bin/sh
# Builds "Trace Engine Preview.app": the app from this checkout, beside an
# installed Trace Engine and apart from it, with its own settings and links.
#   STATE  the state folder it uses
#   OUT    a new folder to build it into
#   SIGN   a signing identity (ad-hoc without one)
# It leaves out the engine for big models and never updates itself.
set -eu
cd "$(dirname "$0")/.."
: "${STATE:?set STATE to a state folder}" "${OUT:?set OUT to a new folder}"
APP="$OUT/Trace Engine Preview.app"
[ ! -e "$APP" ] || { echo "$APP is already there. Choose a new folder." >&2; exit 1; }
ID=com.thomaspeel.traceengine.preview
(cd app && swift build -c release --product TraceEngine && swift build -c release --product TraceEngineWindowApp)
BIN=$(cd app && swift build -c release --product TraceEngine --show-bin-path)
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources" "$APP/Contents/Frameworks"
cp "$BIN/TraceEngine" "$APP/Contents/MacOS/TraceEngine"
# What an app on another computer is shown by, as an app of its own.
mkdir -p "$APP/Contents/Helpers"
cp "$BIN/TraceEngineWindowApp" "$APP/Contents/Helpers/"
cp -R "$BIN/Sparkle.framework" "$APP/Contents/Frameworks/"
install_name_tool -add_rpath "@executable_path/../Frameworks" "$APP/Contents/MacOS/TraceEngine" 2>/dev/null || true
cp app/Resources/AppIcon.icns "$APP/Contents/Resources/"
cp -R "$BIN/TraceEngineApp_TraceEngineUI.bundle" "$APP/Contents/Resources/"
CGO_ENABLED=1 go build -trimpath -o "$APP/Contents/MacOS/gatewayd" ./cmd/gatewayd
cat > "$APP/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
	<key>CFBundleName</key><string>Trace Engine Preview</string>
	<key>CFBundleDisplayName</key><string>Trace Engine Preview</string>
	<key>CFBundleIdentifier</key><string>$ID</string>
	<key>CFBundleExecutable</key><string>TraceEngine</string>
	<key>CFBundleIconFile</key><string>AppIcon</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleShortVersionString</key><string>0.4</string>
	<key>CFBundleVersion</key><string>${BUILD:-$(git rev-list --count HEAD)}</string>
	<key>LSMinimumSystemVersion</key><string>26.0</string>
	<key>LSUIElement</key><true/>
	<key>LSEnvironment</key><dict><key>TRACE_ENGINE_STATE</key><string>$STATE</string></dict>
	<key>NSMicrophoneUsageDescription</key><string>An app you run on another of your computers can hear you while it is recording.</string>
	<key>NSLocalNetworkUsageDescription</key><string>Trace Engine looks for your other computers on this network so you can connect them.</string>
	<key>CFBundleURLTypes</key><array><dict>
		<key>CFBundleURLName</key><string>$ID</string>
		<key>CFBundleURLSchemes</key><array><string>traceengine-preview</string></array>
	</dict><dict>
		<key>CFBundleURLName</key><string>Web page</string>
		<key>CFBundleTypeRole</key><string>Viewer</string>
		<key>CFBundleURLSchemes</key><array><string>http</string><string>https</string></array>
	</dict></array>
</dict></plist>
PLIST
S="${SIGN:--}"
# Without an identity the hardened runtime would refuse the framework.
RUNTIME="--options runtime"; [ "$S" != "-" ] || RUNTIME=""
codesign --force --deep $RUNTIME --sign "$S" "$APP/Contents/Frameworks/Sparkle.framework"
codesign --force $RUNTIME --sign "$S" "$APP/Contents/MacOS/gatewayd"
codesign --force $RUNTIME --sign "$S" "$APP/Contents/Helpers/TraceEngineWindowApp"
codesign --force $RUNTIME --entitlements packaging/mac.entitlements --sign "$S" "$APP"
echo "Built $APP"
