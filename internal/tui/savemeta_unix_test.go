//go:build !windows

package tui

import (
	"os"
	"syscall"
	"testing"
)

// TestSave_KeepsTheGroup covers a file shared through a group the user
// is in but that isn't their own: the renamed temp file belonged to the
// user's own group, so the group the file was shared with lost access
// and the user's own group gained it. (The chown was written but never
// ran: the stat it read the group from was asserted to the wrong type.)
func TestSave_KeepsTheGroup(t *testing.T) {
	groups, err := os.Getgroups()
	if err != nil {
		t.Skip(err)
	}
	gid := -1
	for _, g := range groups {
		if g != os.Getgid() {
			gid = g
			break
		}
	}
	if gid < 0 {
		t.Skip("the user is in no group but their own")
	}
	path, m := newTestModelAt(t, "test.csv", "h\na\n")
	if err := os.Chown(path, -1, gid); err != nil {
		t.Skip(err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	_, save := m.Update(editorFinishedMsg{row: 0, col: 0, original: "a", value: "EDIT"})
	runCmd(t, m, save)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := int(info.Sys().(*syscall.Stat_t).Gid); got != gid {
		t.Errorf("group after save = %d, want %d", got, gid)
	}
	if got := info.Mode().Perm(); got != 0o640 {
		t.Errorf("mode after save = %o, want 0640", got)
	}
}
