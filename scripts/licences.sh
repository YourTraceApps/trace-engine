#!/bin/sh
# Writes THIRD_PARTY_LICENSES.txt: the full licence texts of everything that
# is inside the programs we give people. Every download carries a copy. Run
# it again when a dependency changes. Needs app/ built once, for Sparkle.
set -eu
cd "$(dirname "$0")/.."
OUT=THIRD_PARTY_LICENSES.txt
TMP=$(mktemp)
trap 'rm -f "$TMP"' EXIT
part() { # title, file
	[ -s "$2" ] || { echo "licences: no text for $1" >&2; exit 1; }
	printf '\n================================================================\n%s\n================================================================\n\n' "$1" >>"$TMP"
	tr -d '\r' <"$2" >>"$TMP"
}
echo "The licences of the software inside Trace Engine. THIRD_PARTY_NOTICES.md lists
what each part is for. Trace Engine itself is under the Apache License 2.0." >"$TMP"
GO=$(go env GOROOT)
[ -f "$GO/LICENSE" ] || GO=$GO/..
part "The Go standard library and runtime" "$GO/LICENSE"
F='{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}'
MODS=$(for p in darwin/arm64 windows/amd64 linux/amd64 linux/arm64; do
	CGO_ENABLED=1 GOOS=${p%/*} GOARCH=${p#*/} go list -deps -f "$F" ./cmd/...
done | sort -u)
[ -n "$MODS" ] || { echo "licences: no modules found" >&2; exit 1; }
for m in $MODS; do
	dir=${m##*|}; name=${m%|*}
	[ -f "$dir/LICENSE" ] || { echo "licences: $name has no LICENSE" >&2; exit 1; }
	find "$dir" -type f \( -name 'LICENSE*' -o -name 'NOTICE*' -o -name 'PATENTS' \) ! -name '*.go' ! -path '*/testdata/*' | sort | while read -r f; do
		part "$(echo "$name" | tr '|' ' ') · ${f#"$dir"/}" "$f"
	done
done
part "Sparkle (Mac app)" app/.build/checkouts/Sparkle/LICENSE
part "Archivo, font (Mac app)" packaging/licences/archivo-OFL.txt
part "Newsreader, font (Mac app)" packaging/licences/newsreader-OFL.txt
part "llama.cpp" packaging/llamacpp-LICENSE
part "MinGW-w64 runtime (Windows app)" packaging/licences/mingw-w64.txt
mv "$TMP" $OUT
trap - EXIT
chmod 644 $OUT
echo "Wrote $OUT ($(wc -l <$OUT | tr -d ' ') lines)"
