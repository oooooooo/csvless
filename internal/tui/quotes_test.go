package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// assertLine fails unless screen line i shows cells, in that order.
func assertLine(t *testing.T, view string, i int, cells ...string) {
	t.Helper()
	lines := strings.Split(view, "\n")
	if i >= len(lines) {
		t.Errorf("no line %d to show %q:\n%s", i, cells, view)
		return
	}
	line := lines[i]
	rest := line
	for _, cell := range cells {
		at := strings.Index(rest, cell)
		if at < 0 {
			t.Errorf("line %d %q doesn't show %q after the cells before it:\n%s", i, line, cell, view)
			return
		}
		rest = rest[at+len(cell):]
	}
}

// footerLine is the screen's last line.
func footerLine(view string) string {
	lines := strings.Split(view, "\n")
	return lines[len(lines)-1]
}

// openQuotes writes content to t.csv in a new working directory and
// opens it as `csvless t.csv` does with opts (-d, -encoding) and, if
// noHeader, -header=false.
func openQuotes(t *testing.T, content string, opts csvindex.Options, noHeader bool) *Model {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.WriteFile("t.csv", []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return openWithOptions(t, "t.csv", opts, noHeader)
}

// TestQuotes_RowsWithAQuoteInsideAFieldAreShown opens files with a quote
// where no field starts, as `csvless t.csv`. The row index opened a quoted
// section at any quote, so a row with one ran on over the lines after it,
// and the grid skipped every row encoding/csv refused. Now a quote opens
// a quoted section only where a field starts, every line is a row of its
// own, and a field that isn't valid CSV is shown as it is written.
func TestQuotes_RowsWithAQuoteInsideAFieldAreShown(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		opts          csvindex.Options
		noHeader      bool
		lines         [][]string // screen lines from the top, as cells
		place         string     // the footer's cursor place
	}{
		{"inches", "size,name\n5\" screen,tv\n7,phone\n9,tablet\n", csvindex.Options{}, false,
			[][]string{{"size", "name"}, {`5" screen`, "tv"}, {"7", "phone"}, {"9", "tablet"}}, "1/3:1 A2"},
		{"quotes inside a field after others", "id\nok\nx,y,needle,bad\"quote\"field\n", csvindex.Options{}, false,
			[][]string{{"id", "col 2", "col 3", "col 4"}, {"ok"}, {"x", "y", "needle", `bad"quote"field`}}, "1/2:1 A2"},
		{"text after a closing quote", "a,b\n\"x\"y,1\n2,3\n", csvindex.Options{}, false,
			[][]string{{"a", "b"}, {`"x"y`, "1"}, {"2", "3"}}, "1/2:1 A2"},
		{"a line that ends in a quote", "good,1\nold,bad\"q\nhidden\"\nend,5\n", csvindex.Options{}, true,
			[][]string{{"col 1", "col 2"}, {"good", "1"}, {"old", `bad"q`}, {`hidden"`}, {"end", "5"}}, "1/4:1 A1"},
		{"tab", "a\tb\n1\"x\t2\n3\t\"q\nr\"\n", csvindex.Options{Delimiter: '\t'}, false,
			[][]string{{"a", "b"}, {`1"x`, "2"}, {"3", "q"}}, "1/2:1 A2"},
		{"two-byte delimiter", "a、b\n1\"x、2\n3、\"q\nr\"\n", csvindex.Options{Delimiter: '、'}, false,
			[][]string{{"a", "b"}, {`1"x`, "2"}, {"3", "q"}}, "1/2:1 A2"},
		{"Shift_JIS", "good,1\nold,bad\"q\n\x82\xa0\"\nend,5\n", csvindex.Options{Encoding: csvindex.EncodingShiftJIS}, true,
			[][]string{{"col 1", "col 2"}, {"good", "1"}, {"old", `bad"q`}, {`あ"`}, {"end", "5"}}, "1/4:1 A1"},
		{"Shift_JIS \"|\" as the second byte of ポ", "h|x\n\x83\x7c\"q|z\n7|ok\n",
			csvindex.Options{Encoding: csvindex.EncodingShiftJIS, Delimiter: '|'}, false,
			[][]string{{"h", "x"}, {`ポ"q`, "z"}, {"7", "ok"}}, "1/2:1 A2"},
		{"valid quotes", "a,b\n\"3\",\"4,5\"\n", csvindex.Options{}, false,
			[][]string{{"a", "b"}, {"3", "4,5"}}, "1/1:1 A2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := openQuotes(t, tc.content, tc.opts, tc.noHeader)
			view := viewText(t, m)
			for i, cells := range tc.lines {
				assertLine(t, view, i, cells...)
			}
			assertFooter(t, view, tc.place)
			// A quoted line break after the delimiter is one cell.
			if strings.Contains(tc.content, "\"q\nr\"") {
				if got, _ := m.cellValue(1, 1); got != "q\nr" {
					t.Errorf("B3 = %q, want \"q\\nr\"", got)
				}
			}
		})
	}
}

