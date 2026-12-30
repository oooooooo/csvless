package csvindex

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// headerKeywords are common column-header words (case-insensitive, matched
// against a whole field rather than as a substring, so "id" doesn't fire
// on a data value like "android") drawn from English and Japanese business
// data — the kind of column names a real header row uses and a real data
// row essentially never does verbatim.
var headerKeywords = map[string]struct{}{
	"id": {}, "no": {}, "no.": {}, "name": {}, "date": {}, "code": {},
	"type": {}, "category": {}, "amount": {}, "count": {}, "price": {},
	"email": {}, "phone": {}, "address": {}, "url": {}, "status": {},
	"description": {}, "title": {},
	"日時": {}, "名前": {}, "氏名": {}, "住所": {}, "コード": {}, "種別": {},
	"番号": {}, "区分": {}, "金額": {}, "件数": {}, "備考": {}, "分類": {},
	"日付": {}, "電話": {},
}

// DetectHeader guesses whether rows[0] is a column header rather than an
// ordinary data row, for a file opened without an explicit -no-header (or
// -header) override. rows[1:] is the sample of data rows to compare it
// against — callers pass however many of the already-decoded quick-scan
// rows they have on hand (see resolveHeader in cmd/csvless), so this never
// triggers extra I/O of its own, matching DetectDelimiter/resolveEncoding's
// "only look at what's already been read" approach.
//
// No single signal is reliable on its own (see docs/header-detection-survey.md
// in the repo for the survey this follows — the same problem pandas and
// Python's csv.Sniffer solve by combining several weak signals into a
// score), so this combines three:
//
//  1. type mismatch: a column that's text in rows[0] but numeric in most
//     of the sample (+50) — the strongest signal, since a real header
//     naming a numeric column is nearly universal, while a data row
//     coincidentally doing the same is rare.
//  2. keyword match: rows[0] contains a common header word like "name" or
//     "id" (+30).
//  3. length divergence: rows[0]'s mean field length differs sharply from
//     the sample's (+20) — headers tend to be either shorter (labels) or
//     longer (spelled-out names) than the values below them.
//
// A pure-numeric-or-empty rows[0] (+50 against, since a header made only
// of numbers is implausible) is the one signal that counts against a
// header. A score of 50 or more is treated as "has a header", which
// neither a keyword nor a length reaches alone: a doubtful row is
// deliberately taken for "no header", since misdetecting a real
// header as data only pins one extra (visible, scrollable) row, while
// misdetecting real data as a header silently hides it from every
// row-count and row-index the rest of the session reports.
func DetectHeader(rows [][]string) bool {
	if len(rows) < 2 {
		// Nothing to compare rows[0] against; guess data rather than
		// assume the one row present names columns for nothing.
		return false
	}
	first, sample := rows[0], rows[1:]
	if len(first) == 0 {
		return false
	}

	score := 0
	if headerHasTypeMismatch(first, sample) {
		score += 50
	}
	if headerHasKeyword(first) {
		score += 30
	}
	if headerLengthDiverges(first, sample) {
		score += 20
	}
	if headerAllNumericOrEmpty(first) {
		score -= 50
	}
	return score >= 50
}

// headerHasTypeMismatch reports whether any column is text in first (an
// empty cell included: the blank top-left corner of a pivot table) but
// numeric in most (at least 3/4) of sample's cells that have a value.
// Requiring most rather than all keeps one stray numeric-looking value
// among text from manufacturing a false positive. A blank cell says
// nothing about the column's type, as DuckDB's and qsv's sniffers count
// it: counted as text, a few of them in a column of numbers hid its
// header. A column with no value in sample gives no signal.
func headerHasTypeMismatch(first []string, sample [][]string) bool {
	for col, v := range first {
		if looksNumeric(v) {
			continue
		}
		numeric, withValue := 0, 0
		for _, row := range sample {
			if col >= len(row) || isBlank(row[col]) {
				continue
			}
			withValue++
			if looksNumeric(row[col]) {
				numeric++
			}
		}
		if withValue > 0 && numeric*4 >= withValue*3 {
			return true
		}
	}
	return false
}

// isBlank reports whether s is empty or only spaces: no value.
func isBlank(s string) bool {
	return strings.TrimSpace(s) == ""
}

func looksNumeric(s string) bool {
	if isBlank(s) {
		return false
	}
	_, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return err == nil
}

func headerAllNumericOrEmpty(first []string) bool {
	for _, v := range first {
		if !isBlank(v) && !looksNumeric(v) {
			return false
		}
	}
	return true
}

func headerHasKeyword(first []string) bool {
	for _, v := range first {
		if _, ok := headerKeywords[strings.ToLower(strings.TrimSpace(v))]; ok {
			return true
		}
	}
	return false
}

// headerLengthDiverges reports whether first's mean field length (in
// runes) differs from the sample's by more than 40%.
func headerLengthDiverges(first []string, sample [][]string) bool {
	firstMean := meanFieldLength(first)

	var total, count float64
	for _, row := range sample {
		total += float64(sumFieldLength(row))
		count += float64(len(row))
	}
	if count == 0 {
		return false
	}
	sampleMean := total / count
	if sampleMean == 0 {
		return firstMean != 0
	}
	diff := firstMean - sampleMean
	if diff < 0 {
		diff = -diff
	}
	return diff/sampleMean > 0.4
}

func meanFieldLength(fields []string) float64 {
	if len(fields) == 0 {
		return 0
	}
	return float64(sumFieldLength(fields)) / float64(len(fields))
}

func sumFieldLength(fields []string) int {
	total := 0
	for _, f := range fields {
		total += utf8.RuneCountInString(f)
	}
	return total
}
