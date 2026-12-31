package csvindex

import "testing"

func TestConvertCommand(t *testing.T) {
	for _, tc := range []struct {
		goos string
		from Encoding
		path string
		want string
	}{
		{"linux", EncodingUTF16LE, "a.csv", "iconv -f UTF-16LE -t UTF-8 a.csv > utf8.csv"},
		{"darwin", encodingUTF32BE, "x/a b.csv", "iconv -f UTF-32BE -t UTF-8 'x/a b.csv' > utf8.csv"},
		{"windows", EncodingUTF16LE, `C:\x\a.csv`, `gc C:\x\a.csv -Encoding Unicode | Set-Content utf8.csv -Encoding utf8`},
		{"windows", EncodingUTF16BE, "it's.csv", "gc 'it''s.csv' -Encoding BigEndianUnicode | Set-Content utf8.csv -Encoding utf8"},
		{"windows", encodingUTF32LE, "utf8.csv", "gc utf8.csv -Encoding UTF32 | Set-Content new.csv -Encoding utf8"},
	} {
		if got := convertCommand(tc.goos, tc.from, tc.path); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.goos, got, tc.want)
		}
	}
}
