#!/usr/bin/env bash
# Compare Benchmark* results on the current branch against a base ref (default
# origin/main). Uses a temporary git worktree for the base so you stay on your
# branch with uncommitted changes intact.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"

BASE="${1:-origin/main}"
COUNT="${COUNT:-10}"
THRESHOLD="${THRESHOLD:-50}" # fail when benchstat delta is >= this many % slower

PKGS=(./internal/layout/... ./internal/csvindex/... ./internal/tui/...)
BENCH_FLAGS=(-bench=. -benchmem "-count=${COUNT}" -run='^$')

tmpdir=$(mktemp -d)
trap 'git worktree remove -f "$tmpdir/main" 2>/dev/null || true; rm -rf "$tmpdir"' EXIT

if ! git rev-parse --verify "$BASE^{commit}" >/dev/null 2>&1; then
	echo "base ref not found: $BASE (try: git fetch origin main)" >&2
	exit 1
fi

git worktree add -q "$tmpdir/main" "$BASE"

echo "==> Benchmarking base ($BASE)..."
(
	cd "$tmpdir/main"
	go test "${PKGS[@]}" "${BENCH_FLAGS[@]}" >"$tmpdir/bench-base.txt"
)

echo "==> Benchmarking current branch ($(git rev-parse --short HEAD))..."
go test "${PKGS[@]}" "${BENCH_FLAGS[@]}" >"$tmpdir/bench-head.txt"

if ! command -v benchstat >/dev/null 2>&1; then
	echo "installing benchstat..."
	go install golang.org/x/perf/cmd/benchstat@latest
fi

echo
echo "==> benchstat ($BASE vs HEAD)"
benchstat "$tmpdir/bench-base.txt" "$tmpdir/bench-head.txt" | tee "$tmpdir/benchstat.txt"

echo
if "$ROOT/scripts/check-bench-regression.sh" "$tmpdir/benchstat.txt" "$THRESHOLD"; then
	echo "No regressions >= ${THRESHOLD}% slower."
else
	echo "Regression(s) >= ${THRESHOLD}% slower — fix before merging." >&2
	exit 1
fi
