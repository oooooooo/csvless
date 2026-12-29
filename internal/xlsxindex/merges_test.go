package xlsxindex

import (
	"bytes"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// openMerged opens a workbook of one sheet with the given rows XML and
// merged ranges.
func openMerged(t *testing.T, rows string, merged ...string) *Workbook {
	t.Helper()
	merges := fmt.Sprintf(`<mergeCells count="%d"><mergeCell ref="`, len(merged)) + strings.Join(merged, `"/><mergeCell ref="`) + `"/>`
	path := buildWorkbook(t, func(*excelize.File) {}, [2]string{"<sheetData></sheetData>", "<sheetData>" + rows + "</sheetData>" + merges + "</mergeCells>"})
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	return wb
}

func inlineCell(ref, text string) string {
	return `<c r="` + ref + `" t="inlineStr"><is><t>` + text + `</t></is></c>`
}

func rowOf(t *testing.T, wb *Workbook, i int) []string {
	t.Helper()
	file, _, err := wb.Sheet(0)
	if err != nil {
		t.Fatal(err)
	}
	for !file.Indexed() {
		time.Sleep(time.Millisecond)
	}
	row, err := file.Row(i)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

// TestOpen_MergesTakeLittleMemory is issue #15: a workbook of 1.4 KB whose
// merged range covers a million cells or more. Each was given the range's
// value: 500 MB for the first of these, 2 GB for the second, and more than
// the computer has for others.
func TestOpen_MergesTakeLittleMemory(t *testing.T) {
	for _, tc := range []struct{ name, rows, merged string }{
		{"wider than the data", `<row r="1">` + inlineCell("A1", "title") + `</row><row r="1000"/>`, "A1:XFD1000"},
		{"a long text", `<row r="1">` + inlineCell("A1", strings.Repeat("x", 30000)) + inlineCell("Z1", "z") + `</row><row r="1000"/>`, "A1:Y1000"},
		{"a cell in the last column", `<row r="1">` + inlineCell("A1", "title") + `</row><row r="1000">` + inlineCell("XFD1000", "z") + `</row>`, "A1:XFC1000"},
		{"a column far to the right", `<row r="1">` + inlineCell("XFD1", "z") + `</row><row r="3000"/>`, "XFD1:XFD3000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			wb := openMerged(t, tc.rows, tc.merged)
			runtime.ReadMemStats(&after)
			if got := (after.TotalAlloc - before.TotalAlloc) >> 20; got > 64 {
				t.Errorf("opening it allocated %d MB", got)
			}
			if tc.name != "a column far to the right" && rowOf(t, wb, 0)[0] == "" {
				t.Error("the range's first cell lost its value")
			}
		})
	}
}

// TestOpen_MergeFillsTheColumnsInUse: a title merged over more columns than
// the sheet uses adds none, as in qsv's --fill-merged.
func TestOpen_MergeFillsTheColumnsInUse(t *testing.T) {
	wb := openMerged(t, `<row r="1">`+inlineCell("A1", "title")+`</row><row r="2">`+inlineCell("A2", "a")+inlineCell("C2", "c")+`</row>`+
		`<row r="4">`+inlineCell("B4", "x, &quot;y&quot;")+`</row><row r="6"/>`, "A1:XFD1", "B4:D5")
	for i, want := range [][]string{
		{"title", "title", "title"},
		{"a", "", "c"},
		nil,
		{"", `x, "y"`, `x, "y"`},
		{"", `x, "y"`, `x, "y"`},
		nil,
	} {
		if got := rowOf(t, wb, i); !slices.Equal(got, want) && len(got)+len(want) > 0 {
			t.Errorf("row %d reads %q, want %q", i+1, got, want)
		}
	}
}

// TestOpen_MergeIsFilledWholeOrNotAtAll: a range past what filling may take
// shows its value in the first cell only, and the others are still filled.
func TestOpen_MergeIsFilledWholeOrNotAtAll(t *testing.T) {
	wb := openMerged(t, `<row r="1">`+inlineCell("A1", strings.Repeat("x", 30000))+inlineCell("B1", "small")+inlineCell("C1", "c")+`</row><row r="1000"/>`,
		"A1:A1000", "B1:C3")
	if got := rowOf(t, wb, 0); len(got) != 3 || len(got[0]) != 30000 || got[2] != "small" {
		t.Errorf("row 1 has %d cells, the last %q", len(got), got[len(got)-1])
	}
	for i := 1; i < 3; i++ {
		if got := rowOf(t, wb, i); !slices.Equal(got, []string{"", "small", "small"}) {
			t.Errorf("row %d reads %.60q", i+1, got)
		}
	}
	if got := strings.Join(rowOf(t, wb, 999), ""); got != "" {
		t.Errorf("the last row reads %.60q", got)
	}
}

// TestOpen_LargeSheetKeepsItsMerges: what filling may take grows with the
// sheet, so categories merged down a long list are all filled.
func TestOpen_LargeSheetKeepsItsMerges(t *testing.T) {
	const n = 60000
	var rows strings.Builder
	var merged []string
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&rows, `<row r="%d">`, i)
		if i == 1 {
			for _, col := range []string{"A", "B", "C", "D"} {
				rows.WriteString(inlineCell(col+"1", "a category of 24 letters"))
				merged = append(merged, fmt.Sprintf("%s1:%s%d", col, col, n))
			}
		}
		fmt.Fprintf(&rows, `<c r="E%d"><v>%d</v></c><c r="F%d"><v>123456789</v></c><c r="G%d"><v>123456789</v></c></row>`, i, i, i, i)
	}
	wb := openMerged(t, rows.String(), merged...)
	if got := rowOf(t, wb, n-1); got[0] == "" || got[3] == "" || got[4] != strconv.Itoa(n) {
		t.Errorf("the last row reads %q", got)
	}
}