// TestQuotes_QuoteAsDelimiterIsStillRefused is a quote as csvindex's
// delimiter, which -d itself refuses (parseOptions): encoding/csv
// can't split on a quote, and the screen says so as before, rather than
// taking every row for one with quotes out of place.
func TestQuotes_QuoteAsDelimiterIsStillRefused(t *testing.T) {
	m := openQuotes(t, "a\"b\n1\"2\n", csvindex.Options{Delimiter: '"'}, false)
	if view := viewText(t, m); !strings.Contains(view, "error reading header: csv: invalid field or comment delimiter") {
		t.Errorf("view:\n%s", view)
	}
}

// TestQuotes_AQuoteNeverClosedHoldsTheRestOfTheFile opens a file whose
// quote at the start of a field is never closed: as in Python's csv and
// Rust's csv-core, the field runs to the end of the file. The row is
// shown, the field with its quote and line breaks, and the rows before
// it are as they were.
func TestQuotes_AQuoteNeverClosedHoldsTheRestOfTheFile(t *testing.T) {
	m := openQuotes(t, "good,1\n\"open,2\nnext,3\n", csvindex.Options{}, true)
	view := viewText(t, m)
	assertLine(t, view, 1, "good", "1")
	assertFooter(t, view, "1/2:1 A1")
	if got, ok := m.cellValue(1, 0); !ok || got != "\"open,2\nnext,3\n" {
		t.Errorf("A2 = %q, %v, want the rest of the file from its quote", got, ok)
	}
	// V shows the cell's lines, which the grid joins on one line.
	m.row = 1
	m.handleKey(key("V"))
	if m.mode != modeExpandedCell {
		t.Fatalf("mode = %v after V", m.mode)
	}
	lines := strings.Split(viewText(t, m), "\n")
	if len(lines) < 2 || strings.TrimSpace(lines[0]) != `"open,2` || strings.TrimSpace(lines[1]) != "next,3" {
		t.Errorf("V shows:\n%s", strings.Join(lines, "\n"))
	}
}

