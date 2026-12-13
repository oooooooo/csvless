#!/usr/bin/env bash
# Regenerate cmd/csvless/default.pgo from the Benchmark* suites under
# internal/layout, internal/csvindex, and internal/tui, then report the
# before/after delta via benchstat so a regression introduced by a stale or
# unrepresentative profile is caught before committing it. See docs/pgo.md
# for background and the last known-good comparison.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"

# A too-short benchtime under-samples the fastest benchmarks (observed:
# WidthCapped_HugeCell regressed 80% on a 200ms profile purely from sample
# noise, and dropped to noise-level once resampled at 2s) — see docs/pgo.md.
BENCHTIME="${BENCHTIME:-2s}"
COUNT="${COUNT:-10}"
PKGS=(./internal/layout/... ./internal/csvindex/... ./internal/tui/...)

tmpdir=$(mktemp -d)
trap 'rm -rf "$tmpdir"' EXIT

echo "==> Profiling internal/layout, internal/csvindex, internal/tui (benchtime=${BENCHTIME})..."
go test ./internal/layout/... -bench=. -benchtime="$BENCHTIME" -run='^$' -cpuprofile="$tmpdir/layout.prof" -o "$tmpdir/layout.test" >/dev/null
go test ./internal/csvindex/... -bench=. -benchtime="$BENCHTIME" -run='^$' -cpuprofile="$tmpdir/csvindex.prof" -o "$tmpdir/csvindex.test" >/dev/null
go test ./internal/tui/... -bench=. -benchtime="$BENCHTIME" -run='^$' -cpuprofile="$tmpdir/tui.prof" -o "$tmpdir/tui.test" >/dev/null

echo "==> Merging into cmd/csvless/default.pgo..."
go tool pprof -proto "$tmpdir/layout.prof" "$tmpdir/csvindex.prof" "$tmpdir/tui.prof" >cmd/csvless/default.pgo

if ! command -v benchstat >/dev/null 2>&1; then
	echo "installing benchstat..."
	go install golang.org/x/perf/cmd/benchstat@latest
fi

echo "==> Benchmarking without PGO..."
go test "${PKGS[@]}" -bench=. -benchmem "-count=${COUNT}" -run='^$' -pgo=off >"$tmpdir/before.txt"

echo "==> Benchmarking with the freshly regenerated profile..."
go test "${PKGS[@]}" -bench=. -benchmem "-count=${COUNT}" -run='^$' -pgo="$ROOT/cmd/csvless/default.pgo" >"$tmpdir/after.txt"

echo
echo "==> benchstat (no PGO vs regenerated default.pgo)"
benchstat "$tmpdir/before.txt" "$tmpdir/after.txt"

echo
echo "cmd/csvless/default.pgo regenerated. Review the delta above, update docs/pgo.md if it materially changes, then commit the profile."
