package tui

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/xuri/excelize/v2"
)

// shownColumn is what the grid's rows show in column col, top to bottom.
func shownColumn(m *Model, col int) string {
	var got []string
	for row := range m.dataRowCount() {
		v, _ := m.cellValue(m.dataRow(row), col)
		got = append(got, v)
	}
	return strings.Join(got, " ")
}

func press(t *testing.T, m *Model, keys ...string) {
	t.Helper()
	for _, k := range keys {
		if _, cmd := m.Update(key(k)); cmd != nil && !m.promptOpen() { // not the prompt's cursor blinking
			runCmd(t, m, cmd)
		}
	}
}

// formattedModel is a workbook of one sheet: column A $ amounts shown
// rounded, B percentages, C days shown with the month first, D texts.
func formattedModel(t *testing.T) *Model {
	t.Helper()
	xf := excelize.NewFile()
	defer func() { _ = xf.Close() }()
	for col, format := range []string{`"$"#,##0`, `0%`, `mm/dd/yyyy`} {
		style, err := xf.NewStyle(&excelize.Style{CustomNumFmt: &format})
		if err != nil {
			t.Fatal(err)
		}
		name := string(rune('A' + col))
		if err := xf.SetCellStyle("Sheet1", name+"2", name+"4", style); err != nil {
			t.Fatal(err)
		}
	}
	for i, row := range [][]any{{"amount", "rate", "day", "note"}, {1000.4, 0.6, 45300, "b"}, {20, 0.07, 44900, "a"}, {1000.2, 1, 45100, "NaN"}} {
		at, _ := excelize.CoordinatesToCellName(1, i+1)
		if err := xf.SetSheetRow("Sheet1", at, &row); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "f.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	m := newTestWorkbookModelOpening(t, path)
	resize(m, 100, 12)
	return m
}

// TestSort_ByTheNumberACellHolds covers cells that show their number in a
// format: they were sorted as the texts they show.
func TestSort_ByTheNumberACellHolds(t *testing.T) {
	m := formattedModel(t)
	for col, want := range []string{"$20 $1,000 $1,000", "7% 60% 100%", "12/05/2022 06/23/2023 01/09/2024", "NaN a b"} {
		m.col = col
		press(t, m, "s")
		if got := shownColumn(m, col); got != want {
			t.Errorf("column %d sorted: %s, want %s", col, got, want)
		}
	}
	m.col = 0
	press(t, m, "s") // 1000.2 and 1000.4 both show $1,000
	if got := shownColumn(m, 1); got != "7% 100% 60%" {
		t.Errorf("sorted by the rounded number: %s", got)
	}
	// An edit counts as the number it is saved as.
	m.row = 0
	typeCell(t, m, "$3,000")
	settlePreview(t, m)
	m.sortCol = -1
	press(t, m, "s")
	if got := shownColumn(m, 0); got != "$1,000 $1,000 $3,000" {
		t.Errorf("with an edit: %s", got)
	}
}

func TestProfileAndFilter_ByTheNumberACellHolds(t *testing.T) {
	m := formattedModel(t)
	for col, want := range []string{"sum:2020.6", "min:0.07  max:1", "unique:3/3", "unique:3/3"} {
		m.col = col
		press(t, m, "S")
		if got := ansi.Strip(m.renderFooter(100)); !strings.Contains(got, want) {
			t.Errorf("column %d: %s, want %s", col, got, want)
		}
	}
	for query, want := range map[string]string{">1000.3": "$1,000", "<=7%": "$20", "=60%": "$1,000", "=$20": "$20", ">100%": "$1,000 $20 $1,000"} {
		runCmd(t, m, m.startFilterScan(query, true, nil))
		if got := shownColumn(m, 0); got != want {
			t.Errorf("&/ %s: %s, want %s", query, got, want)
		}
	}
}

// TestScans_LongWholeNumbers covers numbers that differ past the digits of
// a float64.
func TestScans_LongWholeNumbers(t *testing.T) {
	m := newTestModel(t, "id\n9007199254740993\n9007199254740992\n9007199254740994\n")
	press(t, m, "s")
	if got := shownColumn(m, 0); got != "9007199254740992 9007199254740993 9007199254740994" {
		t.Errorf("sorted: %s", got)
	}
	press(t, m, "S")
	if got := ansi.Strip(m.renderFooter(200)); !strings.Contains(got, "sum:27021597764222979") || !strings.Contains(got, "max:9007199254740994") {
		t.Errorf("profile: %s", got)
	}
	if matchFilterOperator("9007199254740993", "=", "9007199254740992") || !matchFilterOperator("9007199254740993", ">", "9007199254740992") {
		t.Error("the filter takes two numbers for the same")
	}
}

// TestProfile_NaNIsAText: "NaN" made the sum NaN.
func TestProfile_NaNIsAText(t *testing.T) {
	m := newTestModel(t, "v\n1\nNaN\n2\n")
	press(t, m, "S")
	if got := ansi.Strip(m.renderFooter(200)); !strings.Contains(got, "sum:3") {
		t.Error(got)
	}
}

// TestProfile_GoesWithItsColumnAndCells: one of another column, or of the
// cells before an edit, stayed on screen.
func TestProfile_GoesWithItsColumnAndCells(t *testing.T) {
	m := newTestModel(t, "a,b\n1,10\n2,20\n")
	shown := func() string { return ansi.Strip(m.renderFooter(200)) }

	press(t, m, "S")
	typeCell(t, m, "5")
	if strings.Contains(shown(), "sum:") {
		t.Errorf("after an edit: %s", shown())
	}
	press(t, m, "S", "U")
	if strings.Contains(shown(), "sum:") {
		t.Errorf("after an undo: %s", shown())
	}

	// A search that ends in the other column.
	press(t, m, "S", "/", "2", "0", "enter")
	if m.col != 1 || strings.Contains(shown(), "sum:") {
		t.Errorf("after a search, in column %d: %s", m.col, shown())
	}

	// The cursor moves while it is calculated.
	_, cmd := m.Update(key("S"))
	press(t, m, "h")
	runCmd(t, m, cmd)
	if m.summing || strings.Contains(shown(), "sum:") {
		t.Errorf("in column %d: %s", m.col, shown())
	}

	// A cell changes while it is calculated.
	_, cmd = m.Update(key("S"))
	typeCell(t, m, "7")
	for cmd != nil {
		cmd = runCmd(t, m, cmd)
	}
	if !strings.Contains(shown(), "sum:8") {
		t.Errorf("calculated before the edit: %s", shown())
	}

	// A message is seen beside it.
	press(t, m, "/", "z", "enter")
	if !strings.Contains(shown(), "pattern not found") {
		t.Errorf("no message: %s", shown())
	}
}

// TestSort_StopsASearchOfTheOldOrder: it ended on the row that had its
// place in the order before.
func TestSort_StopsASearchOfTheOldOrder(t *testing.T) {
	m := newTestModel(t, "a\n3\n2\n1\n")
	_, sorted := m.Update(key("s"))
	press(t, m, "/", "2")
	_, found := m.Update(key("enter"))
	runCmd(t, m, sorted)
	runCmd(t, m, found)
	if m.row != 0 || m.searching || !strings.Contains(m.statusMsg, "search stopped") {
		t.Errorf("row %d, searching %v, status %q", m.row, m.searching, m.statusMsg)
	}
	press(t, m, "n")
	if v, _ := m.cellValue(m.dataRow(m.row), 0); v != "2" {
		t.Errorf("n went to %q", v)
	}
}

// TestCursor_SeenInAnEmptyCell: one edited to nothing, and one of a column
// with nothing in it, showed no cursor.
func TestCursor_SeenInAnEmptyCell(t *testing.T) {
	m := newTestModel(t, "one,,c\naaa,,c\nb,,d\n")
	typeCell(t, m, "")
	if got := m.View().Content; !strings.Contains(got, "\x1b[4;7m   \x1b[0m") {
		t.Errorf("edited to nothing: %q", got)
	}
	press(t, m, "l")
	if got := m.View().Content; !strings.Contains(got, "\x1b[7m ") {
		t.Errorf("empty column: %q", got)
	}
}

// TestCount_TooLong: a count past an int was as none.
func TestCount_TooLong(t *testing.T) {
	m := newTestModel(t, "a\n3\n2\n1\n")
	press(t, m, strings.Split("99999999999999999999G", "")...)
	if m.row != 2 {
		t.Errorf("row %d", m.row)
	}
	if n, ok := countOf("99999999999999999999"); !ok || n < 1<<30 {
		t.Errorf("countOf = %d, %v", n, ok)
	}
}
