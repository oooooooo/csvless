package csvindex

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/encoding/japanese"
)

// Encoding selects (or auto-detects) the source character encoding a File
// is opened with.
type Encoding int

const (
	// EncodingAuto validates the content as UTF-8 first (cheap: no
	// transcoding needed if it already is, which is overwhelmingly the
	// common case) and falls back to Shift_JIS — the realistic non-UTF-8
	// case for this project's stated audience of Japanese business CSVs
	// exported from Excel — if it isn't, unless it is UTF-8 with a few
	// broken bytes (see isBrokenUTF8).
	EncodingAuto Encoding = iota
	// EncodingUTF8 forces UTF-8, skipping detection entirely.
	EncodingUTF8
	// EncodingShiftJIS forces a Shift_JIS transcode, skipping detection.
	EncodingShiftJIS
	// EncodingUTF16LE and EncodingUTF16BE are what Open finds a file to be
	// in, not for Options (see detectUTF16).
	EncodingUTF16LE
	EncodingUTF16BE
	// encodingUTF32LE and encodingUTF32BE are only what to convert from.
	encodingUTF32LE
	encodingUTF32BE
)

// encodingSniffBytes caps how much of the file EncodingAuto inspects to
// decide UTF-8 vs Shift_JIS, so detection cost stays O(sniff size) instead
// of O(file size). unicode/utf8.Valid must read every byte it's given —
// running it over the whole file meant a synchronous, multi-second full
// read before Open could return anything, discovered against this
// project's own real-world sample data (3.5GB, gbizinfo): Open() took
// 2.2s instead of ~500µs, entirely inside this one check. Real files
// don't switch encoding partway through, so checking a bounded leading
// sample is enough to call it correctly.
const encodingSniffBytes = 64 * 1024

// resolveEncoding transcodes raw (the file's content with any UTF-8 BOM
// already stripped) into UTF-8 per want, so that scan/Fields/Field never
// need to know about source encoding at all — only ever operating on
// already-UTF-8 bytes. It returns raw itself, unmodified and uncopied, in
// the common (already-UTF-8) case: forcing an allocation and full-file copy
// on every open regardless of encoding would be wasteful for what is, for
// the vast majority of files, a no-op.
func resolveEncoding(raw []byte, want Encoding) (content []byte, resolved Encoding, err error) {
	switch want {
	case EncodingUTF8:
		return raw, EncodingUTF8, nil
	case EncodingShiftJIS:
		out, err := japanese.ShiftJIS.NewDecoder().Bytes(raw)
		return out, EncodingShiftJIS, err
	default: // EncodingAuto
		if utf8.Valid(utf8SamplePrefix(raw, encodingSniffBytes)) || isBrokenUTF8(raw[:min(len(raw), encodingSniffBytes)]) {
			return raw, EncodingUTF8, nil
		}
		out, err := japanese.ShiftJIS.NewDecoder().Bytes(raw)
		return out, EncodingShiftJIS, err
	}
}

// isBrokenUTF8 reports whether sample, which isn't valid UTF-8, is that
// with some broken bytes, a Latin-1 "é" pasted into it or a character cut
// short, rather than Shift_JIS: it has more than ten times as many
// characters of UTF-8 as breaks, which is ICU's measure of the same, and
// isn't Shift_JIS throughout. One break had the whole file shown as
// Shift_JIS, and what was typed into it saved as that.
func isBrokenUTF8(sample []byte) bool {
	valid, broken := 0, 0
	for i := 0; i < len(sample); {
		if sample[i] < utf8.RuneSelf {
			i++
			continue
		}
		if _, n := utf8.DecodeRune(sample[i:]); n > 1 {
			valid++
			i += n
			continue
		}
		broken++
		for i++; i < len(sample) && !utf8.RuneStart(sample[i]); i++ {
		}
	}
	return valid > broken*10 && !isShiftJIS(sample)
}

// isShiftJIS reports whether sample is Shift_JIS throughout. Its last
// character may be cut short.
func isShiftJIS(sample []byte) bool {
	chars := sjisChars()
	for i := 0; i < len(sample); {
		n, ch := sjisCharAt(chars, sample, i)
		if !ch.valid && (i+1 < len(sample) || !isSJISLead(sample[i])) {
			return false
		}
		i += n
	}
	return true
}

