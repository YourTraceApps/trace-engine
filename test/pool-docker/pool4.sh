#!/usr/bin/env bash
# A four-computer pool (two ARM, two Intel) on one network. Computers join one
# after another through different members, then every computer's member list is
# printed and every pair is checked over the encrypted connection (a ping from
# the approver-test program isn't available here, so "knows" = lists as member).
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
mkdir -p bin/llama/arm64 bin/llama/amd64  # no combining helpers here (Dockerfile.linux)
(cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o test/pool-docker/bin/gatewayd-linux-arm64 ./cmd/gatewayd \
  && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o test/pool-docker/bin/gatewayd-linux-amd64 ./cmd/gatewayd \
  && for a in arm64 amd64; do CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -o test/pool-docker/bin/fakeollama-linux-$a ./test/pool-docker/fakeollama; CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -o test/pool-docker/bin/phoneclient-linux-$a ./test/pool-docker/phoneclient; done)
C="docker compose -f compose4.yml"
$C down -v >/dev/null 2>&1 || true
$C up -d --build >/dev/null 2>&1
trap '$C down -v >/dev/null 2>&1' EXIT
admin() { $C exec -T "$1" sh -c 'S=$(cat /state/admin.secret 2>/dev/null) || exit 7; curl -s -m 150 -X "$1" -H "X-Admin-Secret: $S" -H "Content-Type: application/json" ${3:+-d "$3"} "http://127.0.0.1:47631$2"' _ "$2" "$3" "${4:-}"; }
for s in office-a office-b office-c office-d; do for i in $(seq 1 60); do admin $s GET /admin/pool 2>/dev/null | jq -e .self.id >/dev/null 2>&1 && break; sleep 1; done; done
id() { admin "$1" GET /admin/pool | jq -r .self.id; }
pair() { # approver joiner
  local a=$1 j=$2 jid; jid=$(id "$j")
  admin "$j" POST /admin/pool/join >/dev/null
  for i in $(seq 1 20); do admin "$a" GET /admin/pool/nearby | jq -e --arg id "$jid" 'any(.id==$id)' >/dev/null 2>&1 && break; sleep 1; done
  local code; code=$(admin "$a" POST "/admin/pool/hello/$jid" | jq -r '.code // empty')
  [ "$code" = "$(admin "$j" GET /admin/pool | jq -r .join.code)" ] || { echo "FAIL $a+$j codes"; return 1; }
  admin "$j" POST /admin/pool/join/confirm "{\"code\":\"$code\"}" >/dev/null
  admin "$a" POST "/admin/pool/approve/$jid" | jq -e .ok >/dev/null || { echo "FAIL $a approve $j"; return 1; }
  echo "  $a added $j (code $code)"
}
echo "Joining:"
pair office-a office-b     # A adds B
pair office-b office-c     # B adds C (C learns A from B's list)
pair office-a office-d     # A adds D (D learns B and C from A's list... if A knew C)
# Heartbeats (every 5 s) spread the member list; give them up to 20 s.
echo; echo "Waiting for heartbeats to spread the member list..."
for i in $(seq 1 20); do
  all=true
  for s in office-a office-b office-c office-d; do
    [ "$(admin $s GET /admin/pool | jq '.members | length')" = 3 ] || all=false
  done
  $all && break; sleep 1
done
echo; echo "Who each computer lists:"
for s in office-a office-b office-c office-d; do
  echo "  $s: $(admin $s GET /admin/pool | jq -r '[.members[].name] | sort | join(", ")')"
done
echo; echo "Pairs that know each other both ways (4 computers = 6 pairs):"
ok=0
for p in "office-a office-b" "office-a office-c" "office-a office-d" "office-b office-c" "office-b office-d" "office-c office-d"; do
  set -- $p; ab=$(admin $1 GET /admin/pool | jq --arg n "$2" '[.members[].name] | index($n) != null'); ba=$(admin $2 GET /admin/pool | jq --arg n "$1" '[.members[].name] | index($n) != null')
  if [ "$ab" = true ] && [ "$ba" = true ]; then echo "  ✓ $1 ↔ $2"; ok=$((ok+1)); else echo "  ✗ $1 ↔ $2  ($1 knows $2: $ab, $2 knows $1: $ba)"; fi
done
echo; echo "$ok of 6 pairs complete"
[ "$ok" = 6 ] || { echo "FAIL: expected 6 of 6"; exit 1; }
