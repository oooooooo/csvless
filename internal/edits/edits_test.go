package edits

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestOverlay_SetGet(t *testing.T) {
	o := New()
	if _, ok := o.Get(0, 0); ok {
		t.Fatal("expected no edit before Set")
	}
	o.Set(2, 1, "new value")
	v, ok := o.Get(2, 1)
	if !ok || v != "new value" {
		t.Errorf("Get(2,1) = %q, %v; want %q, true", v, ok, "new value")
	}
	if _, ok := o.Get(2, 0); ok {
		t.Error("Get(2,0) should be unaffected by an edit to a different column")
	}
}

func TestOverlay_Len(t *testing.T) {
	o := New()
	if o.Len() != 0 {
		t.Errorf("Len() = %d, want 0", o.Len())
	}
	o.Set(0, 0, "a")
	o.Set(0, 1, "b")
	o.Set(0, 0, "a-again") // overwrite, not a new entry
	if o.Len() != 2 {
		t.Errorf("Len() = %d, want 2", o.Len())
	}
}

// fakeRow is one file row as a RawSource sees it: its exact source bytes
// (raw), the terminator that followed it, and its decoded fields.
type fakeRow struct {
	raw    string
	term   string
	fields []string
}

type fakeSource struct {
	rows  []fakeRow
	delim rune
}

func (s *fakeSource) RawRow(i int) (raw, terminator []byte, ok bool) {
	if i < 0 || i >= len(s.rows) {
		return nil, nil, false
	}
	return []byte(s.rows[i].raw), []byte(s.rows[i].term), true
}

func (s *fakeSource) RowStart(i, limit int) ([]string, error) {
	if i < 0 || i >= len(s.rows) {
		return nil, fmt.Errorf("row %d out of range", i)
	}
	fields := append([]string(nil), s.rows[i].fields...)
	for j, f := range fields {
		fields[j] = f[:min(limit, len(f))]
	}
	return fields, nil
}

func (s *fakeSource) Delimiter() rune {
	if s.delim == 0 {
		return ','
	}
	return s.delim
}

func (s *fakeSource) Transcodes() bool                     { return false }
func (s *fakeSource) EncodeField(v string) ([]byte, error) { return []byte(v), nil }
func (s *fakeSource) ReadBack(v string) string             { return v }

// RawFields splits at every delimiter: no row here has one inside quotes.
func (s *fakeSource) RawFields(raw []byte) (fields, separators [][]byte) {
	d := []byte(string(s.Delimiter()))
	fields = bytes.Split(raw, d)
	for range fields[1:] {
		separators = append(separators, d)
	}
	return fields, separators
}

func TestWriteCSV_NoEdits_RoundTripsVerbatim(t *testing.T) {
	// A redundantly-quoted field, spaces, CRLF endings, and a final row with
	// no trailing newline — all things a re-serialize-everything save would
	// normalize away, and all of which a no-edit save must leave untouched.
	src := &fakeSource{rows: []fakeRow{
		{raw: "a,b", term: "\r\n", fields: []string{"a", "b"}},
		{raw: `"1"," 2 "`, term: "\r\n", fields: []string{"1", " 2 "}},
		{raw: "3,4", term: "", fields: []string{"3", "4"}},
	}}

	var buf strings.Builder
	if err := WriteCSV(&buf, src, 1, 2, New()); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}

	want := "a,b\r\n" + `"1"," 2 "` + "\r\n" + "3,4"
	if buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}

func TestWriteCSV_OnlyTheEditedCellIsWrittenAnew(t *testing.T) {
	// Both data rows are redundantly quoted. Editing a cell in the second
	// drops that cell's quotes; every other cell keeps them.
	src := &fakeSource{rows: []fakeRow{
		{raw: "a,b", term: "\n", fields: []string{"a", "b"}},
		{raw: `"1","2"`, term: "\n", fields: []string{"1", "2"}},
		{raw: `"3","4"`, term: "\n", fields: []string{"3", "4"}},
	}}

	o := New()
	o.Set(1, 0, "9") // data row 1 (file row 2), first column

	var buf strings.Builder
	if err := WriteCSV(&buf, src, 1, 2, o); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}

	want := "a,b\n" + `"1","2"` + "\n" + `9,"4"` + "\n"
	if buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}

func TestWriteCSV_EditedRowKeepsItsTerminator(t *testing.T) {
	// The edited row originally ended in CRLF; re-serializing it must not
	// force it to LF.
	src := &fakeSource{rows: []fakeRow{
		{raw: "a", term: "\r\n", fields: []string{"a"}},
		{raw: "x", term: "\r\n", fields: []string{"x"}},
	}}

	o := New()
	o.Set(0, 0, "y")

	var buf strings.Builder
	if err := WriteCSV(&buf, src, 1, 1, o); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}

	want := "a\r\ny\r\n"
	if buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}

