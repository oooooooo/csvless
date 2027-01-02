package tui

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/xuri/excelize/v2"
)

// numFmt is a cell's number format: a code, or a number of a built-in one.
type numFmt struct {
	id   int
	code string
}

// writeFormatted writes a workbook whose A2 is value (A1 is a header) in
// format, with the sum of A2 in B2.
func writeFormatted(t *testing.T, value any, format numFmt, date1904 bool) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.xlsx")
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	style := &excelize.Style{NumFmt: format.id}
	if format.code != "" {
		style = &excelize.Style{CustomNumFmt: &format.code}
	}
	id, err := f.NewStyle(style)
	for _, err := range []error{
		err,
		f.SetWorkbookProps(&excelize.WorkbookPropsOptions{Date1904: &date1904}),
		f.SetCellStr("Sheet1", "A1", "h"),
		f.SetCellValue("Sheet1", "A2", value),
		f.SetCellStyle("Sheet1", "A2", "A2", id),
		f.SetCellFormula("Sheet1", "B2", "SUM(A2)"),
		f.SaveAs(path),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// TestXlsx_FormattedNumbers: what was typed into a cell formatted as a
// percentage, an amount or a date was saved as a text, which SUM leaves out
// without a word. It is saved as the number, shown in the cell's format
// before the save as after it, and the editor starts with the cell's own
// number rather than the rounded one on screen.
func TestXlsx_FormattedNumbers(t *testing.T) {
	percent, percent2, amount, fixed := numFmt{id: 9}, numFmt{id: 10}, numFmt{id: 4}, numFmt{id: 2}
	yen, accounting := numFmt{code: `"¥"#,##0;[Red]"¥"-#,##0`}, numFmt{id: 44}
	date, iso := numFmt{id: 14}, numFmt{code: "yyyy-mm-dd"}
	japanese, stamp := numFmt{code: `yyyy"年"m"月"d"日"`}, numFmt{code: "yyyy/mm/dd hh:mm"}
	clock, elapsed, minutes := numFmt{id: 21}, numFmt{code: "[h]:mm"}, numFmt{id: 45}
	for _, tc := range []struct {
		name   string
		value  any
		format numFmt
		seed   string
		typed  string
		saved  string
		shown  string
		text   bool // it is saved as the text typed
	}{
		{"percent", .5, percent, "50%", "60%", "0.6", "60%", false},
		{"percent with decimals", .125, percent2, "12.5%", "12.75%", "0.1275", "12.75%", false},
		{"percent without the sign", .5, percent, "50%", "60", "0.6", "60%", false},
		{"percent under one without the sign", .5, percent, "50%", "0.1", "0.1", "10%", false},
		{"percent under one", .5, percent2, "50%", "0.5%", "0.005", "0.50%", false},
		{"negative percent", .5, percent, "50%", "-5", "-0.05", "-5%", false},
		{"percent in an amount", 2, fixed, "2", "50%", "0.5", "0.50", false},
		{"thousands", 1234.5, amount, "1234.5", "1,300.50", "1300.5", "1,300.50", false},
		{"thousands without the comma", 1234.5, amount, "1234.5", "1300.5", "1300.5", "1,300.50", false},
		{"commas in the wrong place", 1234.5, amount, "1234.5", "13,00", "13,00", "13,00", true},
		{"yen", 1500, yen, "1500", "¥1,600", "1600", "¥1,600", false},
		{"full-width yen", 1500, yen, "1500", "\uffe51,600", "1600", "¥1,600", false},
		{"negative yen", 1500, yen, "1500", "-¥1,600", "-1600", "¥-1,600", false},
		{"negative yen as shown", 1500, yen, "1500", "¥-1,600", "-1600", "¥-1,600", false},
		{"another currency", 1500, yen, "1500", "$5", "$5", "$5", true},
		{"accounting in parentheses", 1500, accounting, "1500", "($1,600.50)", "-1600.5", " $(1,600.50)", false},
		{"digits not on screen", 3.14159, fixed, "3.14159", "3.14158", "3.14158", "3.14", false},
		{"scientific", 1, fixed, "1", "1e3", "1000", "1000.00", false},
		{"a code", 1, fixed, "1", "007", "007", "007", true},
		{"a code as the format shows it", 600001, numFmt{code: "0000000"}, "600001", "0600002", "600002", "0600002", false},
		{"a word", 1, amount, "1", "n/a", "n/a", "n/a", true},
		{"date", 45292, date, "2024-01-01", "2024-01-02", "45293", "01-02-24", false},
		{"date with slashes", 45292, date, "2024-01-01", "2024/1/2", "45293", "01-02-24", false},
		{"date as shown", 45292, date, "2024-01-01", "01-02-24", "45293", "01-02-24", false},
		{"date as shown without zeros", 45292, date, "2024-01-01", "1-2-24", "45293", "01-02-24", false},
		{"date in an order not shown", 45292, date, "2024-01-01", "13-01-24", "13-01-24", "13-01-24", true},
		{"date in other signs than shown", 45292, date, "2024-01-01", "01/02/24", "01/02/24", "01/02/24", true},
		{"no such day", 45292, iso, "2024-01-01", "2024-02-30", "2024-02-30", "2024-02-30", true},
		{"month name", 45292, numFmt{id: 15}, "2024-01-01", "5-Feb-24", "45327", "5-Feb-24", false},
		{"Japanese date", 45292, japanese, "2024-01-01", "2024年1月5日", "45296", "2024年1月5日", false},
		{"date and time", 45292.5625, stamp, "2024-01-01 13:30:00", "2024-01-02 06:00", "45293.25", "2024/01/02 06:00", false},
		{"time", .5625, clock, "13:30:00", "18:00", "0.75", "18:00:00", false},
		{"afternoon", .5625, clock, "13:30:00", "6:00 PM", "0.75", "18:00:00", false},
		{"no such time", .5625, clock, "13:30:00", "25:00", "25:00", "25:00", true},
		{"hours past a day", 1.0625, elapsed, "25:30:00", "36:00", "1.5", "36:00", false},
		{"minutes and seconds", .0625, minutes, "01:30:00", "30:15", "0.0210069444444444", "30:15", false},
		{"a date and a note", 45292, iso, "2024-01-01", "2024-01-02\nnote", "2024-01-02\nnote", "2024-01-02\nnote", true},
		{"a day 300 years on", 45292, iso, "2024-01-01", "2200-01-02", "109576", "2200-01-02", false},
		{"the last day", 45292, iso, "2024-01-01", "9999-12-31", "2958465", "9999-12-31", false},
		{"part of a second", 45292.500001, stamp, "2024-01-01 12:00:00.0864", "2024-01-02 12:00:00.0864", "45293.500001", "2024/01/02 12:00", false},
		{"a small part of a second", .5000000012, clock, "12:00:00.00010368", "13:00:00.00010368", "0.541666667866667", "13:00:00", false},
		{"a time kept to fewer digits", 45292.5242592592, stamp, "2024-01-01 12:34:56", "2024-01-02 12:34:56", "45293.5242592593", "2024/01/02 12:34", false},
		{"text format", "x", numFmt{id: 49}, "x", "50%", "50%", "50%", true},
		{"a text in a formatted cell", "x", percent, "x", "50%", "50%", "50%", true},
		{"no format", 1, numFmt{}, "1", "50%", "50%", "50%", true},
		{"no format, zeros at the end", 1, numFmt{}, "1", "3.50", "3.5", "3.5", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFormatted(t, tc.value, tc.format, false)
			m := newTestWorkbookModelOpening(t, path)
			seed, _ := m.editSeedValue(0, 0)
			if seed != tc.seed {
				t.Errorf("the editor starts with %q, want %q", seed, tc.seed)
			}
			edit(m, 0, 0, seed, tc.typed)
			settlePreview(t, m)
			if got, _ := m.cellValue(0, 0); got != tc.shown {
				t.Errorf("shown as %q before the save, want %q", got, tc.shown)
			}
			if again, _ := m.editSeedValue(0, 0); again == "" {
				t.Error("nothing to edit again")
			} else if edit(m, 0, 0, "", again); true {
				if got, _ := m.cellValue(0, 0); got != tc.shown {
					t.Errorf("shown as %q once edited again from %q, want %q", got, again, tc.shown)
				}
			}
			settlePreview(t, m)
			sum, _ := m.cellValue(0, 1)
			pressSave(t, m, "w")

			f, err := excelize.OpenFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			kind, _ := f.GetCellType("Sheet1", "A2")
			if isText := kind == excelize.CellTypeSharedString; isText != tc.text {
				t.Errorf("saved as a text: %v, want %v", isText, tc.text)
			}
			if got, _ := f.GetCellValue("Sheet1", "A2", excelize.Options{RawCellValue: true}); got != tc.saved {
				t.Errorf("saved %q, want %q", got, tc.saved)
			}
			again := newTestWorkbookModelOpening(t, path)
			if got, _ := again.cellValue(0, 0); got != tc.shown {
				t.Errorf("reopened as %q, want %q", got, tc.shown)
			}
			if got, _ := again.cellValue(0, 1); got != sum {
				t.Errorf("the sum is %q once reopened, was %q", got, sum)
			}
			if !tc.text && sum != plainSum(t, tc.saved) {
				t.Errorf("the sum is %q, want that of %s", sum, tc.saved)
			}
		})
	}
}