// TestQuotes_FooterNamesTheRowsShownAsWritten is the footer of a file
// with rows that aren't valid CSV. It said "parse error: N rows skipped
// on screen" and the rows were left out. They are shown now, and the
// footer says how many rows on screen have a quote out of place, in the
// error color, with the delimiter beside it: a wrong delimiter is what
// puts quotes out of place most often. A header that isn't valid CSV
// stopped the whole screen with "error reading header"; it is shown and
// counted too.
func TestQuotes_FooterNamesTheRowsShownAsWritten(t *testing.T) {
	for _, tc := range []struct {
		name, content, notice string
		opts                  csvindex.Options
		header                []string
	}{
		{"one row", "a,b\n1,x\"y\"z\n3,4\n", "misplaced quotes: 1 rows on screen", csvindex.Options{}, []string{"a", "b"}},
		{"the header too", "\"name\";\"note\"\n\"x\";\"a, b\"\n\"y\";\"c, d\"\n", "misplaced quotes: 3 rows on screen",
			csvindex.Options{Delimiter: ','}, []string{`"name";"note"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := openQuotes(t, tc.content, tc.opts, false)
			m.width = 80
			view := m.View().Content
			text := stripANSI(view)
			assertLine(t, text, 0, tc.header...)
			if tc.name == "one row" {
				assertLine(t, text, 1, "1", `x"y"z`)
			}
			footer := footerLine(text)
			if !strings.Contains(footer, tc.notice) || !strings.Contains(footer, "d:,") {
				t.Errorf("footer %q, want %q and the delimiter", footer, tc.notice)
			}
			if !strings.Contains(view, footerErrorStyle.Render(tc.notice)) {
				t.Errorf("the notice isn't in the error color: %q", view)
			}
		})
	}
	m := openQuotes(t, "a,b\n\"3\",\"4\"\n", csvindex.Options{}, false)
	if footer := footerLine(viewText(t, m)); strings.Contains(footer, "quotes") || strings.Contains(footer, "error") {
		t.Errorf("footer %q of a valid file has a notice", footer)
	}
}

// TestQuotes_FooterAfterAnEditAndItsSave edits a row that isn't valid
// CSV and lets the edit save: the footer stops counting the row once the
// edit replaced every malformed cell, since the row on disk is valid CSV
// then, and keeps counting it when the edit left one. A quoted cell next
// to a malformed one reads as it reads once the row is valid.
func TestQuotes_FooterAfterAnEditAndItsSave(t *testing.T) {
	notice := "misplaced quotes: 1 rows on screen"
	for _, tc := range []struct {
		name, content   string
		col             int
		original, value string
		counted         bool
	}{
		{"the malformed cell", "a,b\nx\"y,1\n", 0, `x"y`, "ok", false},
		{"another cell", "a,b\nx\"y,1\n", 1, "1", "2", true},
		{"one of two malformed cells", "a,b\nx\"y,z\"w\n", 0, `x"y`, "ok", true},
		{"a new column", "a,b,c\nx\"y,1\n", 2, "", "Z", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := openQuotes(t, tc.content, csvindex.Options{}, false)
			m.width = 80
			editAndAutosave(t, m, 0, tc.col, tc.original, tc.value)
			if m.dirty {
				t.Fatalf("the edit wasn't saved: %q", m.statusMsg)
			}
			footer := footerLine(stripANSI(m.View().Content))
			if strings.Contains(footer, notice) != tc.counted {
				t.Errorf("footer %q, want the notice %v", footer, tc.counted)
			}
		})
	}

	m := openQuotes(t, "a,b\nx\"y,\"p\r\nq\"\n", csvindex.Options{}, false)
	if got, _ := m.cellValue(0, 1); got != "p\nq" {
		t.Errorf("B2 beside a malformed cell = %q, want \"p\\nq\"", got)
	}
	editAndAutosave(t, m, 0, 0, `x"y`, "ok")
	m = openWithOptions(t, "t.csv", csvindex.Options{}, false)
	if got, _ := m.cellValue(0, 1); got != "p\nq" {
		t.Errorf("B2 once the row is valid = %q, want \"p\\nq\"", got)
	}
}

// TestQuotes_SearchAndSortSeeALineBreakAsShown searches and sorts on a
// quoted cell whose line break is CRLF in the file, which the grid shows
// as LF, as encoding/csv decodes it: in a valid row, and in one that
// isn't valid CSV. Search matches the LF, and the cell sorts as "p\nq",
// before "p\x0bz"; as "p\r\nq" it would come after.
func TestQuotes_SearchAndSortSeeALineBreakAsShown(t *testing.T) {
	for _, tc := range []struct{ name, row string }{
		{"a valid row", "\"p\r\nq\",1\n"},
		{"a row that isn't valid CSV", "\"p\r\nq\",x\"y\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := openQuotes(t, "a,b\nother,2\n"+tc.row, csvindex.Options{}, false)
			if got, _ := m.cellValue(1, 0); got != "p\nq" {
				t.Fatalf("A3 = %q, want \"p\\nq\"", got)
			}
			searchFor(t, m, `^p\nq$`)
			assertFooter(t, viewText(t, m), "2/2:1 A3")

			m = openQuotes(t, "a,b\n\"p\x0bz\",0\n"+tc.row, csvindex.Options{}, false)
			_, cmd := m.handleKey(key("s"))
			runCmd(t, m, cmd)
			assertLine(t, viewText(t, m), 2, "p␋z", "0")
		})
	}
}

