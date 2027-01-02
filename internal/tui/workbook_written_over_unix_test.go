//go:build unix

package tui

import (
	"os"
	"strings"
	"testing"
)

// TestWrittenOver_Workbook: a workbook can't be reopened in the session, so
// the footer says to quit, and the edits are still there if that is by a
// signal.
func TestWrittenOver_Workbook(t *testing.T) {
	m := newTestWorkbookModel(t, map[string][][]string{"S": {{"h"}, {"a"}}}, []string{"S"})
	other := newTestWorkbookModel(t, map[string][][]string{"S": {{"h"}, {"b"}, {"c"}}}, []string{"S"})
	resize(m, 100, 10)
	typeCell(t, m, "EDIT")
	now := readFile(t, other.savePath)
	if err := os.WriteFile(m.savePath, []byte(now), 0o600); err != nil {
		t.Fatal(err)
	}
	pressSave(t, m, "w")
	want := "test.xlsx: not saved: changed by another program since it was opened — quit and open it again"
	if got := lastLine(m); got != want {
		t.Errorf("the footer is %q, want %q", got, want)
	}
	if got := readFile(t, m.savePath); got != now {
		t.Error("the file isn't the other program's any more")
	}
	said := endUnasked(m)
	if got := readFile(t, m.savePath+".edits"); got != "cell,value\nA2,EDIT\n" || !strings.Contains(said, ".edits") {
		t.Errorf("the edits kept are %q (%s)", got, said)
	}
}
