#!/bin/sh
# Runs all five services as separate processes in one container, for single-service hosts
# such as Railway. Docker Compose overrides this and runs each service in its own container.
rand() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }
# Never fall back to the development secrets on a public deployment.
export AUTH_SECRET="${AUTH_SECRET:-$(rand)}"
export INTERNAL_TOKEN="${INTERNAL_TOKEN:-$(rand)}"
export EVAL_ENABLED="${EVAL_ENABLED:-true}"
export LOG_DIR="${LOG_DIR:-/logs}"
export DB_MAX_CONNS="${DB_MAX_CONNS:-25}"

pids=""
run() { addr=$1; name=$2; ADDR=$addr "$name" & pids="$pids $!"; }
run :8082 inventory
run :8083 checkout
run :8081 catalog
run :8084 worker
run ":${PORT:-8080}" gateway

trap 'kill $pids 2>/dev/null; wait; exit 0' TERM INT
# If any service dies, stop the container so the platform restarts it.
while :; do
  for p in $pids; do
    kill -0 "$p" 2>/dev/null || { kill $pids 2>/dev/null; exit 1; }
  done
  sleep 2 & wait $!
done
