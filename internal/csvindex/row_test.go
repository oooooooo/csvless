package csvindex

import (
	"reflect"
	"testing"
)

func TestFields_Simple(t *testing.T) {
	data := []byte("a,b,c\n1,2,3\n")
	rows := Scan(data)

	got, err := Fields(data, rows[0], ',')
	if err != nil {
		t.Fatalf("Fields: %v", err)
	}
	want := []string{"a", "b", "c"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Fields = %v, want %v", got, want)
	}
}

func TestFields_QuotedWithEmbeddedNewlineAndEscapedQuote(t *testing.T) {
	data := []byte("\"a,b\nc\",\"He said \"\"hi\"\"\"\n")
	rows := Scan(data)
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}

	got, err := Fields(data, rows[0], ',')
	if err != nil {
		t.Fatalf("Fields: %v", err)
	}
	want := []string{"a,b\nc", `He said "hi"`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Fields = %v, want %v", got, want)
	}
}

func TestFields_BlankRow(t *testing.T) {
	data := []byte("a,b\n\n1,2\n")
	rows := Scan(data)

	got, err := Fields(data, rows[1], ',')
	if err != nil {
		t.Fatalf("Fields: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("Fields = %v, want empty", got)
	}
}

func TestField_MatchesFieldsForEveryColumn(t *testing.T) {
	// Field is a hand-rolled fast path for exactly one column; the
	// simplest way to trust it is to check it agrees with the
	// already-trusted Fields (via encoding/csv) on every column of a
	// battery of rows covering plain fields, quoting, escaped quotes,
	// embedded commas/newlines, empty fields (leading, middle, trailing),
	// and a blank row.
	rows := []string{
		`a,b,c`,
		`1,2,3`,
		`"a,b",c,"d""e"`,
		`"multi
line",plain,"another
multi"`,
		`,mid,`,
		`only`,
		``,
		`"trailing quoted"`,
		`a,,c`,
	}
	data := []byte{}
	var spans []Row
	for _, r := range rows {
		start := len(data)
		data = append(data, []byte(r)...)
		spans = append(spans, newRow(int64(start), int64(len(r))))
		data = append(data, '\n')
	}

	for ri, span := range spans {
		want, err := Fields(data, span, ',')
		if err != nil {
			t.Fatalf("row %d: Fields: %v", ri, err)
		}
		for col := 0; col < len(want)+1; col++ {
			got, ok := Field(data, span, col, ',')
			wantOK := col < len(want)
			if ok != wantOK {
				t.Errorf("row %d col %d: Field ok=%v, want %v", ri, col, ok, wantOK)
				continue
			}
			if ok && got != want[col] {
				t.Errorf("row %d col %d: Field = %q, want %q (Fields = %v)", ri, col, got, want[col], want)
			}
		}
	}
}

func TestField_NegativeColumnIsNotOK(t *testing.T) {
	data := []byte("a,b\n")
	rows := Scan(data)
	if _, ok := Field(data, rows[0], -1, ','); ok {
		t.Error("Field with a negative column should report ok=false")
	}
}

func TestFieldBytes_MatchesField(t *testing.T) {
	rows := []string{
		`a,b,c`,
		`"a,b",c,"d""e"`,
		`,mid,`,
		`only`,
		``,
		`"trailing quoted"`,
	}
	data := []byte{}
	var spans []Row
	for _, r := range rows {
		start := len(data)
		data = append(data, []byte(r)...)
		spans = append(spans, newRow(int64(start), int64(len(r))))
		data = append(data, '\n')
	}

	for ri, span := range spans {
		for col := range 5 {
			want, wantOK := Field(data, span, col, ',')
			got, gotOK := FieldBytes(data, span, col, ',')
			if gotOK != wantOK {
				t.Errorf("row %d col %d: FieldBytes ok=%v, want %v", ri, col, gotOK, wantOK)
				continue
			}
			if gotOK && string(got) != want {
				t.Errorf("row %d col %d: FieldBytes = %q, want %q", ri, col, got, want)
			}
		}
	}
}

func TestFieldsFunc_MatchesFields(t *testing.T) {
	rows := []string{
		`a,b,c`,
		`"a,b",c,"d""e"`,
		`,mid,`,
		`only`,
		``,
		`"trailing quoted"`,
	}
	data := []byte{}
	var spans []Row
	for _, r := range rows {
		start := len(data)
		data = append(data, []byte(r)...)
		spans = append(spans, newRow(int64(start), int64(len(r))))
		data = append(data, '\n')
	}

	for ri, span := range spans {
		want, err := Fields(data, span, ',')
		if err != nil {
			t.Fatalf("row %d: Fields: %v", ri, err)
		}
		got := []string{}
		FieldsFunc(data, span, ',', func(_ int, value []byte) bool {
			got = append(got, string(value))
			return true
		})
		if !reflect.DeepEqual(got, want) {
			t.Errorf("row %d: FieldsFunc = %v, want %v", ri, got, want)
		}
	}
}

func TestFieldsFunc_StopsEarly(t *testing.T) {
	data := []byte("a,b,c,d\n")
	row := Scan(data)[0]
	var visited []int
	FieldsFunc(data, row, ',', func(col int, _ []byte) bool {
		visited = append(visited, col)
		return col < 1
	})
	if want := []int{0, 1}; !reflect.DeepEqual(visited, want) {
		t.Errorf("visited = %v, want %v", visited, want)
	}
}
