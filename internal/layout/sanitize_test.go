package layout

import (
	"strings"
	"testing"
	"time"
)

func TestSanitize_ReplacesNewlines(t *testing.T) {
	got := Sanitize("a,b\nc")
	if got != "a,b c" {
		t.Errorf("got %q, want %q", got, "a,b c")
	}
}

func TestSanitize_ReplacesCRLF(t *testing.T) {
	got := Sanitize("a\r\nb")
	if got != "a b" {
		t.Errorf("got %q, want %q", got, "a b")
	}
}

func TestSanitize_ReplacesTabs(t *testing.T) {
	got := Sanitize("a\tb")
	if got != "a b" {
		t.Errorf("got %q, want %q", got, "a b")
	}
}

func TestSanitize_LeavesPlainTextAlone(t *testing.T) {
	got := Sanitize("plain text, nothing odd")
	if got != "plain text, nothing odd" {
		t.Errorf("got %q, want unchanged", got)
	}
}

func TestSanitize_NeverContainsNewlineAfterward(t *testing.T) {
	for _, s := range []string{"a\nb", "a\r\nb\r\nc", "\n\n\n", "a\tb\nc\rd"} {
		got := Sanitize(s)
		for _, r := range got {
			if r == '\n' || r == '\r' {
				t.Fatalf("Sanitize(%q) = %q still contains a line break", s, got)
			}
		}
	}
}

func TestPrepareCell_ShortStringUnaffected(t *testing.T) {
	got := PrepareCell("hello\nworld", 40)
	if got != "hello world" {
		t.Errorf("got %q, want %q", got, "hello world")
	}
}

func TestPrepareCell_HugeCellStaysFast(t *testing.T) {
	huge := strings.Repeat("日本語のテスト、\n", 100000)
	start := time.Now()
	got := PrepareCell(huge, 40)
	elapsed := time.Since(start)

	if Width(got) > 400 { // generous upper bound; real content is short
		t.Errorf("PrepareCell result too long: width %d", Width(got))
	}
	for _, r := range got {
		if r == '\n' || r == '\r' {
			t.Fatalf("PrepareCell(%q...) still contains a line break", got[:20])
		}
	}
	if elapsed > 50*time.Millisecond {
		t.Errorf("PrepareCell on an 800KB cell took %v, want it bounded by maxWidth, not length", elapsed)
	}
}
