package csvindex

import (
	"testing"

	"golang.org/x/sys/windows"
)

// TestCreateCopy_IsPrivate covers a temp folder others can read: the copy
// holds all of a file they may not.
func TestCreateCopy_IsPrivate(t *testing.T) {
	temp := t.TempDir()
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(temp, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMP", temp)
	f, err := createCopy()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	got, err := windows.GetNamedSecurityInfo(f.Name(), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if want := "D:P(A;;FA;;;OW)"; got.String() != want {
		t.Errorf("ACL of the copy = %s, want %s", got, want)
	}
}
