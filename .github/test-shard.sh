#!/usr/bin/env bash
# Runs one shard of the test suite: test-shard.sh <shard> <command-shards>.
# Shard 0 runs every package except ./command. Shard n (1..N) runs every
# Nth test of ./command, by name.
set -euo pipefail
shard=$1 n=$2
if [ "$shard" = 0 ]; then
  # shellcheck disable=SC2046
  go test -count=1 $(go list ./... | grep -v '/command$')
  exit 0
fi
names=$(go test -list '.*' ./command | grep -E '^(Test|Example|Fuzz)' | sort | awk -v n="$n" -v s="$shard" 'NR % n == s % n')
[ -n "$names" ] || { echo "shard $shard has no tests"; exit 1; }
go test -count=1 ./command -run "^($(echo "$names" | paste -sd'|' -))\$"