// utf8SamplePrefix returns a prefix of b at most n bytes long, shrunk as
// needed so it never ends mid-rune: unicode/utf8.Valid would otherwise
// report a false negative on a prefix that happens to cut a multi-byte
// UTF-8 sequence in half at the boundary, wrongly sending a genuinely
// UTF-8 file down the Shift_JIS path (which pays the very full-file-scan
// cost this sampling exists to avoid, and produces garbled output on top
// of it). Trimming back to whatever already-complete rune ends before the
// cutoff is always safe for detection purposes: what's lost is only the
// last, possibly-incomplete rune of the sample, never a genuine validity
// signal about the bytes actually kept.
func utf8SamplePrefix(b []byte, n int) []byte {
	if n >= len(b) {
		return b
	}
	for n > 0 && !utf8.RuneStart(b[n]) {
		n--
	}
	return b[:n]
}

// UnencodableError is a character a save must write that the file's
// encoding has no code for.
type UnencodableError struct {
	Rune     rune
	Encoding string // as the user knows it, e.g. "Shift_JIS"
}

func (e *UnencodableError) Error() string {
	return fmt.Sprintf("%q (U+%04X) has no %s code", e.Rune, e.Rune, e.Encoding)
}

// OtherBytesError is a non-ASCII value a save must write into a file
// whose encoding was detected, but which has bytes that aren't in that
// encoding: it may be the wrong one, UTF-8 for a Shift_JIS file whose
// first encodingSniffBytes are ASCII, and the value written in it would
// leave two encodings in the file. It may as well be the right one with a
// broken byte, so the user is the one to say which. Row is the file row
// (0-based, the header included) of the first such byte.
type OtherBytesError struct {
	Row      int
	Encoding string // the one detected, as the user knows it
}

func (e *OtherBytesError) Error() string {
	return fmt.Sprintf("row %d has bytes that aren't %s", e.Row+1, e.Encoding)
}

// firstNotUTF8 is the offset of content's first byte that isn't UTF-8,
// or -1 if all of it is. utf8.Valid answers a valid file, the usual
// one, many times faster than the loop that finds the offset.
func firstNotUTF8(content []byte) int {
	if utf8.Valid(content) {
		return -1
	}
	for i := 0; i < len(content); {
		if content[i] < utf8.RuneSelf {
			i++
			continue
		}
		r, n := utf8.DecodeRune(content[i:])
		if r == utf8.RuneError && n == 1 {
			return i
		}
		i += n
	}
	return -1
}

// isASCII reports whether s is ASCII only, which reads the same in
// UTF-8 and Shift_JIS.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// sjisPreferred maps each character x/text encodes as a NEC-selected IBM
// extension code (ED/EE) to its IBM extension code (FA 40 to FC 4B), the
// one Windows and Excel (CP932) and the WHATWG encoder write: an edited
// "ⅰ" goes back as FA 40, not EE EF. A character with an IBM extension
// code that x/text gives a JIS X 0208 or NEC special code ("∵" 81 E6,
// "㈱" 87 8A) keeps that code, as Windows does too.
var sjisPreferred = sync.OnceValue(func() map[rune][2]byte {
	m := make(map[rune][2]byte)
	dec := japanese.ShiftJIS.NewDecoder()
	enc := japanese.ShiftJIS.NewEncoder()
	for hi := 0xfa; hi <= 0xfc; hi++ {
		for lo := 0x40; lo <= 0xfc; lo++ {
			if lo == 0x7f {
				continue
			}
			out, err := dec.Bytes([]byte{byte(hi), byte(lo)})
			r, _ := utf8.DecodeRune(out)
			if err != nil || r == utf8.RuneError {
				continue
			}
			if b, err := enc.Bytes(out); err != nil || len(b) != 2 || (b[0] != 0xed && b[0] != 0xee) {
				continue
			}
			if _, ok := m[r]; !ok {
				m[r] = [2]byte{byte(hi), byte(lo)}
			}
		}
	}
	return m
})