func TestWriteCSV_QuotesEditedValueThatNeedsIt(t *testing.T) {
	src := &fakeSource{rows: []fakeRow{
		{raw: "a", term: "\n", fields: []string{"a"}},
		{raw: "x", term: "\n", fields: []string{"x"}},
	}}

	o := New()
	o.Set(0, 0, "has,a comma")

	var buf strings.Builder
	if err := WriteCSV(&buf, src, 1, 1, o); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}

	want := "a\n\"has,a comma\"\n"
	if buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}

func TestWriteCSV_NoHeader(t *testing.T) {
	src := &fakeSource{rows: []fakeRow{
		{raw: "1,2", term: "\n", fields: []string{"1", "2"}},
		{raw: "3,4", term: "\n", fields: []string{"3", "4"}},
	}}

	var buf strings.Builder
	if err := WriteCSV(&buf, src, 0, 2, New()); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}

	want := "1,2\n3,4\n"
	if buf.String() != want {
		t.Errorf("got %q, want %q (no header line)", buf.String(), want)
	}
}

func TestWriteCSV_DoesNotMutateSourceRows(t *testing.T) {
	src := &fakeSource{rows: []fakeRow{
		{raw: "a", term: "\n", fields: []string{"a"}},
		{raw: "original", term: "\n", fields: []string{"original"}},
	}}

	o := New()
	o.Set(0, 0, "edited")

	var buf strings.Builder
	if err := WriteCSV(&buf, src, 1, 1, o); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}
	if src.rows[1].fields[0] != "original" {
		t.Errorf("source row slice was mutated: %q", src.rows[1].fields[0])
	}
}

func TestOverlay_Has(t *testing.T) {
	o := New()
	if o.Has(0, 0) {
		t.Error("Has should be false before any edit")
	}
	o.Set(0, 0, "v")
	if !o.Has(0, 0) {
		t.Error("Has should be true for an edited cell")
	}
	if o.Has(0, 1) {
		t.Error("Has should be false for an untouched column")
	}
}

func TestOverlay_Delete(t *testing.T) {
	o := New()
	o.Set(1, 2, "edited")

	if !o.Delete(1, 2) {
		t.Error("Delete should report true when it drops an edit")
	}
	if _, ok := o.Get(1, 2); ok {
		t.Error("the edit should be gone after Delete")
	}
	if o.Len() != 0 {
		t.Errorf("Len() = %d after deleting the only edit, want 0", o.Len())
	}
	if o.Delete(1, 2) {
		t.Error("Delete should report false when there was nothing to drop")
	}
}

// TestWriteCSV_DeletedEditWritesOriginalRowVerbatim ties undo back to the
// minimal-diff save: undoing the only edit in a row must return that row to
// the verbatim path, not leave it re-serialized (which would still reflow its
// quoting even though nothing about it changed).
func TestWriteCSV_DeletedEditWritesOriginalRowVerbatim(t *testing.T) {
	src := &fakeSource{rows: []fakeRow{
		{raw: "a,b", term: "\n", fields: []string{"a", "b"}},
		{raw: `"1","2"`, term: "\n", fields: []string{"1", "2"}},
	}}

	o := New()
	o.Set(0, 0, "9")
	o.Delete(0, 0)

	var buf strings.Builder
	if err := WriteCSV(&buf, src, 1, 1, o); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}

	want := "a,b\n" + `"1","2"` + "\n"
	if buf.String() != want {
		t.Errorf("got %q, want %q (undone row should be verbatim again)", buf.String(), want)
	}
}

// TestOverlay_CloneIsIndependent covers what a background save reads: a
// copy taken when the save starts, so edits made while it runs neither
// race with it nor leak half-applied into the file.
func TestOverlay_CloneIsIndependent(t *testing.T) {
	o := New()
	o.Set(0, 0, "a")
	c := o.Clone()
	o.Set(0, 0, "b")
	o.Set(1, 0, "c")

	if v, _ := c.Get(0, 0); v != "a" {
		t.Errorf("clone's (0,0) = %q, want %q", v, "a")
	}
	if c.Len() != 1 {
		t.Errorf("clone's Len() = %d, want 1", c.Len())
	}
	if c.Rev() == o.Rev() {
		t.Error("clone and original report the same Rev after the original changed")
	}
}

// TestOverlay_RevChangesOnEveryEdit covers how a finished save tells
// whether edits were made after it started: only then is the overlay
// still unsaved.
func TestOverlay_RevChangesOnEveryEdit(t *testing.T) {
	o := New()
	r0 := o.Rev()
	o.Set(0, 0, "a")
	r1 := o.Rev()
	o.Delete(0, 0)
	r2 := o.Rev()
	o.Delete(0, 0) // nothing to delete
	r3 := o.Rev()

	if r0 == r1 || r1 == r2 {
		t.Errorf("Rev did not change on Set/Delete: %d, %d, %d", r0, r1, r2)
	}
	if r2 != r3 {
		t.Errorf("Rev changed on a Delete that removed nothing: %d -> %d", r2, r3)
	}
}

