package xlsxindex

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/edits"
)

// differences is what openpyxl finds to be different between two workbooks:
// the other tests read what csvless saves with the library it saves with,
// which doesn't see its own mistakes. They are skipped without openpyxl,
// unless CSVLESS_TEST_OPENPYXL is set, as in lint.yml.
func differences(t *testing.T, was, now string) []string {
	t.Helper()
	if err := exec.Command("python3", "-I", "-c", "import openpyxl").Run(); err != nil && os.Getenv("CSVLESS_TEST_OPENPYXL") == "" {
		t.Skip("no python3 with openpyxl")
	}
	cmd := exec.Command("python3", "-I", "testdata/differences.py", was, now)
	var said strings.Builder
	cmd.Stderr = &said
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v\n%s", err, said.String())
	}
	if len(out) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
}

// excelBook is a workbook that Excel 16 saved: a chart sheet in front, a
// table, shared formulas, number formats, a conditional format, a merged
// range, a validation, a link, a comment and a chart.
const excelBook = "testdata/excel.xlsx"

// TestOpenpyxl_OnlyTheEditsDiffer edits cells of each kind in excelBook:
// another library finds those to be different, and nothing else.
func TestOpenpyxl_OnlyTheEditsDiffer(t *testing.T) {
	type edit struct {
		sheet int
		at    string
		typed string
	}
	for name, tc := range map[string]struct {
		edits []edit
		want  []string
	}{
		"none": {nil, nil},
		"all": {
			[]edit{
				{0, "B3", "1500"}, {0, "E4", "12.5%"}, {0, "F5", "2026-05-06"}, {0, "G6", "改行\n二行目 <&>"}, {0, "G7", "007"},
				{0, "G1", "備考"}, {0, "I2", "=AVERAGE(D2:D21)"}, {0, "J2", "5"}, {0, "A10", " 前後に空白 "},
				{1, "A1", "結合を編集"}, {1, "B2", "いいえ"}, {1, "A5", "98765432109"}, {1, "A6", "0.25"},
			},
			[]string{
				"table Uriage columns: ['品名', '単価', '数量', '金額', '割引', '日付', 'メモ'] -> ['品名', '単価', '数量', '金額', '割引', '日付', '備考']",
				"その他!A1: '結合' -> '結合を編集'",
				"その他!A5: 12345678901 -> 98765432109",
				"その他!A6: 0.1 -> 0.25",
				"その他!B2: 'はい' -> 'いいえ'",
				"売上!A10: '商品9' -> ' 前後に空白 '",
				"売上!B3: 300.5 -> 1500",
				"売上!E4: 0.04 -> 0.125",
				"売上!F5: datetime.datetime(2026, 1, 5, 0, 0) -> datetime.datetime(2026, 5, 6, 0, 0)",
				"売上!G1: 'メモ' -> '備考'",
				`売上!G6: 'メモ5' -> '改行\n二行目 <&>'`,
				"売上!G7: 'メモ6' -> '007'",
				"売上!I2: '=SUM(D2:D21)' -> '=AVERAGE(D2:D21)'",
				"売上!J2: '=B2*1.1' -> 5",
				"売上!J2 type: 'f' -> 'n'",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			wb, err := Open(excelBook)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = wb.Close() })
			overlays := map[int]*edits.Overlay{0: edits.New(), 1: edits.New()}
			for _, e := range tc.edits {
				at := parseRef(e.at)
				overlays[e.sheet].Set(at.row-1, at.col-1, wb.EnteredValue(e.sheet, at.row-1, at.col-1, 0, e.typed))
			}
			saved := t.TempDir() + "/saved.xlsx"
			saveSheets(t, wb, saved, overlays)
			if got := differences(t, excelBook, saved); !slices.Equal(got, tc.want) {
				t.Errorf("openpyxl finds\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

// TestOpenpyxl_SeesABrokenTable covers the check itself: openpyxl opens a
// workbook that Excel refuses, as its table's column has another name than
// the cell that heads it.
func TestOpenpyxl_SeesABrokenTable(t *testing.T) {
	broken := t.TempDir() + "/broken.xlsx"
	rewriteArchive(t, excelBook, broken, func(s string) string { return strings.Replace(s, `name="メモ"`, `name="備考"`, 1) })
	if got := strings.Join(differences(t, excelBook, broken), "\n"); !strings.Contains(got, "table Uriage is broken") {
		t.Errorf("openpyxl finds only\n%s", got)
	}
}
