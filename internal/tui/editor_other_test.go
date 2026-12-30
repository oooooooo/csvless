//go:build !windows

package tui

import "testing"

func TestEditorCommand_FallsBackToVi(t *testing.T) {
	name, args := editorCommand("")
	if name != "vi" || len(args) != 0 {
		t.Errorf("editorCommand(\"\") = %q, %v; want \"vi\", []", name, args)
	}
}
