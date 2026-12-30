package tui

import (
	"os"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// openMoved opens t.csv with an index that keeps some rows' places only,
// and then has another program write over its first rows in place: as many
// rows and bytes, but the second row starts elsewhere.
func openMoved(t *testing.T) *Model {
	t.Helper()
	t.Chdir(t.TempDir())
	content := "id,name\nabc,def\nx,yzzzz\n" + strings.Repeat("1,row\n", 5000)
	writeSJIS(t, "t.csv", content)
	m := openWithOptions(t, "t.csv", csvindex.Options{Delimiter: ',', MaxRows: 1024}, false)
	m.Init()
	cutTo(t, "t.csv", strings.Replace(content, "abc,def\nx,", "abc\ndef,x,", 1))
	return m
}

// TestMovedRows_AsksToReopen: rows whose places aren't kept can't be found
// once another program has moved the rows around them. They left the
// screen and every search without a word.
func TestMovedRows_AsksToReopen(t *testing.T) {
	m := openMoved(t)
	m.View()
	deliverCutNotice(t, m)
	resize(m, 80, 10)
	want := "changed by another program: t.csv\ny: reopen, n: keep this view, q: quit"
	if got := strings.Join(screenLines(m), "\n"); !strings.HasSuffix(got, want) {
		t.Fatalf("the screen doesn't ask %q:\n%s", want, got)
	}
	m.handleKey(key("n"))
	lines := screenLines(m)
	if last := lines[len(lines)-1]; !strings.Contains(last, "t.csv was changed: ") || !strings.Contains(last, " rows not shown") {
		t.Errorf("after n, the footer is %q", last)
	}
	m.handleKey(key("G"))
	if got := strings.Join(screenLines(m), "\n"); !strings.Contains(got, "1     row") {
		t.Errorf("the last rows, not moved, aren't shown:\n%s", got)
	}
}

// TestMovedRows_YReopens shows the rows as they are now.
func TestMovedRows_YReopens(t *testing.T) {
	m := openMoved(t)
	m.View()
	deliverCutNotice(t, m)
	m.handleKey(key("y"))
	waitIndexed(t, m)
	if got := strings.Join(screenLines(m), "\n"); !strings.Contains(got, "def x    yzzzz") {
		t.Errorf("not the rows there are now:\n%s", got)
	}
}

// TestMovedRows_NoSaveOfAnEdit: a copy of the file with the edit would
// have it in another row.
func TestMovedRows_NoSaveOfAnEdit(t *testing.T) {
	m := openMoved(t)
	m.overlay.Set(0, 1, "NEW")
	msg := m.startSave("copy.csv")().(saveResultMsg)
	if msg.err == nil || !strings.Contains(msg.err.Error(), "changed by another program") {
		t.Errorf("saved with %v, want it refused", msg.err)
	}
	if b, err := os.ReadFile("copy.csv"); err == nil {
		t.Errorf("a copy is there: %.40q", b)
	}
}