// cp932Codes is, for each BMP character the Shift_JIS decoder reads
// from a code, the code Windows (CP932) writes it as (see sjisPreferred):
// a one-byte code as itself, a two-byte one as lead<<8 | trail, 0 for a
// character no code decodes to. ASCII is left out: it is its own code.
var cp932Codes = sync.OnceValue(func() []uint16 {
	t := make([]uint16, 0x10000)
	dec := japanese.ShiftJIS.NewDecoder()
	enc := japanese.ShiftJIS.NewEncoder()
	add := func(code []byte) {
		out, err := dec.Bytes(code)
		r, size := utf8.DecodeRune(out)
		if err != nil || r == utf8.RuneError || size != len(out) || r < utf8.RuneSelf || r > 0xffff || t[r] != 0 {
			return
		}
		var b []byte
		if p, ok := sjisPreferred()[r]; ok {
			b = p[:]
		} else if r == 0x80 {
			b = []byte{0x80}
		} else if b, err = enc.Bytes(out); err != nil {
			return
		}
		if len(b) == 1 {
			t[r] = uint16(b[0])
		} else {
			t[r] = uint16(b[0])<<8 | uint16(b[1])
		}
	}
	for c := 0x80; c < 0x100; c++ {
		if !isSJISLead(byte(c)) {
			add([]byte{byte(c)})
		}
	}
	eachSJISPair(func(lead, trail byte) { add([]byte{lead, trail}) })
	return t
})

// appendCP932 appends s, UTF-8, to dst in Shift_JIS as Windows (CP932)
// writes it, or returns the first character with no code and false. A
// character no code decodes to but x/text can still encode is written as
// x/text does, so EncodeField refuses only what neither knows.
func appendCP932(dst, s []byte) ([]byte, rune, bool) {
	codes := cp932Codes()
	for i := 0; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			dst = append(dst, c)
			i++
			continue
		}
		r, n := utf8.DecodeRune(s[i:])
		if r <= 0xffff {
			if code := codes[r]; code >= 0x100 {
				dst = append(dst, byte(code>>8), byte(code))
				i += n
				continue
			} else if code != 0 {
				dst = append(dst, byte(code))
				i += n
				continue
			}
		}
		b, err := japanese.ShiftJIS.NewEncoder().Bytes(s[i : i+n])
		if err != nil || r == utf8.RuneError {
			return dst, r, false
		}
		dst = append(dst, b...)
		i += n
	}
	return dst, 0, true
}

// cp932LookAlikes are characters no Shift_JIS code reads back as that
// Windows (CP932) still writes, as the code of the full-width look-alike
// each maps to (iconv -t CP932; Python's cp932 has all but U+2014), so a
// "〜" typed on Linux or macOS saves as Windows' "～". Not "¥" and "‾":
// the one-byte codes WHATWG gives them read back as "\" and "~", another
// character rather than a look-alike.
var cp932LookAlikes = map[rune]rune{
	'\u301c': '\uff5e', // 〜 ～
	'\u2212': '\uff0d', // − －
	'\u2016': '\u2225', // ‖ ∥
	'\u2014': '\u2015', // — ―
	'\u00a2': '\uffe0', // ¢ ￠
	'\u00a3': '\uffe1', // £ ￡
	'\u00ac': '\uffe2', // ¬ ￢
}

// shiftJISReadBack is s as a save in Shift_JIS writes it and the file
// reads it back: each character of cp932LookAlikes as its look-alike.
func shiftJISReadBack(s string) string {
	return strings.Map(func(r rune) rune {
		if alike, ok := cp932LookAlikes[r]; ok {
			return alike
		}
		return r
	}, s)
}

// shiftJISField is s in Shift_JIS as CP932 writes it (see appendCP932 and
// cp932LookAlikes), or an *UnencodableError for its first character that
// has no code.
func shiftJISField(s string) ([]byte, error) {
	s = shiftJISReadBack(s)
	out, r, ok := appendCP932(make([]byte, 0, len(s)), []byte(s))
	if !ok {
		return nil, &UnencodableError{Rune: r, Encoding: "Shift_JIS"}
	}
	return out, nil
}

// sjisCharLen is how many bytes of b, from i, the Shift_JIS decoder reads
// as one character, mirroring x/text's: a lead byte takes the next byte
// with it unless that one is below 0x40 or 0x7F, which it reads again on
// its own. Splitting raw Shift_JIS by character this way never cuts a
// byte that is the second half of a character, such as the 7C ("|") in
// "ポ" (83 7C).
func sjisCharLen(b []byte, i int) int {
	if isSJISLead(b[i]) {
		if i+1 < len(b) && b[i+1] >= 0x40 && b[i+1] != 0x7f {
			return 2
		}
	}
	return 1
}

// sjisChar is what the decoder makes of one Shift_JIS character: how many
// bytes of UTF-8 it decodes to, whether Windows' encoding of them (see
// appendCP932) gives the same bytes back, and whether it is a character at
// all: one of the decoder's, or a user-defined one (F0 40 to F9 FC), which
// x/text decodes to U+FFFD.
type sjisChar struct {
	utf8Len   uint8
	roundTrip bool
	valid     bool
}

