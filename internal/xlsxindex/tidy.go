package xlsxindex

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// tidySheet gives xf sheet i as tidied, before it reads it. A sheet of more
// than 16 MiB, which excelize keeps in a file of its own, is left as it is.
func (wb *Workbook) tidySheet(xf *excelize.File, i int) error {
	zr, err := wb.src.archive()
	if err != nil {
		return err
	}
	part, err := sheetPart(zr, wb.names[i])
	if err != nil {
		return nil //nolint:nilerr // excelize says what is wrong with it
	}
	wb.mu.Lock()
	wb.parts[i] = part
	wb.mu.Unlock()
	if data, _ := xf.Pkg.Load(part); data != nil {
		if data, ok := data.([]byte); ok {
			xf.Pkg.Store(part, tidied(data))
		}
	}
	return nil
}

// tidied is a sheet's XML with everything left out or turned round in its
// references put right, for excelize to read: it takes a cell without one
// after a gap for the column of its number in the row, where it lists the
// rows otherwise, and a merged range for the cell its reference names first.
// It is never what is written to a file.
func tidied(data []byte) []byte {
	return withReferences(withMergesInOrder(data))
}

func withMergesInOrder(data []byte) []byte {
	rows := bytes.LastIndex(data, []byte("sheetData"))
	if rows < 0 {
		return data
	}
	s := &tagScanner{data: data, at: rows}
	var changes []change
	for {
		t, ok := s.next()
		if !ok {
			return changed(data, changes)
		}
		if !t.opens || localName(t.name) != "mergeCell" {
			continue
		}
		tag := data[t.start:t.end]
		ref, _ := attrOf(tag, "ref")
		if r, ok := parseRange(ref); ok {
			if sorted := (gridCell{r.c1, r.r1}).String() + ":" + (gridCell{r.c2, r.r2}).String(); strings.Contains(ref, ":") && ref != sorted {
				changes = append(changes, change{t.start, t.end, strings.Replace(string(tag), ref, sorted, 1)})
			}
		}
	}
}

func withReferences(data []byte) []byte {
	if !mayLackReferences(data) {
		return data
	}
	s := &tagScanner{data: data}
	prefix := ""
	for {
		t, ok := s.next()
		if !ok || localName(t.name) == "sheetData" && t.ends {
			return data
		}
		if localName(t.name) == "sheetData" {
			prefix = strings.TrimSuffix(t.name, "sheetData")
			break
		}
	}
	var changes []change
	add := func(t xmlTag, r string) {
		at := t.start + len("<"+t.name)
		changes = append(changes, change{at, at, ` r="` + r + `"`})
	}
	for row := 0; ; {
		t, ok := s.next()
		if !ok {
			return data
		}
		if !t.opens {
			return changed(data, changes)
		}
		if t.name != prefix+"row" {
			return data
		}
		n := row + 1
		if r, ok := attrOf(data[t.start:t.end], "r"); ok {
			var err error
			if n, err = strconv.Atoi(r); err != nil || n <= row {
				return data // see errUnclear
			}
		} else {
			add(t, strconv.Itoa(n))
		}
		row = n
		for col := 0; !t.ends; {
			c, ok := s.next()
			if !ok {
				return data
			}
			if !c.opens {
				break
			}
			if c.name == prefix+"c" {
				col++
				if r, ok := attrOf(data[c.start:c.end], "r"); !ok {
					add(c, gridCell{col, row}.String())
				} else if ref := parseRef(r); ref.kind != cellRef || ref.row != row || ref.col < col {
					return data
				} else {
					col = ref.col
				}
			}
			if _, ok := s.end(c); !ok {
				return data
			}
		}
	}
}

// mayLackReferences reports whether a sheet may have rows or cells without
// one. Most programs write all of them, and write them first, which takes no
// more than counting to see.
func mayLackReferences(data []byte) bool {
	if bytes.Contains(data, []byte(":sheetData")) {
		return true
	}
	for _, name := range []string{"<row", "<c"} {
		for _, next := range []string{">", "/", "\n", "\r", "\t"} {
			if bytes.Contains(data, []byte(name+next)) {
				return true
			}
		}
		if bytes.Count(data, []byte(name+" ")) != bytes.Count(data, []byte(name+` r="`)) {
			return true
		}
	}
	return false
}

func changed(data []byte, changes []change) []byte {
	if len(changes) == 0 {
		return data
	}
	var out bytes.Buffer
	_ = writeChanged(&out, data, changes) // a Buffer's Write never fails
	return out.Bytes()
}