// TestQuotes_FooterCountsOnlyTheRowsOnScreen draws a file whose row with
// quotes out of place is near the top, twice (the second time from the
// rows already read), then after G, when the row is off screen; and a
// file read with -header=false whose first row has them, counted once.
func TestQuotes_FooterCountsOnlyTheRowsOnScreen(t *testing.T) {
	notice := "misplaced quotes: 1 rows on screen"
	m := openQuotes(t, "a,b\n1,x\"y\n"+strings.Repeat("n,m\n", 20), csvindex.Options{}, false)
	for range 2 {
		if footer := footerLine(viewText(t, m)); !strings.Contains(footer, notice) {
			t.Errorf("footer %q, want %q", footer, notice)
		}
	}
	m.handleKey(key("G"))
	if footer := footerLine(viewText(t, m)); strings.Contains(footer, "quotes") {
		t.Errorf("after G the footer is %q, with the row off screen", footer)
	}

	m = openQuotes(t, "\"x\"y,b\n1,2\n", csvindex.Options{}, true)
	view := viewText(t, m)
	assertLine(t, view, 0, "col 1", "col 2")
	assertLine(t, view, 1, `"x"y`, "b")
	if footer := footerLine(view); !strings.Contains(footer, notice) {
		t.Errorf("footer %q, want %q", footer, notice)
	}
}

// TestQuotes_SearchFilterSortAndCopySeeTheCellAsShown is "/", "&", "s",
// "V" and "y" on a cell that isn't valid CSV: each takes the cell as the
// grid shows it, quotes and all. "/needle" landed on a row the grid had
// skipped; search and sort took `"x"y` as x"y.
func TestQuotes_SearchFilterSortAndCopySeeTheCellAsShown(t *testing.T) {
	t.Run("search", func(t *testing.T) {
		m := openQuotes(t, "id\nok\nx,y,needle,bad\"quote\"field\n", csvindex.Options{}, false)
		searchFor(t, m, "needle")
		assertFooter(t, viewText(t, m), "2/2:3 C3")
		m = openQuotes(t, "a,b\n2,3\n\"x\"y,1\n\"x\"tail\",1\n", csvindex.Options{}, false)
		searchFor(t, m, `^"x"y$`)
		assertFooter(t, viewText(t, m), "2/3:1 A3")
		searchFor(t, m, `^"x"tail"$`)
		assertFooter(t, viewText(t, m), "3/3:1 A4")
	})
	t.Run("filter", func(t *testing.T) {
		m := openQuotes(t, "a,b\n\"x\"y,1\n2,3\n", csvindex.Options{}, false)
		filterFor(t, m, `"x"y`)
		view := viewText(t, m)
		assertLine(t, view, 1, `"x"y`, "1")
		assertFooter(t, view, "1/1:1 A2")
	})
	t.Run("filter over an unsaved edit", func(t *testing.T) {
		m := openQuotes(t, "a,b\n\"x\"y,1\n\"x\"y,2\nother,3\n", csvindex.Options{}, false)
		// The edit as it stands when its autosave hasn't run.
		m.overlay.Set(0, 1, "EDIT")
		m.dirty = true
		filterFor(t, m, "EDIT")
		assertFooter(t, viewText(t, m), "1/1:1 A2")
		filterFor(t, m, `"x"y`)
		view := viewText(t, m)
		assertLine(t, view, 1, `"x"y`, "EDIT")
		assertLine(t, view, 2, `"x"y`, "2")
		assertFooter(t, view, "1/2:1 A2")
	})
	t.Run("profile", func(t *testing.T) {
		m := openQuotes(t, "a,b\n\"x\"y,1\n\"x\"y,2\nother,3\n", csvindex.Options{}, false)
		_, cmd := m.handleKey(key("S"))
		if cmd != nil {
			runCmd(t, m, cmd)
		}
		if footer := footerLine(viewText(t, m)); !strings.Contains(footer, `top:"x"y ×2`) {
			t.Errorf("footer %q, want the top value as written", footer)
		}
	})
	t.Run("sort", func(t *testing.T) {
		// `"x"y` sorts by its quote (22): after "!" (21), before "#"
		// (23) and "w". Taken as empty, it would come before "!".
		m := openQuotes(t, "a,b\nw,1\n\"x\"y,2\n#,3\n!,4\n", csvindex.Options{}, false)
		_, cmd := m.handleKey(key("s"))
		runCmd(t, m, cmd)
		view := viewText(t, m)
		assertLine(t, view, 1, "!", "4")
		assertLine(t, view, 2, `"x"y`, "2")
		assertLine(t, view, 3, "#", "3")
		assertLine(t, view, 4, "w", "1")
	})
	t.Run("V and y", func(t *testing.T) {
		var copied []string
		old := clipboardWrite
		clipboardWrite = func(_ context.Context, text string) error {
			copied = append(copied, text)
			return nil
		}
		t.Cleanup(func() { clipboardWrite = old })
		m := openQuotes(t, "a,b\n\"x\"y,1\n", csvindex.Options{}, false)
		m.handleKey(key("V"))
		if view := viewText(t, m); !strings.Contains(view, `"x"y`) {
			t.Errorf("V doesn't show the cell as written:\n%s", view)
		}
		m.handleKey(key("x"))
		_, cmd := m.handleKey(key("y"))
		if cmd != nil {
			runCmd(t, m, cmd)
		}
		if len(copied) != 1 || copied[0] != `"x"y` {
			t.Errorf("y copied %q, want the cell as written", copied)
		}
		// v gives the editor the cell as written.
		if got, _ := m.editSeedValue(0, 0); got != `"x"y` {
			t.Errorf("v opens the editor on %q", got)
		}
	})
}

