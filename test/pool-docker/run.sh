#!/usr/bin/env bash
# Pairs Linux on ARM with Linux on Intel (emulated), both ways, on one Docker
# network, finding each other by name as on an office Wi-Fi. The Windows build
# under Wine is experimental (SERVICES/COMBOS env vars) and hangs on Docker
# Desktop for Mac; see README.
# Each pair: join -> nearby -> hello -> both codes match -> confirm -> approve
# -> each lists the other. Exits non-zero on the first failure.
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
mkdir -p bin/llama/arm64 bin/llama/amd64  # no combining helpers here (Dockerfile.linux)
echo "building gateways"
(cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o test/pool-docker/bin/gatewayd-linux-arm64 ./cmd/gatewayd)
(cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o test/pool-docker/bin/gatewayd-linux-amd64 ./cmd/gatewayd)
for a in arm64 amd64; do (cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -o test/pool-docker/bin/fakeollama-linux-$a ./test/pool-docker/fakeollama; CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -o test/pool-docker/bin/phoneclient-linux-$a ./test/pool-docker/phoneclient); done
(cd "$ROOT" && CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -o test/pool-docker/bin/gatewayd-windows-arm64.exe ./cmd/gatewayd)  # for the experimental windows service
docker compose down -v --remove-orphans >/dev/null 2>&1 || true
docker compose up -d --build ${SERVICES:-linux-arm linux-intel}
trap 'docker compose logs --no-color > logs.txt 2>&1; docker compose down -v --remove-orphans >/dev/null 2>&1' EXIT

admin() { # admin <service> <method> <path> [json]
  local s=$1 m=$2 p=$3 body=${4:-}
  docker compose exec -T "$s" sh -c '
    secret=$(cat /state/admin.secret 2>/dev/null) || exit 7
    if [ -n "$3" ]; then
      curl -s -m 150 -X "$1" -H "X-Admin-Secret: $secret" -H "Content-Type: application/json" -d "$3" "http://127.0.0.1:47631$2"
    else
      curl -s -m 150 -X "$1" -H "X-Admin-Secret: $secret" "http://127.0.0.1:47631$2"
    fi' _ "$m" "$p" "$body"
}
wait_up() {
  for i in $(seq 1 60); do
    if admin "$1" GET /admin/pool >/dev/null 2>&1 && [ -n "$(admin "$1" GET /admin/pool | jq -r '.self.id // empty' 2>/dev/null)" ]; then return 0; fi
    sleep 1
  done
  echo "FAIL: $1 never came up"; return 1
}
for s in ${SERVICES:-linux-arm linux-intel}; do wait_up "$s"; echo "up: $s ($(admin "$s" GET /admin/pool | jq -r .self.name))"; done

pair() { # pair <approver> <joiner>
  local a=$1 j=$2
  echo; echo "== $a adds $j"
  admin "$j" POST /admin/pool/join >/dev/null
  local jid jname id="" code jcode
  jid=$(admin "$j" GET /admin/pool | jq -r .self.id); jname=$(admin "$j" GET /admin/pool | jq -r .self.name)
  for i in $(seq 1 20); do
    id=$(admin "$a" GET /admin/pool/nearby | jq -r --arg id "$jid" '.[] | select(.id==$id) | .id' 2>/dev/null || true)
    [ -n "$id" ] && break; sleep 1
  done
  [ -n "$id" ] || { echo "FAIL: $a never saw $jname nearby"; return 1; }
  echo "   $a sees \"$jname\" nearby"
  code=$(admin "$a" POST "/admin/pool/hello/$id" | jq -r '.code // empty')
  [ -n "$code" ] || { echo "FAIL: hello from $a to $j: $(admin "$a" POST "/admin/pool/hello/$id")"; return 1; }
  jcode=$(admin "$j" GET /admin/pool | jq -r '.join.code')
  echo "   codes: $a shows $code, $j shows $jcode"
  [ "$code" = "$jcode" ] || { echo "FAIL: codes differ"; return 1; }
  admin "$j" POST /admin/pool/join/confirm "{\"code\":\"$jcode\"}" | jq -e '.ok' >/dev/null || { echo "FAIL: confirm on $j"; return 1; }
  admin "$a" POST "/admin/pool/approve/$id" | jq -e '.ok' >/dev/null || { echo "FAIL: approve on $a"; return 1; }
  local aid; aid=$(admin "$a" GET /admin/pool | jq -r .self.id)
  admin "$a" GET /admin/pool | jq -e --arg id "$jid" '.members | any(.id==$id)' >/dev/null || { echo "FAIL: $a doesn't list $j"; return 1; }
  admin "$j" GET /admin/pool | jq -e --arg id "$aid" '.members | any(.id==$id)' >/dev/null || { echo "FAIL: $j doesn't list $a"; return 1; }
  echo "   PASS: paired, each lists the other"
}
unpair() { # unpair <a> <b>: both forget each other, so the next pair starts clean
  local a=$1 b=$2 aid bid
  aid=$(admin "$a" GET /admin/pool | jq -r .self.id); bid=$(admin "$b" GET /admin/pool | jq -r .self.id)
  admin "$a" DELETE "/admin/pool/members/$bid" >/dev/null || true
  admin "$b" DELETE "/admin/pool/members/$aid" >/dev/null || true
}

fails=0
COMBOS=${COMBOS:-"linux-arm,linux-intel linux-intel,linux-arm"}
for combo in $COMBOS; do
  combo=${combo/,/ }
  set -- $combo
  if pair "$1" "$2"; then unpair "$1" "$2"; else fails=$((fails+1)); unpair "$1" "$2"; fi
done
echo
if [ "$fails" -eq 0 ]; then echo "ALL PAIRINGS PASSED"; else echo "$fails PAIRING(S) FAILED (see logs.txt)"; exit 1; fi
