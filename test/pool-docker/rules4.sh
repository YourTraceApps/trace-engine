#!/usr/bin/env bash
# Four computers pair into one pool, then the sharing rules decide who answers:
#   baseline: Linux containers have no session, so idle is unknown and none
#      is a laptop; every computer shares with the desktop defaults
#   1. office-b stops sharing: while office-a is busy it answers nothing
#   2. office-c is paused: it answers nothing; resumed, it answers within 10 s
#   3. office-d's memory cap is 25%: the model does not fit, so it answers nothing
#   4. the model in use changes to small:2b (only office-a has it): the computers
#      it fits download it in the background; office-d, where it does not fit, does not
# Each check has a control: the same computer answers when the rule lets it.
# Each computer runs a stand-in model server (fakeollama), which reports every
# model as the same size (set from the Docker VM memory) and answers "answered by {hostname}". Prints PASS/FAIL per check;
# exits non-zero on any FAIL.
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
# Every model reports the same size, chosen from the Docker VM's memory so the
# model's need (size x 1.2 + 1 GB) is half of it: above the 25% cap (does not
# fit) and below the 75% default (fits). office-a alone has small:2b installed.
MEM_KB=$(docker run --rm debian:bookworm-slim awk '/MemTotal/{print $2}' /proc/meminfo 2>/dev/null || true)
MODEL_GB=$(awk -v kb="${MEM_KB:-0}" 'BEGIN{m=kb/1e6; s=(m*0.5-1)/1.2; if (s >= 0.5) printf "%.2f", s}')
if [ -z "$MODEL_GB" ]; then
  echo "FAIL: the Docker VM has ${MEM_KB:-unknown} kB of memory; at least about 4 GB is needed to pick a model size that fits at 75% but not at 25%"
  exit 1
fi
echo "Docker VM memory $MEM_KB kB: every model reports $MODEL_GB GB (needs $(awk -v s="$MODEL_GB" 'BEGIN{printf "%.1f", s*1.2+1}') GB)"
export MODEL_GB MODELS_A="tiny:1b,small:2b"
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
  dc=$(admin $s POST /oauth/device_authorization '{"client_name":"rules4"}')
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

sharing_on()  { admin "$1" PUT /admin/pool/rules '{"share":true}' | jq -e .ok >/dev/null; }
sharing_off() { admin "$1" PUT /admin/pool/rules '{"share":false}' | jq -e .ok >/dev/null; }
# sees <id> <jq test on that member's status>: office-a's list of that member
sees() { admin office-a GET /admin/pool | jq -e --arg id "$1" ".members[] | select(.id==\$id) | $2" >/dev/null; }
sees_not_sharing() { sees "$1" ".status.sharing == false and .status.why == \"$2\""; }
sees_sharing() { sees "$1" '.status.sharing == true and .status.why == ""'; }

