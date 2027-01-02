package csvindex

import (
	"bufio"
	"io"
	"os"
	"strings"
)

// OpenWith is the flags csvless needs to read path, which a save of f just
// wrote, as f is read, or "" if it detects that by itself. An edit can take
// away what f was told by: the only other ';' of a small file, or the only
// bytes that weren't UTF-8 among its first ones. Nothing is said of a file
// opened with the flag: its user knows of it.
func (f *File) OpenWith(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	head, err := io.ReadAll(io.LimitReader(file, SniffBytes))
	if err != nil {
		return ""
	}
	var flags []string
	if d := f.Delimiter(); f.opts.Delimiter == 0 && f.rowsToSniff() {
		saved := head
		if bom := f.Preamble(); len(saved) >= len(bom) {
			saved = saved[len(bom):]
		}
		if f.SniffDelimiter(saved) != d {
			name := "'" + string(d) + "'"
			if d == '\t' {
				name = "tab"
			}
			flags = append(flags, "-d "+name)
		}
	}
	if name := flagOf(f.encoding); f.opts.Encoding == EncodingAuto && name != "" && detectedEncoding(head) != f.encoding {
		// ASCII is the same in both.
		if _, err := file.Seek(0, io.SeekStart); err == nil && !asciiThroughout(file) {
			flags = append(flags, "-encoding="+name)
		}
	}
	return strings.Join(flags, " ")
}

// rowsToSniff reports whether f has anything a delimiter can be told by: a
// file of one column is read the same with any.
func (f *File) rowsToSniff() bool {
	for i := range min(f.RowCount(), SniffLines) {
		if row, err := f.RowStart(i, 1); err == nil && len(row) > 1 {
			return true
		}
	}
	return false
}

func flagOf(enc Encoding) string {
	switch enc {
	case EncodingUTF8:
		return "utf8"
	case EncodingShiftJIS:
		return "sjis"
	}
	return ""
}

// detectedEncoding is the encoding Open detects a file that starts with head
// in.
func detectedEncoding(head []byte) Encoding {
	enc, _, err := detectUTF16(head, EncodingAuto)
	if err != nil || enc != EncodingAuto {
		return enc
	}
	raw, hadBOM := trimBOM(head)
	if hadBOM {
		return EncodingUTF8
	}
	_, enc, err = resolveEncoding(raw[:min(len(raw), encodingSniffBytes+4)], EncodingAuto)
	if err != nil {
		return EncodingAuto
	}
	return enc
}

func asciiThroughout(r io.Reader) bool {
	for br := bufio.NewReader(r); ; {
		b, err := br.ReadByte()
		if err != nil {
			return err == io.EOF
		}
		if b >= 0x80 || b == 0 {
			return false
		}
	}
}