// TestQuotes_SearchFindsAnUnsavedEditInARowShownAsWritten is "/" over a
// row that isn't valid CSV, with an edit to it not saved yet: the search
// looks at the edit and at the row's other cells, as written.
func TestQuotes_SearchFindsAnUnsavedEditInARowShownAsWritten(t *testing.T) {
	m := openQuotes(t, "id\nok\nx,y,needle,bad\"quote\"field\n", csvindex.Options{}, false)
	// The edit as it stands when its autosave hasn't run.
	m.overlay.Set(1, 0, "EDIT")
	m.dirty = true
	searchFor(t, m, `bad"quote`)
	assertFooter(t, viewText(t, m), "2/2:4 D3")
	searchFor(t, m, "EDIT")
	assertFooter(t, viewText(t, m), "2/2:1 A3")
}

// TestQuotes_AnEditSavesOnlyTheEditedCell edits a cell of a row that
// isn't valid CSV, or of a row next to one, as `v` and the editor do,
// and lets it save itself: every other byte of the file stays as it was.
// The save was refused, or with LazyQuotes would have deleted lines the
// grid never showed. Opened again, the file shows the edit.
func TestQuotes_AnEditSavesOnlyTheEditedCell(t *testing.T) {
	for _, tc := range []struct {
		name, content   string
		opts            csvindex.Options
		noHeader        bool
		row, col        int
		original, value string
		want            string
	}{
		{"a cell beside a quote inside a field", "size,name\n5\" screen,tv\n7,phone\n9,tablet\n", csvindex.Options{}, false,
			0, 1, "tv", "X", "size,name\n5\" screen,X\n7,phone\n9,tablet\n"},
		{"a cell before quotes inside a field", "id\nok\nx,y,needle,bad\"quote\"field\n", csvindex.Options{}, false,
			1, 0, "x", "X", "id\nok\nX,y,needle,bad\"quote\"field\n"},
		{"the cell with the quotes", "id\nok\nx,y,needle,bad\"quote\"field\n", csvindex.Options{}, false,
			1, 3, `bad"quote"field`, "ok", "id\nok\nx,y,needle,ok\n"},
		{"to a value that needs quotes", "id\nok\nx,y,needle,bad\"quote\"field\n", csvindex.Options{}, false,
			1, 3, `bad"quote"field`, "a,\"b\"\nc", "id\nok\nx,y,needle,\"a,\"\"b\"\"\nc\"\n"},
		{"text after a closing quote", "a,b\n\"x\"y,1\n2,3\n", csvindex.Options{}, false,
			0, 0, `"x"y`, "X", "a,b\nX,1\n2,3\n"},
		{"a row before a line that ends in a quote", "good,1\nold,bad\"q\nhidden\"\nend,5\n", csvindex.Options{}, true,
			1, 0, "old", "X", "good,1\nX,bad\"q\nhidden\"\nend,5\n"},
		{"CRLF", "a,b\r\n1,x\"y\"z\r\n3,4\r\n", csvindex.Options{}, false,
			0, 0, "1", "9", "a,b\r\n9,x\"y\"z\r\n3,4\r\n"},
		{"a row before a quote never closed", "good,1\n\"open,2\nnext,3\n", csvindex.Options{}, true,
			0, 1, "1", "9", "good,9\n\"open,2\nnext,3\n"},
		{"a new column", "a,b,c\nx\"y,1\n", csvindex.Options{}, false,
			0, 2, "", "Z", "a,b,c\nx\"y,1,Z\n"},
		{"two-byte delimiter", "a、b\n1\"x、2\n3、4\n", csvindex.Options{Delimiter: '、'}, false,
			0, 1, "2", "Z", "a、b\n1\"x、Z\n3、4\n"},
		{"Shift_JIS", "good,1\nold,bad\"q\n\x82\xa0\"\nend,5\n", csvindex.Options{Encoding: csvindex.EncodingShiftJIS}, true,
			1, 1, `bad"q`, "X", "good,1\nold,X\n\x82\xa0\"\nend,5\n"},
		{"Shift_JIS \"|\" as the second byte of ポ", "h|x\n\x83\x7c\"q|z\n7|ok\n",
			csvindex.Options{Encoding: csvindex.EncodingShiftJIS, Delimiter: '|'}, false,
			0, 1, "z", "Z", "h|x\n\x83\x7c\"q|Z\n7|ok\n"},
		{"a valid row next to one", "a,b\nx\"y,1\n\"7\",\"phone\"\n", csvindex.Options{}, false,
			1, 1, "phone", "X", "a,b\nx\"y,1\n7,X\n"},
		{"the only cell, emptied, at the end of the file", "a,b,c\nx\"y", csvindex.Options{}, false,
			0, 0, `x"y`, "", "a,b,c\n\"\""},
		{"a new column after an empty one, at the end of the file", "a,b,c\nx\"y", csvindex.Options{}, false,
			0, 2, "", "Z", "a,b,c\nx\"y,,Z"},
		{"a quote never closed, edited", "a,b,c\n1,\"open\nnext,3\n", csvindex.Options{}, false,
			0, 1, "\"open\nnext,3\n", "X", "a,b,c\n1,X"},
		{"two-byte delimiter, bytes that aren't UTF-8 past 64 KiB", "a、b\nx\"y、1\n" + strings.Repeat("p、q\n", 20000) + "\xff、2\n",
			csvindex.Options{Delimiter: '、'}, false,
			0, 1, "1", "Z", "a、b\nx\"y、Z\n" + strings.Repeat("p、q\n", 20000) + "\xff、2\n"},
		{"two-byte delimiter, bytes that aren't UTF-8 past 64 KiB, a new column", "a、b、c\nx\"y、1\n" + strings.Repeat("p、q\n", 20000) + "\xff、2\n",
			csvindex.Options{Delimiter: '、'}, false,
			0, 2, "", "Z", "a、b、c\nx\"y、1、Z\n" + strings.Repeat("p、q\n", 20000) + "\xff、2\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := openQuotes(t, tc.content, tc.opts, tc.noHeader)
			editAndAutosave(t, m, tc.row, tc.col, tc.original, tc.value)
			if got := readFile(t, "t.csv"); got != tc.want || m.dirty {
				t.Fatalf("status %q, dirty %v\n got %q\nwant %q", m.statusMsg, m.dirty, got, tc.want)
			}
			m = openWithOptions(t, "t.csv", tc.opts, tc.noHeader)
			if got, ok := m.cellValue(tc.row, tc.col); !ok || got != tc.value {
				t.Errorf("opened again, the cell is %q, %v, want %q", got, ok, tc.value)
			}
		})
	}
}

