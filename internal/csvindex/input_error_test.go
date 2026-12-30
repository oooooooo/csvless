package csvindex

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestOpenGrowing_InputError: input whose copy failed is indexed as far as
// it came, and says why it ends there once it counts as indexed, not a
// moment later: nobody looks again.
func TestOpenGrowing_InputError(t *testing.T) {
	failed := &fs.PathError{Op: "write", Path: "/tmp/csvless-stdin-1.csv", Err: syscall.ENOSPC}
	for _, tc := range []struct {
		name, content string
		err           error
		rows          int
	}{
		{"nothing came", "", failed, 0},
		{"in the middle of a row", "a,b\n1,2\n3", failed, 3},
		{"inside quotes", "a,b\n1,\"2\n3", failed, 2},
		{"after a whole row", "a,b\n1,2\n", failed, 2},
		{"all of it came", "a,b\n1,2\n", nil, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "in.csv")
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			close(done)
			f, err := OpenGrowing(path, done, Options{InputErr: func() error { return tc.err }})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			for deadline := time.Now().Add(5 * time.Second); !f.Indexed(); {
				if time.Now().After(deadline) {
					t.Fatal("never indexed")
				}
			}
			got := f.IndexErr()
			if f.RowCount() != tc.rows {
				t.Errorf("%d rows, want %d", f.RowCount(), tc.rows)
			}
			var input *InputError
			if errors.As(got, &input) != (tc.err != nil) {
				t.Fatalf("IndexErr() = %v, want it to tell of %v", got, tc.err)
			}
			if tc.err == nil {
				return
			}
			if !errors.Is(got, syscall.ENOSPC) {
				t.Errorf("%v does not match the copy's error", got)
			}
			// The temp file's name means nothing to the user.
			if want := "input cut off: " + syscall.ENOSPC.Error(); got.Error() != want {
				t.Errorf("IndexErr() = %q, want %q", got, want)
			}
		})
	}
}
