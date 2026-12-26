#!/usr/bin/env bash
# Four computers (two ARM, two Intel emulated) pair into one pool, then:
#   1. each asks a question with an app key made on itself; who answered is printed
#   2. office-a is made busy; its next question is answered by another computer
#   3. a computer is stopped while it is answering; the app gets a readable error
#   4. office-c is removed from office-a; the others stop listing it and office-c
#      forgets the pool
#   5. office-a removes office-b, then office-d: in a pool of two the removed
#      computer forgets the pool within 5 s
# Each computer runs a stand-in model server (fakeollama) that answers
# "answered by {hostname}". Prints PASS/FAIL per check; exits non-zero on any FAIL.
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
mkdir -p bin/llama/arm64 bin/llama/amd64  # no combining helpers here (Dockerfile.linux)
(cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o test/pool-docker/bin/gatewayd-linux-arm64 ./cmd/gatewayd \
  && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o test/pool-docker/bin/gatewayd-linux-amd64 ./cmd/gatewayd \
  && for a in arm64 amd64; do CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -o test/pool-docker/bin/fakeollama-linux-$a ./test/pool-docker/fakeollama; CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -o test/pool-docker/bin/phoneclient-linux-$a ./test/pool-docker/phoneclient; done)
C="docker compose -f compose4.yml"
T=$(mktemp -d)
$C down -v >/dev/null 2>&1 || true
cleanup() { jobs -p | xargs kill 2>/dev/null || true; if [ "$FAILS" != 0 ]; then for s in office-a office-b office-c office-d; do echo "--- $s log (tail)"; $C logs --no-color --tail 15 $s 2>&1 | cut -c1-240; done; fi; $C down -v >/dev/null 2>&1; rm -rf "$T"; }
FAILS=0
trap cleanup EXIT
$C up -d --build >/dev/null 2>&1

pass() { echo "  PASS: $*"; }
fail() { echo "  FAIL: $*"; FAILS=$((FAILS+1)); }
admin() { $C exec -T "$1" sh -c 'S=$(cat /state/admin.secret 2>/dev/null) || exit 7; curl -s -m 150 -X "$1" -H "X-Admin-Secret: $S" -H "Content-Type: application/json" ${3:+-d "$3"} "http://127.0.0.1:47631$2"' _ "$2" "$3" "${4:-}"; }
# until <seconds> <command...>: run the command once a second until it succeeds
until_ok() { local n=$1; shift; for _ in $(seq 1 "$n"); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done; return 1; }
id() { admin "$1" GET /admin/pool | jq -r .self.id; }
ready() { admin "$1" GET /admin/pool 2>/dev/null | jq -e .self.id >/dev/null 2>&1; }

NAMES="office-a office-b office-c office-d"
for s in $NAMES; do until_ok 60 ready $s || { fail "$s did not start"; exit 1; }; done
# Each computer's model is loaded before pairing, so every computer scores the
# same and the tie goes to the computer that was asked.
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
echo "Pairing:"
pair office-a office-b || { fail "pairing failed"; exit 1; }
pair office-b office-c || { fail "pairing failed"; exit 1; }
pair office-a office-d || { fail "pairing failed"; exit 1; }

lists_all() { # every computer lists the other three, awake and with the model
  for s in $NAMES; do
    admin $s GET /admin/pool | jq -e '(.members | length) == 3 and all(.members[]; .status != null and (.status.away | not) and (.status.models | index("tiny:1b")))' >/dev/null || return 1
  done
}
echo "Waiting for the pool to settle (heartbeats every 5 s)"
until_ok 60 lists_all || { fail "pool did not settle with 3 members each"; exit 1; }

