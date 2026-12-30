package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestExpandWildcards covers "csvless *.csv", which was an error: cmd.exe
// and PowerShell leave wildcards to the program.
func TestExpandWildcards(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, name := range []string{"b.csv", "A.CSV", "c[1].csv", "c1.csv", "note.txt"} {
		touch(t, filepath.Join(dir, name))
	}
	for _, c := range []struct{ args, want []string }{
		{[]string{"*.csv"}, []string{"A.CSV", "b.csv", "c1.csv", "c[1].csv"}},
		{[]string{"note.txt", "?.csv"}, []string{"note.txt", "A.CSV", "b.csv"}},
		{[]string{"c[1]*.csv"}, []string{"c[1].csv"}},
		{[]string{"c[1].csv"}, []string{"c[1].csv"}},
		{[]string{`.\B*.csv`}, []string{`.\b.csv`}},
		{[]string{dir + `\*.txt`}, []string{dir + `\note.txt`}},
		{[]string{dir + `/*.txt`}, []string{dir + `/note.txt`}},
		{nil, nil},
	} {
		if got, err := expandWildcards(c.args); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("expandWildcards(%q) = %q, %v, want %q", c.args, got, err, c.want)
		}
	}
	if err := os.Mkdir("empty", 0o777); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"*.xyz", `no\such\*.csv`, `empty\*`} {
		got, err := expandWildcards([]string{"b.csv", arg})
		if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), arg) {
			t.Errorf("expandWildcards(%q) = %q, %v, want an error naming it", arg, got, err)
		}
	}
}
