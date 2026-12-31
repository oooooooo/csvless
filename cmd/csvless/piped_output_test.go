package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMainAsProgram is csvless itself, for tests that run it as a program.
func TestMainAsProgram(t *testing.T) {
	if os.Getenv("CSVLESS_AS_PROGRAM") != "1" {
		t.Skip("run by other tests")
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"csvless"}, os.Args[i+1:]...)
			break
		}
	}
	main()
	os.Exit(0)
}

// runPiped runs csvless with its output going to a pipe.
func runPiped(t *testing.T, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestMainAsProgram$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), "CSVLESS_AS_PROGRAM=1")
	var out, errs bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &out, &errs
	err = cmd.Run()
	if ctx.Err() != nil {
		t.Fatal("csvless waited for a key")
	}
	return out.String(), errs.String(), err
}

func writeFiles(t *testing.T, contents map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range contents {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestPipedOutput_IsTheFileAsItIs: `csvless a.csv | head` writes the file,
// as less and ov do, byte for byte.
func TestPipedOutput_IsTheFileAsItIs(t *testing.T) {
	const a = "\xef\xbb\xbfid,name\r\n1,\"two\r\nlines\"\r\n2,\x93\xfa" // BOM, CRLF, Shift_JIS bytes, no last line end
	const b = "x;y\n1;2\n"
	dir := writeFiles(t, map[string]string{"a.csv": a, "b.csv": b, "empty.csv": ""})
	pathA, pathB := filepath.Join(dir, "a.csv"), filepath.Join(dir, "b.csv")
	for _, tt := range []struct {
		name, stdin string
		args        []string
		want        string
	}{
		{"file", "", []string{pathA}, a},
		{"empty file", "", []string{filepath.Join(dir, "empty.csv")}, ""},
		{"several files", "", []string{pathA, pathB}, a + b},
		{"piped input", b, nil, b},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, errs, err := runPiped(t, tt.stdin, tt.args...)
			if err != nil || errs != "" {
				t.Errorf("csvless failed: %v\n%s", err, errs)
			}
			if out != tt.want {
				t.Errorf("wrote %q; want %q", out, tt.want)
			}
		})
	}
}

// TestPipedOutput_Refused: what can't be written out as text is told, and
// nothing is written.
func TestPipedOutput_Refused(t *testing.T) {
	dir := writeFiles(t, map[string]string{"b.xlsx": "PK", "a.csv": "a\n"})
	csv, book := filepath.Join(dir, "a.csv"), filepath.Join(dir, "b.xlsx")
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{"workbook", []string{book}, "terminal"},
		{"missing file", []string{filepath.Join(dir, "none.csv")}, "none.csv"},
		{"second file missing", []string{csv, filepath.Join(dir, "none.csv")}, "none.csv"},
		{"directory", []string{dir}, "directory"},
		{"-sheet for a CSV file", []string{"-sheet=2", csv}, "-sheet only applies"},
		{"-d for a workbook", []string{"-d=;", book}, "-d and -encoding"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, errs, err := runPiped(t, "", tt.args...)
			if err == nil || !strings.HasPrefix(errs, "csvless: ") || !strings.Contains(errs, tt.want) {
				t.Errorf("err %v, told %q; want an error with %q", err, errs, tt.want)
			}
			if out != "" {
				t.Errorf("wrote %q; want nothing", out)
			}
		})
	}
}

// appendTo adds what is written to the file at path, up to a megabyte.
type appendTo struct {
	path string
	left int
}

func (a *appendTo) Write(p []byte) (int, error) {
	if a.left -= len(p); a.left < 0 {
		return 0, errors.New("wrote on and on")
	}
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return 0, err
	}
	n, err := f.Write(p)
	return n, errors.Join(err, f.Close())
}

// TestWriteOut_OntoItself: `csvless a.csv >> a.csv` read what it had just
// written, until the disk was full. less writes the file once.
func TestWriteOut_OntoItself(t *testing.T) {
	const content = "a,b\n1,2\n"
	path := filepath.Join(writeFiles(t, map[string]string{"a.csv": content}), "a.csv")
	if err := writeOut(&appendTo{path, 1 << 20}, []string{path}); err != nil {
		t.Error(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != content+content {
		t.Errorf("the file has %d bytes, %v; want its %d twice", len(got), err, len(content))
	}
}

// TestCopyInput_OntoItself is the same for `csvless < a.csv >> a.csv`, and
// for input something else has read a part of.
func TestCopyInput_OntoItself(t *testing.T) {
	const read, rest = "a,b\n", "1,2\n"
	path := filepath.Join(writeFiles(t, map[string]string{"a.csv": read + rest}), "a.csv")
	in, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	if _, err := in.Seek(int64(len(read)), io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if err := copyInput(&appendTo{path, 1 << 20}, in); err != nil {
		t.Error(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != read+rest+rest {
		t.Errorf("the file has %d bytes, %v; want %q", len(got), err, read+rest+rest)
	}
}

// TestPipedOutput_FileOfNoSize: Linux says 0 for the size of its files in
// /proc, whatever they hold.
func TestPipedOutput_FileOfNoSize(t *testing.T) {
	const path = "/proc/version"
	want, err := os.ReadFile(path)
	if err != nil {
		t.Skip(err)
	}
	var byName, redirected bytes.Buffer
	if err := writeOut(&byName, []string{path}); err != nil {
		t.Error(err)
	}
	in, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	if err := copyInput(&redirected, in); err != nil {
		t.Error(err)
	}
	if byName.String() != string(want) || redirected.String() != string(want) {
		t.Errorf("wrote %q by name, %q redirected; want %q", &byName, &redirected, want)
	}
}
