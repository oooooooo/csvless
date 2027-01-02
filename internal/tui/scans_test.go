package tui

import (
	"os"
	"path/filepath"
	"runtime"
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

// numbersModel is a workbook whose sheet build fills, with a header row.
func numbersModel(t *testing.T, build func(xf *excelize.File, style func(format string) int)) (string, *Model) {
	t.Helper()
	xf := excelize.NewFile()
	defer func() { _ = xf.Close() }()
	build(xf, func(format string) int {
		id, err := xf.NewStyle(&excelize.Style{CustomNumFmt: &format})
		if err != nil {
			t.Fatal(err)
		}
		return id
	})
	path := filepath.Join(t.TempDir(), "n.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	m := newTestWorkbookModelOpening(t, path)
	m.headerRows = 1
	resize(m, 200, 12)
	return path, m
}

func must(t *testing.T, errs ...error) {
	t.Helper()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

// profile is what S shows of the column the cursor is in.
func profile(t *testing.T, m *Model) string {
	t.Helper()
	m.sumCol = -1
	press(t, m, "S")
	return ansi.Strip(m.renderFooter(200))
}

// TestNumbers_OfFormulas: what a format shows of a result doesn't tell the
// number (thousands, a day without its year), and a file may hold none.
func TestNumbers_OfFormulas(t *testing.T) {
	_, m := numbersModel(t, func(xf *excelize.File, style func(string) int) {
		must(t,
			xf.SetSheetRow("Sheet1", "A1", &[]any{"n", "thousands", "day"}),
			xf.SetSheetRow("Sheet1", "A2", &[]any{1234567, nil, 45300}),
			xf.SetSheetRow("Sheet1", "A3", &[]any{1, 2500000, 44900}),
			xf.SetCellStyle("Sheet1", "B2", "B3", style("#,##0,")),
			xf.SetCellStyle("Sheet1", "C2", "D3", style("d-mmm")),
			xf.SetCellFormula("Sheet1", "B2", "A2"),
			xf.SetCellFormula("Sheet1", "D2", "C2"),
			xf.SetCellFormula("Sheet1", "D3", "C3"))
	})
	for _, want := range []string{"sum:3734567", "sum:3734568"} {
		m.col = 1
		if got := profile(t, m); !strings.Contains(got, want) {
			t.Errorf("%s, want %s", got, want)
		}
		m.sortCol, m.col = -1, 3
		press(t, m, "s")
		if got := shownColumn(m, 0); !strings.HasPrefix(got, "1 ") {
			t.Errorf("days out of order: %s", shownColumn(m, 3))
		}
		m.order.sort, m.sortCol = nil, -1
		m.row, m.col = 0, 0
		typeCell(t, m, "1234568")
		settlePreview(t, m)
		m.col = 2
		typeCell(t, m, "2024-01-10")
		settlePreview(t, m)
	}
}

// TestNumbers_OfAnEditWhereNoCellWas: its format is the column's.
func TestNumbers_OfAnEditWhereNoCellWas(t *testing.T) {
	_, m := numbersModel(t, func(xf *excelize.File, style func(string) int) {
		percent := style("0%")
		must(t,
			xf.SetColStyle("Sheet1", "C", percent), // first: it gives the cells there are one
			xf.SetSheetCol("Sheet1", "A1", &[]any{"a", 1, 2, 3}),
			xf.SetCellValue("Sheet1", "C2", 0.5), xf.SetCellValue("Sheet1", "C4", 1),
			xf.SetCellStyle("Sheet1", "C2", "C2", percent), xf.SetCellStyle("Sheet1", "C4", "C4", percent))
	})
	m.row, m.col = 1, 2
	typeCell(t, m, "60%")
	settlePreview(t, m)
	if got := profile(t, m); !strings.Contains(got, "sum:2.1 ") {
		t.Error(got)
	}
	press(t, m, "s")
	if got := shownColumn(m, 2); got != "50% 60% 100%" {
		t.Error(got)
	}
}

// TestNumbers_OfTheFileAsOpened: one written over in place since gave the
// numbers of other cells than those shown.
func TestNumbers_OfTheFileAsOpened(t *testing.T) {
	book := func(values ...any) (string, *Model) {
		return numbersModel(t, func(xf *excelize.File, style func(string) int) {
			must(t, xf.SetSheetCol("Sheet1", "A1", &values), xf.SetCellStyle("Sheet1", "A2", "A4", style(`"$"0`)))
		})
	}
	path, m := book("a", 3, 1, 2)
	other, _ := book("a", 300, 200, 100)
	data, err := os.ReadFile(other)
	must(t, err)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Skip(err)
	}
	if got := profile(t, m); !strings.Contains(got, "sum:6 ") {
		t.Error(got)
	}
	press(t, m, "s")
	if got := shownColumn(m, 0); got != "$1 $2 $3" {
		t.Error(got)
	}
}

// TestNumbers_OfFarCells: each column took room for every row above.
func TestNumbers_OfFarCells(t *testing.T) {
	_, m := numbersModel(t, func(xf *excelize.File, style func(string) int) {
		must(t, xf.SetCellValue("Sheet1", "A1", "a"), xf.SetCellStyle("Sheet1", "A9000", "GR9000", style("0.00")))
		for col := range 200 {
			at, _ := excelize.CoordinatesToCellName(col+1, 9000)
			must(t, xf.SetCellValue("Sheet1", at, 1))
		}
	})
	numbers := m.scanNumbers()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	must(t, numbers.read(func() bool { return false }))
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > 10<<20 {
		t.Errorf("%d bytes for 200 cells", used)
	}
}
