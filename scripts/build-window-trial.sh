#!/bin/sh
# Builds "Trace Window Trial.app" into build/: an app running on one Mac,
# shown and used on another. A trial, before it goes into Trace Engine.
# SIGN names a signing identity, so macOS remembers what you allowed it
# between builds; without one it asks again each time.
set -eu
cd "$(dirname "$0")/.."
APP="$PWD/build/Trace Window Trial.app"
(cd app && swift build -c release --product WindowTrial)
rm -rf "$APP" && mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
cp app/.build/release/WindowTrial "$APP/Contents/MacOS/WindowTrial"
cp app/Resources/AppIcon.icns "$APP/Contents/Resources/AppIcon.icns"
cat > "$APP/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
	<key>CFBundleName</key><string>Trace Window Trial</string>
	<key>CFBundleIdentifier</key><string>com.thomaspeel.traceengine.windowtrial</string>
	<key>CFBundleExecutable</key><string>WindowTrial</string>
	<key>CFBundleIconFile</key><string>AppIcon</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleShortVersionString</key><string>0.1</string>
	<key>CFBundleVersion</key><string>1</string>
	<key>LSMinimumSystemVersion</key><string>26.0</string>
	<key>NSLocalNetworkUsageDescription</key><string>Finds your other Mac, so you can use its apps from this one.</string>
	<key>NSBonjourServices</key><array><string>_tracewindow._tcp</string></array>
</dict></plist>
PLIST
codesign --force --options runtime --sign "${SIGN:--}" "$APP"
echo "Built $APP"
