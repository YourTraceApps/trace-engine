#!/bin/sh
# Runs the stand-in model server (answers on 127.0.0.1:11434), then the gateway.
# MEMORY_GB, when set, caps the memory the gateway reports (--memory-gb, for tests; needs
# TRACE_TEST_FLAGS=1). A test build of the gateway, when a script copies one in
# as gatewayd-forge, runs instead, with TRACE_TEST_FLAGS=1 so its test routes are mounted.
G=gatewayd
if [ -x /usr/local/bin/gatewayd-forge ]; then G=gatewayd-forge; export TRACE_TEST_FLAGS=1; fi
fakeollama &
exec $G --listen 127.0.0.1:47631 --state-dir /state ${MEMORY_GB:+--memory-gb "$MEMORY_GB"}
