//go:build unix

package csvindex

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// openWithin runs Open on path and fails the test if it hasn't returned
// within a second, so a test of a FIFO nobody writes to reports a hang
// instead of hanging the whole run.
func openWithin(t *testing.T, path string) (*File, error) {
	t.Helper()
	type result struct {
		f   *File
		err error
	}
	done := make(chan result, 1)
	go func() {
		f, err := Open(path, Options{})
		done <- result{f, err}
	}()
	select {
	case r := <-done:
		return r.f, r.err
	case <-time.After(time.Second):
		t.Fatalf("Open(%s) did not return", path)
		return nil, nil
	}
}

// TestOpen_RejectsWhatIsNotARegularFile covers paths that aren't regular
// files. A FIFO with no writer blocked Open forever (a second file opened
// lazily then hung q); a FIFO with a writer, a directory or a device was
// mapped as an empty file, and saving one replaced it with a regular file.
// Open now refuses them without blocking, saying they aren't regular files.
func TestOpen_RejectsWhatIsNotARegularFile(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "in.fifo")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	link := filepath.Join(dir, "link.csv")
	if err := os.Symlink(fifo, link); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"fifo":            fifo,
		"symlink to fifo": link,
		"directory":       dir,
		"device":          os.DevNull,
	} {
		t.Run(name, func(t *testing.T) {
			f, err := openWithin(t, path)
			if err == nil {
				_ = f.Close()
				t.Fatal("Open succeeded")
			}
			if !errors.Is(err, ErrNotRegular) {
				t.Errorf("err = %v, want ErrNotRegular", err)
			}
		})
	}
}

// TestOpen_EmptyRegularFileStillOpens keeps the check from catching an
// ordinary empty file, which also has size 0.
func TestOpen_EmptyRegularFileStillOpens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.csv")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := openWithin(t, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = f.Close()
}
