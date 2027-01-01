package csvindex

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestConvertCommand(t *testing.T) {
	for _, tc := range []struct {
		goos string
		from Encoding
		path string
		want string
	}{
		{"linux", EncodingUTF16LE, "a.csv", "iconv -f UTF-16LE -t UTF-8 a.csv > utf8.csv"},
		{"darwin", encodingUTF32BE, "x/a b.csv", "iconv -f UTF-32BE -t UTF-8 'x/a b.csv' > utf8.csv"},
		{"windows", EncodingUTF16LE, `C:\x\a.csv`, `gc -Lit C:\x\a.csv -Raw -En Unicode | Set-Content utf8.csv -NoN -En utf8`},
		{"windows", EncodingUTF16BE, "it's.csv", "gc -Lit 'it''s.csv' -Raw -En BigEndianUnicode | Set-Content utf8.csv -NoN -En utf8"},
	} {
		if got := convertCommand(tc.goos, tc.from, tc.path, "utf8.csv"); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.goos, got, tc.want)
		}
	}
}

// TestConvertCommand_KeepsEveryFile runs the command where files of the
// names it could write are: a shell empties what it writes to first, the
// source itself if that is it by another name.
func TestConvertCommand_KeepsEveryFile(t *testing.T) {
	const text = "a,\x00\n\"b\nc\",日本\r\n"
	utf16 := string(encodeAll(text))
	dir := t.TempDir()
	t.Chdir(dir)
	for _, name := range []string{"utf8.csv", "report1.csv", "report[1].csv"} {
		if err := os.WriteFile(name, []byte(utf16), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i, path := range []string{"utf8.csv", "./utf8.csv", filepath.Join(dir, "utf8.csv"), "report[1].csv"} {
		command := ConvertCommand(EncodingUTF16LE, path)
		shell, needs := []string{"sh", "-c", command}, "iconv"
		if runtime.GOOS == "windows" {
			shell, needs = []string{"powershell.exe", "-NoProfile", "-Command", command}, "powershell.exe"
		}
		if _, err := exec.LookPath(needs); err != nil {
			t.Skip(err)
		}
		if out, err := exec.Command(shell[0], shell[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", command, err, out)
		}
		files, _ := filepath.Glob("utf8*.csv")
		if len(files) != i+2 {
			t.Fatalf("%s: the files are %q", command, files)
		}
		converted := 0
		for _, name := range files {
			switch got, _ := os.ReadFile(name); {
			case name == "utf8.csv" && string(got) != utf16:
				t.Fatalf("%s: the source holds %q", command, got)
			case strings.TrimPrefix(string(got), "\ufeff") == text:
				converted++
			}
		}
		if converted != i+1 {
			t.Errorf("%s: %d files converted, want %d", command, converted, i+1)
		}
	}
}

func encodeAll(s string) []byte {
	raw, _ := encodeUTF16([]byte(s), EncodingUTF16LE)
	return raw
}
