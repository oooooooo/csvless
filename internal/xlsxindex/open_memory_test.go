//go:build unix

// Unix only: on Windows a workbook is read whole on purpose (see
// open_other.go).

package xlsxindex

import (
	"archive/zip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writePaddedWorkbook writes a valid one-cell workbook whose worksheet XML
// is padded with pad bytes of whitespace and stored uncompressed, so the
// file is about pad bytes on disk.
func writePaddedWorkbook(t *testing.T, pad int) string {
	t.Helper()
	const ns = `http://schemas.openxmlformats.org/spreadsheetml/2006/main`
	files := []struct{ name, body string }{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="` + ns + `" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`},
		{"xl/worksheets/sheet1.xml", `<worksheet xmlns="` + ns + `"><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>x</t></is></c></row></sheetData>` + strings.Repeat(" ", pad) + `</worksheet>`},
	}
	path := filepath.Join(t.TempDir(), "padded.xlsx")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	for _, f := range files {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestOpenArchive_DoesNotReadItAllIntoMemory covers opening a large
// workbook: reading it through excelize.OpenReader held the whole archive
// in memory first (a 128 MiB workbook went from about 7 MiB to 276 MiB at
// peak while excelize opened it). It is now read the way excelize.OpenFile
// does, entry by entry, spilling a large worksheet to a temp file. Only
// the opening is measured: parsing the sheet afterwards costs the same
// either way.
func TestOpenArchive_DoesNotReadItAllIntoMemory(t *testing.T) {
	const pad = 32 << 20
	path := writePaddedWorkbook(t, pad)

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	xf, src, _, err := openArchive(path)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatalf("openArchive: %v", err)
	}
	t.Cleanup(func() { _ = xf.Close(); _ = src.close() })

	if got := after.TotalAlloc - before.TotalAlloc; got > pad/4 {
		t.Errorf("openArchive allocated %d MiB for a %d MiB workbook, want well under its size", got>>20, pad>>20)
	}
}
