#!/usr/bin/env bash
# Runs a Windows test binary from WSL, for `go test -exec` (see the
# test-windows task). WSL sometimes fails to start a Windows program: it
# gives up after 10 seconds with "UtilAcceptVsock ... accept4 failed", and
# the program never ran. Only that is tried again.
#
# The tests start in C:\: from a folder of WSL's, which Windows sees as a
# network path, t.Chdir can't go back at the end of a test.
set -uo pipefail

# shellcheck disable=SC1003
cd "$(wslpath 'C:\')" || exit 1

out=$(mktemp)
trap 'rm -f "$out"' EXIT
for _ in 1 2 3 4 5; do
  "$@" >"$out" 2>&1
  status=$?
  # The message is all there is when the program didn't start.
  if [ "$(wc -l <"$out")" -gt 1 ] || ! grep -q 'WSL.*UtilAcceptVsock.*accept4 failed' "$out"; then
    break
  fi
done
cat "$out"
exit "$status"
