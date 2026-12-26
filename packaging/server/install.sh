#!/bin/sh
# Installs Trace Engine on a Linux computer with no screen, for this user:
# the program in ~/.local/lib/trace-engine-server, the command trace-engine
# in ~/.local/bin, and a service that runs it. Run it again to update.
set -eu
[ "$(id -u)" != 0 ] || { echo "Run this as the user Trace Engine should run as, not root." >&2; exit 1; }
command -v systemctl >/dev/null || { echo "This needs a Linux with systemd (Debian, Ubuntu, Fedora and most others)." >&2; exit 1; }
HERE=$(cd "$(dirname "$0")" && pwd)
LIB="$HOME/.local/lib/trace-engine-server"
BIN="$HOME/.local/bin"
UNITS="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
mkdir -p "$LIB" "$BIN" "$UNITS"
# Moved into place, so a running copy is not written over.
install -m 0755 "$HERE/trace-engine" "$LIB/trace-engine.new"
mv -f "$LIB/trace-engine.new" "$LIB/trace-engine"
if [ -d "$HERE/llama" ]; then
	mkdir -p "$LIB/llama"
	cp -Rf "$HERE/llama/." "$LIB/llama/"
fi
ln -sf "$LIB/trace-engine" "$BIN/trace-engine"
cat > "$UNITS/trace-engine.service" <<UNIT
[Unit]
Description=Trace Engine
After=network-online.target

[Service]
ExecStart=$LIB/trace-engine
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
UNIT
systemctl --user daemon-reload
systemctl --user enable trace-engine.service
systemctl --user restart trace-engine.service
# Keep it running when nobody is logged in.
if [ "$(loginctl show-user "$(id -un)" -p Linger --value 2>/dev/null)" != yes ] &&
	! loginctl enable-linger "$(id -un)" 2>/dev/null; then
	echo "To keep it running after you log out: sudo loginctl enable-linger $(id -un)"
fi
case ":$PATH:" in *":$BIN:"*) CMD=trace-engine ;; *) CMD="$BIN/trace-engine" ;; esac
echo "Trace Engine is running. Next:"
echo "  $CMD join      add this computer to your others"
echo "  $CMD share always   work for them whenever this computer is on"
echo "  $CMD jobs on   let them give it programs to run"
echo "  $CMD setup     install the AI engine, to answer questions here too"
echo "If a firewall is on, let your own network reach TCP 47632 and UDP 5353."
