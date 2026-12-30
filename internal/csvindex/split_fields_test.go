package csvindex

import (
	"math/rand/v2"
	"reflect"
	"testing"
)

// TestSplitUTF8FieldsIsSplitFields checks the two ways to split a record
// against each other, on records made of the bytes that decide where one
// is split.
func TestSplitUTF8FieldsIsSplitFields(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for _, delimiter := range []string{",", "、"} {
		pieces := []string{`"`, `"`, delimiter, delimiter, "a", "\r", "\n", " ", "\xe3", "\x80", "\x81"}
		for range 200_000 {
			var raw []byte
			for range rng.IntN(10) {
				raw = append(raw, pieces[rng.IntN(len(pieces))]...)
			}
			fields, separators := splitUTF8Fields(raw, []byte(delimiter))
			wantFields, wantSeparators := splitFields(raw, [][]byte{[]byte(delimiter)}, func(int) int { return 1 })
			if !reflect.DeepEqual(fields, wantFields) || !reflect.DeepEqual(separators, wantSeparators) {
				t.Fatalf("%q split into %q %q, want %q %q", raw, fields, separators, wantFields, wantSeparators)
			}
		}
	}
}
