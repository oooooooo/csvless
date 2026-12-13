#!/usr/bin/env bash
# Downloads a slice of NYC Yellow Taxi Trip Data (NYC Open Data / TLC) for use
# as a large, realistic CSV when recording demos (sort/filter/edit, huge-file
# progressive loading). Not checked into the repo — see .gitignore.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
OUT="${1:-$ROOT/testdata/demo-taxi.csv}"
LIMIT="${LIMIT:-3000000}" # rows; full month is ~9M, this keeps the download reasonable

if [ -s "$OUT" ]; then
	echo "already have $OUT ($(du -h "$OUT" | cut -f1), $(wc -l <"$OUT") lines) — skipping"
	exit 0
fi

URL="https://data.cityofnewyork.us/resource/biws-g3hs.csv"
WHERE="tpep_pickup_datetime between '2017-06-01T00:00:00' and '2017-06-30T23:59:59'"

echo "==> Fetching NYC Yellow Taxi Trip Data (2017-06, up to ${LIMIT} rows)..."
mkdir -p "$(dirname "$OUT")"
curl -sS --fail -G "$URL" \
	--data-urlencode "\$where=${WHERE}" \
	--data-urlencode "\$limit=${LIMIT}" \
	-o "$OUT"

echo "==> Done: $OUT ($(du -h "$OUT" | cut -f1), $(wc -l <"$OUT") lines)"
echo "    Source: NYC Open Data (https://data.cityofnewyork.us/Transportation/2017-Yellow-Taxi-Trip-Data/biws-g3hs), per NYC.gov Terms of Use."
