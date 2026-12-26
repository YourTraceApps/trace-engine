#!/usr/bin/env bash
# Three Linux computers (ARM) run a model none of them can hold alone, with the real combining
# helpers from the Linux bundle (llama-server and ggml-rpc-server, pinned build) and the real
# gateways. Each reports 1.2 GB of memory (--memory-gb) and lets the pool use 90% of it: 1.08 GB,
# below the 1.46 GB tinymodel (SmolLM2-360M-Instruct Q8_0, 0.39 GB) needs, so it takes two of them.
#   1. GET /admin/pool/where?models=tinymodel:latest says "together"
#   2. computer-a asks and gets real text, made by the computers together; its last_answer.by is
#      "Your computers together". The words a second are measured.
#   3. in every container, ss -ltn shows the helpers and the model server only on 127.0.0.1, and
#      only the gateway on all addresses (0.0.0.0:47632)
#      Also: the model server's log has no trace of its per-run key, the helper's log shows the
#      host's checks that it answers, and the host (no graphics card) runs a helper of its own
#      whose share is used.
#   4. the helper is stopped mid-answer: the answer ends with "{name} stopped helping with this
#      answer. Ask again."; the next answer still comes, from the two computers left (the plan
#      picks the host again among them)
#   5. the new helper is stopped too: GET /admin/pool on the one left shows the fallback note, and
#      the question is answered with the model that fits one computer (tiny:1b)
#
# Needs the Linux helpers built by ./scripts/build-desktop.sh (build/llamacpp-linux-arm64-<tag>,
# from the commit packaging/llamacpp.sums pins) and the model file: TINY_GGUF points at it, or it is
# downloaded into TINY_DIR (default build/tinymodel, not committed). Either way its SHA-256 is
# checked (tinymodel/README.md). Uses its own compose project (combine2). Prints PASS/FAIL per
# check; exits non-zero on any FAIL.
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
MODEL=tinymodel:latest
SHA=48ab3034d0dd401fbc721eb1df3217902fee7dab9078992d66431f09b7750201
URL=https://huggingface.co/HuggingFaceTB/SmolLM2-360M-Instruct-GGUF/resolve/593b5a2e04c8f3e4ee880263f93e0bd2901ad47f/smollm2-360m-instruct-q8_0.gguf
NAMES="computer-a computer-b computer-c"

# --- the model file: downloaded once, never used unchecked
if [ -z "${TINY_GGUF:-}" ]; then
  TINY_DIR=${TINY_DIR:-$ROOT/build/tinymodel}
  TINY_GGUF=$TINY_DIR/smollm2-360m-instruct-q8_0.gguf
  if [ ! -f "$TINY_GGUF" ]; then
    mkdir -p "$TINY_DIR"
    echo "Downloading tinymodel (386 MB) into $TINY_DIR"
    curl -fsSL --retry 3 -o "$TINY_GGUF.part" "$URL"
    mv "$TINY_GGUF.part" "$TINY_GGUF"
  fi
fi
[ -f "$TINY_GGUF" ] || { echo "FAIL: TINY_GGUF $TINY_GGUF is not a file"; exit 1; }
got=$(shasum -a 256 "$TINY_GGUF" | awk '{print $1}')
[ "$got" = "$SHA" ] || { echo "FAIL: $TINY_GGUF has SHA-256 $got, not the pinned $SHA"; exit 1; }
export TINY_GGUF

