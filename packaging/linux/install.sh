#!/bin/sh
# Installs Trace Engine for this user: the programs in ~/.local/lib/trace-engine
# (with a link in ~/.local/bin), a menu entry, the icon, and a start-at-login
# entry. Nothing needs sudo.
set -eu
HERE=$(cd "$(dirname "$0")" && pwd)
BIN="$HOME/.local/bin"
LIB="$HOME/.local/lib/trace-engine"
APPS="$HOME/.local/share/applications"
ICONS="$HOME/.local/share/icons/hicolor/256x256/apps"
AUTO="${XDG_CONFIG_HOME:-$HOME/.config}/autostart"
# Its windows use the system's WebKitGTK: 4.1 on newer systems, 4.0 on older.
have() { PATH="$PATH:/sbin:/usr/sbin" ldconfig -p | grep -q "$1"; }
if have libwebkit2gtk-4.1.so.0; then
	APP=traceengine-webkit41
elif have libwebkit2gtk-4.0.so.37; then
	APP=traceengine-webkit40
else
	echo "Trace Engine's windows need WebKitGTK. Install it, then run this again:" >&2
	echo "  Ubuntu, Debian:  sudo apt install libwebkit2gtk-4.1-0" >&2
	echo "  Fedora:          sudo dnf install webkit2gtk4.1" >&2
	exit 1
fi
mkdir -p "$BIN" "$LIB/llama" "$APPS" "$ICONS" "$AUTO"
install -m 0755 "$HERE/$APP" "$LIB/traceengine"
# The helpers for running a model on several computers together stay in
# llama/ beside the program, where it looks for them.
install -m 0755 "$HERE/llama/llama-server" "$HERE/llama/ggml-rpc-server" "$LIB/llama/"
install -m 0644 "$HERE/llama/LICENSE" "$LIB/llama/"
rm -f "$BIN/traceengine"
ln -s "$LIB/traceengine" "$BIN/traceengine"
install -m 0644 "$HERE/trace-engine.png" "$ICONS/trace-engine.png"
sed "s|^Exec=.*|Exec=$BIN/traceengine|" "$HERE/trace-engine.desktop" > "$APPS/trace-engine.desktop"
cp "$APPS/trace-engine.desktop" "$AUTO/trace-engine.desktop"
echo "Installed. Start it from your app menu, or run: $BIN/traceengine &"
echo "It also starts when you log in. Remove $AUTO/trace-engine.desktop to stop that."
echo
echo "Trace Engine shows in the system tray. On GNOME, the tray needs the"
echo "'AppIndicator and KStatusNotifierItem Support' extension."
echo "Running a model on your computers together also needs libvulkan1:"
echo "sudo apt install libvulkan1"
