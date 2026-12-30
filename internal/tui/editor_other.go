//go:build !windows

package tui

import "strings"

// defaultEditor is vi, present on essentially every Unix system and
// consistent with this project's vi-style keymap.
func defaultEditor() string { return "vi" }

// splitEditor splits an $EDITOR value at white space (not a full shell
// parse: quoted spaces in a path aren't supported).
func splitEditor(spec string) []string { return strings.Fields(spec) }
