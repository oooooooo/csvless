package csvindex

import (
	"bytes"
	"errors"
	"unicode/utf16"
	"unicode/utf8"
)

// A UTF-16 file is read as csvi, vim and Helix read one: told by its BOM,
// or by the NULs in its ASCII characters, decoded to UTF-8 as a whole, as
// a Shift_JIS file is, and saved in UTF-16 with the BOM it had.
//
// The decoding loses nothing, so no row's bytes need keeping: what is not
// valid UTF-16 becomes bytes that no UTF-8 has, and encodes back to what it
// was. A surrogate without its other half becomes the 3 bytes UTF-8 would
// have for it (as in WTF-8), and the last byte of a file with an odd number
// of them becomes 2 (see halfUnit). Both show as invalid bytes do.

var utf16LEBOM, utf16BEBOM = []byte{0xff, 0xfe}, []byte{0xfe, 0xff}

// ErrUTF32 is a file in UTF-32, told by its BOM or as looksUTF32 does,
// which csvless doesn't read. It comes as a *utf32Error. As UTF-16 or Shift_JIS it
// would show NULs, and a save would leave two encodings in it.
var ErrUTF32 = errors.New("it is UTF-32")

// ErrNotAsNamed is a file that starts with the BOM of UTF-16 opened as
// another encoding by name.
var ErrNotAsNamed = errors.New("it is UTF-16; open it without -encoding")

// ErrPipedUTF16 is piped input in UTF-16: see OpenGrowing for why that is
// always read as UTF-8.
var ErrPipedUTF16 = errors.New("piped input is read as UTF-8, and this is UTF-16; open the file by name instead")

// detectUTF16 is the encoding of data, a file or its beginning, if it is
// UTF-16, and the BOM it starts with, if any. want is the encoding named by
// the user: one that a file without a BOM is taken at.
func detectUTF16(data []byte, want Encoding) (enc Encoding, bom []byte, err error) {
	switch {
	case bytes.HasPrefix(data, []byte{0xff, 0xfe, 0, 0}), bytes.HasPrefix(data, []byte{0, 0, 0xfe, 0xff}):
		return EncodingAuto, nil, &utf32Error{EncodingAuto}
	case bytes.HasPrefix(data, utf16LEBOM):
		enc, bom = EncodingUTF16LE, utf16LEBOM
	case bytes.HasPrefix(data, utf16BEBOM):
		enc, bom = EncodingUTF16BE, utf16BEBOM
	case want != EncodingAuto:
		return EncodingAuto, nil, nil
	default:
		sample := data[:min(len(data), encodingSniffBytes)]
		for _, enc := range []Encoding{EncodingUTF16LE, EncodingUTF16BE} {
			if looksUTF16(sample, enc) {
				return enc, nil, nil
			}
		}
		for _, enc := range []Encoding{encodingUTF32LE, encodingUTF32BE} {
			if looksUTF32(sample, enc) {
				return EncodingAuto, nil, &utf32Error{enc}
			}
		}
		return EncodingAuto, nil, nil
	}
	if want != EncodingAuto && want != enc {
		return EncodingAuto, nil, ErrNotAsNamed
	}
	return enc, bom, nil
}

// asciiShare is how few of the characters of a file without a BOM, one in
// so many, may be ASCII or Latin-1 for looksUTF16.
const asciiShare = 32

// looksUTF16 reports whether sample, without a BOM, reads as a CSV in enc.
// csvi goes by where the first NUL is; a UTF-8 file can hold a NUL too, so
// this asks for more: line breaks, separators and the like in their place
// all along, and nothing that text doesn't have. Bytes that UTF-8 can have
// too are UTF-16 only if most of the characters are ASCII. A single line
// must be ASCII or Latin-1 throughout. An odd number of bytes isn't UTF-16.
func looksUTF16(sample []byte, enc Encoding) bool {
	if bytes.IndexByte(sample, 0) < 0 || len(sample)%2 != 0 {
		return false
	}
	units, low, lines := len(sample)/2, 0, 0
	for i := range units {
		switch u := unitAt(sample, 2*i, enc); {
		case u == 0:
			return false
		case u == '\n':
			lines++
			low++
		case u < 0x100:
			low++
		case utf16.IsSurrogate(rune(u)):
			// The sample can end, but not start, inside a pair.
			if u < 0xdc00 && i+1 < units && !isLowSurrogate(unitAt(sample, 2*i+2, enc)) ||
				u >= 0xdc00 && (i == 0 || !isHighSurrogate(unitAt(sample, 2*i-2, enc))) {
				return false
			}
		}
	}
	if utf8.Valid(utf8SamplePrefix(sample, len(sample)-1)) {
		return low == units || lines > 0 && low*2 > units
	}
	return low == units || lines > 0 && low*asciiShare >= units
}

func isHighSurrogate(u uint16) bool { return u >= 0xd800 && u < 0xdc00 }
func isLowSurrogate(u uint16) bool  { return u >= 0xdc00 && u < 0xe000 }

// unitAt is the UTF-16 unit in b's 2 bytes from i.
func unitAt(b []byte, i int, enc Encoding) uint16 {
	if enc == EncodingUTF16BE {
		return uint16(b[i])<<8 | uint16(b[i+1])
	}
	return uint16(b[i]) | uint16(b[i+1])<<8
}

func appendUnit(b []byte, u uint16, enc Encoding) []byte {
	if enc == EncodingUTF16BE {
		return append(b, byte(u>>8), byte(u))
	}
	return append(b, byte(u), byte(u>>8))
}