// TestWriteCSV_EditPastShortRowExtendsIt covers a ragged CSV whose row has
// fewer fields than the header. The grid shows the missing cells blank and
// lets them be edited, but the save only filled in fields the row already
// had, so the edit was dropped while the save reported success.
func TestWriteCSV_EditPastShortRowExtendsIt(t *testing.T) {
	src := &fakeSource{rows: []fakeRow{
		{raw: "a,b,c", term: "\n", fields: []string{"a", "b", "c"}},
		{raw: "1", term: "\n", fields: []string{"1"}},
	}}

	o := New()
	o.Set(0, 2, "z")

	var buf strings.Builder
	if err := WriteCSV(&buf, src, 1, 1, o); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}
	if want := "a,b,c\n1,,z\n"; buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}

// TestOverlay_ChangesCountsCellsThatDifferFromBase covers how many edits
// are unsaved: those whose value differs from what the last save wrote,
// plus cells restored with U after that save (the file still holds the
// edited value). base nil means nothing was saved yet.
func TestOverlay_ChangesCountsCellsThatDifferFromBase(t *testing.T) {
	base := New()
	base.Set(0, 0, "saved")
	base.Set(1, 0, "restored later")

	o := base.Clone()
	o.Set(2, 0, "new")     // added after the save
	o.Set(0, 0, "changed") // changed after the save
	o.Delete(1, 0)         // restored after the save

	if got := o.Changes(base); got != 3 {
		t.Errorf("Changes(base) = %d, want 3", got)
	}
	if got := base.Clone().Changes(base); got != 0 {
		t.Errorf("unchanged clone: Changes(base) = %d, want 0", got)
	}
	if got := o.Changes(nil); got != o.Len() {
		t.Errorf("Changes(nil) = %d, want Len() = %d", got, o.Len())
	}
}

// splitSource is fakeSource transcoding, as a Shift_JIS file does, with
// RawFields giving fields: what the bytes split into, which may disagree
// with Row.
type splitSource struct {
	fakeSource
	fields [][]byte
}

func (s *splitSource) Transcodes() bool { return true }
func (s *splitSource) RawFields([]byte) (fields, separators [][]byte) {
	return s.fields, nil
}

// TestWriteCSV_TranscodingRowItCantSplitKeepsItsCells is an edited row
// of a transcoding source whose bytes split into a different number of
// fields than the row decodes to. Writing the row anew would change the
// bytes of a cell the user didn't edit (the quotes of "q" here), so the
// save fails naming that cell, and an empty row, with no cell to keep,
// is written anew.
func TestWriteCSV_TranscodingRowItCantSplitKeepsItsCells(t *testing.T) {
	src := &splitSource{
		fakeSource: fakeSource{rows: []fakeRow{
			{raw: "h,i", term: "\n", fields: []string{"h", "i"}},
			{raw: "x,\"q\"", term: "\n", fields: []string{"x", "q"}},
		}},
		fields: [][]byte{[]byte("x,\"q\"")},
	}
	o := New()
	o.Set(0, 0, "y")
	var buf bytes.Buffer
	err := WriteCSV(&buf, src, 1, 1, o)
	var cellErr *CellError
	if !errors.As(err, &cellErr) || cellErr.Row != 1 || cellErr.Col != 1 {
		t.Fatalf("WriteCSV = %v, written %q; want a CellError for row 1, column 1", err, buf.String())
	}

	// RawFields can't split it at all (the delimiter has no code).
	src.fields = nil
	buf.Reset()
	if err := WriteCSV(&buf, src, 1, 1, o); !errors.As(err, &cellErr) || cellErr.Col != 1 {
		t.Errorf("no split: WriteCSV = %v, written %q; want a CellError for column 1", err, buf.String())
	}

	// Every cell is edited, but the separator between them is not.
	o.Set(0, 1, "r")
	buf.Reset()
	src.fields = [][]byte{[]byte("x,\"q\"")}
	if err := WriteCSV(&buf, src, 1, 1, o); err == nil {
		t.Errorf("every cell edited: WriteCSV wrote %q; want it refused", buf.String())
	}
	o.Delete(0, 1)

	src.rows[1] = fakeRow{raw: "", term: "\n"}
	src.fields = [][]byte{nil}
	buf.Reset()
	if err := WriteCSV(&buf, src, 1, 1, o); err != nil || buf.String() != "h,i\ny\n" {
		t.Errorf("empty row: WriteCSV = %v, written %q; want %q", err, buf.String(), "h,i\ny\n")
	}
}