// sjisChars is sjisChar for every character: indexed by the byte for a
// one-byte one, by 0x100 + lead<<8 | trail for a two-byte one.
var sjisChars = sync.OnceValue(func() []sjisChar {
	t := make([]sjisChar, 0x100+0x10000)
	dec := japanese.ShiftJIS.NewDecoder()
	look := func(code []byte) sjisChar {
		out, err := dec.Bytes(code)
		if err != nil {
			return sjisChar{utf8Len: 3}
		}
		back, _, ok := appendCP932(nil, out)
		r, _ := utf8.DecodeRune(out)
		return sjisChar{
			utf8Len:   uint8(len(out)),
			roundTrip: ok && bytes.Equal(back, code),
			valid:     r != utf8.RuneError || len(code) == 2 && code[0] >= 0xf0 && code[0] <= 0xf9,
		}
	}
	for c := range 0x100 {
		t[c] = look([]byte{byte(c)})
	}
	eachSJISPair(func(lead, trail byte) {
		t[0x100+int(lead)<<8|int(trail)] = look([]byte{lead, trail})
	})
	return t
})

// sjisException is a character of a Shift_JIS file that Windows'
// encoding of its decoding (see appendCP932) doesn't give back as it was:
// a NEC-selected IBM extension code ("ⅰ" EE EF comes back FA 40), a
// second code of a NEC special ("㈱" FA 58 comes back 87 8A), or bytes
// that decode to no character (U+FFFD). at is where its decoded UTF-8
// starts in content, n how long that is.
type sjisException struct {
	at     int64
	n      uint8
	raw    [2]byte
	rawLen uint8
}

// sjisCheckpoint is a place in a Shift_JIS file where a character starts:
// at in its decoding, raw in its bytes.
type sjisCheckpoint struct{ at, raw int64 }

// sjisCheckpointEvery is how many bytes of decoding apart sjisCheckpoints
// are, which bounds how far sjisRawOffset walks for one offset.
const sjisCheckpointEvery = 4096

// sjisExceptionLimit is how many exceptions Open records for a file of
// rawLen bytes before it keeps a copy of the bytes instead: a record is
// 16 bytes, so the records stay within a quarter of the file's size, and
// within its size with what append over-allocates, or within 4096 (80
// KiB with what append over-allocates) for a small file, which is not
// worth a copy.
var sjisExceptionLimit = func(rawLen int) int { return max(rawLen/64, 4096) }

// sjisWalk is what walking a Shift_JIS file finds (see findSJISExceptions).
type sjisWalk struct {
	exceptions  []sjisException
	checkpoints []sjisCheckpoint
	overflow    bool  // more exceptions than the limit; exceptions is nil
	notSJIS     int64 // where in the decoding the first bytes that are no character start, or -1
	ok          bool  // the walk ended where the decoding does
}

// findSJISExceptions walks raw, a Shift_JIS file, by character as the
// decoder reads it (see sjisCharLen) and lists the characters content, its
// decoding, can't be encoded back to, up to limit of them, and a
// checkpoint every sjisCheckpointEvery bytes of content. ok is false if
// the walk doesn't end where content does, which would mean it read raw
// differently from the decoder.
func findSJISExceptions(raw []byte, contentLen, limit int) sjisWalk {
	chars := sjisChars()
	w := sjisWalk{notSJIS: -1}
	var at, next int64
	for i := 0; i < len(raw); {
		if at >= next {
			w.checkpoints = append(w.checkpoints, sjisCheckpoint{at: at, raw: int64(i)})
			next = at + sjisCheckpointEvery
		}
		c := raw[i]
		if c < utf8.RuneSelf {
			i++
			at++
			continue
		}
		n, ch := sjisCharAt(chars, raw, i)
		if !ch.valid && w.notSJIS < 0 {
			w.notSJIS = at
		}
		if !ch.roundTrip && !w.overflow {
			if len(w.exceptions) == limit {
				w.overflow, w.exceptions = true, nil
			} else {
				e := sjisException{at: at, n: ch.utf8Len, rawLen: uint8(n)}
				copy(e.raw[:], raw[i:i+n])
				w.exceptions = append(w.exceptions, e)
			}
		}
		at += int64(ch.utf8Len)
		i += n
	}
	w.ok = at == int64(contentLen)
	return w
}

