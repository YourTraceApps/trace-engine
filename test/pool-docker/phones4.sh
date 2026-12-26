#!/usr/bin/env bash
# Four computers pair into one pool, then a phone (phoneclient, a stand-in for
# Trace Chat that follows only the wire contract) joins through one of them:
#   1. office-c opens phone pairing; the phone, in a fifth container, pairs from
#      the URL in GET /admin/pool; both screens show the same code; allowing a
#      wrong code is refused (409 code_changed); office-c allows the right one
#   2. every computer lists the phone; the phone asks and is answered by a
#      computer ("answered by office-x")
#   3. office-c is stopped: office-c is unreachable, yet the phone is answered
#      through another member (it never answers from office-c)
#   4. office-c is started again; the phone is removed on office-a; within 15 s
#      every computer (all four) answers the phone with 401 phone_removed
#   5. pairing with a wrong fingerprint in the URL fails before the secret is
#      sent (the pairing on office-c is untouched), then the right URL pairs a
#      second phone, which is answered
# Prints PASS/FAIL per check; exits non-zero on any FAIL. Uses its own compose
# project name (phones4).
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
mkdir -p bin/llama/arm64 bin/llama/amd64  # no combining helpers here (Dockerfile.linux)
(cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o test/pool-docker/bin/gatewayd-linux-arm64 ./cmd/gatewayd \
  && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o test/pool-docker/bin/gatewayd-linux-amd64 ./cmd/gatewayd \
  && for a in arm64 amd64; do CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -o test/pool-docker/bin/fakeollama-linux-$a ./test/pool-docker/fakeollama; CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -o test/pool-docker/bin/phoneclient-linux-$a ./test/pool-docker/phoneclient; done)
C="docker compose -p phones4 --profile phones -f compose4.yml"
T=$(mktemp -d)
$C down -v >/dev/null 2>&1 || true
FAILS=0
cleanup() {
  jobs -p | xargs kill 2>/dev/null || true
  if [ "$FAILS" != 0 ]; then for s in office-a office-b office-c office-d; do echo "--- $s log (tail)"; $C logs --no-color --tail 15 $s 2>&1 | cut -c1-240; done; fi
  $C down -v >/dev/null 2>&1; rm -rf "$T"
}
trap cleanup EXIT
$C up -d --build >/dev/null 2>&1

pass() { echo "  PASS: $*"; }
fail() { echo "  FAIL: $*"; FAILS=$((FAILS+1)); }
admin() { $C exec -T "$1" sh -c 'S=$(cat /state/admin.secret 2>/dev/null) || exit 7; curl -s -m 150 -X "$1" -H "X-Admin-Secret: $S" -H "Content-Type: application/json" ${3:+-d "$3"} "http://127.0.0.1:47631$2"' _ "$2" "$3" "${4:-}"; }
until_ok() { local n=$1; shift; for _ in $(seq 1 "$n"); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done; return 1; }
id() { admin "$1" GET /admin/pool | jq -r .self.id; }
ready() { admin "$1" GET /admin/pool 2>/dev/null | jq -e .self.id >/dev/null 2>&1; }
# phone <phoneclient args...>: runs in the fifth container
phone() { $C exec -T phone phoneclient "$@"; }
# said <phoneclient args...>: what phoneclient printed (it exits 1 on an error)
said() { phone "$@" 2>&1 || true; }

NAMES="office-a office-b office-c office-d"
for s in $NAMES; do until_ok 60 ready $s || { fail "$s did not start"; exit 1; }; done
for s in $NAMES; do
  until_ok 30 $C exec -T $s curl -sf -X POST http://127.0.0.1:11434/api/generate -d '{"model":"tiny:1b","prompt":""}' || { fail "$s model server"; exit 1; }
done

