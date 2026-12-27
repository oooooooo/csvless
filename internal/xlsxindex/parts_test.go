package xlsxindex

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// buildWorkbook saves what setup writes into a new workbook whose one
// sheet is "Sheet1", then applies each patch (old, new) to that sheet's
// XML, for cell metadata excelize itself cannot write.
func buildWorkbook(t *testing.T, setup func(xf *excelize.File), patches ...[2]string) string {
	t.Helper()
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	setup(xf)
	var buf bytes.Buffer
	if err := xf.Write(&buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if f.Name == "xl/worksheets/sheet1.xml" {
			s := string(data)
			for _, p := range patches {
				if !strings.Contains(s, p[0]) {
					t.Fatalf("sheet XML has no %q:\n%s", p[0], s)
				}
				s = strings.Replace(s, p[0], p[1], 1)
			}
			data = []byte(s)
		}
		w, err := zw.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "book.xlsx")
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func set(t *testing.T, xf *excelize.File, cell string, v any) {
	t.Helper()
	if err := xf.SetCellValue("Sheet1", cell, v); err != nil {
		t.Fatal(err)
	}
}

func formula(t *testing.T, xf *excelize.File, cell, f string, opts ...excelize.FormulaOpts) {
	t.Helper()
	if err := xf.SetCellFormula("Sheet1", cell, f, opts...); err != nil {
		t.Fatal(err)
	}
}

// TestSheetPart_FindsTheSheetByRelationshipNotPosition covers a workbook
// whose sheet parts are not numbered in sheet order, as after sheets are
// reordered or deleted in Excel.
func TestSheetPart_FindsTheSheetByRelationshipNotPosition(t *testing.T) {
	xf := excelize.NewFile()
	t.Cleanup(func() { _ = xf.Close() })
	if _, err := xf.NewSheet("second"); err != nil {
		t.Fatal(err)
	}
	if err := xf.MoveSheet("second", "Sheet1"); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := xf.Write(&buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"Sheet1": "xl/worksheets/sheet1.xml", "second": "xl/worksheets/sheet2.xml"} {
		if got, err := sheetPart(zr, name); got != want || err != nil {
			t.Errorf("part of %s = %q, %v, want %q", name, got, err, want)
		}
	}
}
