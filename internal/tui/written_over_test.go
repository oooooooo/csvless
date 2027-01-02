package tui

import (
	"os"
	"strings"
	"testing"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// TestWrittenOver_NoSaveOfRowsMoved covers another program writing other
// rows over the open file in place, as cp and a shell's > do. The session
// reads its rows from there, so what it saved was neither version: pieces of
// the new rows, cut where the old ones ended.
func TestWrittenOver_NoSaveOfRowsMoved(t *testing.T) {
	const was = "id,name\n1,aa\n2,bb\n3,cc\n"
	for name, now := range map[string]string{
		"longer rows":            "id,name\n0,zero-long\n1,aa\n2,bb\n3,cc\n4,dd\n",
		"one more of as long":    "id,name\n0,zz\n1,aa\n2,bb\n3,cc\n",
		"as long, other breaks":  "id,name\n1,a\n22,bb\n3,cc\n",
		"CRLF":                   "id,name\r\n1,aa\r\n2,bb\r\n3,cc\r\n",
		"rows in another order":  "id,name\n3,cc\n1,aa\n2,bb\n",
		"a last row that is cut": "id,name\n1,aa\n2,bb\n3,ccccc",
	} {
		for _, at := range []string{"save", "question"} { // when the file changes
			t.Run(name+"/"+at, func(t *testing.T) {
				t.Chdir(t.TempDir())
				writeSJIS(t, "t.csv", was)
				m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
				m.Init()
				resize(m, 80, 10)
				m.overlay.Set(1, 1, "NEW")
				m.dirty = true
				save := []string{"w"}
				if at == "question" {
					later := m.file.OpenedInfo().ModTime().Add(2e9)
					if err := os.Chtimes("t.csv", later, later); err != nil {
						t.Fatal(err)
					}
					pressSave(t, m, "w")
					save = []string{"w", "o"}
				}
				cutTo(t, "t.csv", now)
				pressSave(t, m, save...)
				if got := readFile(t, "t.csv"); got != now {
					t.Errorf("the file is %q, want the other program's %q", got, now)
				}
				want := "changed by another program: t.csv\ny: reopen (drops 1 unsaved edit(s)), n: keep this view, q: quit"
				if got := strings.Join(screenLines(m), "\n"); !strings.HasSuffix(got, want) {
					t.Errorf("the screen doesn't ask %q:\n%s", want, got)
				}
				m.Update(key("n"))
				if msg := m.startSave("copy.csv")().(saveResultMsg); msg.err == nil || !strings.Contains(msg.err.Error(), "changed by another program") {
					t.Errorf("a copy is saved with %v, want it refused", msg.err)
				}
				if b, err := os.ReadFile("copy.csv"); err == nil {
					t.Errorf("a copy is there: %q", b)
				}
			})
		}
	}
}

// TestWrittenOver_RowsWhereTheyWere: the session's version can still be
// saved where its rows are all in place.
func TestWrittenOver_RowsWhereTheyWere(t *testing.T) {
	const was = "id,name\n1,aa\n2,bb\n3,cc\n"
	for name, now := range map[string]string{"touched": was, "rows added": was + "4,dd\n"} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeSJIS(t, "t.csv", was)
			m := openWithOptions(t, "t.csv", csvindex.Options{}, false)
			m.Init()
			resize(m, 80, 10)
			m.overlay.Set(1, 1, "NEW")
			m.dirty = true
			cutTo(t, "t.csv", now)
			later := m.file.OpenedInfo().ModTime().Add(2e9)
			if err := os.Chtimes("t.csv", later, later); err != nil {
				t.Fatal(err)
			}
			pressSave(t, m, "w")
			pressSave(t, m, "w", "o")
			if got, want := readFile(t, "t.csv"), "id,name\n1,aa\n2,NEW\n3,cc\n"; got != want {
				t.Errorf("the file is %q, want %q", got, want)
			}
		})
	}
}
