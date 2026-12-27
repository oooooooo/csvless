package xlsxindex

import "testing"

func TestKindOfNumber(t *testing.T) {
	for s, want := range map[string]cellKind{
		"58": valueCell, "-58": valueCell, "0": valueCell,
		"0.58": decimalCell, ".58": decimalCell, "-.58": decimalCell, "-0.58": decimalCell, "1E-3": decimalCell,
	} {
		if got := kindOfNumber(s); got != want {
			t.Errorf("kindOfNumber(%q) = %d, want %d", s, got, want)
		}
	}
}

func TestSharedString_Escapes(t *testing.T) {
	for s, want := range map[string]string{
		"_x0031_": "1", "a_x000D_b": "a\rb", "_x005F_x0031_": "_x0031_", "_x31_": "_x31_", "_x3042_": "あ",
	} {
		if got := (sharedString{T: s}).String(); got != want {
			t.Errorf("%q reads %q, want %q", s, got, want)
		}
	}
	if got := (sharedString{R: []string{"_x00", "31_"}}).String(); got != "1" {
		t.Errorf("an escape across parts reads %q, want 1", got)
	}
}
