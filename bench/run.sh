#!/usr/bin/env bash
# Runs all benchmarks, saves the raw output to bench/results.txt, regenerates the charts.
# Usage: bench/run.sh [extra go test args, e.g. -short or -bench <regex>]
# Database files are created on a disk-backed directory (BENCH_TMPDIR, default
# $HOME/.cache) so that fsync is realistic; /tmp is often tmpfs.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

parent="${BENCH_TMPDIR:-$HOME/.cache}"
mkdir -p "$parent"
dir="$(mktemp -d -p "$parent" dbonthego-bench.XXXXXX)"
trap 'rm -rf "$dir"' EXIT
export TMPDIR="$dir"

fstype="$(findmnt -T "$dir" -no FSTYPE 2>/dev/null || stat -f -c %T "$dir")"
cpu="$(grep -m1 'model name' /proc/cpuinfo | cut -d: -f2- | sed 's/^ *//')"
{
  echo "# date: $(date -Is)"
  echo "# go: $(go version)"
  echo "# system: $(uname -srm)"
  echo "# cpu: $cpu"
  echo "# benchmark temp dir filesystem: $fstype ($dir)"
} > bench/results.txt

go test -run '^$' -bench . -benchmem -count=1 -timeout 0 "$@" ./tests/ | tee -a bench/results.txt

python3 bench/plot.py
