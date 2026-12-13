package layout

import (
	"testing"

	"github.com/oooooooo/csvless/internal/testenv"
)

// TestMain runs this package's tests with ambiguous characters such as
// "…" 1 cell wide, whatever RUNEWIDTH_EASTASIAN the developer has set;
// tests of the 2-cell layout opt in with testenv.Wide.
func TestMain(m *testing.M) {
	testenv.Main(m)
}
