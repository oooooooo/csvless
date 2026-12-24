package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

func touch(t *testing.T, path string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte("h\n1\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return path
}

func TestSelectPaths_KeepsOrder(t *testing.T) {
	dir := t.TempDir()
	a := touch(t, filepath.Join(dir, "a.csv"))
	b := touch(t, filepath.Join(dir, "b.csv"))

	got, err := selectPaths([]string{b, a}, "")
	if err != nil {
		t.Fatalf("selectPaths: %v", err)
	}
	if want := []string{b, a}; !slices.Equal(got, want) {
		t.Errorf("selectPaths = %v, want %v", got, want)
	}
}

// TestSelectPaths_OpensTheSameFileOnce covers one file named twice, as
// the same path, through a different spelling, or through a symlink. Two
// tabs over one file would each keep their own edits and each save
// would overwrite the other's, so it is opened once, where it first
// appears.
func TestSelectPaths_OpensTheSameFileOnce(t *testing.T) {
	dir := t.TempDir()
	a := touch(t, filepath.Join(dir, "a.csv"))
	b := touch(t, filepath.Join(dir, "b.csv"))
	link := filepath.Join(dir, "link.csv")
	if err := os.Symlink(a, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	t.Chdir(dir)

	got, err := selectPaths([]string{a, b, a, "a.csv", link, "./b.csv"}, "")
	if err != nil {
		t.Fatalf("selectPaths: %v", err)
	}
	if want := []string{a, b}; !slices.Equal(got, want) {
		t.Errorf("selectPaths = %v, want %v", got, want)
	}
}

// TestSelectPaths_MissingFileFailsUpFront covers a typo in a later
// argument: reporting it before the viewer starts beats discovering it
// only when switching to that file.
func TestSelectPaths_MissingFileFailsUpFront(t *testing.T) {
	dir := t.TempDir()
	a := touch(t, filepath.Join(dir, "a.csv"))

	_, err := selectPaths([]string{a, filepath.Join(dir, "typo.csv")}, "")
	if err == nil || !strings.Contains(err.Error(), "typo.csv") {
		t.Errorf("err = %v, want one naming typo.csv", err)
	}
}

// TestSelectPaths_RejectsWorkbookAmongSeveralFiles covers mixing an xlsx
// workbook with other files: its sheets and the files would share one
// row of tabs with two ways of saving (whole workbook on w, each CSV on
// every edit), which is too easy to get wrong.
func TestSelectPaths_RejectsWorkbookAmongSeveralFiles(t *testing.T) {
	dir := t.TempDir()
	a := touch(t, filepath.Join(dir, "a.csv"))
	x := touch(t, filepath.Join(dir, "x.xlsx"))

	if _, err := selectPaths([]string{a, x}, ""); err == nil {
		t.Error("selectPaths accepted an .xlsx among several files")
	}
}

func TestSelectPaths_RejectsSheetWithSeveralFiles(t *testing.T) {
	dir := t.TempDir()
	a := touch(t, filepath.Join(dir, "a.csv"))
	b := touch(t, filepath.Join(dir, "b.csv"))

	if _, err := selectPaths([]string{a, b}, "2"); err == nil {
		t.Error("selectPaths accepted -sheet with several files")
	}
}

// TestSelectPaths_SingleFileUnchecked keeps one file on the existing
// path: its own open reports a missing file, and -sheet is checked
// against its type later.
func TestSelectPaths_SingleFileUnchecked(t *testing.T) {
	got, err := selectPaths([]string{"missing.xlsx"}, "2")
	if err != nil || !slices.Equal(got, []string{"missing.xlsx"}) {
		t.Errorf("selectPaths = %v, %v; want [missing.xlsx], nil", got, err)
	}
}

// TestRunFile_NamesTheFileOnce covers the startup error for a file that
// can't be opened: the path was printed twice, as in "open a.csv: open
// a.csv: no such file or directory", because the error from opening
// already names it.
func TestRunFile_NamesTheFileOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.csv")
	for name, run := range map[string]func() error{
		"one file": func() error {
			return runFile(context.Background(), path, false, false, false, false, false, csvindex.Options{})
		},
		"several files": func() error {
			return runFiles(context.Background(), []string{path}, false, false, false, false, false, csvindex.Options{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := run()
			if err == nil {
				t.Fatal("no error")
			}
			if n := strings.Count(err.Error(), path); n != 1 {
				t.Errorf("error %q names the file %d times, want once", err, n)
			}
		})
	}
}
