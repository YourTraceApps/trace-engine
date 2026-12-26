#!/bin/sh
# Redraws app/Resources/AppIcon.icns from scripts/icon/MakeIcon.swift and the
# Trace loop shape in app/Sources/TraceEngineUI/TraceMark.swift.
set -eu
cd "$(dirname "$0")/.."
TMP=$(mktemp -d)
swiftc -parse-as-library -o "$TMP/make" app/Sources/TraceEngineUI/TraceMark.swift scripts/icon/MakeIcon.swift
"$TMP/make" "$TMP/AppIcon.iconset"
iconutil -c icns "$TMP/AppIcon.iconset" -o app/Resources/AppIcon.icns
# The same artwork for the setup window and the Windows/Linux app.
cp "$TMP/AppIcon.iconset/icon_256x256@2x.png" app/Sources/TraceEngineUI/Images/app-icon.png
cp "$TMP/AppIcon.iconset/icon_16x16.png" internal/desktop/icons/icon-16.png
cp "$TMP/AppIcon.iconset/icon_32x32.png" internal/desktop/icons/icon-32.png
cp "$TMP/AppIcon.iconset/icon_32x32@2x.png" internal/desktop/icons/icon-64.png
cp "$TMP/AppIcon.iconset/icon_256x256.png" internal/desktop/icons/icon-256.png
rm "$TMP/AppIcon.iconset/site-1024.png"
rm -rf "$TMP"
echo "Wrote app/Resources/AppIcon.icns and the PNG copies"