// sjisRawOffset is where in raw, a Shift_JIS file, the character at
// offset at of its decoding starts, or -1 if no character starts there.
// It walks from the checkpoint before at, or from from, a place where a
// character starts, if that is nearer.
func sjisRawOffset(raw []byte, checkpoints []sjisCheckpoint, at int64, from *sjisCheckpoint) int {
	k := sort.Search(len(checkpoints), func(k int) bool { return checkpoints[k].at > at }) - 1
	if k < 0 {
		return -1
	}
	start := checkpoints[k]
	if from != nil && start.at <= from.at && from.at <= at {
		start = *from
	}
	chars := sjisChars()
	pos, i := start.at, int(start.raw)
	for pos < at && i < len(raw) {
		if c := raw[i]; c < utf8.RuneSelf {
			pos++
			i++
			continue
		}
		n, ch := sjisCharAt(chars, raw, i)
		pos += int64(ch.utf8Len)
		i += n
	}
	if pos != at {
		return -1
	}
	return i
}

// encodeSJISSpan is span, content[at:at+len(span)], in the Shift_JIS it
// was decoded from: Windows' encoding (see appendCP932), with each of
// exceptions (sorted by at) that falls inside it put back as its original
// bytes.
func encodeSJISSpan(span []byte, at int64, exceptions []sjisException) ([]byte, error) {
	i := sort.Search(len(exceptions), func(k int) bool { return exceptions[k].at >= at })
	out := make([]byte, 0, len(span))
	pos := 0
	var ok bool
	var r rune
	for ; i < len(exceptions) && exceptions[i].at < at+int64(len(span)); i++ {
		e := exceptions[i]
		start := int(e.at - at)
		if out, r, ok = appendCP932(out, span[pos:start]); !ok {
			return nil, &UnencodableError{Rune: r, Encoding: "Shift_JIS"}
		}
		out = append(out, e.raw[:e.rawLen]...)
		pos = start + int(e.n)
	}
	if out, r, ok = appendCP932(out, span[pos:]); !ok {
		return nil, &UnencodableError{Rune: r, Encoding: "Shift_JIS"}
	}
	return out, nil
}

// sjisCodesByRune is every Shift_JIS code of each character the decoder
// reads from one, a character with more than one ("ⅰ": FA 40 and EE EF)
// listing them all.
var sjisCodesByRune = sync.OnceValue(func() map[rune][][]byte {
	m := make(map[rune][][]byte)
	dec := japanese.ShiftJIS.NewDecoder()
	add := func(code []byte) {
		out, err := dec.Bytes(code)
		r, _ := utf8.DecodeRune(out)
		if err == nil && r != utf8.RuneError && utf8.RuneLen(r) == len(out) {
			m[r] = append(m[r], code)
		}
	}
	for c := range 0x100 {
		if !isSJISLead(byte(c)) {
			add([]byte{byte(c)})
		}
	}
	eachSJISPair(func(lead, trail byte) { add([]byte{lead, trail}) })
	return m
})

// sjisCodes is every Shift_JIS code of r, none if it has no code.
func sjisCodes(r rune) [][]byte {
	return sjisCodesByRune()[r]
}

// eachSJISPair calls yield with every two-byte Shift_JIS code: a lead
// byte and a trail byte from 0x40 up, but not 0x7F (see sjisCharLen).
func eachSJISPair(yield func(lead, trail byte)) {
	for lead := range 0x100 {
		if !isSJISLead(byte(lead)) {
			continue
		}
		for trail := 0x40; trail < 0x100; trail++ {
			if trail != 0x7f {
				yield(byte(lead), byte(trail))
			}
		}
	}
}

// sjisCharAt is the character of raw at i as the decoder reads it (see
// sjisCharLen): how many bytes it takes, and its entry in chars, the
// sjisChars table.
func sjisCharAt(chars []sjisChar, raw []byte, i int) (int, sjisChar) {
	n := sjisCharLen(raw, i)
	if n == 2 {
		return 2, chars[0x100+int(raw[i])<<8|int(raw[i+1])]
	}
	return 1, chars[raw[i]]
}

// isSJISLead reports whether c starts a two-byte Shift_JIS character.
func isSJISLead(c byte) bool {
	return (0x81 <= c && c < 0xa0) || (0xe0 <= c && c < 0xfd)
}