pair() { # approver joiner
  local a=$1 j=$2 jid; jid=$(id "$j")
  admin "$j" POST /admin/pool/join >/dev/null
  nearby() { admin "$a" GET /admin/pool/nearby | jq -e --arg id "$jid" 'any(.id==$id)'; }
  until_ok 20 nearby
  local code; code=$(admin "$a" POST "/admin/pool/hello/$jid" | jq -r '.code // empty')
  [ -n "$code" ] && [ "$code" = "$(admin "$j" GET /admin/pool | jq -r .join.code)" ] || { fail "$a+$j codes"; return 1; }
  admin "$j" POST /admin/pool/join/confirm "{\"code\":\"$code\"}" >/dev/null
  admin "$a" POST "/admin/pool/approve/$jid" | jq -e .ok >/dev/null || { fail "$a approve $j"; return 1; }
  echo "  $a added $j (code $code)"
}
echo "Pairing the computers:"
pair office-a office-b || { fail "pairing failed"; exit 1; }
pair office-b office-c || { fail "pairing failed"; exit 1; }
pair office-a office-d || { fail "pairing failed"; exit 1; }
lists_all() {
  for s in $NAMES; do
    admin $s GET /admin/pool | jq -e '(.members | length) == 3 and all(.members[]; .status != null and (.status.away | not))' >/dev/null || return 1
  done
}
until_ok 60 lists_all && pass "all four computers list the other three, awake" || { fail "pool did not settle with 3 members each"; exit 1; }

phone_pairing() { admin office-c GET /admin/pool | jq -c '.phone_pairing'; }
# open_pairing: office-c opens phone pairing; prints the URL from GET /admin/pool
open_pairing() {
  admin office-c POST /admin/phones/pair | jq -e '.url and .until' >/dev/null || return 1
  admin office-c GET /admin/pool | jq -re '.phone_pairing | select(.open == true) | .url'
}
wait_for() { # <seconds> <file> <pattern>
  until_ok "$1" grep -q "$3" "$2"
}

echo; echo "1. A phone pairs through office-c"
URL=$(open_pairing) && [ -n "$URL" ] && pass "office-c is open for a phone; the URL is in GET /admin/pool" || { fail "office-c did not open phone pairing"; exit 1; }
# The URL must be a contract URL: v=1, 64 hex f, 32 hex s, at least one a
echo "$URL" | grep -Eq '^traceengine://pair\?v=1&' && echo "$URL" | grep -Eq '&f=[0-9a-f]{64}(&|$)' && echo "$URL" | grep -Eq '&s=[0-9a-f]{32}(&|$)' && echo "$URL" | grep -Eq '&a=' \
  && pass "the URL has the contract's shape (v, n, f, s, a)" || fail "unexpected URL shape: $(echo "$URL" | sed 's/s=[0-9a-f]*/s=…/')"
phone pair "$URL" "Test iPhone" /tmp/phone1.json > "$T/pair1.out" 2>&1 &
PAIR1=$!
wait_for 20 "$T/pair1.out" '^CODE: ' && pass "the phone shows a code" || { fail "the phone showed no code: $(cat "$T/pair1.out")"; exit 1; }
CODE=$(sed -n 's/^CODE: //p' "$T/pair1.out")
shows_code() { [ "$(phone_pairing | jq -r .code)" = "$CODE" ]; }
until_ok 10 shows_code && pass "office-c shows the same code as the phone ($CODE)" || fail "office-c shows $(phone_pairing | jq -r .code), the phone $CODE"
[ "$(phone_pairing | jq -r .phone_name)" = "Test iPhone" ] && pass "office-c names the phone: Test iPhone" || fail "phone name on office-c: $(phone_pairing)"
admin office-c POST /admin/phones/pair/allow '{"code":"ZZZ-ZZZ"}' | jq -e '.code == "code_changed"' >/dev/null && pass "allowing a code that is not on the screen is refused (code_changed)" || fail "a wrong code was not refused with code_changed"
kill -0 $PAIR1 2>/dev/null && ! grep -q PAIRED "$T/pair1.out" && pass "the phone is still waiting after the refused allow" || fail "the phone stopped: $(cat "$T/pair1.out")"
admin office-c POST /admin/phones/pair/allow "{\"code\":\"$CODE\"}" | jq -e .ok >/dev/null && pass "office-c allowed code $CODE" || fail "allow failed"
wait_for 20 "$T/pair1.out" '^PAIRED' && pass "the phone paired: $(grep PAIRED "$T/pair1.out")" || { fail "the phone did not pair: $(cat "$T/pair1.out")"; exit 1; }
wait $PAIR1 2>/dev/null || true
grep -q "$(echo "$URL" | sed -n 's/.*&s=\([0-9a-f]*\).*/\1/p')" "$T/pair1.out" && fail "the phone printed the pairing secret" || pass "the phone never printed the pairing secret"
phone_on_all() { for s in $NAMES; do admin $s GET /admin/pool | jq -e '.phones | length == 1 and .[0].name == "Test iPhone"' >/dev/null || return 1; done; }
until_ok 20 phone_on_all && pass "all four computers list the phone" || fail "not every computer lists the phone"
PID=$(admin office-a GET /admin/pool | jq -r '.phones[0].id')

