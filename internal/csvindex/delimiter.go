package csvindex

import (
	"bytes"
	"math"

	"golang.org/x/text/encoding/japanese"
)

// candidateDelimiters are the delimiters DetectDelimiter chooses among.
// Order also acts as a tiebreak priority when candidates score equally
// (comma first, since it's overwhelmingly the common case).
var candidateDelimiters = [...]byte{',', '\t', ';', '|'}

// SniffLines is how many leading lines DetectDelimiter inspects. Enough to
// tell a real delimiter (consistently present on every sampled line) apart
// from a candidate byte that just happens to appear in one row's data by
// coincidence, without scanning anywhere near a whole large file.
const SniffLines = 10

// IsCandidateDelimiter reports whether DetectDelimiter can choose r.
func IsCandidateDelimiter(r rune) bool {
	return bytes.ContainsRune(candidateDelimiters[:], r)
}

// SniffBytes is how much of data those lines are taken from at most: as
// much as Open reads before the first screen, which waits for both.
const SniffBytes = initialPieces * scanPiece

// DetectDelimiter sniffs which of candidateDelimiters most consistently
// separates fields across data's leading lines: it counts how often each
// candidate occurs per line outside quotes (see countDelimiters) and picks
// whichever scores highest per consistencyScore. Getting it wrong here only means the
// user needs to pass -d explicitly; it never corrupts anything, since the
// real scan/decode path doesn't depend on this guess being perfect.
//
// Returns ',' if data is empty or no candidate outscores comma (comma is
// also first in candidateDelimiters, so it wins any tie).
func DetectDelimiter(data []byte) byte {
	lines := countDelimiters(data[:min(len(data), SniffBytes)], SniffLines)
	if len(lines) == 0 {
		return ','
	}

	best := candidateDelimiters[0]
	bestScore := -1.0
	for i, d := range candidateDelimiters {
		score := consistencyScore(lines, i)
		if score > bestScore {
			bestScore = score
			best = d
		}
	}
	return best
}

// delimiterCounts is how often each of candidateDelimiters occurs in a line.
type delimiterCounts [len(candidateDelimiters)]int

// consistencyScore rates how much d, the number of a candidate, looks like the real field separator of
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
func consistencyScore(lines []delimiterCounts, d int) float64 {
	counts := make(map[int]int)
	for _, line := range lines {
		n := line[d]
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

// countDelimiters counts the candidates in up to maxLines leading lines of
// data, leaving out what is inside quotes, line breaks included, as
// PapaParse and DuckDB do. The delimiter isn't known yet, so a quote opens a
// field after any candidate, but only if the quote that closes it ends the
// field too: any other is an ordinary character, as in `"a" x;1`.
func countDelimiters(data []byte, maxLines int) []delimiterCounts {
	var lines []delimiterCounts
	var line delimiterCounts
	lineStart, fieldStart, quotes := 0, true, true
	for i := 0; i < len(data) && len(lines) < maxLines; i++ {
		c := data[i]
		if c == '"' && fieldStart && quotes {
			end := closingQuote(data, i)
			quotes = end >= 0 // none closes any later one either
			if quotes && endsField(data, end+1) {
				i, fieldStart = end, false
				continue
			}
		}
		fieldStart = c == '\n'
		if c == '\n' {
			lines = append(lines, line)
			line, lineStart = delimiterCounts{}, i+1
		} else if d := bytes.IndexByte(candidateDelimiters[:], c); d >= 0 {
			line[d]++
			fieldStart = true
		}
	}
	if len(lines) < maxLines && lineStart < len(data) {
		lines = append(lines, line)
	}
	return lines
}

// endsField reports whether a field can end before data[i].
func endsField(data []byte, i int) bool {
	return i == len(data) || data[i] == '\n' || data[i] == '\r' ||
		bytes.IndexByte(candidateDelimiters[:], data[i]) >= 0
}

// SniffDelimiter is the delimiter a file that starts with head, rows as a
// save of this one writes them, is detected with when it is opened.
func (f *File) SniffDelimiter(head []byte) rune {
	switch {
	case f.inUTF16():
		head = decodeUTF16(head, f.encoding)
	case f.encoding == EncodingShiftJIS:
		// Bytes that are no character don't matter here, and are no error.
		head, _ = japanese.ShiftJIS.NewDecoder().Bytes(head)
	}
	return rune(DetectDelimiter(head))
}