# --- app keys: each computer makes one for itself through the device flow
mkkey() {
  local s=$1 dc code dev
  dc=$(admin $s POST /oauth/device_authorization '{"client_name":"route4"}')
  code=$(jq -r .user_code <<<"$dc"); dev=$(jq -r .device_code <<<"$dc")
  admin $s POST "/admin/pending/$code/approve" | jq -e . >/dev/null
  admin $s POST /oauth/token "{\"grant_type\":\"urn:ietf:params:oauth:grant-type:device_code\",\"device_code\":\"$dev\"}" | jq -r .access_token
}
for s in $NAMES; do
  k=$(mkkey $s)
  { [ -n "$k" ] && [ "$k" != null ]; } || { fail "no app key on $s"; exit 1; }
  echo "$k" > "$T/key-$s"
done

# ask <computer> <stream:true|false> <text>: the app's question, as the app sends it
ask() {
  local s=$1 stream=$2 text=$3
  $C exec -T $s sh -c 'curl -sN -m 60 -H "Authorization: Bearer $1" -H "Content-Type: application/json" -d "$2" http://127.0.0.1:47631/v1/chat/completions' _ "$(cat "$T/key-$s")" \
    "{\"model\":\"tiny:1b\",\"stream\":$stream,\"messages\":[{\"role\":\"user\",\"content\":\"$text\"}]}"
}
answer() { jq -r '.choices[0].message.content // empty' 2>/dev/null; }
who() { sed -n 's/.*answered by \(office-[a-d]\).*/\1/p' | head -1; }
last_by() { admin "$1" GET /admin/pool | jq -r '.last_answer.by // empty'; }
stream_done() { grep -q '\[DONE\]' "$1" 2>/dev/null; }
stream_who() { grep -q 'answered by office-' "$1" 2>/dev/null; }

echo; echo "1. Each computer asks (all idle, same model loaded: the asked computer answers)"
for s in $NAMES; do
  got=$(ask $s false "hello" | answer)
  echo "  $s asked -> \"$got\""
  [ "$got" = "answered by $s" ] && pass "$s answered its own question" || fail "$s: expected \"answered by $s\""
done

echo; echo "2. office-a is busy, so another computer answers"
ask office-a true "[slow] one" > "$T/busy.out" 2>&1 &
BUSY=$!
until_ok 15 stream_who "$T/busy.out" || fail "the slow request did not start"
first=$(who < "$T/busy.out")
[ "$first" = office-a ] && pass "the slow request runs on office-a" || fail "slow request answered by '$first', expected office-a"
got=$(ask office-a false "second question" | answer)
echo "  office-a asked while busy -> \"$got\""
case "$got" in "answered by office-a"|"") fail "expected another computer, got \"$got\"" ;;
  "answered by office-"[bcd]) pass "another computer answered: $got" ;; *) fail "unexpected answer \"$got\"" ;; esac
by=$(last_by office-a); [ "$got" = "answered by $by" ] && pass "office-a's last answer names $by" || fail "last_answer.by is '$by', answer was \"$got\""
until_ok 20 stream_done "$T/busy.out" || fail "the slow answer did not finish"
wait $BUSY 2>/dev/null || true
grep -q "went to sleep" "$T/busy.out" && fail "the slow answer was cut off" || pass "the slow answer on office-a finished normally"
grep -q '"usage"' "$T/busy.out" && pass "the slow answer ended with a usage chunk" || fail "no usage chunk"