echo; echo "2. The phone asks"
phone ask /tmp/phone1.json "hello from my phone" > "$T/ask1.out" 2>&1 || true
cat "$T/ask1.out" | sed 's/^/  /'
grep -Eq '^ANSWER: answered by office-[a-d]$' "$T/ask1.out" && pass "the phone was answered: $(grep ANSWER "$T/ask1.out")" || fail "no answer: $(cat "$T/ask1.out")"
grep -q '^MODEL tiny:1b$' "$T/ask1.out" && pass "models lists tiny:1b first" || fail "models: $(grep MODEL "$T/ask1.out")"
grep -q 'HELLO from office-a' <<<"$(said hello --member office-a /tmp/phone1.json)" && pass "each computer answers a hello (office-a)" || fail "office-a did not answer the phone's hello"

echo; echo "3. office-c is stopped: the phone is answered through another member"
$C stop office-c >/dev/null 2>&1
# office-c goes first in the phone's saved list, so a failover has to happen
$C exec -T phone sh -c 'jq ".members |= sort_by(.name != \"office-c\")" /tmp/phone1.json > /tmp/p.tmp && mv /tmp/p.tmp /tmp/phone1.json'
[ "$($C exec -T phone jq -r '.members[0].name' /tmp/phone1.json)" = office-c ] && pass "office-c is the first computer the phone tries" || fail "could not put office-c first in the phone's list"
DIAL='i/o timeout|refused|no route|unreachable'
phone hello --member office-c /tmp/phone1.json > "$T/c-down.out" 2>&1 && fail "office-c answered although stopped" \
  || { grep -Eq "^office-c: .*($DIAL)" "$T/c-down.out" && pass "office-c does not answer the phone: a dial error ($(head -1 "$T/c-down.out" | cut -c1-110))" || fail "hello to the stopped office-c failed, but not with a dial error: $(cat "$T/c-down.out")"; }
phone ask /tmp/phone1.json "are you there" > "$T/ask2.out" 2>&1 || true
cat "$T/ask2.out" | sed 's/^/  /'
FAILLINE=$(grep -nE "^office-c: .*($DIAL)" "$T/ask2.out" | head -1 | cut -d: -f1)
HELLOLINE=$(grep -nE '^HELLO from ' "$T/ask2.out" | head -1 | cut -d: -f1)
[ -n "$FAILLINE" ] && [ -n "$HELLOLINE" ] && [ "$FAILLINE" -lt "$HELLOLINE" ] && pass "failover: office-c was tried first and skipped, then another member said hello" || fail "no failover from office-c to another member: $(cat "$T/ask2.out")"
grep -Eq '^HELLO from office-[abd] ' "$T/ask2.out" && grep -Eq '^ANSWER: answered by office-[abd]$' "$T/ask2.out" \
  && pass "answered through another member: $(grep ANSWER "$T/ask2.out")" || fail "not answered by a, b or d: $(cat "$T/ask2.out")"

