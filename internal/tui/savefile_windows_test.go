package tui

import "testing"

// TestDirOf_DriveRelative covers "C:data.csv", in drive C's current
// directory: its directory came out as "C", a directory named C in the
// working directory.
func TestDirOf_DriveRelative(t *testing.T) {
	for path, want := range map[string]string{
		`C:data.csv`:      `C:`,
		`C:\data.csv`:     `C:\`,
		`C:\dir\data.csv`: `C:\dir`,
		`dir\..\data.csv`: `dir\..`,
		`data.csv`:        `.`,
	} {
		if got := dirOf(path); got != want {
			t.Errorf("dirOf(%q) = %q, want %q", path, got, want)
		}
	}
}
