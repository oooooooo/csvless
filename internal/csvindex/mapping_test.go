package csvindex

import (
	"os"
	"testing"
)

// TestUnmap_Once: what was unmapped isn't again, by a second Close say.
// Another file can be mapped at that address by then.
func TestUnmap_Once(t *testing.T) {
	f, err := os.Open(writeTemp(t, "a,b\n"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	m, err := mapFile(f)
	if err != nil {
		t.Fatal(err)
	}
	if string(m) != "a,b\n" {
		t.Errorf("mapped %q", m)
	}
	if err := m.Unmap(); err != nil || m != nil {
		t.Errorf("Unmap: %v, and the mapping is still there: %v", err, m != nil)
	}
}
