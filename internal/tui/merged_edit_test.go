package tui

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/xlsxindex"
)

// mergedModel opens a workbook of rows, from A1 on ("=..." a formula), with
// the ranges in merged ("A2:A3") merged, and a second sheet, "two".
func mergedModel(t *testing.T, noHeader bool, rows [][]string, merged ...string) *Model {
	t.Helper()
	xf := excelize.NewFile()
	for _, r := range merged {
		from, to, _ := strings.Cut(r, ":")
		if err := xf.MergeCell("Sheet1", from, to); err != nil {
			t.Fatal(err)
		}
	}
	for r, row := range rows {
		for c, v := range row {
			ref, err := excelize.CoordinatesToCellName(c+1, r+1)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case v == "":
			case v[0] == '=':
				err = xf.SetCellFormula("Sheet1", ref, v)
			default:
				err = xf.SetCellDefault("Sheet1", ref, v)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := xf.NewSheet("two"); err != nil {
		t.Fatal(err)
	}
	if err := xf.SetCellStr("two", "A1", "z"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "m.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	waitForSheets(t, wb)
	f, _, err := wb.Sheet(0)
	if err != nil {
		t.Fatal(err)
	}
	for !f.Indexed() {
		time.Sleep(time.Millisecond)
	}
	m := NewWorkbook(path, wb, 0, false, false, noHeader, false)
	t.Cleanup(m.closeForTest)
	m.width, m.height = 60, 12
	return m
}

// goTo moves the cursor from the top left to data row row, column col.
func goTo(m *Model, row, col int) {
	m.Update(key("0"))
	m.Update(key("g"))
	m.Update(key("g"))
	for range row {
		m.Update(key("j"))
	}
	for range col {
		m.Update(key("l"))
	}
}

// gridRows is the first n lines of the screen, their columns separated by
// one space.
func gridRows(m *Model, n int) string {
	lines := screenLines(m)[:n]
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.Join(lines, "\n")
}

// mergeShapes are a header row and merged ranges of the data rows below,
// and the cells, by data row and column, each shows its value in.
var mergeShapes = map[string]struct {
	rows   [][]string
	merged string
	cells  [][2]int
}{
	"across": {[][]string{{"h", "i", "j"}, {"old", "", "c"}, {"d", "e", "f"}}, "A2:B2", [][2]int{{0, 0}, {0, 1}}},
	"down":   {[][]string{{"h", "i", "j"}, {"old", "b", "c"}, {"", "e", "f"}}, "A2:A3", [][2]int{{0, 0}, {1, 0}}},
	"both":   {[][]string{{"h", "i", "j"}, {"a", "old", ""}, {"d", "", ""}}, "B2:C3", [][2]int{{0, 1}, {0, 2}, {1, 1}, {1, 2}}},
}

// TestMergedCells_TheLastEditIsKept: a merged range is one cell in the
// file. Edits through two of its cells were kept as two, and a save wrote
// the one further right or down last, whichever came last.
func TestMergedCells_TheLastEditIsKept(t *testing.T) {
	for name, tc := range mergeShapes {
		for _, first := range tc.cells {
			for _, last := range tc.cells {
				m := mergedModel(t, false, tc.rows, tc.merged)
				goTo(m, first[0], first[1])
				typeCell(t, m, "first")
				goTo(m, last[0], last[1])
				typeCell(t, m, "last")
				pressSave(t, m, "w")
				for _, c := range tc.cells {
					if got := savedCell(t, m.savePath, 0, c[0]+1, c[1]); got != "last" {
						t.Errorf("%s, edited at %v then %v: saved %q, want \"last\"", name, first, last, got)
						break
					}
				}
			}
		}
	}
}

// TestMergedCells_ShowTheEditInEveryCell: the grid shows a merged range's
// value in each of its cells, an edited one too, made through any of them.
func TestMergedCells_ShowTheEditInEveryCell(t *testing.T) {
	want := map[string]string{
		"across": "h i j\nnew new c\nd e f",
		"down":   "h i j\nnew b c\nnew e f",
		"both":   "h i j\na new new\nd new new",
	}
	for name, tc := range mergeShapes {
		for _, c := range tc.cells {
			m := mergedModel(t, false, tc.rows, tc.merged)
			goTo(m, c[0], c[1])
			gridRows(m, 3) // as drawn before the edit, and kept
			typeCell(t, m, "new")
			if got := gridRows(m, 3); got != want[name] {
				t.Errorf("%s, edited at %v:\n%s\nwant:\n%s", name, c, got, want[name])
			}
			if m.row != c[0] || m.col != c[1] {
				t.Errorf("%s: the cursor moved from %v to %d, %d", name, c, m.row, m.col)
			}
		}
	}
}

// TestMergedCells_ReadTheEditFromEveryCell: V and v start from the edit in
// whichever of the range's cells they are pressed, a formula's too.
func TestMergedCells_ReadTheEditFromEveryCell(t *testing.T) {
	for name, tc := range mergeShapes {
		for _, c := range tc.cells {
			for value, shows := range map[string]string{"new": "new", "=6*7": "42"} {
				m := mergedModel(t, false, tc.rows, tc.merged)
				goTo(m, tc.cells[0][0], tc.cells[0][1])
				typeCell(t, m, value)
				goTo(m, c[0], c[1])
				if got := editSeed(t, m, m.dataRow(m.row), m.col); got != value {
					t.Errorf("%s: v at %v starts from %q, want %q", name, c, got, value)
				}
				m.Update(key("V"))
				screen := strings.Join(screenLines(m), "\n")
				if !strings.Contains(screen, shows) || strings.Contains(screen, "old") {
					t.Errorf("%s: V at %v shows\n%s\nwant %q", name, c, screen, shows)
				}
				if banner := "formula: " + value; value[0] == '=' && !strings.Contains(screen, banner) {
					t.Errorf("%s: V at %v shows\n%s\nwant %q", name, c, screen, banner)
				}
			}
		}
	}
}

// TestMergedCells_UndoAndPasteInAnyCell: U takes the range's edit back in
// whichever of its cells it is pressed, and p edits it there.
func TestMergedCells_UndoAndPasteInAnyCell(t *testing.T) {
	old := clipboardRead
	clipboardRead = func(context.Context) (string, error) { return "pasted", nil }
	t.Cleanup(func() { clipboardRead = old })
	for name, tc := range mergeShapes {
		for _, c := range tc.cells {
			m := mergedModel(t, false, tc.rows, tc.merged)
			before := gridRows(m, 3)
			goTo(m, tc.cells[0][0], tc.cells[0][1])
			typeCell(t, m, "typed")
			goTo(m, c[0], c[1])
			m.Update(key("p"))
			settlePreview(t, m)
			if got := gridRows(m, 3); strings.Count(got, "pasted") != len(tc.cells) || strings.Contains(got, "typed") {
				t.Errorf("%s: after p at %v:\n%s", name, c, got)
			}
			if got := m.totalUnsavedEdits(); got != 1 {
				t.Errorf("%s: %d unsaved edits, want 1", name, got)
			}
			m.Update(key("U"))
			settlePreview(t, m)
			if got := gridRows(m, 3); got != before {
				t.Errorf("%s: after U at %v:\n%s\nwant:\n%s", name, c, got, before)
			}
			if m.anyDirty() {
				t.Errorf("%s: after U at %v something is still unsaved", name, c)
			}
		}
	}
}

// TestMergedCells_AreAllMarkedEdited: every cell that shows the edit is
// underlined as edited, the one under the cursor too, and no other.
func TestMergedCells_AreAllMarkedEdited(t *testing.T) {
	for name, tc := range mergeShapes {
		m := mergedModel(t, false, tc.rows, tc.merged)
		c := tc.cells[0]
		goTo(m, c[0], c[1])
		typeCell(t, m, "new")
		for _, cursor := range [][2]int{{0, 0}, {1, 2}} {
			goTo(m, cursor[0], cursor[1])
			var underlined strings.Builder
			for _, sgr := range regexp.MustCompile(`\x1b\[[0-9;]*m[^\x1b]*`).FindAllString(m.View().Content, -1) {
				codes, text, _ := strings.Cut(strings.TrimPrefix(sgr, "\x1b["), "m")
				if slices.Contains(strings.Split(codes, ";"), "4") {
					underlined.WriteString(strings.TrimSpace(text))
				}
			}
			if want := strings.Repeat("new", len(tc.cells)); underlined.String() != want {
				t.Errorf("%s, cursor at %v: underlined %q, want %q", name, cursor, underlined.String(), want)
			}
		}
	}
}

// TestMergedCells_ScansSeeTheEdit: a search, a filter, a sort and S read
// what the grid shows in each of the range's cells.
func TestMergedCells_ScansSeeTheEdit(t *testing.T) {
	rows := [][]string{{"h", "i"}, {"5", "a"}, {"", "b"}, {"3", "c"}, {"4", "d"}}
	open := func(value string) *Model {
		m := mergedModel(t, false, rows, "A2:A3")
		m.indexingDone = true
		typeCell(t, m, value)
		return m
	}
	run := func(m *Model, keys ...string) {
		var cmd tea.Cmd
		for _, k := range keys {
			_, cmd = m.Update(key(k))
		}
		if cmd == nil {
			t.Fatalf("%v ran nothing", keys)
		}
		m.Update(cmd())
	}
	for _, value := range []string{"1", "=3-2"} {
		m := open(value)
		run(m, "s")
		if got, want := gridRows(m, 5), "▲ i\n1 a\n1 b\n3 c\n4 d"; got != want {
			t.Errorf("%s, sorted:\n%s\nwant:\n%s", value, got, want)
		}
		m = open(value)
		run(m, "&", "1", "enter")
		if got, want := gridRows(m, 4), "h i\n1 a\n1 b\n"; got != want {
			t.Errorf("%s, filtered:\n%q\nwant:\n%q", value, got, want)
		}
		m = open(value)
		run(m, "/", "1", "enter")
		if m.row != 1 {
			t.Errorf("%s: the search from the first cell went to row %d, want 1", value, m.row)
		}
		m = open(value)
		run(m, "S")
		if got := strings.Join(screenLines(m), "\n"); !strings.Contains(got, "sum:9 ") {
			t.Errorf("%s: S shows\n%s\nwant a sum of 1+1+3+4", value, got)
		}
	}
}

// TestMergedCells_WithTheHeader: a range that starts in the header row is
// edited through its data cells, which show the edit, and a save writes it
// to the range.
func TestMergedCells_WithTheHeader(t *testing.T) {
	m := mergedModel(t, false, [][]string{{"h", "i"}, {"", "a"}, {"", "b"}, {"x", "c"}}, "A1:A3")
	goTo(m, 1, 0)
	typeCell(t, m, "first")
	goTo(m, 0, 0)
	typeCell(t, m, "last")
	if got, want := gridRows(m, 4), "h i\nlast a\nlast b\nx c"; got != want {
		t.Errorf("the grid shows\n%s\nwant:\n%s", got, want)
	}
	pressSave(t, m, "w")
	if got := savedCell(t, m.savePath, 0, 0, 0); got != "last" {
		t.Errorf("saved %q, want \"last\"", got)
	}
}

// TestMergedCells_NotFilled: a range too large to show its value in every
// cell (see xlsxindex's fillMerges) shows it in the first only, and an edit
// through another cell is that one's.
func TestMergedCells_NotFilled(t *testing.T) {
	rows := make([][]string, 600)
	rows[0], rows[599] = []string{strings.Repeat("x", 30000), "b"}, []string{"", "end"}
	m := mergedModel(t, true, rows, "A1:A600")
	goTo(m, 1, 0)
	if got := editSeed(t, m, 1, 0); got != "" {
		t.Fatalf("the range is filled: %.10q", got)
	}
	t.Setenv("EDITOR", "true") // never run
	m.Update(key("v"))
	seeded, err := os.ReadFile(m.editPath)
	if err != nil || len(seeded) != 30001 {
		t.Errorf("v below the first cell starts from %d bytes, %v; want the range's 30000 and a line break", len(seeded), err)
	}
	typeCell(t, m, "new")
	if got, want := gridRows(m, 3), "new b\n"; !strings.HasSuffix(got, want) {
		t.Errorf("the grid shows\n%q\nwant it to end with\n%q", got, want)
	}
	pressSave(t, m, "w")
	if got := savedCell(t, m.savePath, 0, 0, 0); got != "new" {
		t.Errorf("saved %.10q, want \"new\"", got)
	}
}

// TestMergedCells_FormulasFollow: formulas that read the range follow an
// edit through any of its cells.
func TestMergedCells_FormulasFollow(t *testing.T) {
	m := mergedModel(t, false, [][]string{{"h", "i", "j"}, {"1", "", "=A2*2"}}, "A2:B2")
	goTo(m, 0, 1)
	typeCell(t, m, "21")
	if got, want := gridRows(m, 2), "h i j\n21 21 42"; got != want {
		t.Errorf("the grid shows\n%s\nwant:\n%s", got, want)
	}
	typeCell(t, m, "=20+3")
	if got, want := gridRows(m, 2), "h i j\n23 23 46"; got != want {
		t.Errorf("the grid shows\n%s\nwant:\n%s", got, want)
	}
}

// TestMergedCells_EditedFromAnotherSheet: an edit that comes in once
// another sheet is on screen belongs to the range as well.
func TestMergedCells_EditedFromAnotherSheet(t *testing.T) {
	tc := mergeShapes["down"]
	m := mergedModel(t, false, tc.rows, tc.merged)
	typeCell(t, m, "first")
	m.switchSheet(1, 1)
	m.Update(editorFinishedMsg{sheet: 0, row: 1, col: 0, value: "last", original: "first"})
	if got := gridRows(m, 1); got != "z" {
		t.Errorf("sheet two shows %q", got)
	}
	m.switchSheet(-1, 1)
	settlePreview(t, m)
	if got, want := gridRows(m, 3), "h i j\nlast b c\nlast e f"; got != want {
		t.Errorf("the grid shows\n%s\nwant:\n%s", got, want)
	}
	if got := m.totalUnsavedEdits(); got != 1 {
		t.Errorf("%d unsaved edits, want 1", got)
	}
}