echo; echo "3. A computer stops while answering"
ask office-a true "[slow] keep a busy" > "$T/s1.out" 2>&1 &
S1=$!
until_ok 15 stream_who "$T/s1.out" || fail "office-a's busy request did not start"
ask office-a true "[slow] stream" > "$T/s2.out" 2>&1 &
S2=$!
until_ok 15 stream_who "$T/s2.out" || fail "the second request did not start"
Y=$(who < "$T/s2.out")
case "$Y" in office-[bcd]) pass "the second request is being answered by $Y" ;; *) fail "second request answered by '$Y', expected another computer" ;; esac
[ -n "$Y" ] || { fail "no computer to stop"; exit 1; }
sleep 1
echo "  stopping $Y"
$C stop -t 0 "$Y" >/dev/null 2>&1
until_ok 30 stream_done "$T/s2.out" || fail "the stream from office-a did not end"
wait $S2 2>/dev/null || true
msg=$(grep -o '"message":"[^"]*"' "$T/s2.out" | tail -1 || true)
echo "  last chunks from office-a:"; tail -n 5 "$T/s2.out" | grep -v '^$' | cut -c1-200 | sed 's/^/    /'
[ "$msg" = "\"message\":\"$Y went to sleep. Ask again.\"" ] && pass "error says: $Y went to sleep. Ask again." || fail "expected '$Y went to sleep. Ask again.', got '$msg'"
[ "$(grep -c '\[DONE\]' "$T/s2.out")" = 1 ] && pass "the stream ends with [DONE]" || fail "stream does not end with a single [DONE]"
until_ok 20 stream_done "$T/s1.out"; wait $S1 2>/dev/null || true
if [ "$(who < "$T/s1.out")" = office-a ] && stream_done "$T/s1.out" && grep -q '"usage"' "$T/s1.out" && ! grep -q "went to sleep" "$T/s1.out"; then pass "office-a's own answer finished normally, with usage"; else fail "office-a's own answer did not finish normally"; fi

echo "  starting $Y again"
$C start "$Y" >/dev/null 2>&1
until_ok 60 ready "$Y" || fail "$Y did not come back"
until_ok 90 lists_all && pass "all four computers list each other again" || fail "pool did not recover after $Y restarted"

echo; echo "4. office-a removes office-c"
cid=$(id office-c)
admin office-a DELETE "/admin/pool/members/$cid" | jq -e .ok >/dev/null && pass "office-a removed office-c" || fail "remove failed"
# positive: a good reply listing exactly the two other computers, not office-c
no_c() { admin "$1" GET /admin/pool | jq -e --arg id "$cid" '(.members | length) == 2 and all(.members[]; .id != $id)' >/dev/null; }
for s in office-a office-b office-d; do
  # heartbeats are every 5 s: within 3 of them (15 s)
  until_ok 15 no_c $s && pass "$s no longer lists office-c" || fail "$s still lists office-c"
done
c_empty() { admin office-c GET /admin/pool | jq -e '(.members | length) == 0' >/dev/null; }
until_ok 15 c_empty && pass "office-c forgot the pool" || fail "office-c still lists members: $(admin office-c GET /admin/pool | jq -c '[.members[].name]')"
echo "  who lists whom now:"
for s in $NAMES; do echo "    $s: $(admin $s GET /admin/pool | jq -r '[.members[].name] | sort | join(", ")')"; done

echo; echo "5. Two computers: office-a removes office-b, then office-d, its last member"
bid=$(id office-b); did=$(id office-d)
empty() { admin "$1" GET /admin/pool | jq -e '(.members | length) == 0' >/dev/null; }
only_d() { admin office-a GET /admin/pool | jq -e --arg id "$did" '(.members | length) == 1 and .members[0].id == $id' >/dev/null; }
admin office-a DELETE "/admin/pool/members/$bid" | jq -e .ok >/dev/null || fail "remove office-b failed"
until_ok 5 empty office-b && pass "office-b forgot the pool at once" || fail "office-b still lists members"
until_ok 15 only_d || fail "office-a does not list just office-d"
d_only_a() { admin office-d GET /admin/pool | jq -e '(.members | length) == 1' >/dev/null; }
until_ok 15 d_only_a && pass "office-a and office-d are a pool of two" || fail "office-d does not list just office-a"
admin office-a DELETE "/admin/pool/members/$did" | jq -e .ok >/dev/null && pass "office-a removed office-d" || fail "remove office-d failed"
# office-a now has no members and stops serving; office-d must be told at once.
until_ok 5 empty office-d && pass "office-d forgot the pool within 5 s" || fail "office-d still lists: $(admin office-d GET /admin/pool | jq -c '[.members[].name]')"
until_ok 5 empty office-a && pass "office-a lists nobody" || fail "office-a still lists members"

echo
if [ "$FAILS" = 0 ]; then echo "ALL CHECKS PASSED"; else echo "$FAILS CHECK(S) FAILED"; exit 1; fi
