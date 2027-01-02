package tui

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/edits"
)

func benchModel(b *testing.B, content string, colorColumns bool) *Model {
	b.Helper()
	path := filepath.Join(b.TempDir(), "bench.csv")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		b.Fatalf("WriteFile: %v", err)
	}
	f, err := csvindex.Open(path, csvindex.Options{})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !f.Indexed() {
		if time.Now().After(deadline) {
			b.Fatal("timed out waiting for index")
		}
		time.Sleep(time.Millisecond)
	}
	b.Cleanup(func() { _ = f.Close() })

	m := New(path, path, f, colorColumns, false, false, false)
	m.width, m.height = 120, 24
	return m
}

func benchModelFromFile(b *testing.B, path string, colorColumns bool) *Model {
	b.Helper()
	f, err := csvindex.Open(path, csvindex.Options{})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !f.Indexed() {
		if time.Now().After(deadline) {
			b.Fatal("timed out waiting for index")
		}
		time.Sleep(time.Millisecond)
	}
	b.Cleanup(func() { _ = f.Close() })

	m := New(path, path, f, colorColumns, false, false, false)
	m.width, m.height = 120, 24
	return m
}

func BenchmarkView_SampleCSV_Cold(b *testing.B) {
	path := filepath.Join("..", "..", "testdata", "sample.csv")
	m := benchModelFromFile(b, path, true)
	b.ReportAllocs()
	for b.Loop() {
		m.rowCache = make(map[int]shownRow)
		m.View()
	}
}

func BenchmarkView_SampleCSV_Warm(b *testing.B) {
	path := filepath.Join("..", "..", "testdata", "sample.csv")
	m := benchModelFromFile(b, path, true)
	m.View()
	b.ReportAllocs()
	for b.Loop() {
		m.View()
	}
}

func BenchmarkView_HugeCells_Warm(b *testing.B) {
	huge := strings.Repeat("x", 500000)
	content := "a,b\n" + huge + ",1\n" + huge + ",2\n" + huge + ",3\n"
	m := benchModel(b, content, true)
	m.View()
	b.ReportAllocs()
	for b.Loop() {
		m.View()
	}
}

// benchFillRowCache scrolls through more entries than maxRowCacheEntries so
// the cache is at capacity (triggering a full clear at the cap on map cache).
func benchFillRowCache(b *testing.B, m *Model, rows int) {
	b.Helper()
	m.rowCache = make(map[int]shownRow)
	for dr := range rows {
		if _, err := m.preparedFields(dr); err != nil {
			b.Fatalf("preparedRow(%d): %v", dr, err)
		}
	}
}

func BenchmarkPreparedRow_RevisitTail(b *testing.B) {
	const rows = maxRowCacheEntries + 500
	m := benchModel(b, buildCSVRows(rows), false)

	b.ReportAllocs()
	for b.Loop() {
		benchFillRowCache(b, m, rows)
		if _, err := m.preparedFields(rows - 1); err != nil {
			b.Fatalf("preparedRow: %v", err)
		}
	}
}

func BenchmarkPreparedRow_RevisitHead(b *testing.B) {
	const rows = maxRowCacheEntries + 500
	m := benchModel(b, buildCSVRows(rows), false)

	b.ReportAllocs()
	for b.Loop() {
		benchFillRowCache(b, m, rows)
		if _, err := m.preparedFields(0); err != nil {
			b.Fatalf("preparedRow: %v", err)
		}
	}
}

// RevisitMiddle hits rows evicted by LRU but wiped by the old full clear.
func BenchmarkPreparedRow_RevisitMiddle(b *testing.B) {
	const rows = maxRowCacheEntries + 500
	const mid = maxRowCacheEntries / 2
	m := benchModel(b, buildCSVRows(rows), false)

	b.ReportAllocs()
	for b.Loop() {
		benchFillRowCache(b, m, rows)
		if _, err := m.preparedFields(mid); err != nil {
			b.Fatalf("preparedRow: %v", err)
		}
	}
}

