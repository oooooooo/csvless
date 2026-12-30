package tui

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// pressAndWait presses k and delivers what it started, if anything.
func pressAndWait(m *Model, k tea.KeyPressMsg) {
	if _, cmd := m.Update(k); cmd != nil {
		m.Update(cmd())
	}
}

// TestTooManyRows_SortIsRefused: row numbers past what a rowOrder holds
// wrapped (#63).
func TestTooManyRows_SortIsRefused(t *testing.T) {
	m := newTestModel(t, "n\n3\n1\n2\n")
	waitIndexed(t, m)
	m.maxOrderRows = 2
	resize(m, 80, 6)
	pressAndWait(m, key("s"))
	want := []string{"n", "3", "1", "2", ""}
	got := screenLines(m)
	if !slices.Equal(got[:5], want) || !strings.Contains(got[5], "too many rows to sort") {
		t.Errorf("screen = %q, want %q and the refusal", got, want)
	}
}

// TestTooManyRows_FilterIsRefused: before a pattern is typed for nothing.
func TestTooManyRows_FilterIsRefused(t *testing.T) {
	m := newTestModel(t, "n\n3\n1\n2\n")
	waitIndexed(t, m)
	m.maxOrderRows = 2
	resize(m, 80, 6)
	pressAndWait(m, key("&"))
	want := []string{"n", "3", "1", "2", ""}
	got := screenLines(m)
	if !slices.Equal(got[:5], want) || !strings.Contains(got[5], "too many rows to filter") {
		t.Errorf("screen = %q, want %q and the refusal", got, want)
	}
	if m.View().Cursor != nil {
		t.Error("a prompt's cursor is drawn")
	}
}

// TestTooManyRows_TheLimitItselfIsAllowed: the header isn't one of the
// rows counted.
func TestTooManyRows_TheLimitItselfIsAllowed(t *testing.T) {
	for _, tc := range []struct {
		name          string
		open          func(*testing.T, string) *Model
		content       string
		sorted, found []string // the screen's lines above the footer
	}{
		{"header", newTestModel, "n\n3\n1\n2\n", []string{"▲", "1", "2", "3", ""}, []string{"n", "2", "", "", ""}},
		{"no header", newTestModelNoHeader, "3\n1\n2\n", []string{"col…▲", "1", "2", "3", ""}, []string{"col 1", "2", "", "", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, limit := range []int64{2, 3} {
				m := tc.open(t, tc.content)
				waitIndexed(t, m)
				m.maxOrderRows = limit
				resize(m, 80, 6)
				pressAndWait(m, key("s"))
				if got := screenLines(m)[:5]; slices.Equal(got, tc.sorted) != (limit == 3) {
					t.Errorf("limit %d, after s: %q", limit, got)
				}

				m = tc.open(t, tc.content)
				waitIndexed(t, m)
				m.maxOrderRows = limit
				resize(m, 80, 6)
				m.Update(key("&"))
				m.Update(key("2"))
				pressAndWait(m, keyEnter())
				if got := screenLines(m)[:5]; slices.Equal(got, tc.found) != (limit == 3) {
					t.Errorf("limit %d, after &2: %q", limit, got)
				}
			}
		})
	}
}

// TestTooManyRows_OtherKeysGoOn: a refusal leaves nothing running, and
// goes with the next key. Search and the column profile need no rowOrder.
func TestTooManyRows_OtherKeysGoOn(t *testing.T) {
	for _, k := range []string{"s", "&"} {
		m := newTestModel(t, "n\n3\n1\n2\n")
		waitIndexed(t, m)
		m.maxOrderRows = 2
		m.Update(key(k))
		m.Update(key("/"))
		m.Update(key("2"))
		pressAndWait(m, keyEnter())
		screen := strings.Join(screenLines(m), "\n")
		if m.row != 2 || strings.Contains(screen, "too many") || strings.Contains(screen, "sorting") || strings.Contains(screen, "filtering") {
			t.Errorf("%s, then /2: row %d, screen:\n%s", k, m.row, screen)
		}
		pressAndWait(m, key("S"))
		if screen := strings.Join(screenLines(m), "\n"); !strings.Contains(screen, "sum") {
			t.Errorf("%s, then S: no profile:\n%s", k, screen)
		}
	}
}

// TestTooManyRows_EachFileOnItsOwn: the file on screen is the one counted.
func TestTooManyRows_EachFileOnItsOwn(t *testing.T) {
	_, m := newTestFilesModel(t, "n\n3\n1\n2\n", "n\n2\n1\n")
	m.maxOrderRows = 2
	resize(m, 80, 6)
	pressAndWait(m, key("s"))
	if got := screenLines(m); !strings.Contains(got[5], "too many rows to sort") {
		t.Fatalf("first file: %q", got)
	}
	m.Update(key(":"))
	m.Update(key("n"))
	pressAndWait(m, key("s"))
	if got := screenLines(m); !slices.Equal(got[:3], []string{"▲", "1", "2"}) {
		t.Errorf("second file isn't sorted: %q", got)
	}
}

// TestTooManyRows_RefusalIsSeen: at 40 columns and any height, with and
// without the border, and over a column profile.
func TestTooManyRows_RefusalIsSeen(t *testing.T) {
	for k, want := range map[string]string{"s": "too many rows to sort", "&": "too many rows to filter"} {
		for _, profile := range []bool{false, true} {
			m := newTestModel(t, "n\n3\n1\n2\n")
			waitIndexed(t, m)
			m.maxOrderRows = 2
			if profile {
				pressAndWait(m, key("S"))
				if m.sumCol < 0 {
					t.Fatal("S showed no profile")
				}
			}
			m.Update(key(k))
			for _, m.border = range []bool{false, true} {
				for height := 1; height <= 10; height++ {
					resize(m, 40, height)
					lines := screenLines(m)
					if last := lines[len(lines)-1]; len(lines) != height || !strings.Contains(last, want) {
						t.Errorf("%s, profile %v, border %v, height %d: %q", k, profile, m.border, height, lines)
					}
				}
			}
		}
	}
}

// TestTooManyRows_RealLimit: the last row of the most rows allowed is
// found by its number, and there is no number for one more.
func TestTooManyRows_RealLimit(t *testing.T) {
	if got := newTestModel(t, "n\n1\n").maxOrderRows; got != 1<<32 {
		t.Fatalf("limit = %d, want 1<<32", got)
	}
	if strconv.IntSize < 64 {
		t.Skip("no file here has that many rows")
	}
	last := int64(maxOrderRows - 1)
	order := rowOrder{filter: []uint32{0, uint32(last)}, sort: []uint32{1, 0}}
	if got := int64(order.at(0)); got != last {
		t.Errorf("last row = %d, want %d", got, last)
	}
}
