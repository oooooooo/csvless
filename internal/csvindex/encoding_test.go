package csvindex

import (
	"bytes"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding/japanese"
)

func encodeShiftJIS(t *testing.T, s string) []byte {
	t.Helper()
	out, err := japanese.ShiftJIS.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("encoding fixture to Shift_JIS: %v", err)
	}
	return out
}

func TestResolveEncoding_AutoDetectsValidUTF8Unchanged(t *testing.T) {
	raw := []byte("name,age\nあいう,30\n")
	content, resolved, err := resolveEncoding(raw, EncodingAuto)
	if err != nil {
		t.Fatalf("resolveEncoding: %v", err)
	}
	if resolved != EncodingUTF8 {
		t.Errorf("resolved = %v, want EncodingUTF8", resolved)
	}
	// Valid UTF-8 should pass through untouched, not merely equal.
	if &content[0] != &raw[0] {
		t.Error("valid UTF-8 content was copied instead of passed through unchanged")
	}
}

func TestResolveEncoding_AutoDetectsAndDecodesShiftJIS(t *testing.T) {
	want := "name,age\nあいう,30\n" // "あいう" in the age example
	raw := encodeShiftJIS(t, want)

	content, resolved, err := resolveEncoding(raw, EncodingAuto)
	if err != nil {
		t.Fatalf("resolveEncoding: %v", err)
	}
	if resolved != EncodingShiftJIS {
		t.Errorf("resolved = %v, want EncodingShiftJIS", resolved)
	}
	if string(content) != want {
		t.Errorf("decoded content = %q, want %q", content, want)
	}
}

func TestResolveEncoding_ForcedUTF8SkipsDetection(t *testing.T) {
	raw := []byte("a,b\n1,2\n")
	content, resolved, err := resolveEncoding(raw, EncodingUTF8)
	if err != nil {
		t.Fatalf("resolveEncoding: %v", err)
	}
	if resolved != EncodingUTF8 {
		t.Errorf("resolved = %v, want EncodingUTF8", resolved)
	}
	if !bytes.Equal(content, raw) {
		t.Errorf("content = %q, want unchanged %q", content, raw)
	}
}

func TestResolveEncoding_ForcedShiftJISDecodes(t *testing.T) {
	want := "日本語,test\n" // "日本語,test\n"
	raw := encodeShiftJIS(t, want)

	content, resolved, err := resolveEncoding(raw, EncodingShiftJIS)
	if err != nil {
		t.Fatalf("resolveEncoding: %v", err)
	}
	if resolved != EncodingShiftJIS {
		t.Errorf("resolved = %v, want EncodingShiftJIS", resolved)
	}
	if string(content) != want {
		t.Errorf("decoded content = %q, want %q", content, want)
	}
}

// TestResolveEncoding_AutoOnlySniffsALeadingSample is a regression test
// for a real perf bug: EncodingAuto used to run unicode/utf8.Valid over
// the *entire* file, which for a real multi-GB CSV (this project's own
// gbizinfo sample data) meant Open() took ~2.2 seconds instead of the
// ~500µs the mmap design otherwise guarantees, entirely inside that one
// validity check.
//
// Proved deterministically rather than by timing: the content is valid
// UTF-8 only within the first encodingSniffBytes, and deliberately
// invalid (a lone, never-valid continuation byte, 0x80) everywhere after
// that. If resolveEncoding looked past the sample at all, it would see
// that invalid tail and (wrongly) fall back to a Shift_JIS decode; getting
// EncodingUTF8 back here is only possible if detection never inspected
// anything past the sniffed prefix.
func TestResolveEncoding_AutoOnlySniffsALeadingSample(t *testing.T) {
	raw := append([]byte("name,age\nalice,30\n"), bytes.Repeat([]byte{' '}, encodingSniffBytes)...)
	raw = append(raw, bytes.Repeat([]byte{0x80}, 4096)...)

	content, resolved, err := resolveEncoding(raw, EncodingAuto)
	if err != nil {
		t.Fatalf("resolveEncoding: %v", err)
	}
	if resolved != EncodingUTF8 {
		t.Errorf("resolved = %v, want EncodingUTF8 (detection must never have looked past the sniffed sample)", resolved)
	}
	if &content[0] != &raw[0] {
		t.Error("valid UTF-8 content was copied instead of passed through unchanged")
	}
}

// TestUTF8SamplePrefix_NeverSplitsARune guards utf8SamplePrefix against
// the false-negative this project's own encoding-detection regression fix
// depends on not reintroducing: a naive byte-count truncation that lands
// mid-rune would make unicode/utf8.Valid report invalid UTF-8 even though
// the untruncated content is entirely valid, wrongly routing a genuine
// UTF-8 file down the (expensive, and wrong) Shift_JIS path.
func TestUTF8SamplePrefix_NeverSplitsARune(t *testing.T) {
	s := "aあ" // 'a' (1 byte) + 'あ' (3 bytes in UTF-8)
	b := []byte(s)

	// Cut right in the middle of "あ"'s 3-byte encoding.
	got := utf8SamplePrefix(b, 2)

	if !utf8.Valid(got) {
		t.Errorf("utf8SamplePrefix(%q, 2) = %q, not valid UTF-8 (should have backed off the partial rune)", s, got)
	}
	if string(got) != "a" {
		t.Errorf("utf8SamplePrefix(%q, 2) = %q, want %q (just the complete rune before the cut)", s, got, "a")
	}
}

func TestUTF8SamplePrefix_NIsPastEndReturnsWholeSlice(t *testing.T) {
	b := []byte("short")
	if got := utf8SamplePrefix(b, 1000); string(got) != "short" {
		t.Errorf("utf8SamplePrefix with n > len(b) = %q, want the whole slice unchanged", got)
	}
}