// decodeUTF16 is raw, in enc, in UTF-8 (see the top of this file for what
// isn't valid).
func decodeUTF16(raw []byte, enc Encoding) []byte {
	whole := len(raw) &^ 1
	size := 2 * (len(raw) - whole)
	for i := 0; i < whole; i += 2 {
		switch u := unitAt(raw, i, enc); {
		case u < 0x80:
			size++
		case u < 0x800 || utf16.IsSurrogate(rune(u)): // 2 of a pair's 4
			size += 2
		default:
			size += 3
		}
	}
	out := make([]byte, 0, size)
	for i := 0; i < whole; i += 2 {
		u := unitAt(raw, i, enc)
		switch {
		case u < 0x80:
			out = append(out, byte(u))
		case isHighSurrogate(u) && i+2 < whole && isLowSurrogate(unitAt(raw, i+2, enc)):
			out = utf8.AppendRune(out, utf16.DecodeRune(rune(u), rune(unitAt(raw, i+2, enc))))
			i += 2
		case utf16.IsSurrogate(rune(u)):
			out = append(out, 0xe0|byte(u>>12), 0x80|byte(u>>6)&0x3f, 0x80|byte(u)&0x3f)
		default:
			out = utf8.AppendRune(out, rune(u))
		}
	}
	if whole < len(raw) {
		out = append(out, halfUnit|raw[whole]>>6, 0x80|raw[whole]&0x3f)
	}
	return out
}

// halfUnit starts the 2 bytes that stand for the last byte of a file with
// an odd number of them: 0xfc to 0xff, by its top 2 bits, and 0x80 and its
// other 6.
const halfUnit = 0xfc

// encodeUTF16 is s, as decodeUTF16 made it or typed by the user, in enc. ok
// is false if s has bytes that are neither UTF-8 nor what decodeUTF16 makes
// of what isn't valid.
func encodeUTF16(s []byte, enc Encoding) (raw []byte, ok bool) {
	raw = make([]byte, 0, 2*len(s))
	for i := 0; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			raw = appendUnit(raw, uint16(c), enc)
			i++
			continue
		}
		r, n := utf8.DecodeRune(s[i:])
		switch {
		case r != utf8.RuneError || n > 1:
			if hi, lo := utf16.EncodeRune(r); hi != utf8.RuneError {
				raw = appendUnit(appendUnit(raw, uint16(hi), enc), uint16(lo), enc)
			} else {
				raw = appendUnit(raw, uint16(r), enc)
			}
		case i+2 < len(s) && s[i] == 0xed && s[i+1] >= 0xa0 && s[i+1] < 0xc0 && s[i+2]&0xc0 == 0x80:
			raw = appendUnit(raw, 0xd000|uint16(s[i+1]&0x3f)<<6|uint16(s[i+2]&0x3f), enc)
			n = 3
		case i+1 < len(s) && s[i] >= halfUnit && s[i+1]&0xc0 == 0x80:
			raw = append(raw, s[i]<<6|s[i+1]&0x3f)
			n = 2
		default:
			return nil, false
		}
		i += n
	}
	return raw, true
}

// errNotUTF8Value is a value to save in UTF-16 that isn't text.
var errNotUTF8Value = errors.New("it has bytes that aren't UTF-8, which UTF-16 can't hold")

// utf16Field is s, an edited cell or part of a row, in enc. The 2 bytes
// that stand for the last byte of a file (see halfUnit) are refused: half a
// character would put all after it a byte out of step.
func utf16Field(s string, enc Encoding) ([]byte, error) {
	for i := range len(s) {
		if s[i] >= halfUnit { // no other character has such a byte
			return nil, errNotUTF8Value
		}
	}
	raw, ok := encodeUTF16([]byte(s), enc)
	if !ok {
		return nil, errNotUTF8Value
	}
	return raw, nil
}

// splitUTF16Fields is splitUTF8Fields of raw, a record in enc.
func splitUTF16Fields(raw, delimiter []byte, enc Encoding) (fields, separators [][]byte) {
	fields, separators = splitUTF8Fields(decodeUTF16(raw, enc), delimiter)
	at := 0
	for i := range fields {
		for _, part := range []*[]byte{&fields[i], partAt(separators, i)} {
			if part == nil {
				continue
			}
			encoded, _ := encodeUTF16(*part, enc) // a part of what was just decoded
			*part = raw[at : at+len(encoded)]
			at += len(encoded)
		}
	}
	return fields, separators
}

func partAt(parts [][]byte, i int) *[]byte {
	if i >= len(parts) {
		return nil
	}
	return &parts[i]
}

// refuseUTF16 is f, just opened by OpenGrowing with the encoding want, or,
// if what has come of it isn't in an encoding it can be read in, closed and
// why.
func (f *File) refuseUTF16(want Encoding) (*File, error) {
	if err := f.growingUTF16(want); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func (f *File) growingUTF16(want Encoding) (err error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	defer endGuard(f, guard(), &err, nil) // the rows tell of a cut
	come := f.data[:len(f.data)&^1]       // the rest of a character may be to come
	enc, _, err := detectUTF16(come, want)
	if enc != EncodingAuto || errors.Is(err, ErrNotAsNamed) {
		return ErrPipedUTF16
	}
	f.setMaybeUTF16(f.data, want)
	return err
}

// setMaybeUTF16 notes whether data, the file or its beginning, may be
// UTF-16 after all (see EncodeField). want is the encoding named by the
// user, who then knows.
func (f *File) setMaybeUTF16(data []byte, want Encoding) {
	if want == EncodingAuto {
		f.maybeUTF16 = maybeUTF16(data[:min(len(data), encodingSniffBytes)])
	}
}