echo; echo "4. The phone is removed on office-a"
$C start office-c >/dev/null 2>&1
ready_c() { grep -q 'HELLO from office-c' <<<"$(said hello --member office-c /tmp/phone1.json)"; }
until_ok 60 ready_c && pass "office-c is back and answers the phone" || fail "office-c did not answer the phone after a restart"
admin office-a DELETE "/admin/phones/$PID" | jq -e .ok >/dev/null && pass "office-a removed the phone" || fail "removing the phone failed"
T0=$SECONDS
removed_on() { grep -q '^ERROR 401 phone_removed:' <<<"$(said hello --member "$1" /tmp/phone1.json)"; }
# one 15 s deadline from the removal, shared by all four computers
PENDING="$NAMES"
while [ -n "$PENDING" ] && [ $((SECONDS-T0)) -lt 15 ]; do
  NEXT=""
  for s in $PENDING; do
    if removed_on $s; then pass "$s answers the phone with 401 phone_removed ($((SECONDS-T0)) s after removal)"; else NEXT="$NEXT $s"; fi
  done
  PENDING=$(echo $NEXT)
  [ -z "$PENDING" ] || sleep 1
done
for s in $PENDING; do fail "$s did not answer 401 phone_removed within 15 s of the removal: $(said hello --member $s /tmp/phone1.json | head -2)"; done
grep -q '^ERROR 401 phone_removed:' <<<"$(said ask /tmp/phone1.json "anyone?")" && pass "the phone's question is refused with 401 phone_removed (no member answers it)" || fail "a removed phone's question was not refused"
phone_gone() { for s in $NAMES; do admin $s GET /admin/pool | jq -e '.phones | length == 0' >/dev/null || return 1; done; }
until_ok 15 phone_gone && pass "no computer lists the phone any more" || fail "a computer still lists the phone"

echo; echo "5. A wrong fingerprint fails before the secret is sent"
URL2=$(open_pairing) && [ -n "$URL2" ] || { fail "office-c did not reopen phone pairing"; exit 1; }
F=$(echo "$URL2" | sed -n 's/.*&f=\([0-9a-f]*\).*/\1/p')
BAD=$(echo "$URL2" | sed "s/&f=$F/\&f=$(printf '%064d' 7)/")
[ "$BAD" != "$URL2" ] || { fail "could not alter the fingerprint"; exit 1; }
phone pair "$BAD" "Wrong-print phone" /tmp/phone-bad.json > "$T/bad.out" 2>&1 && fail "pairing with a wrong fingerprint succeeded" || pass "pairing with a wrong fingerprint failed: $(head -1 "$T/bad.out" | cut -c1-120)"
grep -q 'does not match the pinned fingerprint' "$T/bad.out" && pass "it failed on the certificate pin" || fail "failed for another reason: $(cat "$T/bad.out")"
$C exec -T phone sh -c '[ ! -e /tmp/phone-bad.json ]' && pass "no key was saved" || fail "a key file exists"
admin office-c GET /admin/pool | jq -e '.phone_pairing.open == true and (.phone_pairing.phone_name // "") == "" and (.phone_pairing.code // "") == ""' >/dev/null \
  && pass "office-c saw no attempt: the pairing is open, no phone name, no code" || fail "office-c's pairing was touched: $(phone_pairing | sed 's/"url":"[^"]*"/"url":"…"/')"
phone pair "$URL2" "Second iPhone" /tmp/phone2.json > "$T/pair2.out" 2>&1 &
PAIR2=$!
wait_for 20 "$T/pair2.out" '^CODE: ' && pass "the same pairing still works with the right URL (the secret was not used up)" || { fail "the right URL no longer pairs: $(cat "$T/pair2.out")"; exit 1; }
CODE2=$(sed -n 's/^CODE: //p' "$T/pair2.out")
admin office-c POST /admin/phones/pair/allow "{\"code\":\"$CODE2\"}" | jq -e .ok >/dev/null || fail "allow failed"
wait_for 20 "$T/pair2.out" '^PAIRED' && pass "the second phone paired ($CODE2)" || fail "second phone did not pair: $(cat "$T/pair2.out")"
wait $PAIR2 2>/dev/null || true
grep -Eq '^ANSWER: answered by office-[a-d]$' <<<"$(said ask /tmp/phone2.json "second phone here")" && pass "the second phone is answered" || fail "the second phone got no answer"
grep -q '^ERROR 401 phone_removed:' <<<"$(said ask /tmp/phone1.json "first phone again")" && pass "the removed phone is still refused" || fail "the removed phone was answered"

echo
if [ "$FAILS" = 0 ]; then echo "ALL CHECKS PASSED"; else echo "$FAILS CHECK(S) FAILED"; exit 1; fi