// TestQuotes_EditsThatCantKeepTheOtherBytes are edits to a row that
// isn't valid CSV which would change bytes the user didn't edit: a cell
// after a quote that is never closed would be read as part of that
// cell, and a value that isn't UTF-8 can't be written next to bytes
// that aren't. The save is refused naming the cell, the file stays as it
// was, and the edit stays unsaved.
func TestQuotes_EditsThatCantKeepTheOtherBytes(t *testing.T) {
	for _, tc := range []struct {
		name, content, value, reason string
		opts                         csvindex.Options
		col                          int
	}{
		{"a cell after a quote never closed", "a,b,c\n1,\"open\nnext,3\n", "Z", "cell B2: its quote is never closed",
			csvindex.Options{}, 2},
		{"a value that isn't ASCII, bytes that aren't UTF-8 past 64 KiB",
			"a,b\nx\"y,1\n" + strings.Repeat("p,q\n", 20000) + "\xff,2\n", "é", "needs -encoding", csvindex.Options{}, 1},
		{"a new separator, bytes that aren't UTF-8 past 64 KiB",
			"a、b\nx\"y\n" + strings.Repeat("p、q\n", 20000) + "\xff、2\n", "Z", "needs -encoding", csvindex.Options{Delimiter: '、'}, 1},
		{"Shift_JIS, a new separator after a lead byte", "h|x|y\nbad\"q|\x83\n", "Z",
			`cell B2: its last byte reads as one character with the new "|" after it`,
			csvindex.Options{Encoding: csvindex.EncodingShiftJIS, Delimiter: '|'}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := openQuotes(t, tc.content, tc.opts, false)
			original, _ := m.cellValue(0, tc.col)
			editAndAutosave(t, m, 0, tc.col, original, tc.value)
			if got := readFile(t, "t.csv"); got != tc.content {
				t.Errorf("the file changed to %q", got)
			}
			if v, ok := m.overlay.Get(0, tc.col); !ok || v != tc.value || !m.dirty {
				t.Errorf("the edit = %q, %v, dirty %v; want it kept unsaved", v, ok, m.dirty)
			}
			if !strings.Contains(m.statusMsg, tc.reason) {
				t.Errorf("status %q, want %q", m.statusMsg, tc.reason)
			}
		})
	}
}

