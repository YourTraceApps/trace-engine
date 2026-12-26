#!/bin/sh
# usage: run1.sh RPCADDR LABEL [ASK] [MODEL]  -- (re)starts llama-server, times load, optionally asks
RPC=$1; LABEL=$2; ASK=${3:-ask}; MODEL=${4:-/models/qwen2.5-1.5b-instruct-q4_k_m.gguf}
pkill -f llama-server; sleep 1
cd /llama
if [ "$RPC" = none ]; then R="-ngl 0"; else R="--rpc $RPC -ngl 14"; fi
LD_LIBRARY_PATH=/llama ./llama-server -m "$MODEL" $R -t 4 -c 2048 --host 127.0.0.1 --port 8080 --no-warmup > /tmp/server-$LABEL.log 2>&1 &
echo "== $LABEL load: $(/tools/rpcbench wait --url http://127.0.0.1:8080)"
[ "$ASK" = ask ] && /tools/rpcbench ask --url http://127.0.0.1:8080 --runs 3 --n 200 | sed "s/^/$LABEL /"
exit 0