# --- the helpers, as the Linux bundle has them
TAG=$(awk '$1=="tag"{print $2}' "$ROOT/packaging/llamacpp.sums")
COMMIT=$(awk '$1=="commit"{print $2}' "$ROOT/packaging/llamacpp.sums")
LB=$ROOT/build/llamacpp-linux-arm64-$TAG
[ -f "$LB/.complete" ] || { echo "FAIL: no Linux helpers in $LB; run ./scripts/build-desktop.sh first (it builds them once)"; exit 1; }
C="docker compose -f compose-combine.yml"
T=$(mktemp -d)
$C down -v >/dev/null 2>&1 || true
FAILS=0
cleanup() {
  jobs -p | xargs kill 2>/dev/null || true
  if [ "$FAILS" != 0 ]; then
    for s in $NAMES; do
      echo "--- $s log (tail)"; $C logs --no-color --tail 25 $s 2>&1 | cut -c1-240
      for l in server worker; do
        echo "--- $s $l.log (tail)"; $C exec -T $s sh -c "tail -n 25 /state/llamacpp/logs/$l.log 2>/dev/null" 2>/dev/null | cut -c1-240 || true
      done
    done
  fi
  $C down -v >/dev/null 2>&1; rm -rf "$T"
  # The other scripts' computers have no helpers.
  rm -rf bin/llama/arm64/* bin/llama/amd64/*
}
trap cleanup EXIT

# The helpers go in only once the trap that takes them out again is set.
rm -rf bin/llama && mkdir -p bin/llama/arm64 bin/llama/amd64
cp "$LB/llama-server" "$LB/ggml-rpc-server" bin/llama/arm64/
(cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o test/pool-docker/bin/gatewayd-linux-arm64 ./cmd/gatewayd \
  && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o test/pool-docker/bin/fakeollama-linux-arm64 ./test/pool-docker/fakeollama \
  && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o test/pool-docker/bin/phoneclient-linux-arm64 ./test/pool-docker/phoneclient)

if ! $C up -d --build > "$T/up.log" 2>&1; then
  echo "FAIL: the computers did not build or start:"; tail -n 40 "$T/up.log"; FAILS=1; exit 1
fi

pass() { echo "  PASS: $*"; }
fail() { echo "  FAIL: $*"; FAILS=$((FAILS+1)); }
admin() { $C exec -T "$1" sh -c 'S=$(cat /state/admin.secret 2>/dev/null) || exit 7; curl -s -m 150 -X "$1" -H "X-Admin-Secret: $S" -H "Content-Type: application/json" ${3:+-d "$3"} "http://127.0.0.1:47631$2"' _ "$2" "$3" "${4:-}"; }
until_ok() { local n=$1; shift; for _ in $(seq 1 "$n"); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done; return 1; }
id() { admin "$1" GET /admin/pool | jq -r .self.id; }
ready() { admin "$1" GET /admin/pool 2>/dev/null | jq -e .self.id >/dev/null 2>&1; }
# runs <computer> <program>: the program (llama-server or ggml-rpc-server) is running there
runs() { $C exec -T "$1" pgrep -f "^/usr/local/bin/llama/$2 " >/dev/null 2>&1; }
log_of() { $C exec -T "$1" sh -c "cat /state/llamacpp/logs/$2.log 2>/dev/null" || true; }

for s in $NAMES; do until_ok 60 ready $s || { fail "$s did not start"; exit 1; }; done

echo "The helpers are the pinned build:"
for s in $NAMES; do
  v=$($C exec -T $s /usr/local/bin/llama/llama-server --version 2>&1 | grep -o 'commit [0-9a-f]*' || true)
  [ "$v" = "commit ${COMMIT:0:7}" ] && pass "$s: llama-server is $TAG ($v)" || fail "$s: llama-server says '$v', want commit ${COMMIT:0:7}"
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
pair computer-a computer-b || { fail "pairing failed"; exit 1; }
pair computer-a computer-c || { fail "pairing failed"; exit 1; }
lists_all() { # every computer lists the other two, awake, with both models and 1.2 GB
  for s in $NAMES; do
    admin $s GET /admin/pool | jq -e --arg m "$MODEL" '(.members | length) == 2 and all(.members[]; .status != null and (.status.away | not)
      and (.status.models | index($m)) and (.status.models | index("tiny:1b")) and .status.memory_gb == 1.2)' >/dev/null || return 1
  done
}
until_ok 60 lists_all && pass "all three list each other, each with 1.2 GB and both models" || { fail "pool did not settle"; exit 1; }
for s in $NAMES; do
  admin $s PUT /admin/pool/rules '{"max_memory_pct":90}' | jq -e .ok >/dev/null || fail "$s: setting the 90% cap failed"
done
admin computer-a POST /admin/default-model "{\"model\":\"$MODEL\"}" | jq -e .ok >/dev/null && pass "computer-a chose $MODEL" || fail "choosing $MODEL failed"

# --- app keys, through the device flow
mkkey() {
  local s=$1 dc code dev
  dc=$(admin $s POST /oauth/device_authorization '{"client_name":"combine2"}')
  code=$(jq -r .user_code <<<"$dc"); dev=$(jq -r .device_code <<<"$dc")
  admin $s POST "/admin/pending/$code/approve" | jq -e . >/dev/null
  admin $s POST /oauth/token "{\"grant_type\":\"urn:ietf:params:oauth:grant-type:device_code\",\"device_code\":\"$dev\"}" | jq -r .access_token
}
for s in $NAMES; do
  k=$(mkkey $s); { [ -n "$k" ] && [ "$k" != null ]; } || { fail "no app key on $s"; exit 1; }
  echo "$k" > "$T/key-$s"
done
# ask <computer> <stream:true|false> <max_tokens> <text>
ask() {
  $C exec -T $1 sh -c 'curl -sN -m 300 -H "Authorization: Bearer $1" -H "Content-Type: application/json" -d "$2" http://127.0.0.1:47631/v1/chat/completions' _ "$(cat "$T/key-$1")" \
    "{\"model\":\"$MODEL\",\"stream\":$2,\"max_tokens\":$3,\"temperature\":0,\"messages\":[{\"role\":\"user\",\"content\":\"$4\"}]}" || true
}
# A reply that is not JSON (or no reply) is no answer: the callers try again.
answer() { jq -r '.choices[0].message.content // empty' 2>/dev/null || true; }
last_by() { admin "$1" GET /admin/pool | jq -r '.last_answer.by // empty' 2>/dev/null || true; }
stream_done() { grep -q '\[DONE\]' "$1" 2>/dev/null; }
# real text: not empty and not the stand-in model server's "answered by ..."
real() { [ -n "$1" ] && ! grep -q '^answered by ' <<<"$1"; }

echo; echo "1. Where tinymodel runs"
where() { admin computer-a GET "/admin/pool/where?models=$MODEL" | jq -r '.[0].where // .models[0].where // empty'; }
w_together() { [ "$(where)" = together ]; }
until_ok 30 w_together && pass "where says together ($(admin computer-a GET "/admin/pool/where?models=$MODEL" | jq -c '.[0] // .models[0]'))" \
  || fail "where says '$(where)': $(admin computer-a GET "/admin/pool/where?models=$MODEL")"

echo; echo "2. computer-a asks"
host_ready() { for s in $NAMES; do runs $s llama-server && log_of $s server | grep -q 'listening on http://127.0.0.1:' && { echo $s; return 0; }; done; return 1; }
HOST=""
for _ in $(seq 1 180); do HOST=$(host_ready || true); [ -n "$HOST" ] && break; sleep 1; done
[ -n "$HOST" ] && pass "$HOST hosts the model" || { fail "no computer started the model server within 180 s"; exit 1; }
HELPERS=""; THIRD=""
for s in $NAMES; do [ $s = "$HOST" ] && continue; if runs $s ggml-rpc-server; then HELPERS="$HELPERS $s"; else THIRD=$s; fi; done
HELPERS=$(echo $HELPERS)
echo "  host $HOST, helping: $HELPERS, not helping: ${THIRD:-none}"
[ -n "$HELPERS" ] && [ "$(wc -w <<<"$HELPERS" | tr -d ' ')" = 1 ] && [ -n "$THIRD" ] && pass "two computers run it: $HOST and $HELPERS" \
  || fail "expected one helper besides the host, got '$HELPERS'"
W=$HELPERS
got=""
for _ in $(seq 1 60); do
  got=$(ask computer-a false 64 "Write one sentence about the sea." | answer)
  real "$got" && break; sleep 2
done
echo "  computer-a asked -> \"$(head -c 200 <<<"$got")\""
real "$got" && pass "real text came back" || fail "no real text: \"$got\""
by=$(last_by computer-a); [ "$by" = "Your computers together" ] && pass "last_answer.by is \"$by\"" || fail "last_answer.by is '$by'"

# Speed: a 200-token answer, timed by the model server and by the clock.
t0=$(date +%s.%N 2>/dev/null || python3 -c 'import time;print(time.time())')
ask computer-a false 200 "Tell me a short story about a lighthouse keeper." > "$T/speed.json"
t1=$(date +%s.%N 2>/dev/null || python3 -c 'import time;print(time.time())')
words=$(answer < "$T/speed.json" | wc -w | tr -d ' ')
pms=$(jq -r '.timings.predicted_ms // empty' "$T/speed.json")
tps=$(jq -r '.timings.predicted_per_second // empty' "$T/speed.json")
if [ -n "$pms" ]; then WPS=$(awk -v w="$words" -v ms="$pms" 'BEGIN{printf "%.1f", w/(ms/1000)}'); else WPS=$(awk -v w="$words" -v a="$t0" -v b="$t1" 'BEGIN{printf "%.1f", w/(b-a)}'); fi
echo "  speed: $words words, ${pms:-?} ms generating (${tps:-?} tokens/s), wall $(awk -v a="$t0" -v b="$t1" 'BEGIN{printf "%.1f", b-a}') s -> about $WPS words a second"
echo "$WPS" > "$T/wps"

echo; echo "3. Listening ports"
for s in $NAMES; do
  ss=$($C exec -T $s ss -ltnpH)
  echo "$ss" | awk '{print "    '$s' " $4 " " $6}' | cut -c1-120
  # Anything not on 127.0.0.1 must be the gateway's pool port, and that must be there. Docker's
  # own name server listens on 127.0.0.11 in every container, with no process of ours behind it.
  open=$(echo "$ss" | grep -v -E '^\S+\s+\S+\s+\S+\s+127\.0\.0\.11:[0-9]+\s+\S+\s*$' | awk '{print $4}' | grep -v '^127\.0\.0\.1:' || true)
  bad=$(echo "$open" | grep -v -E '^(0\.0\.0\.0|\*|\[::\]):47632$' | grep -v '^$' || true)
  [ -z "$bad" ] && echo "$open" | grep -q ':47632$' && pass "$s: only the gateway on all addresses (:47632)" || fail "$s: open beyond loopback: $(echo $open)"
  gw=$(echo "$ss" | grep -E ':47632 ' || true)
  grep -q 'gatewayd' <<<"$gw" && pass "$s: :47632 is the gateway" || fail "$s: :47632 is not the gateway: $gw"
  for p in llama-server ggml-rpc-server; do
    mine=$(echo "$ss" | grep "\"$p\"" | awk '{print $4}' || true)
    if [ -n "$mine" ]; then
      ! grep -v '^127\.0\.0\.1:' <<<"$mine" | grep -q . && pass "$s: $p listens on 127.0.0.1 only ($(echo $mine))" || fail "$s: $p listens on $(echo $mine)"
    fi
  done
done
echo "$($C exec -T $HOST ss -ltnpH)" | grep -q '"llama-server"' && pass "$HOST: the model server is listening" || fail "$HOST: no model server listening"
for s in $HOST $W; do echo "$($C exec -T $s ss -ltnpH)" | grep -q '"ggml-rpc-server"' && pass "$s: a helper is listening" || fail "$s: no helper listening"; done

echo "   The model server's key, the helpers' logs, the host's own share:"
pid=$($C exec -T $HOST pgrep -f '^/usr/local/bin/llama/llama-server ' | head -1)
key=$($C exec -T $HOST sh -c "tr '\0' '\n' < /proc/$pid/environ | sed -n 's/^LLAMA_API_KEY=//p'")
# no_key <when> <required logs...>: the whole key appears in none of the logs: every model server
# log and helper log there is (read with compose cp, which works on stopped computers too) and every
# gateway's own log. The required ones ("computer:worker", "computer:server") must be there, and
# every log scanned must be readable and not empty, so a log that could not be read never passes.
no_key() {
  local where=$1 s f n; shift
  for s in $NAMES; do
    for f in gateway server worker; do
      rm -f "$T/scan"
      if [ $f = gateway ]; then
        $C logs --no-color $s > "$T/scan" 2>&1 || { fail "$where: could not read $s's gateway log"; continue; }
      elif ! $C cp "$s:/state/llamacpp/logs/$f.log" "$T/scan" >/dev/null 2>&1; then
        case " $* " in *" $s:$f "*) fail "$where: $s's $f.log is missing or unreadable" ;; esac
        continue
      fi
      n=$(wc -c < "$T/scan" | tr -d ' ')
      [ "$n" -gt 0 ] || { fail "$where: $s's $f log is empty"; continue; }
      grep -qF -- "$key" "$T/scan" && fail "$where: $s's $f log ($n bytes) holds the model server's key" \
        || pass "$where: $s's $f log ($n bytes, read) has no trace of the key"
    done
  done
}
FIRST_HOST=$HOST
if [ ${#key} = 64 ]; then no_key "now" $HOST:server $HOST:worker $W:worker; else fail "could not read the model server's key (got ${#key} characters)"; fi
$C exec -T $HOST sh -c "cat /proc/$pid/cmdline | tr '\0' ' '" > "$T/cmdline"
echo "    host command line: $(cut -c1-300 "$T/cmdline")"
grep -q -- "${key:-nokey}" "$T/cmdline" && fail "the key is on the command line" || pass "the key is not on the command line"
acc=$(log_of $W worker | grep -c 'Accepted client connection' || true)
[ "$acc" -ge 2 ] && pass "$W's helper log shows $acc connections from the host (its checks, then the model)" || fail "$W's helper log shows $acc connections"
runs $HOST ggml-rpc-server && pass "$HOST (no graphics card) runs a helper of its own" || fail "$HOST runs no helper of its own"
own=$(log_of $HOST worker | grep -c 'Accepted client connection' || true)
[ "$own" -ge 1 ] && pass "$HOST's own helper was used ($own connections)" || fail "$HOST's own helper had no connections"
# Each helper holds its share of the model in its own memory.
rss() { $C exec -T $1 sh -c 'ps -o rss= -p $(pgrep -f "^/usr/local/bin/llama/ggml-rpc-server " | head -1)' | tr -d ' '; }
for s in $HOST $W; do
  kb=$(rss $s || echo 0)
  echo "    $s helper: $((kb/1024)) MB in memory"
  [ "${kb:-0}" -gt 102400 ] && pass "$s's helper holds part of the model ($((kb/1024)) MB)" || fail "$s's helper holds ${kb:-0} KB: its share is not used"
done

echo; echo "4. $W stops helping mid-answer"
ASKER=computer-a; [ "$ASKER" = "$W" ] && ASKER=$HOST
ask $ASKER true 2000 "Write a long story about a ship crossing the ocean, chapter by chapter." > "$T/s.out" 2>&1 &
S=$!
some_text() { [ "$(grep -c '"content":"[^"]' "$T/s.out" 2>/dev/null)" -ge 5 ]; }
until_ok 60 some_text && pass "$ASKER's answer is streaming" || fail "the answer did not start"
echo "  stopping $W"
$C stop -t 0 "$W" >/dev/null 2>&1
until_ok 60 stream_done "$T/s.out" || fail "the stream did not end"
wait $S 2>/dev/null || true
msg=$(grep -o '"message":"[^"]*"' "$T/s.out" | tail -1 || true)
echo "  last chunks:"; tail -n 4 "$T/s.out" | grep -v '^$' | cut -c1-200 | sed 's/^/    /'
[ "$msg" = "\"message\":\"$W stopped helping with this answer. Ask again.\"" ] && pass "the answer ends: $W stopped helping with this answer. Ask again." \
  || fail "expected '$W stopped helping with this answer. Ask again.', got '$msg'"
[ "$(grep -c '\[DONE\]' "$T/s.out")" = 1 ] && pass "the stream ends with one [DONE]" || fail "the stream does not end with one [DONE]"
got=""
for _ in $(seq 1 90); do
  got=$(ask $ASKER false 48 "Name three colours." | answer)
  real "$got" && break; sleep 2
done
echo "  $ASKER asked again -> \"$(head -c 200 <<<"$got")\""
real "$got" && pass "the next answer came (real text)" || fail "no real answer after $W left: \"$got\""
[ "$(last_by $ASKER)" = "Your computers together" ] && pass "made by the computers together" || fail "last_answer.by is '$(last_by $ASKER)'"
# The replanned pair is the two computers left: one hosts (either may: the plan picks again, from
# the computers that remain), and both run a helper (the host's own share runs in one).
H2=""; for s in $HOST $THIRD; do runs $s llama-server && H2=$s; done
O2=$HOST; [ "$H2" = "$HOST" ] && O2=$THIRD
if [ -n "$H2" ] && runs $H2 ggml-rpc-server && runs $O2 ggml-rpc-server && ! runs $O2 llama-server; then
  pass "the replanned pair: $H2 hosts, $O2 helps"
else
  fail "the pair after $W left is not $HOST and $THIRD"; for s in $HOST $THIRD; do echo "    $s:"; $C exec -T $s ps -eo args | grep llama | cut -c1-160 || true; done
fi
[ -n "$H2" ] || H2=$HOST

echo; echo "5. $O2 stops too: one computer left"
$C stop -t 0 "$O2" >/dev/null 2>&1
HOST=$H2
fb_note() { admin $HOST GET /admin/pool | jq -e --arg m "$MODEL" '.fallback.asked == $m and .fallback.using == "tiny:1b" and .fallback.why == "combine"' >/dev/null; }
got=""
for _ in $(seq 1 60); do
  got=$(ask $HOST false 16 "hello" | answer)
  [ "$got" = "answered by $HOST" ] && fb_note && break; sleep 2
done
echo "  $HOST asked -> \"$got\"; fallback: $(admin $HOST GET /admin/pool | jq -c .fallback)"
[ "$got" = "answered by $HOST" ] && pass "answered with the model that fits one computer" || fail "expected the fallback model's answer, got \"$got\""
fb_note && pass "GET /admin/pool shows the fallback note (asked $MODEL, using tiny:1b, why combine)" || fail "no fallback note"
until_ok 30 bash -c "! $C exec -T $HOST pgrep -f '^/usr/local/bin/llama/' >/dev/null" && pass "$HOST stopped the model server and its helper" || fail "$HOST still runs combining programs"

echo; echo "The first model server's key, once more, in every log still there:"
[ ${#key} = 64 ] && no_key "at the end" $FIRST_HOST:server $FIRST_HOST:worker $W:worker

echo
echo "Measured: about $(cat "$T/wps") words a second for tinymodel on two Docker computers together."
if [ "$FAILS" = 0 ]; then echo "ALL CHECKS PASSED"; else echo "$FAILS CHECK(S) FAILED"; exit 1; fi