// TestQuotes_ClosingTheEditorUnchangedKeepsTheCell is $EDITOR closed
// without a change on a cell that isn't valid CSV: nothing is edited, and
// the file stays as it was.
func TestQuotes_ClosingTheEditorUnchangedKeepsTheCell(t *testing.T) {
	orig := "a,b\n\"x\"y,1\n"
	m := openQuotes(t, orig, csvindex.Options{}, false)
	seed, _ := m.editSeedValue(0, 0)
	if cmd := edit(m, 0, 0, seed, seed); cmd != nil {
		runCmd(t, m, cmd)
	}
	if got := readFile(t, "t.csv"); got != orig || m.dirty {
		t.Errorf("dirty %v, file %q", m.dirty, got)
	}
}

// TestQuotes_PasteSavesOnlyThePastedCell is "p" on a cell of a row that
// isn't valid CSV: the paste saves itself, with the rest of the row as
// it was written.
func TestQuotes_PasteSavesOnlyThePastedCell(t *testing.T) {
	m := openQuotes(t, "a,b\n\"x\"y,1\n", csvindex.Options{}, false)
	old := clipboardRead
	clipboardRead = func(context.Context) (string, error) { return "Z", nil }
	t.Cleanup(func() { clipboardRead = old })
	m.row, m.col = 0, 1
	cmd := pressClipboardKey(t, m, "p")
	if cmd == nil {
		t.Fatalf("the paste started no autosave: %s", m.statusMsg)
	}
	runCmd(t, m, cmd)
	if got, want := readFile(t, "t.csv"), "a,b\n\"x\"y,Z\n"; got != want || m.dirty {
		t.Errorf("status %q, dirty %v\n got %q\nwant %q", m.statusMsg, m.dirty, got, want)
	}
}

// TestQuotes_UndoingAnEditPutsTheRowBack is "U" on the edit of a row that
// isn't valid CSV, after the edit was saved: the file is as it was.
func TestQuotes_UndoingAnEditPutsTheRowBack(t *testing.T) {
	orig := "id\nok\nx,y,needle,bad\"quote\"field\n"
	m := openQuotes(t, orig, csvindex.Options{}, false)
	editAndAutosave(t, m, 1, 3, `bad"quote"field`, "ok")
	if got, want := readFile(t, "t.csv"), "id\nok\nx,y,needle,ok\n"; got != want {
		t.Fatalf("before U\n got %q\nwant %q", got, want)
	}
	m.row, m.col = 1, 3
	_, cmd := m.handleKey(key("U"))
	runCmd(t, m, cmd)
	if got := readFile(t, "t.csv"); got != orig || m.dirty {
		t.Errorf("status %q, dirty %v\n got %q\nwant %q", m.statusMsg, m.dirty, got, orig)
	}
}

