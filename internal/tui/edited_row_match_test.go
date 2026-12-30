package tui

import (
	"math"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
	"github.com/oooooooo/csvless/internal/edits"
)

// matchDecoded is what editedRowMatchIn must find, from the whole row
// decoded as the grid shows it.
func matchDecoded(file *csvindex.File, edited *edits.Overlay, dr int, match func([]byte) bool, lo, hi int, forward bool) int {
	fields, err := file.Row(dr)
	if !shown(err) {
		return -1
	}
	found := -1
	for c, v := range edited.Apply(dr, fields) {
		if c >= lo && c <= hi && match([]byte(v)) {
			found = c
			if forward {
				break
			}
		}
	}
	return found
}

func TestEditedRowMatch_FindsWhatTheRowShows(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	pieces := []string{"a", "b", ",", ",", `"`, `""`, `"a,b"`, "\r", "\"\n\"", "é"}
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`a`), regexp.MustCompile(`^$`), regexp.MustCompile(`x*`),
		regexp.MustCompile(`E`), regexp.MustCompile(`"`), regexp.MustCompile(`\n|\r`),
	}
	rows, matched := 0, 0
	for range 400 {
		var b strings.Builder
		for range 20 {
			for range r.IntN(8) {
				b.WriteString(pieces[r.IntN(len(pieces))])
			}
			b.WriteString([]string{"\n", "\r\n"}[r.IntN(2)])
		}
		file := openTestFile(t, b.String())
		waitFileIndexed(t, file)
		for dr := range file.RowCount() {
			edited := edits.New()
			for range 1 + r.IntN(2) {
				edited.Set(dr, r.IntN(8), []string{"", "E", "a"}[r.IntN(3)])
			}
			lo, hi := r.IntN(6), math.MaxInt
			if r.IntN(2) == 0 {
				hi = r.IntN(8) - 1
			}
			for _, re := range patterns {
				for _, forward := range []bool{true, false} {
					got := editedRowMatchIn(file, edited, dr, 0, re.Match, lo, hi, forward)
					want := matchDecoded(file, edited, dr, re.Match, lo, hi, forward)
					if got != want {
						fields, err := file.Row(dr)
						t.Fatalf("%q (%v) edited to %q, /%s/ in [%d, %d], forward %v: column %d, want %d",
							fields, err, edited.Apply(dr, fields), re, lo, hi, forward, got, want)
					}
					rows++
					if got >= 0 {
						matched++
					}
				}
			}
		}
		_ = file.Close()
	}
	if matched == 0 || matched == rows {
		t.Errorf("%d of %d matched: the test tells nothing", matched, rows)
	}
}

// TestEditedRowMatch_LeavesAHugeCellWhereItIs: a row with one edit was
// decoded whole, a cell of hundreds of MB with it.
func TestEditedRowMatch_LeavesAHugeCellWhereItIs(t *testing.T) {
	const size = 16 << 20
	file := openTestFile(t, "a,b\n1,"+strings.Repeat("x", size)+"\n")
	waitFileIndexed(t, file)
	edited := edits.New()
	edited.Set(0, 0, "E")
	missing := regexp.MustCompile(`NOPE`)
	found := false
	perRun := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if editedRowMatch(file, edited, 0, 1, missing.Match) >= 0 {
				found = true // b.Fatal would only end the benchmark
				break
			}
		}
	}).AllocedBytesPerOp()
	if found {
		t.Error("found what is not there")
	}
	if perRun > size/16 {
		t.Errorf("a search of the row took %d bytes of memory", perRun)
	}
}

func waitFileIndexed(t *testing.T, f *csvindex.File) {
	t.Helper()
	m := &Model{file: f}
	waitIndexed(t, m)
}
