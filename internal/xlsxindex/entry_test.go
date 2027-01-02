package xlsxindex

import (
	"math"
	"math/rand/v2"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// TestEntry_AnyTextInAnyFormat types random text into cells of every kind
// of format, and takes random numbers to the editor and back.
func TestEntry_AnyTextInAnyFormat(t *testing.T) {
	styles := []*excelize.Style{}
	for _, id := range []int{0, 1, 2, 4, 9, 10, 11, 12, 14, 15, 16, 17, 18, 20, 22, 37, 44, 45, 46, 47, 49} {
		styles = append(styles, &excelize.Style{NumFmt: id})
	}
	for _, code := range []string{
		`"¥"#,##0;[Red]"¥"-#,##0`, `[$-411]ge.m.d`, `yyyy"年"m"月"d"日"`, `0.0"kg"`, `[h]:mm:ss`, `0000000`,
		`;;;`, `"only text"`, `[>100]0.0;0.00`, `h:mm AM/PM`, `yyyy-mm-dd hh:mm:ss.000`, `G/標準`, `# ?/?`,
	} {
		styles = append(styles, &excelize.Style{CustomNumFmt: &code})
	}
	path := filepath.Join(t.TempDir(), "t.xlsx")
	f := excelize.NewFile()
	for i, style := range styles {
		at := gridCell{1, i + 1}.String()
		id, err := f.NewStyle(style)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellInt("Sheet1", at, 1); err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellStyle("Sheet1", at, at, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	wb, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wb.Close() }()

	parts := []string{"1", "0", "24", "2024", "31", "99999", ".", ",", "-", "/", ":", " ", "\n", "\r\n", "%", "(", ")", "+", "e", "¥", "$", "T", "PM", "am", "Jan", "年", "月", "日", "kg", "\xff", "\x00"}
	r := rand.New(rand.NewPCG(1, 2))
	for range 20000 {
		row := r.IntN(len(styles))
		var b strings.Builder
		for range 1 + r.IntN(8) {
			b.WriteString(parts[r.IntN(len(parts))])
		}
		typed := b.String()
		held := wb.EnteredValue(0, row, 0, 0, typed)
		if held != typed && !isNumberEdit(held, false, false) {
			t.Errorf("row %d: %q typed is held as %q", row, typed, held)
		}
		wb.ShownEdit(0, row, 0, 0, held)
	}
	for range 20000 {
		row := r.IntN(len(styles))
		v := []float64{r.Float64(), r.Float64() * 60000, float64(r.IntN(2958466)), float64(r.IntN(100)) / 100, -r.Float64() * 1000}[r.IntN(5)]
		text, ok := wb.EditText(0, row, 0, 0, plainDigits(v), true)
		if !ok {
			continue
		}
		got, err := strconv.ParseFloat(wb.EnteredValue(0, row, 0, 0, text), 64)
		// Two in the last of the 15 digits a number is kept to.
		if near := 2 * math.Pow(10, math.Floor(math.Log10(math.Max(math.Abs(v), 1e-9)))-14); err != nil || math.Abs(got-v) > near {
			t.Errorf("row %d: %v is edited as %q, and read back as %v", row, v, text, got)
		}
	}
}
