#!/bin/sh
# Prints the path of a release file of the pinned llama.cpp build
# (packaging/llamacpp.sums), downloading it first if it is not already in
# the cache folder. A file whose SHA-256 is not the pinned one is deleted
# and the script fails: nothing unchecked is ever used.
#
#   ./scripts/llamacpp-fetch.sh tag              prints the pinned tag
#   ./scripts/llamacpp-fetch.sh commit           prints the pinned commit
#   ./scripts/llamacpp-fetch.sh <asset name>     prints the checked file's path
#
# LLAMACPP_CACHE sets the cache folder (build/llamacpp-cache by default).
set -eu
cd "$(dirname "$0")/.."
SUMS=packaging/llamacpp.sums
fail() { echo "llamacpp-fetch: $*" >&2; exit 1; }
TAG=$(awk '$1=="tag"{print $2}' "$SUMS")
[ -n "$TAG" ] || fail "no tag in $SUMS"
case "${1:?usage: llamacpp-fetch.sh tag|commit|<asset>}" in
tag) echo "$TAG"; exit 0 ;;
commit) awk '$1=="commit"{print $2}' "$SUMS"; exit 0 ;;
esac
ASSET=$1
case "$ASSET" in */* | .*) fail "not an asset name: $ASSET" ;; esac
WANT=$(awk -v a="$ASSET" 'length($1)==64 && $2==a {print $1}' "$SUMS")
[ -n "$WANT" ] || fail "$ASSET is not in $SUMS"
CACHE=${LLAMACPP_CACHE:-build/llamacpp-cache}
mkdir -p "$CACHE"
F="$CACHE/$ASSET"
sum() { shasum -a 256 "$1" | awk '{print $1}'; }
if [ ! -f "$F" ] || [ "$(sum "$F")" != "$WANT" ]; then
	rm -f "$F" "$F.part"
	echo "llamacpp-fetch: downloading $ASSET" >&2
	curl -fsSL --retry 3 -o "$F.part" "https://github.com/ggml-org/llama.cpp/releases/download/$TAG/$ASSET" \
		|| fail "could not download $ASSET"
	GOT=$(sum "$F.part")
	[ "$GOT" = "$WANT" ] || { rm -f "$F.part"; fail "$ASSET has SHA-256 $GOT, not the pinned $WANT"; }
	mv "$F.part" "$F"
fi
echo "$F"
