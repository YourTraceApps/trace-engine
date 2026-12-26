#!/usr/bin/env bash
# Pairs this Mac with Linux in Docker, both ways. Docker Desktop keeps
# containers on a hidden network, so the two can't find each other by name; the
# approving side is handed the joining computer's address (approver/main.go).
# Everything else is real: the joining side is the real gateway on each system,
# both codes are compared, the joining side confirms through its admin route,
# the approver approves and pings the new member over the encrypted connection.
set -euo pipefail
cd "$(dirname "$0")"
ARCH=${ARCH:-arm64}   # ARCH=amd64 tests the Intel Linux build (emulated)
ROOT=$(cd ../.. && pwd)
T=$(mktemp -d)
mkdir -p bin/llama/arm64 bin/llama/amd64  # no combining helpers here (Dockerfile.linux)
(cd "$ROOT" && go build -o "$T/gatewayd" ./cmd/gatewayd && go build -o "$T/approver" ./test/pool-docker/approver)
(cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=$ARCH go build -o test/pool-docker/bin/gatewayd-linux-$ARCH ./cmd/gatewayd \
  && CGO_ENABLED=0 GOOS=linux GOARCH=$ARCH go build -o test/pool-docker/bin/approver-linux-$ARCH ./test/pool-docker/approver \
  && CGO_ENABLED=0 GOOS=linux GOARCH=$ARCH go build -o test/pool-docker/bin/fakeollama-linux-$ARCH ./test/pool-docker/fakeollama \
  && CGO_ENABLED=0 GOOS=linux GOARCH=$ARCH go build -o test/pool-docker/bin/phoneclient-linux-$ARCH ./test/pool-docker/phoneclient)
docker build -q --platform linux/$ARCH -f Dockerfile.linux -t pool-docker-linux-$ARCH . >/dev/null
cleanup() { docker rm -f te-mac-test >/dev/null 2>&1 || true; [ -n "${GW:-}" ] && kill "$GW" 2>/dev/null; rm -rf "$T"; }
trap cleanup EXIT

confirm_when_code() { # confirm_when_code <approver-output-file> <get-joiner-pool-cmd> <confirm-cmd-prefix>
  local out=$1 code="" jcode=""
  for i in $(seq 1 60); do code=$(sed -n 's/^CODE //p' "$out"); [ -n "$code" ] && break; sleep 0.5; done
  [ -n "$code" ] || { echo "FAIL: approver showed no code"; cat "$out"; return 1; }
  jcode=$(eval "$2" | jq -r .join.code)
  echo "   codes: approver shows $code, joining computer shows $jcode"
  [ "$code" = "$jcode" ] || { echo "FAIL: codes differ"; return 1; }
  eval "$3 '{\"code\":\"$jcode\"}'" | jq -e .ok >/dev/null || { echo "FAIL: confirm"; return 1; }
}

echo "== Mac adds Linux ($ARCH)"
docker run -d --name te-mac-test --hostname linux-docker -p 47672:47632 --platform linux/$ARCH pool-docker-linux-$ARCH >/dev/null
L() { docker exec te-mac-test sh -c 'S=$(cat /state/admin.secret); curl -s -m 30 -X "$1" -H "X-Admin-Secret: $S" -H "Content-Type: application/json" ${3:+-d "$3"} "http://127.0.0.1:47631$2"' _ "$@"; }
for i in $(seq 1 30); do L GET /admin/pool >/dev/null 2>&1 && break; sleep 0.5; done
L POST /admin/pool/join >/dev/null
lid=$(L GET /admin/pool | jq -r .self.id); lname=$(L GET /admin/pool | jq -r .self.name)
"$T/approver" -peer 127.0.0.1:47672 -peer-id "$lid" -peer-name "$lname" > "$T/a1.out" 2>&1 & AP=$!
confirm_when_code "$T/a1.out" "L GET /admin/pool" "L POST /admin/pool/join/confirm"
wait "$AP" || { echo "FAIL:"; cat "$T/a1.out"; exit 1; }
grep PAIRED "$T/a1.out" | sed 's/^/   /'
mac_id=$(sed -n 's/^SELF \([^ ]*\).*/\1/p' "$T/a1.out")
L GET /admin/pool | jq -e --arg id "$mac_id" '.members | any(.id==$id)' >/dev/null && echo "   PASS: Linux lists the Mac, the Mac lists Linux"

echo "== Linux ($ARCH) adds Mac"
"$T/gatewayd" --listen 127.0.0.1:47641 --pool-port 47642 --state-dir "$T/mac" > "$T/gw.log" 2>&1 & GW=$!
M() { S=$(cat "$T/mac/admin.secret"); curl -s -m 30 -X "$1" -H "X-Admin-Secret: $S" -H "Content-Type: application/json" ${3:+-d "$3"} "http://127.0.0.1:47641$2"; }
for i in $(seq 1 30); do [ -f "$T/mac/admin.secret" ] && M GET /admin/pool >/dev/null 2>&1 && break; sleep 0.5; done
M POST /admin/pool/join >/dev/null
mid=$(M GET /admin/pool | jq -r .self.id); mname=$(M GET /admin/pool | jq -r .self.name)
docker cp bin/approver-linux-$ARCH te-mac-test:/usr/local/bin/approver
docker exec te-mac-test approver -peer host.docker.internal:47642 -peer-id "$mid" -peer-name "$mname" > "$T/a2.out" 2>&1 & AP=$!
confirm_when_code "$T/a2.out" "M GET /admin/pool" "M POST /admin/pool/join/confirm"
wait "$AP" || { echo "FAIL:"; cat "$T/a2.out"; exit 1; }
grep PAIRED "$T/a2.out" | sed 's/^/   /'
lin_id=$(sed -n 's/^SELF \([^ ]*\).*/\1/p' "$T/a2.out")
M GET /admin/pool | jq -e --arg id "$lin_id" '.members | any(.id==$id)' >/dev/null && echo "   PASS: the Mac lists Linux, Linux lists the Mac"
echo; echo "MAC <-> LINUX ($ARCH) PASSED"