func buildHugeCSVRows(n, cellSize int) string {
	huge := strings.Repeat("x", cellSize)
	var b strings.Builder
	b.WriteString("a,b\n")
	for i := range n {
		if i == n/2 {
			b.WriteString(huge)
			b.WriteByte(',')
			b.WriteString(strconv.Itoa(i))
			b.WriteByte('\n')
			continue
		}
		b.WriteString(strconv.Itoa(i))
		b.WriteString(",0\n")
	}
	return b.String()
}

// buildWideCSVRows builds a header row (h0..h(cols-1), which auto-header
// detection reliably recognizes as a header since it looks nothing like
// the "valR_C" data rows below it) followed by an n-row, cols-column CSV
// body, with needle planted only at data row needleRow, column
// needleCol. That forces a search/filter scan to walk every other
// row/column without matching before it reaches it — the worst case for
// a rare, late match, and the shape that makes per-field decode cost
// (not the match itself) dominate the scan.
func buildWideCSVRows(rows, cols, needleRow, needleCol int, needle string) string {
	var b strings.Builder
	for c := range cols {
		if c > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('h')
		b.WriteString(strconv.Itoa(c))
	}
	b.WriteByte('\n')
	for r := range rows {
		for c := range cols {
			if c > 0 {
				b.WriteByte(',')
			}
			if r == needleRow && c == needleCol {
				b.WriteString(needle)
			} else {
				b.WriteString("val")
				b.WriteString(strconv.Itoa(r))
				b.WriteByte('_')
				b.WriteString(strconv.Itoa(c))
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// BenchmarkFindMatch_CaseInsensitive_WideRows exercises findMatch's
// plain=false path (real shape of a case-insensitive "/" search, or any
// query with regex metacharacters): RawContains can't pre-filter at all,
// so every row up to the match gets a full decode-and-match. The needle
// sits in the last row's last column, forcing a full scan of every
// column of every preceding row.
func BenchmarkFindMatch_CaseInsensitive_WideRows(b *testing.B) {
	const rows, cols = 2000, 20
	content := buildWideCSVRows(rows, cols, rows-1, cols-1, "NEEDLE")
	m := benchModel(b, content, false)
	if m.headerRows != 1 {
		b.Fatalf("headerRows = %d, want 1 (auto-detection didn't recognize the header row)", m.headerRows)
	}
	re := regexp.MustCompile("(?i)needle")
	n := m.dataRowCount()
	b.ReportAllocs()
	for b.Loop() {
		row, _, _ := findMatch(nil, m.file, edits.New(), n, rowOrder{}, m.headerRows, re, "needle", false, true, 0, -1)
		if row != rows-1 {
			b.Fatalf("row = %d, want %d", row, rows-1)
		}
	}
}

// BenchmarkFilterRows_Extended_WideRows exercises filterRows's extended
// (regex) mode, which — like findMatch's plain=false path — always
// decodes every row in full before matching, in parallel across workers.
func BenchmarkFilterRows_Extended_WideRows(b *testing.B) {
	const rows, cols = 2000, 20
	content := buildWideCSVRows(rows, cols, rows-1, cols-1, "NEEDLE")
	m := benchModel(b, content, false)
	if m.headerRows != 1 {
		b.Fatalf("headerRows = %d, want 1 (auto-detection didn't recognize the header row)", m.headerRows)
	}
	re := regexp.MustCompile("(?i)needle")
	n := m.dataRowCount()
	b.ReportAllocs()
	for b.Loop() {
		got := filterRows(nil, m.file, edits.New(), cellNumbers{}, n, m.headerRows, "needle", true, re)
		if len(got) != 1 || got[0] != rows-1 {
			b.Fatalf("filterRows = %v, want [%d]", got, rows-1)
		}
	}
}

// RevisitHugeRow measures jumping back to one 500KB row after scrolling past
// the cache cap. LRU keeps it; the old map cache cleared everything at 20k.
func BenchmarkPreparedRow_RevisitHugeRow(b *testing.B) {
	const rows = maxRowCacheEntries + 500
	const hugeRow = rows / 2
	m := benchModel(b, buildHugeCSVRows(rows, 500000), false)

	b.ReportAllocs()
	for b.Loop() {
		benchFillRowCache(b, m, rows)
		if _, err := m.preparedFields(hugeRow); err != nil {
			b.Fatalf("preparedRow: %v", err)
		}
	}
}