// TestOpen_MergesLeaveOtherCellsAsTheyWere reads the same rows with and
// without a merged range that reaches them. "\r\r\n" lost one CR more when
// filling decoded a row and wrote it again.
func TestOpen_MergesLeaveOtherCellsAsTheyWere(t *testing.T) {
	rows := `<row r="1">` + inlineCell("A1", "m") + inlineCell("C1", "x&#13;&#13;&#10;y") + `</row>` +
		`<row r="2">` + inlineCell("B2", "&quot;a&quot;, b") + inlineCell("C2", " c&#10;") + `</row><row r="3"/>` +
		`<row r="5">` + inlineCell("C5", "&#13;") + `</row>`
	plain, merged := openMerged(t, rows, "A9:A9"), openMerged(t, rows, "A1:A5")
	for i := range 5 {
		want := rowOf(t, plain, i)
		if len(want) == 0 {
			want = []string{""}
		}
		want[0] = "m"
		if got := rowOf(t, merged, i); !slices.Equal(got, want) {
			t.Errorf("row %d reads %q, want %q", i+1, got, want)
		}
	}
}

// TestOpen_MergeOfAnEmptyCell: an empty first cell empties the others, and
// makes no row longer.
func TestOpen_MergeOfAnEmptyCell(t *testing.T) {
	if got := rowOf(t, openMerged(t, `<row r="1"/><row r="2">`+inlineCell("A2", "hidden")+`</row>`, "A1:A2"), 1); len(got) != 0 {
		t.Errorf("a row left without a value reads %q, want none", got)
	}
	wb := openMerged(t, `<row r="1">`+inlineCell("D1", "d")+`</row><row r="2">`+inlineCell("B2", "hidden")+`</row><row r="3">`+inlineCell("A3", "a")+`</row>`, "B1:C3")
	for i, want := range [][]string{{"", "", "", "d"}, {"", ""}, {"a"}} {
		if got := rowOf(t, wb, i); !slices.Equal(got, want) {
			t.Errorf("row %d reads %q, want %q", i+1, got, want)
		}
	}
}

// TestPlanFills_WideRowsTakeLittleMemory: only the rows' widths are needed
// of the rows no range starts in.
func TestPlanFills_WideRowsTakeLittleMemory(t *testing.T) {
	content := bytes.Repeat([]byte(strings.Repeat(",", 9999)+"\n"), 1000)
	rows, spare := csvindex.Scan(content), mergeFillSpare
	for _, m := range []cellRange{{1, 1, 1, 2}, {20000, 1, 20001, 1000}} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		planFills(content, rows, 10000, []cellRange{m}, &spare)
		runtime.ReadMemStats(&after)
		if got := (after.TotalAlloc - before.TotalAlloc) >> 20; got > 4 {
			t.Errorf("%v: planning allocated %d MB", m, got)
		}
	}
}

// TestPlanFills_ManyInALongRow: each range's value was looked for from the
// start of its row, which took seconds for thousands in one long row.
func TestPlanFills_ManyInALongRow(t *testing.T) {
	const n = 4000
	content := []byte(strings.Repeat("a,", 2*n) + strings.Repeat("x", 4<<20) + "\n\n")
	var merges []cellRange
	for i := range n {
		merges = append(merges, cellRange{2*i + 1, 1, 2*i + 1, 2})
	}
	spare := mergeFillSpare
	start := time.Now()
	fills, _ := planFills(content, csvindex.Scan(content), 2*n+1, merges, &spare)
	if len(fills) != n {
		t.Errorf("%d ranges filled, want %d", len(fills), n)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("planning took %v", took)
	}
}

// TestFilledMerges_WaitsForItsOwnSheetOnly: a preview must not wait for
// every sheet of the workbook to load.
func TestFilledMerges_WaitsForItsOwnSheetOnly(t *testing.T) {
	loaded := []chan struct{}{make(chan struct{}), make(chan struct{})}
	wb := &Workbook{filled: []map[gridCell]cellRange{{{1, 1}: {1, 1, 2, 1}}, nil}, loaded: loaded, stop: make(chan struct{})}
	close(loaded[0])
	if got := wb.filledMerges(0, nil); len(got) != 1 {
		t.Errorf("sheet 0: %v", got)
	}
	done := make(chan struct{})
	go func() { wb.filledMerges(1, nil); close(done) }()
	select {
	case <-done:
		t.Error("sheet 1 did not wait to be loaded")
	case <-time.After(20 * time.Millisecond):
	}
	close(wb.stop)
	<-done
}

// TestPreviewer_FillsWhatOpeningFilled: an edit's results reach the cells
// of a merged range that show its value, and no others.
func TestPreviewer_FillsWhatOpeningFilled(t *testing.T) {
	const rows = `<row r="1">` + `<c r="A1"><v>5</v></c><c r="B1"><f>A1*2</f><v>10</v></c><c r="D1"><v>1</v></c></row><row r="1000"/>`
	for _, tc := range []struct {
		merged string
		want   int // cells with the new result
	}{{"B1:C1", 2}, {"B1:C1000", 2000}, {"B1:XFD1000", 3000}} {
		wb := openMerged(t, rows, tc.merged)
		p := newTestPreviewer(t, wb)
		p.Request(PreviewSnapshot{Edits: map[PreviewCell]string{{0, 0, 0}: "7"}}, 1)
		res := nextResult(t, p)
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		n := 0
		for _, v := range res.Values {
			if v.Value == "14" {
				n++
			}
		}
		if n != tc.want {
			t.Errorf("%s: %d cells show the result, want %d", tc.merged, n, tc.want)
		}
	}
}
