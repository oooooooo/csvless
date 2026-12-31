package tui

import tea "charm.land/bubbletea/v2"

// suspend does nothing: Windows has no way to stop a program and go back
// to the shell.
func suspend() tea.Cmd { return nil }
