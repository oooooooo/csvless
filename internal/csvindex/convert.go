package csvindex

import (
	"bytes"
	"regexp"
	"runtime"
	"strings"
)

// MaybeUTF16Error is a value a save must write into a file that was taken
// for UTF-8 or Shift_JIS but may be UTF-16, in From: written as the former
// it would put all after it a byte out of step.
type MaybeUTF16Error struct{ From Encoding }

func (e *MaybeUTF16Error) Error() string { return "it looks like UTF-16" }

// utf32Error is a file without a BOM that is UTF-32: an ErrUTF32 that says
// which one iconv is to be told of.
type utf32Error struct{ from Encoding }

func (e *utf32Error) Error() string { return utf32Advice(e.from) }

func (e *utf32Error) Is(target error) bool { return target == ErrUTF32 }

func utf32Advice(from Encoding) string {
	return "it is UTF-32; convert it to UTF-8 first, as in: " + ConvertCommand(from, "FILE")
}

// converters is what iconv and PowerShell call the encodings a file is to
// be converted from. EncodingAuto is UTF-32 with a BOM.
var converters = map[Encoding]struct{ iconv, powershell string }{
	EncodingUTF16LE: {"UTF-16LE", "Unicode"},
	EncodingUTF16BE: {"UTF-16BE", "BigEndianUnicode"},
	encodingUTF32LE: {"UTF-32LE", "UTF32"},
	encodingUTF32BE: {"UTF-32BE", "BigEndianUTF32"},
	EncodingAuto:    {"UTF-32", "UTF32"},
}

// ConvertCommand is the command that converts the file at path from an
// encoding csvless doesn't edit, for the user to run: iconv's, or
// PowerShell's on Windows, which has no iconv. gc is Get-Content, short to
// fit a footer of 80 columns.
func ConvertCommand(from Encoding, path string) string {
	return convertCommand(runtime.GOOS, from, path)
}

func convertCommand(goos string, from Encoding, path string) string {
	out := "utf8.csv"
	if path == out {
		out = "new.csv" // the shell would empty path first
	}
	if strings.HasPrefix(path, "-") {
		path = "./" + path
	}
	if goos == "windows" {
		if !plainArgument.MatchString(strings.ReplaceAll(path, `\`, "/")) {
			path = "'" + strings.ReplaceAll(path, "'", "''") + "'"
		}
		return "gc " + path + " -Encoding " + converters[from].powershell + " | Set-Content " + out + " -Encoding utf8"
	}
	if !plainArgument.MatchString(path) {
		path = "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	}
	return "iconv -f " + converters[from].iconv + " -t UTF-8 " + path + " > " + out
}

// plainArgument is a path a shell takes as it is.
var plainArgument = regexp.MustCompile(`^[\pL\pN_./:+-]+$`)

// maybeUTF16 is which UTF-16 sample, a file's beginning that looksUTF16
// doesn't take for one, may be all the same, or EncodingAuto. It holds a
// NUL, as nearly any CSV in UTF-16 does and hardly one in UTF-8, and its
// line breaks and commas are where UTF-16 has them. In a file that holds a
// NUL by chance they come at odd and even places alike.
func maybeUTF16(sample []byte) Encoding {
	if bytes.IndexByte(sample, 0) < 0 {
		return EncodingAuto
	}
	best, most := EncodingAuto, -1
	for _, enc := range []Encoding{EncodingUTF16LE, EncodingUTF16BE} {
		if n, ok := utf16Separators(sample, enc); ok && n > most {
			best, most = enc, n
		}
	}
	return best
}

// utf16Separators is how many line breaks and commas sample has in enc. ok
// is false if it can't be in enc: a byte of one is the high byte of a unit
// (U+0Axx is Gurmukhi and Gujarati, U+2Cxx Glagolitic and Coptic), or
// there are such bytes but not one line break or comma.
func utf16Separators(sample []byte, enc Encoding) (n int, ok bool) {
	others := 0
	for i := 0; i+1 < len(sample); i += 2 {
		u := unitAt(sample, i, enc)
		switch hi, lo := u>>8, u&0xff; {
		case hi == '\n' || hi == ',':
			return 0, false
		case lo != '\n' && lo != ',':
		case hi == 0:
			n++
		default:
			others++
		}
	}
	return n, n > 0 || others < 2
}

// looksUTF32 reports whether data, a file or its beginning, without a BOM,
// is text in UTF-32, as ICU does: more than 3 characters, and nothing that
// isn't one. NULs aren't text.
func looksUTF32(data []byte, enc Encoding) bool {
	if len(data) < 16 || len(data)%4 != 0 {
		return false
	}
	for i := 0; i < len(data); i += 4 {
		b := [4]byte(data[i : i+4])
		if enc == encodingUTF32LE {
			b[0], b[1], b[2], b[3] = b[3], b[2], b[1], b[0]
		}
		r := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
		if r == 0 || r > 0x10ffff || r >= 0xd800 && r < 0xe000 {
			return false
		}
	}
	return true
}
