package xlsxindex

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/edits"
)

// tableBook is a workbook with a table in B2:C3, whose columns are Name and
// Total, and formula in E5 if it isn't "".
func tableBook(t *testing.T, formula string) *Workbook {
	t.Helper()
	path := buildWorkbook(t, func(xf *excelize.File) {
		for at, v := range map[string]any{"A1": "x", "B2": "Name", "C2": "Total", "B3": "a", "C3": 5} {
			if err := xf.SetCellValue("Sheet1", at, v); err != nil {
				t.Fatal(err)
			}
		}
		if err := xf.AddTable("Sheet1", &excelize.Table{Range: "B2:C3", Name: "T"}); err != nil {
			t.Fatal(err)
		}
		if formula != "" {
			if err := xf.SetCellFormula("Sheet1", "E5", formula); err != nil {
				t.Fatal(err)
			}
		}
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	return wb
}

// TestSave_TableHeader covers an edit of a cell that heads a table's column.
// The column kept its name, and Excel takes a file where the two differ for
// a broken one.
func TestSave_TableHeader(t *testing.T) {
	for name, tc := range map[string]struct {
		formula string
		edits   map[gridCell]string
		names   []string // the columns'
		why     string   // the save is refused
	}{
		"renamed":             {"", map[gridCell]string{{3, 2}: `A & "B"`}, []string{"Name", "A &amp; &#34;B&#34;"}, ""},
		"a number":            {"", map[gridCell]string{{3, 2}: "2011"}, []string{"Name", "2011"}, ""},
		"a line break":        {"", map[gridCell]string{{3, 2}: "a\nb"}, []string{"Name", "a_x000a_b"}, ""},
		"both swapped":        {"", map[gridCell]string{{2, 2}: "Total", {3, 2}: "Name"}, []string{"Total", "Name"}, ""},
		"as it was":           {"SUM(T[Total])", map[gridCell]string{{3, 2}: "Total"}, []string{"Name", "Total"}, ""},
		"a cell below":        {"", map[gridCell]string{{3, 3}: "6"}, []string{"Name", "Total"}, ""},
		"the name of another": {"", map[gridCell]string{{3, 2}: "name"}, nil, "cell C2 heads a table column: another one has that name"},
		"nothing":             {"", map[gridCell]string{{3, 2}: ""}, nil, "cell C2 heads a table column: it needs a text"},
		"a formula":           {"", map[gridCell]string{{3, 2}: "=1+1"}, nil, "cell C2 heads a table column: it needs a text"},
		"named in a formula":  {"SUM(T[Total])", map[gridCell]string{{3, 2}: "Sum"}, nil, "cell C2 heads a table column a formula names"},
	} {
		t.Run(name, func(t *testing.T) {
			wb := tableBook(t, tc.formula)
			ov := edits.New()
			for c, v := range tc.edits {
				ov.Set(c.row-1, c.col-1, v)
			}
			if tc.why != "" {
				var bad *UnsavableTextError
				if err := wb.Save(&strings.Builder{}, map[int]*edits.Overlay{0: ov}, 0); !errors.As(err, &bad) || !strings.HasPrefix(err.Error(), tc.why) {
					t.Errorf("Save = %v, want %q", err, tc.why)
				}
				return
			}
			path := saveTo(t, wb, ov)
			table := partOf(t, path, "xl/tables/table1.xml")
			var names []string
			for _, m := range regexp.MustCompile(`<tableColumn [^>]*?\bname="([^"]*)"`).FindAllStringSubmatch(table, -1) {
				names = append(names, m[1])
			}
			if !slices.Equal(names, tc.names) {
				t.Errorf("the columns are %q, want %q", names, tc.names)
			}
			for c := range tc.edits {
				if at := cellsXML(t, path)[c.String()]; c.row == 2 && !strings.Contains(at, `t="s"`) && !strings.Contains(at, `t="inlineStr"`) {
					t.Errorf("the header is not a text: %s", at)
				}
			}
		})
	}
}

// TestOpen_ChartSheets covers chart sheets, which have no cells: one in
// front kept the workbook from opening, and gt stuck before the others. A
// name of one sheet only still finds its sheet, by a number that counts them.
func TestOpen_ChartSheets(t *testing.T) {
	src := buildWorkbook(t, func(xf *excelize.File) {
		for _, name := range []string{"Data", "More"} {
			if _, err := xf.NewSheet(name); err != nil {
				t.Fatal(err)
			}
			if err := xf.SetCellValue(name, "A1", 7); err != nil {
				t.Fatal(err)
			}
		}
		chart := &excelize.Chart{Type: excelize.Col, Series: []excelize.ChartSeries{{Name: "a", Values: "Data!$A$1:$A$1"}}}
		for _, name := range []string{"Chart1", "Chart2"} {
			if err := xf.AddChartSheet(name, chart); err != nil {
				t.Fatal(err)
			}
		}
		if err := xf.SetDefinedName(&excelize.DefinedName{Name: "here", RefersTo: "More!$A$1", Scope: "More"}); err != nil {
			t.Fatal(err)
		}
	})
	// Chart1, Sheet1, Data, Chart2, More.
	path := t.TempDir() + "/charts.xlsx"
	rewriteArchive(t, src, path, func(s string) string {
		sheet := func(name string) string {
			return regexp.MustCompile(`<sheet name="` + name + `"[^>]*>(</sheet>)?`).FindString(s)
		}
		first, second, more := sheet("Chart1"), sheet("Chart2"), sheet("More")
		if first == "" {
			return s
		}
		s = strings.Replace(strings.Replace(s, first, "", 1), second, "", 1)
		s = strings.Replace(s, "<sheets>", "<sheets>"+first, 1)
		s = strings.Replace(s, more, second+more, 1)
		return strings.Replace(s, `localSheetId="2"`, `localSheetId="4"`, 1)
	})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if got := strings.Join(wb.Names(), " "); got != "Sheet1 Data More" {
		t.Errorf("the sheets are %q", got)
	}
	b, err := wb.readFormulaBook(func() bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if got := b.names.defined["here"]; len(got) != 1 || got[0].sheet != 2 {
		t.Errorf("the name of sheet More is %+v", got)
	}
}

// TestSave_TableHeaderNamedByAnEdit: whether a formula names the column is
// asked of the workbook with the edits made, not of the one opened.
func TestSave_TableHeaderNamedByAnEdit(t *testing.T) {
	for name, tc := range map[string]struct {
		was, now string // the formula in E5
		refused  bool
	}{
		"typed":         {"", "=SUM(T[Total])", true},
		"renamed too":   {"SUM(T[Total])", "=SUM(T[Sum])", false},
		"taken out":     {"SUM(T[Total])", "=SUM(C3:C3)", false},
		"deleted":       {"SUM(T[Total])", "", false},
		"still in file": {"SUM(T[Total])", "=SUM(T[total])", true},
	} {
		t.Run(name, func(t *testing.T) {
			wb := tableBook(t, tc.was)
			ov := edits.New()
			ov.Set(1, 2, "Sum")
			ov.Set(4, 4, tc.now)
			var bad *UnsavableTextError
			err := wb.Save(&strings.Builder{}, map[int]*edits.Overlay{0: ov}, 0)
			if refused := errors.As(err, &bad); refused != tc.refused || !refused && err != nil {
				t.Errorf("Save = %v, want refused %v", err, tc.refused)
			}
		})
	}
}

// TestSave_TableHeaderSpecialName covers columns whose names are written
// otherwise in the table's XML than in a formula.
func TestSave_TableHeaderSpecialName(t *testing.T) {
	for _, name := range []string{"A&B", "a<b", `a"b`, "a>b", "_x000a_", "_x0041_b", "a\nb"} {
		t.Run(name, func(t *testing.T) {
			first, ov := tableBook(t, ""), edits.New()
			ov.Set(1, 2, name)
			path := saveTo(t, first, ov)
			for what, edit := range map[string]func(*edits.Overlay){
				"as it was": func(ov *edits.Overlay) { ov.Set(1, 2, name) },
				"renamed":   func(ov *edits.Overlay) { ov.Set(1, 2, "Sum") },
			} {
				wb, err := Open(path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = wb.Close() })
				ov := edits.New()
				ov.Set(4, 4, "=SUM(T["+name+"])")
				edit(ov)
				var bad *UnsavableTextError
				err = wb.Save(&strings.Builder{}, map[int]*edits.Overlay{0: ov}, 0)
				if refused := errors.As(err, &bad); refused != (what == "renamed") || !refused && err != nil {
					t.Errorf("%s: Save = %v", what, err)
				}
			}
		})
	}
}
