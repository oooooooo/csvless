#!/usr/bin/env bash
# Parse benchstat output and exit 1 if any benchmark regressed by >= threshold%.
# Usage: check-bench-regression.sh benchstat.txt [threshold-percent]
set -euo pipefail

file=$1
threshold=${2:-50}

if [[ ! -f "$file" ]]; then
	echo "missing file: $file" >&2
	exit 1
fi

awk -v max="$threshold" '
/±/ {
	for (i = 1; i <= NF; i++) {
		if ($i ~ /^\+[0-9]+(\.[0-9]+)?%$/) {
			pct = $i
			gsub(/[^0-9.]/, "", pct)
			if (pct + 0 >= max) {
				print "REGRESSION (>=" max "% slower):", $0
				bad = 1
			}
		}
	}
}
END { exit bad + 0 }
' "$file"