# round <n>: office-a is made busy with a slow request, then asks n quick
# questions. Who answered each goes to $T/round.out, one per line ("none" for
# no answer); $T/round.at gets the time the last one came back.
ROUND=0
round() {
  local n=$1 f="$T/slow.$ROUND"; ROUND=$((ROUND+1))
  ask office-a true "[slow] hold office-a busy" > "$f" 2>&1 &
  local p=$!
  until_ok 15 stream_who "$f" || echo "  the slow request did not start"
  [ "$(who < "$f")" = office-a ] || echo "  the slow request did not run on office-a"
  : > "$T/round.out"
  for i in $(seq 1 "$n"); do
    got=$(ask office-a false "question $i" | answer | sed -n 's/^answered by //p' || true)
    echo "${got:-none}" >> "$T/round.out"
  done
  echo $SECONDS > "$T/round.at"
  until_ok 20 stream_done "$f"; wait $p 2>/dev/null || true
}
# all_by <computer> N: the last round was N answers, all from that computer
all_by() { [ "$(wc -l < "$T/round.out" | tr -d ' ')" = "$2" ] && [ "$(grep -cx "$1" "$T/round.out")" = "$2" ]; }
summary() { sort "$T/round.out" | uniq -c | awk '{printf "%s x%s  ", $2, $1}'; }
tags() { $C exec -T "$1" curl -s http://127.0.0.1:11434/api/tags | jq -r '[.models[].name] | sort | join(",")'; }

IDA=$(id office-a); IDB=$(id office-b); IDC=$(id office-c); IDD=$(id office-d)

echo; echo "Baseline: Linux containers have no session and no battery: desktop defaults, all sharing"
for s in $NAMES; do
  v=$(admin $s GET /admin/pool | jq -c '{idle_known, laptop, only_idle: .rules.only_idle, share: .rules.share, sharing_now}')
  echo "  $s $v"
  jq -e '.idle_known == false and .laptop == false and .only_idle == false and .share == true and .sharing_now.ok == true and .sharing_now.why == ""' <<<"$v" >/dev/null \
    && pass "$s: idle unknown, not a laptop, sharing now" || fail "$s: unexpected $v"
done
all_sharing() { for i in $IDB $IDC $IDD; do sees_sharing $i || return 1; done; }
until_ok 15 all_sharing && pass "office-a lists b, c and d as sharing" || fail "office-a does not list all as sharing"

echo; echo "1. office-b stops sharing (office-c and office-d are off, so it is only office-b or office-a)"
sharing_off office-c || fail "office-c off"; sharing_off office-d || fail "office-d off"
until_ok 15 sees_not_sharing $IDC off && until_ok 15 sees_not_sharing $IDD off || fail "office-a does not see c and d as off"
round 5; echo "  office-a busy, sharing on at b: $(summary)"
all_by office-b 5 && pass "control: with sharing on, office-b answered all 5" || fail "control: expected 5 answers from office-b, got: $(summary)"
sharing_off office-b || fail "office-b off"
admin office-b GET /admin/pool | jq -e '.sharing_now.ok == false and .sharing_now.why == "off"' >/dev/null && pass "office-b says it is not sharing: off" || fail "office-b's sharing_now is not off"
until_ok 15 sees_not_sharing $IDB off && pass "office-a sees office-b as not sharing (why: off)" || fail "office-a does not see office-b as off"
round 5; echo "  office-a busy, sharing off at b: $(summary)"
all_by office-a 5 && pass "office-b answered none of 5; office-a answered them itself" || fail "expected 5 answers from office-a, got: $(summary)"
grep -qx office-b "$T/round.out" && fail "office-b answered while not sharing" || pass "office-b answered nothing"

echo; echo "2. office-c is paused, then resumed (office-b and office-d stay off)"
sharing_on office-c || fail "office-c on"
until_ok 15 sees_sharing $IDC || fail "office-a does not see office-c sharing"
round 5; echo "  office-a busy, c sharing: $(summary)"
all_by office-c 5 && pass "control: office-c answered all 5" || fail "control: expected 5 answers from office-c, got: $(summary)"
admin office-c POST /admin/pool/pause | jq -e .ok >/dev/null && pass "office-c paused" || fail "pause failed"
admin office-c GET /admin/pool | jq -e '.sharing_now.ok == false and .sharing_now.why == "paused" and (.rules.paused_until != null)' >/dev/null && pass "office-c says: paused, with a time" || fail "office-c's sharing_now is not paused"
until_ok 15 sees_not_sharing $IDC paused && pass "office-a sees office-c as paused" || fail "office-a does not see office-c paused"
round 5; echo "  office-a busy, c paused: $(summary)"
all_by office-a 5 && pass "paused office-c answered none of 5" || fail "expected 5 answers from office-a, got: $(summary)"
admin office-c DELETE /admin/pool/pause | jq -e .ok >/dev/null || fail "resume failed"
T0=$SECONDS
until_ok 10 sees_sharing $IDC || fail "office-a does not see office-c sharing after resume"
round 5; echo "  office-a busy, c resumed: $(summary), $(( $(cat "$T/round.at") - T0 )) s after resuming"
all_by office-c 5 && pass "resumed office-c answers again" || fail "expected 5 answers from office-c, got: $(summary)"
[ $(( $(cat "$T/round.at") - T0 )) -le 10 ] && pass "within 10 s of resuming" || fail "took $(( $(cat "$T/round.at") - T0 )) s"

echo; echo "3. office-d's memory cap is 25%: a $MODEL_GB GB model needs $(awk -v s="$MODEL_GB" 'BEGIN{printf "%.1f", s*1.2+1}') GB and it lets $(awk -v kb="$MEM_KB" 'BEGIN{printf "%.1f", kb/1e6*0.25}') GB be used"
sharing_off office-c || fail "office-c off"; sharing_on office-d || fail "office-d on"
until_ok 15 sees_not_sharing $IDC off && until_ok 15 sees_sharing $IDD || fail "office-a does not see c off and d sharing"
round 5; echo "  office-a busy, d at 75%: $(summary)"
all_by office-d 5 && pass "control: at the default cap office-d answered all 5" || fail "control: expected 5 answers from office-d, got: $(summary)"
admin office-d PUT /admin/pool/rules '{"max_memory_pct":25}' | jq -e .ok >/dev/null && pass "office-d's cap set to 25%" || fail "setting the cap failed"
admin office-d GET /admin/pool | jq -e '.rules.max_memory_pct == 25 and .sharing_now.ok == true' >/dev/null && pass "office-d is still sharing; the cap is 25%" || fail "office-d rules unexpected"
sleep 6   # one heartbeat (5 s) so office-a has office-d's new limit
round 5; echo "  office-a busy, d at 25%: $(summary)"
all_by office-a 5 && pass "office-d answered none of 5 (the model does not fit); office-a answered" || fail "expected 5 answers from office-a, got: $(summary)"
admin office-d PUT /admin/pool/rules '{"max_memory_pct":30}' | jq -e '.code == "bad_memory_pct"' >/dev/null && pass "a cap outside 25/50/75/90 is rejected" || fail "bad cap accepted"
admin office-d GET /admin/pool | jq -e '.rules.max_memory_pct == 25' >/dev/null && pass "the rejected cap changed nothing" || fail "cap changed by a bad value"

echo; echo "4. The model in use becomes small:2b: computers it fits download it, office-d does not"
sharing_on office-b || fail "office-b on"; sharing_on office-c || fail "office-c on"
for s in $NAMES; do echo "  $s has: $(tags $s)"; done
[ "$(tags office-a)" = "small:2b,tiny:1b" ] && [ "$(tags office-b)" = "tiny:1b" ] && [ "$(tags office-c)" = "tiny:1b" ] && [ "$(tags office-d)" = "tiny:1b" ] \
  && pass "before: only office-a has small:2b" || fail "unexpected models before"
until_ok 15 all_sharing || fail "office-a does not see b, c and d sharing"
admin office-a POST /admin/default-model '{"model":"small:2b"}' | jq -e .ok >/dev/null && pass "office-a chose small:2b" || fail "choosing small:2b failed"
T0=$SECONDS
has_small() { tags "$1" | grep -q 'small:2b'; }
until_ok 60 has_small office-b && pass "office-b downloaded small:2b in $((SECONDS-T0)) s" || fail "office-b did not get small:2b within 60 s (has: $(tags office-b))"
until_ok 60 has_small office-c && pass "office-c downloaded small:2b in $((SECONDS-T0)) s" || fail "office-c did not get small:2b within 60 s (has: $(tags office-c))"
# office-d checks every 30 s and when the pool changes: wait out a full 30 s.
D_FETCHED=0
while [ $((SECONDS-T0)) -lt 40 ]; do
  # office-a's list shows office-d's status
  admin office-a GET /admin/pool | jq -e --arg id "$IDD" '.members[] | select(.id==$id) | .status.fetching != null' >/dev/null && D_FETCHED=1
  sleep 1
done
[ "$D_FETCHED" = 0 ] && pass "office-d never showed a download in progress" || fail "office-d showed fetching during the wait"
has_small office-d && fail "office-d downloaded small:2b although it does not fit (has: $(tags office-d))" || pass "office-d did not download it ($((SECONDS-T0)) s later; does not fit at 25%)"
[ "$(tags office-d)" = "tiny:1b" ] && pass "office-d still has just tiny:1b" || fail "office-d models: $(tags office-d)"
for s in $NAMES; do echo "  $s has: $(tags $s)"; done
fetching_done() { admin office-a GET /admin/pool | jq -e 'all(.members[]; .status.fetching == null)' >/dev/null; }
until_ok 15 fetching_done && pass "no member is still downloading" || fail "a member still shows fetching"

echo
if [ "$FAILS" = 0 ]; then echo "ALL CHECKS PASSED"; else echo "$FAILS CHECK(S) FAILED"; exit 1; fi
