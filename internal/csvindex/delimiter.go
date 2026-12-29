package csvindex

import (
	"bytes"
	"math"
)

// candidateDelimiters are the delimiters DetectDelimiter chooses among.
// Order also acts as a tiebreak priority when candidates score equally
// (comma first, since it's overwhelmingly the common case).
var candidateDelimiters = []byte{',', '\t', ';', '|'}

// sniffLines is how many leading lines DetectDelimiter inspects. Enough to
// tell a real delimiter (consistently present on every sampled line) apart
// from a candidate byte that just happens to appear in one row's data by
// coincidence, without scanning anywhere near a whole large file.
const sniffLines = 10

// sniffBytes is how much of data those lines are taken from at most: as
// much as Open reads before the first screen, which waits for both.
const sniffBytes = initialPieces * scanPiece

// DetectDelimiter sniffs which of candidateDelimiters most consistently
// separates fields across data's leading lines. It's a lightweight
// heuristic, not a full quote-aware parse: it just counts each candidate's
// raw byte occurrences per line (a quoted field containing the delimiter
// itself, or containing a comma when the real delimiter is something else,
// can throw off the count on that one line) and picks whichever candidate
// scores highest per consistencyScore. Getting it wrong here only means the
// user needs to pass -d explicitly; it never corrupts anything, since the
// real scan/decode path doesn't depend on this guess being perfect.
//
// Returns ',' if data is empty or no candidate outscores comma (comma is
// also first in candidateDelimiters, so it wins any tie).
func DetectDelimiter(data []byte) byte {
	lines := sniffLineSlices(data[:min(len(data), sniffBytes)], sniffLines)
	if len(lines) == 0 {
		return ','
	}

	best := candidateDelimiters[0]
	bestScore := -1.0
	for _, d := range candidateDelimiters {
		score := consistencyScore(lines, d)
		if score > bestScore {
			bestScore = score
			best = d
		}
	}
	return best
}

// consistencyScore rates how much d looks like the real field separator of
// lines, combining two signals:
//
//   - agreement: how many lines share whatever nonzero count of d is most
//     common among them (if 8 of 10 lines each contain d exactly 5 times,
//     that's 8). Lines with zero occurrences never count toward any bucket,
//     so a candidate absent from the data scores 0. This is the primary
//     signal: a byte that really separates fields recurs a fixed number of
//     times per line, while one that merely appears in the data doesn't.
//
//   - that modal count itself, dampened through log1p. Agreement alone is
//     wrong on genuinely ragged files, where field count legitimately
//     varies per row (a call detail record (CDR) export: a delimiter-less banner
//     line, then records of several types with 189-513 commas each). No
//     single comma count repeats often there, so comma's agreement is low
//     in absolute terms — yet a byte occurring ~370 times on every line is
//     obviously structural, and an incidental ';' hitting the same count of
//     5 on one more line is obviously not. Weighting by magnitude expresses
//     that; log1p keeps the weighting gentle enough that agreement still
//     decides whenever the magnitudes are within an order of each other, so
//     a consistent tab delimiter isn't overturned by free-text fields that
//     merely contain more commas than the line has tabs.
//
// Ties on agreement take the larger count, both to keep the result
// deterministic under Go's randomized map iteration and because, between
// two equally consistent readings, the one describing more fields is the
// likelier separator.
func consistencyScore(lines [][]byte, d byte) float64 {
	counts := make(map[int]int)
	for _, line := range lines {
		n := bytes.Count(line, []byte{d})
		if n == 0 {
			continue
		}
		counts[n]++
	}

	agreement, modal := 0, 0
	for n, c := range counts {
		if c > agreement || (c == agreement && n > modal) {
			agreement, modal = c, n
		}
	}
	if agreement == 0 {
		return 0
	}
	return float64(agreement) * math.Log1p(float64(modal))
}

// sniffLineSlices returns up to maxLines leading lines of data, split on
// '\n' (a plain split, not quote-aware — sniffing happens before the
// delimiter is even known, so there's no way to run the real quote-aware
// scanner yet; a rare multi-line quoted field in the sniffed prefix just
// means one of the "lines" here is really a fragment, which at worst
// slightly skews one candidate's count on that line rather than breaking
// anything).
func sniffLineSlices(data []byte, maxLines int) [][]byte {
	var lines [][]byte
	start := 0
	for i := 0; i < len(data) && len(lines) < maxLines; i++ {
		if data[i] == '\n' {
			end := i
			if end > start && data[end-1] == '\r' {
				end--
			}
			lines = append(lines, data[start:end])
			start = i + 1
		}
	}
	if len(lines) < maxLines && start < len(data) {
		lines = append(lines, data[start:])
	}
	return lines
}