// TestQuotes_PipedInputReadsAQuoteInsideAField is piped input, read while
// it grows, with a quote inside a field, and with ";" detected as the
// delimiter, so that only a quote after ";" starts a quoted section.
func TestQuotes_PipedInputReadsAQuoteInsideAField(t *testing.T) {
	m, finish := newGrowingTestModel(t, "a;b\n5\" x;tv\n7;\"q\nr\"\n9;z\n")
	finish()
	view := viewText(t, m)
	assertLine(t, view, 1, `5" x`, "tv")
	assertLine(t, view, 2, "7", "q")
	assertLine(t, view, 3, "9", "z")
	assertFooter(t, view, "1/3:1 A2")
	if got, _ := m.cellValue(1, 1); got != "q\nr" {
		t.Errorf("B3 = %q, want \"q\\nr\"", got)
	}

	// Piped input saves only on "w", to a path the user types.
	m.savePath = ""
	if cmd := edit(m, 0, 1, "tv", "TV"); cmd != nil {
		t.Fatalf("an edit to piped input started a save: %s", m.statusMsg)
	}
	out := t.TempDir() + "/out.csv"
	runCmd(t, m, saveVia(m, out))
	if got, want := readFile(t, out), "a;b\n5\" x;TV\n7;\"q\nr\"\n9;z\n"; got != want {
		t.Errorf("status %q\n got %q\nwant %q", m.statusMsg, got, want)
	}
}

// TestQuotes_SwitchingToAnotherFileReadsItsQuotes opens two CSV files and
// switches to the second, read on the switch with ";" detected as its
// delimiter: a quote inside a field stays in the field, and a quote after
// ";" opens a quoted section across a line break.
func TestQuotes_SwitchingToAnotherFileReadsItsQuotes(t *testing.T) {
	_, m := newTestFilesModel(t, "a,b\n1,2\n", "a;b\n5\" x;tv\n7;\"q\nr\"\n")
	m.switchSheet(1)
	view := viewText(t, m)
	assertLine(t, view, 1, `5" x`, "tv")
	assertLine(t, view, 2, "7", "q")
	if got, _ := m.cellValue(1, 1); got != "q\nr" {
		t.Errorf("B3 = %q, want \"q\\nr\"", got)
	}
}

// preparedFields is the fields of preparedRow's row.
func (m *Model) preparedFields(dr int) ([]string, error) {
	row, err := m.preparedRow(dr)
	return row.fields, err
}

// TestQuotes_PipedInputCutBetweenTwoQuotes is piped input whose first
// piece ends between the two quotes of an escaped quote, "" inside a
// quoted field across a line break: the index reads the piece before
// the rest comes, and the quote at its end must not close the field.
// The grid then shows the field whole, and the row after it.
func TestQuotes_PipedInputCutBetweenTwoQuotes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "piped.csv")
	if err := os.WriteFile(path, []byte("a;b\n7;\"q\""), 0o644); err != nil {
		t.Fatal(err)
	}
	writerDone := make(chan struct{})
	f, err := csvindex.OpenGrowing(path, writerDone, csvindex.Options{Delimiter: ';'})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	m := New(path, "", f, true, false, false, false)
	m.width, m.height = 80, 10
	// The header row is read with the first piece: the piece was read.
	for deadline := time.Now().Add(5 * time.Second); f.RowCount() < 1; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the first piece was never read")
		}
	}
	w, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString("\"r\ns\"\n5\" x;tv\n"); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	close(writerDone)
	for deadline := time.Now().Add(5 * time.Second); !f.Indexed(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the pipe's end")
		}
	}
	view := viewText(t, m)
	assertLine(t, view, 1, "7", `q"r`)
	assertLine(t, view, 2, `5" x`, "tv")
	assertFooter(t, view, "1/2:1 A2")
	if got, _ := m.cellValue(0, 1); got != "q\"r\ns" {
		t.Errorf("B2 = %q, want \"q\\\"r\\ns\"", got)
	}
}
