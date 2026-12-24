#!/usr/bin/env bash
# Runs the integration tests as independent shards at the same time, each with
# its own temporary memories. Every test runs exactly once.
#
# Usage: scripts/test-shards.sh [SHARDS] [extra go build flags, e.g. -race]
set -euo pipefail
cd "$(dirname "$0")/../tests"
shards=${1:-4}; shift || true
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
go test -c "$@" -o "$work/tests" .
"$work/tests" -test.list . | grep '^Test' >"$work/all"
export GOMAXPROCS=$(( ($(getconf _NPROCESSORS_ONLN) + shards - 1) / shards ))
pids=()
for ((i = 0; i < shards; i++)); do
  awk -v n="$shards" -v i="$i" 'NR % n == i' "$work/all" >"$work/$i.list"
  [ -s "$work/$i.list" ] || continue
  "$work/tests" -test.count=1 -test.v -test.run "^($(paste -sd'|' "$work/$i.list"))\$" >"$work/$i.log" 2>&1 &
  pids+=("$!:$i")
done
failed=0
for p in "${pids[@]}"; do
  if ! wait "${p%%:*}"; then failed=1; echo "== shard ${p##*:} failed"; grep -vE '^(=== |--- PASS|PASS$)' "$work/${p##*:}.log" | head -200; fi
done
grep -hE '^--- SKIP' "$work"/*.log || true
ran=$(cat "$work"/*.log | grep -cE '^--- (PASS|FAIL|SKIP)')
echo "$ran of $(wc -l <"$work/all") tests ran in $shards shards"
[ "$ran" -eq "$(wc -l <"$work/all")" ] || failed=1
exit $failed