// plainSum is the result of SUM for the number n alone.
func plainSum(t *testing.T, n string) string {
	t.Helper()
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	if err := errors.Join(f.SetCellDefault("Sheet1", "A1", n), f.SetCellFormula("Sheet1", "B1", "SUM(A1)")); err != nil {
		t.Fatal(err)
	}
	v, err := f.CalcCellValue("Sheet1", "B1")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestXlsx_FormattedDateOf1904(t *testing.T) {
	path := writeFormatted(t, 43830, numFmt{code: "yyyy-mm-dd"}, true)
	m := newTestWorkbookModelOpening(t, path)
	seed, _ := m.editSeedValue(0, 0)
	if seed != "2024-01-01" {
		t.Errorf("the editor starts with %q", seed)
	}
	edit(m, 0, 0, seed, "2024-01-02")
	pressSave(t, m, "w")
	if got := savedCell(t, path, 0, 1, 0); got != "2024-01-02" {
		t.Errorf("saved %q", got)
	}
}

// What is found, sorted and pasted is what the cell shows.
func TestXlsx_FormattedNumberIsPastedAndFound(t *testing.T) {
	path := writeFormatted(t, .5, numFmt{id: 9}, false)
	m := newTestWorkbookModelOpening(t, path)
	boardClipboard(t, 0)
	if err := clipboardWrite(t.Context(), "60%"); err != nil {
		t.Fatal(err)
	}
	goTo(m, 0, 0)
	m.Update(key("p"))
	settlePreview(t, m)
	edited, ready := m.scanEdits()
	if v, ok := edited.Get(0, 0); !ready || !ok || v != "60%" {
		t.Errorf("scans read %q, %v, %v", v, ok, ready)
	}
	if got, _ := m.cellValue(0, 1); got != "0.6" {
		t.Errorf("the sum is %q", got)
	}
}
