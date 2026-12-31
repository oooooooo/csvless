package csvindex

import (
	"errors"
	"strings"
	"testing"
)

// TestOpen_RefusesWhatItWouldGarble: UTF-32, and UTF-16 opened as another
// encoding by name, showed garbage, and an edit left two encodings in the
// file.
func TestOpen_RefusesWhatItWouldGarble(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		enc           Encoding
		want          error
	}{
		{"UTF-32LE", "\xff\xfe\x00\x00a\x00\x00\x00", EncodingAuto, ErrUTF32},
		{"UTF-32BE", "\x00\x00\xfe\xff\x00\x00\x00a", EncodingAuto, ErrUTF32},
		{"UTF-32LE as utf8", "\xff\xfe\x00\x00a\x00\x00\x00", EncodingUTF8, ErrUTF32},
		{"UTF-32LE, no BOM", "a\x00\x00\x00,\x00\x00\x00\x71\x67\x00\x00\n\x00\x00\x00", EncodingAuto, ErrUTF32},
		{"UTF-32BE, no BOM", "\x00\x00\x00a\x00\x00\x00,\x00\x01\xf6\x00\x00\x00\x00\n", EncodingAuto, ErrUTF32},
		{"UTF-32LE, no BOM, as utf8", "a\x00\x00\x00,\x00\x00\x00\x71\x67\x00\x00\n\x00\x00\x00", EncodingUTF8, nil},
		{"UTF-16LE that reads as UTF-32", "a\x00\t\x00b\x00\n\x001\x00\t\x002\x00\n\x00", EncodingAuto, nil},
		{"all NULs", strings.Repeat("\x00", 64), EncodingAuto, nil},
		{"a NUL every 4 bytes", "abc\x00abc\x00abc\x00abc\x00", EncodingAuto, nil},
		{"UTF-16LE as utf8", "\xff\xfea\x00", EncodingUTF8, ErrNotAsNamed},
		{"UTF-16BE as sjis", "\xfe\xff\x00a", EncodingShiftJIS, ErrNotAsNamed},
		{"no BOM, as utf8", "a\x00,\x00b\x00\n\x00", EncodingUTF8, nil},
		{"only a BOM", "\xff\xfe", EncodingAuto, nil},
	} {
		path := writeTemp(t, tc.content)
		f, err := Open(path, Options{Encoding: tc.enc})
		if err == nil {
			_ = f.Close()
		}
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: Open = %v, want %v", tc.name, err, tc.want)
		}
		if err != nil && !strings.Contains(err.Error(), path) {
			t.Errorf("%s: %q does not name the file", tc.name, err)
		}
	}
}

// TestOpenGrowing_RefusesUTF16: piped input is read as UTF-8 as it comes.
func TestOpenGrowing_RefusesUTF16(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		enc           Encoding
		want          error
	}{
		{"LE", "\xff\xfea\x00,\x00b\x00\n\x001\x00", EncodingAuto, ErrPipedUTF16},
		{"BE", "\xfe\xff\x00a\x00,\x00b\x00\n\x001", EncodingAuto, ErrPipedUTF16},
		{"LE as utf8", "\xff\xfea\x00,\x00b\x00\n\x001\x00", EncodingUTF8, ErrPipedUTF16},
		{"no BOM", "a\x00,\x00b\x00\n\x001\x00,\x002\x00\n\x00", EncodingAuto, ErrPipedUTF16},
		{"no BOM, half a character come", "a\x00,\x00b\x00\n\x001\x00,\x002\x00\n\x003", EncodingAuto, ErrPipedUTF16},
		{"no BOM, as utf8", "a\x00,\x00b\x00\n\x001\x00,\x002\x00\n\x00", EncodingUTF8, nil},
		{"UTF-32", "\xff\xfe\x00\x00a\x00\x00\x00\n\x00\x00\x00", EncodingAuto, ErrUTF32},
		{"UTF-8", "a,b\n1,2\n", EncodingAuto, nil},
	} {
		done := make(chan struct{})
		close(done)
		f, err := OpenGrowing(writeTemp(t, tc.content), done, Options{Encoding: tc.enc})
		if err == nil {
			_ = f.Close()
		}
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: OpenGrowing = %v, want %v", tc.name, err, tc.want)
		}
	}
}
