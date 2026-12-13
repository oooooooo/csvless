package main

import (
	"path/filepath"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/oooooooo/csvless/internal/xlsxindex"
)

func TestIsXLSX(t *testing.T) {
	cases := map[string]bool{
		"file.xlsx":     true,
		"file.XLSX":     true,
		"dir/file.Xlsx": true,
		"file.xlsm":     true,
		"file.XLSM":     true,
		"dir/file.Xlsm": true,
		"file.csv":      false,
		"file.xls":      false,
		"file":          false,
		"file.xlsx.csv": false,
		"":              false,
	}
	for in, want := range cases {
		if got := isXLSX(in); got != want {
			t.Errorf("isXLSX(%q) = %v, want %v", in, got, want)
		}
	}
}

func openTestWorkbook(t *testing.T, sheetNames ...string) *xlsxindex.Workbook {
	t.Helper()
	xf := excelize.NewFile()
	for i, name := range sheetNames {
		if i == 0 {
			if err := xf.SetSheetName("Sheet1", name); err != nil {
				t.Fatalf("SetSheetName: %v", err)
			}
		} else if _, err := xf.NewSheet(name); err != nil {
			t.Fatalf("NewSheet(%q): %v", name, err)
		}
	}
	path := filepath.Join(t.TempDir(), "test.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}
	_ = xf.Close()

	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("xlsxindex.Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	return wb
}

func TestResolveSheet_EmptySpecSelectsFirst(t *testing.T) {
	wb := openTestWorkbook(t, "one", "two")
	i, err := resolveSheet(wb, "")
	if err != nil {
		t.Fatalf("resolveSheet: %v", err)
	}
	if i != 0 {
		t.Errorf("resolveSheet(\"\") = %d, want 0", i)
	}
}

// openTestWorkbookWithHidden is openTestWorkbook plus the ability to hide
// some of the sheets by name, for tests covering resolveSheet/Visible's
// hidden-sheet handling — kept separate rather than added as a parameter
// to openTestWorkbook so its many existing all-visible call sites don't
// all need updating.
func openTestWorkbookWithHidden(t *testing.T, hidden map[string]bool, sheetNames ...string) *xlsxindex.Workbook {
	t.Helper()
	xf := excelize.NewFile()
	for i, name := range sheetNames {
		if i == 0 {
			if err := xf.SetSheetName("Sheet1", name); err != nil {
				t.Fatalf("SetSheetName: %v", err)
			}
		} else if _, err := xf.NewSheet(name); err != nil {
			t.Fatalf("NewSheet(%q): %v", name, err)
		}
	}
	for i, name := range sheetNames {
		if !hidden[name] {
			continue
		}
		// SetSheetVisible silently no-ops on whichever sheet is currently
		// the active tab (excelize's own doc: "If the given worksheet has
		// been activated, this setting will be invalidated") — Sheet1 (index
		// 0) is active by default and NewSheet never changes that, so
		// hiding it (or, after that, whichever sheet SetActiveSheet last
		// pointed at) needs the active tab moved off it first.
		safe := 0
		if i == 0 {
			safe = 1
		}
		xf.SetActiveSheet(safe)
		if err := xf.SetSheetVisible(name, false); err != nil {
			t.Fatalf("SetSheetVisible(%q): %v", name, err)
		}
	}
	path := filepath.Join(t.TempDir(), "test.xlsx")
	if err := xf.SaveAs(path); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}
	_ = xf.Close()

	wb, err := xlsxindex.Open(path)
	if err != nil {
		t.Fatalf("xlsxindex.Open: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	return wb
}

// TestResolveSheet_EmptySpecSelectsFirstVisible covers resolveSheet's
// default-selection change: when sheet 0 is hidden, an empty -sheet spec
// should land on the first sheet Excel itself would actually show, not on
// index 0 regardless.
func TestResolveSheet_EmptySpecSelectsFirstVisible(t *testing.T) {
	wb := openTestWorkbookWithHidden(t, map[string]bool{"one": true}, "one", "two", "three")
	i, err := resolveSheet(wb, "")
	if err != nil {
		t.Fatalf("resolveSheet: %v", err)
	}
	if i != 1 {
		t.Errorf("resolveSheet(\"\") = %d, want 1 (\"two\", the first visible sheet)", i)
	}
}

// TestResolveSheet_ExplicitNameReachesHiddenSheet confirms hidden sheets
// stay reachable when named directly — only the empty-spec default skips
// them.
func TestResolveSheet_ExplicitNameReachesHiddenSheet(t *testing.T) {
	wb := openTestWorkbookWithHidden(t, map[string]bool{"one": true}, "one", "two")
	i, err := resolveSheet(wb, "one")
	if err != nil {
		t.Fatalf("resolveSheet: %v", err)
	}
	if i != 0 {
		t.Errorf("resolveSheet(\"one\") = %d, want 0 (explicit name reaches a hidden sheet)", i)
	}
}

// resolveSheet's empty-spec case falls back to index 0 outright if no
// sheet reports as visible, so a workbook that does, after all, have
// sheets never errors out just because every one of them is hidden. This
// isn't covered by a test: excelize's own SetSheetVisible refuses to hide
// a workbook's last non-hidden sheet ("a workbook must contain at least
// one visible worksheet" — see its doc), so an all-hidden workbook can't
// actually be constructed through excelize's writing API the way every
// other test fixture here is; only a file assembled some other way could
// trigger it. The fallback is retained as defensive code regardless.

func TestResolveSheet_ByName(t *testing.T) {
	wb := openTestWorkbook(t, "one", "two", "three")
	i, err := resolveSheet(wb, "two")
	if err != nil {
		t.Fatalf("resolveSheet: %v", err)
	}
	if i != 1 {
		t.Errorf("resolveSheet(\"two\") = %d, want 1", i)
	}
}

func TestResolveSheet_ByOneBasedIndex(t *testing.T) {
	wb := openTestWorkbook(t, "one", "two", "three")
	i, err := resolveSheet(wb, "3")
	if err != nil {
		t.Fatalf("resolveSheet: %v", err)
	}
	if i != 2 {
		t.Errorf("resolveSheet(\"3\") = %d, want 2", i)
	}
}

func TestResolveSheet_NameWinsOverAmbiguousNumericName(t *testing.T) {
	// A sheet literally named "2" should resolve by name, not be
	// reinterpreted as a 1-based index into a different sheet.
	wb := openTestWorkbook(t, "1", "2", "3")
	i, err := resolveSheet(wb, "2")
	if err != nil {
		t.Fatalf("resolveSheet: %v", err)
	}
	if i != 1 {
		t.Errorf("resolveSheet(\"2\") = %d, want 1 (the sheet named \"2\")", i)
	}
}

func TestResolveSheet_UnknownSpecIsError(t *testing.T) {
	wb := openTestWorkbook(t, "one", "two")
	if _, err := resolveSheet(wb, "missing"); err == nil {
		t.Error("resolveSheet(\"missing\") returned no error, want one")
	}
	if _, err := resolveSheet(wb, "0"); err == nil {
		t.Error("resolveSheet(\"0\") returned no error, want one (1-based, so 0 is out of range)")
	}
	if _, err := resolveSheet(wb, "99"); err == nil {
		t.Error("resolveSheet(\"99\") returned no error, want one (out of range)")
	}
}
