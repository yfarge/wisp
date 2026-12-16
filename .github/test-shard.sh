#!/usr/bin/env bash
# Runs one shard of the test suite: test-shard.sh <shard> <slow-shards>.
# The slow packages drive the built wisp, tmux and git. Shard 0 runs every
# other package. Shard n (1..N) runs every Nth test of the slow packages,
# by name.
set -euo pipefail
shard=$1 n=$2
slow=(./e2e ./apps/cli ./apps/picker ./apps/hooks)
if [ "$shard" = 0 ]; then
  # Every package but the slow ones, by import path.
  skip=$(go list "${slow[@]}" | sed 's/^/^/; s/$/$/' | paste -sd'|' -)
  # shellcheck disable=SC2046
  go test -count=1 $(go list ./... | grep -Ev "$skip")
  # The packages with tests only a test build has: wispd's runs over
  # HTTP, its restart, and the failpoint read from a run's environment.
  # The slow packages have none.
  go test -tags wisptest -count=1 ./apps/wispd/... ./lib/domain-platform-workflow/...
  exit 0
fi
names=$(go test -list '.*' "${slow[@]}" | grep -E '^(Test|Example|Fuzz)' | sort -u | awk -v n="$n" -v s="$shard" 'NR % n == s % n')
[ -n "$names" ] || { echo "shard $shard has no tests"; exit 1; }
# -p 1: one slow package at a time; run together they double the wispds
# starting at once, and a test wispd may take past the 10 s that
# testkit.WaitHealthy waits for it to answer health.
go test -p 1 -count=1 "${slow[@]}" -run "^($(echo "$names" | paste -sd'|' -))\$"
