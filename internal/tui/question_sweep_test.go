package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/oooooooo/csvless/internal/layout"
	"github.com/oooooooo/csvless/internal/testenv"
)

// questionVariant is one kind of save question, with the words it must
// show written out here rather than taken from the code that makes them.
type questionVariant struct {
	name string
	// open makes the file at path, from a fresh working directory, and
	// returns a session with the question open on it.
	open func(t *testing.T, path string) *Model
	// shown is how the question names path.
	shown       func(path string) string
	reason      string
	keys, short string // the keys on two lines, and on one
}

const (
	conflictKeys        = "o: overwrite with this session's version, c: save a copy, other: cancel"
	conflictAnywayKeys  = "o: overwrite it anyway, c: save a copy, other: cancel"
	conflictLinkedKeys  = "o: overwrite it anyway (breaks the hard link), c: save a copy, other: cancel"
	conflictShort       = "o: overwrite, c: copy, other: cancel"
	conflictLinkedShort = "o: overwrite (breaks hard link), c: copy, other: cancel"
	overwriteKeys       = "y: overwrite, other: cancel"
	overwriteLinkedKeys = "y: overwrite (breaks the hard link), other: cancel"
	overwriteLinked     = "y: overwrite (breaks hard link), other: cancel"
	failedKeys          = "w: try again, c: save a copy, other: cancel"
	failedShort         = "w: retry, c: copy, other: cancel"
	reopenKeys          = "y: reopen, n: keep this view, q: quit"
	reopenShort         = "y: reopen, n: keep, q: quit"
	reopenEditedKeys    = "y: reopen (drops 1 unsaved edit(s)), n: keep this view, q: quit"
	reopenEditedShort   = "y: reopen, dropping 1 edit(s), n: keep, q: quit"
)

func asIs(path string) string { return path }

// questionVariants are every save question there is: the one w asks
// after a refusal, for each reason and for a symlink, and the one the
// save prompt asks about an existing file, plain and with each reason;
// and the question whether to reopen a file cut short, laid out the same
// way.
// A width test runs over all of them, so a question with longer words
// than the one a fix was tried on is not left out.
func questionVariants() []questionVariant {
	conflict := func(spoil func(t *testing.T, path string)) func(t *testing.T, path string) *Model {
		return func(t *testing.T, path string) *Model {
			m := openIn(t, path)
			spoil(t, path)
			editAndAutosave(t, m, 0, 0, "a", "EDIT")
			m.handleKey(key("w"))
			return m
		}
	}
	overwrite := func(spoil func(t *testing.T, path string)) func(t *testing.T, path string) *Model {
		return func(t *testing.T, path string) *Model {
			t.Chdir(t.TempDir())
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			spoil(t, path)
			m := newTestStdinModel(t, "h\na\n")
			saveVia(m, path)
			return m
		}
	}
	changed := func(t *testing.T, path string) { replaceFile(t, path, "h\nOUTSIDE\n") }
	readOnly := func(t *testing.T, path string) {
		if err := os.Chmod(path, 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	}
	linked := func(t *testing.T, path string) { hardLink(t, path, "other.csv") }
	failing := func(t *testing.T, _ string) {
		setForTest(t, &syncFile, func(*os.File) error {
			return &os.PathError{Op: "sync", Path: "x", Err: os.ErrPermission}
		})
	}
	both := func(a, b func(*testing.T, string)) func(*testing.T, string) {
		return func(t *testing.T, path string) { a(t, path); b(t, path) }
	}
	all := both(changed, both(linked, readOnly))
	conflictVia := func(link string) func(t *testing.T, path string) *Model {
		return func(t *testing.T, path string) *Model {
			openIn(t, path) // only to make the file
			symlink(t, path, link)
			m := newTestModelOpening(t, link)
			m.width = 80
			changed(t, path)
			editAndAutosave(t, m, 0, 0, "a", "EDIT")
			m.handleKey(key("w"))
			return m
		}
	}
	via := func(link string) func(path string) string {
		return func(path string) string { return link + " → " + filepath.FromSlash(path) }
	}
	const longLink = "a-very-long-link-name-to-the-sales-file.csv"
	changedPrompt := func(after func(*testing.T, string)) func(t *testing.T, path string) *Model {
		return func(t *testing.T, path string) *Model {
			t.Chdir(t.TempDir())
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			m := newTestStdinModel(t, "h\na\n")
			runCmd(t, m, saveVia(m, path))
			changed(t, path)
			runCmd(t, m, saveVia(m, path)) // refused: changed on disk
			after(t, path)
			saveVia(m, path)
			return m
		}
	}
	nothing := func(*testing.T, string) {}
	cutShort := func(edited bool) func(t *testing.T, path string) *Model {
		return func(t *testing.T, path string) *Model {
			t.Chdir(t.TempDir())
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			writeSJIS(t, path, cutShortRows())
			m := newTestModelOpening(t, path)
			m.Init()
			cutTo(t, path, "")
			if edited {
				if cmd := edit(m, 0, 1, "name0", "z"); cmd != nil {
					runCmd(t, m, cmd)
				}
			}
			m.handleKey(key("G"))
			m.View()
			return m
		}
	}
	return []questionVariant{
		{"w: changed on disk", conflict(changed), asIs, "changed on disk", conflictKeys, conflictShort},
		{"w: read-only", conflict(readOnly), asIs, "read-only", conflictAnywayKeys, conflictShort},
		{"w: hard-linked", conflict(linked), asIs, "hard-linked", conflictLinkedKeys, conflictLinkedShort},
		{"w: changed and read-only", conflict(both(changed, readOnly)), asIs, "changed on disk, read-only", conflictAnywayKeys, conflictShort},
		{"w: changed and hard-linked", conflict(both(changed, linked)), asIs, "changed on disk, hard-linked", conflictLinkedKeys, conflictLinkedShort},
		{"w: read-only and hard-linked", conflict(both(linked, readOnly)), asIs, "read-only, hard-linked", conflictLinkedKeys, conflictLinkedShort},
		{"w: all three", conflict(all), asIs, "changed on disk, read-only, hard-linked", conflictLinkedKeys, conflictLinkedShort},
		{"w: symlink", conflictVia("link.csv"), via("link.csv"), "changed on disk", conflictKeys, conflictShort},
		{"w: symlink with a long name", conflictVia(longLink), via(longLink), "changed on disk", conflictKeys, conflictShort},
		{"w: save failed", conflict(failing), asIs, "save failed, permission denied", failedKeys, failedShort},
		{"prompt: file exists", overwrite(nothing), asIs, "file exists", overwriteKeys, overwriteKeys},
		{"prompt: read-only", overwrite(readOnly), asIs, "read-only", overwriteKeys, overwriteKeys},
		{"prompt: hard-linked", overwrite(linked), asIs, "hard-linked", overwriteLinkedKeys, overwriteLinked},
		{"prompt: read-only and hard-linked", overwrite(func(t *testing.T, path string) { linked(t, path); readOnly(t, path) }),
			asIs, "read-only, hard-linked", overwriteLinkedKeys, overwriteLinked},
		{"prompt: changed on disk", changedPrompt(nothing), asIs, "changed on disk", overwriteKeys, overwriteKeys},
		{"prompt: changed on disk and read-only", changedPrompt(readOnly), asIs, "changed on disk, read-only", overwriteKeys, overwriteKeys},
		{"prompt: symlink", func(t *testing.T, path string) *Model {
			m := overwrite(nothing)(t, path)
			symlink(t, path, longLink)
			m.mode = modeNormal
			saveVia(m, longLink)
			return m
		}, via(longLink), "file exists", overwriteKeys, overwriteKeys},
		{"reopen: cut short", cutShort(false), asIs, "cut short by another program", reopenKeys, reopenShort},
		{"reopen: cut short, edited", cutShort(true), asIs, "cut short by another program", reopenEditedKeys, reopenEditedShort},
	}
}

// questionPaths are the paths a question is tried with: a bare name; short; long
// enough to be cut; with a file name too long to keep beside the reason;
// and in full-width characters, two cells each.
var questionPaths = []string{
	"sales-2026.csv",
	"data/sales-2026.csv",
	filepath.Join(strings.Repeat("a-very-long-directory-name/", 4), "sales-2026.csv"),
	filepath.Join("dir", "quarterly-sales-report-for-the-whole-company-2026.csv"),
	filepath.Join("売上データ", "四半期ごとの売上報告書.csv"),
}

// openQuestion opens v on path, failing t unless the question is open.
func openQuestion(t *testing.T, v questionVariant, path string) *Model {
	t.Helper()
	m := v.open(t, path)
	m.width, m.height = 80, 24
	m.noticeCut() // the cut was found drawing the screen, after the last key
	if m.mode != modeConfirmConflict && m.mode != modeConfirmOverwrite && m.mode != modeConfirmReopen {
		t.Fatalf("no question is open (mode %v): %s", m.mode, m.statusMsg)
	}
	return m
}

// resize gives m a terminal of width by height, as the terminal would.
func resize(m *Model, width, height int) {
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
}

// TestQuestion_EveryKindAndPathAt80Columns is each question at 80
// columns: on two lines, the reason and the whole path, then the keys;
// on one line (a screen too low for two), the keys whole after the file
// name. The one-line form was fixed for the overwrite question alone,
// and the conflict question's longer keys still cut the file name.
func TestQuestion_EveryKindAndPathAt80Columns(t *testing.T) {
	short, long := questionPaths[0], questionPaths[2]
	for _, v := range questionVariants() {
		t.Run(v.name, func(t *testing.T) {
			m := openQuestion(t, v, short)
			reason, keys := questionLines(t, m)
			if want := v.reason + ": " + v.shown(short); strings.TrimRight(reason, " ") != want {
				t.Errorf("reason line = %q, want %q", reason, want)
			}
			if strings.TrimRight(keys, " ") != v.keys {
				t.Errorf("keys line = %q, want %q", keys, v.keys)
			}
		})
		t.Run(v.name+"/one line", func(t *testing.T) {
			m := openQuestion(t, v, long)
			resize(m, 80, 3)
			lines := strings.Split(m.View().Content, "\n")
			last := strings.TrimRight(stripANSI(lines[len(lines)-1]), " ")
			if want := filepath.Base(long) + " — " + v.short; !strings.HasSuffix(last, want) {
				t.Errorf("line = %q, want it to end %q", last, want)
			}
		})
	}
}

// TestQuestion_EverySizeKeepsWhatFits sweeps every question and path
// over terminal widths and heights, with and without -border, and checks
// what each screen must keep: no question line wider than the terminal, as many
// lines as with no question, and of the reason, the file name and the
// keys, everything there is room for, the file name before the reason
// and the keys before both. The two-line form was only tried at 80
// columns, and below 76 it cut its keys; with a reason as wide as the
// screen it lost the file name.
func TestQuestion_EverySizeKeepsWhatFits(t *testing.T) { sweepQuestions(t) }

// TestQuestion_EverySizeKeepsWhatFitsWide is the sweep with ambiguous
// characters ("…", "→") two cells wide.
func TestQuestion_EverySizeKeepsWhatFitsWide(t *testing.T) {
	if !testenv.Wide(t) {
		return
	}
	sweepQuestions(t)
}

func sweepQuestions(t *testing.T) {
	for _, v := range questionVariants() {
		for _, path := range questionPaths {
			for _, border := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/border=%v", v.name, path, border), func(t *testing.T) {
					m := openQuestion(t, v, path)
					m.border = border
					failures := 0
					for height := 1; height <= 9 && failures < 5; height++ {
						for width := 1; width <= 160 && failures < 5; width++ {
							if msg := checkQuestionScreen(m, v, path, width, height); msg != "" {
								t.Errorf("%dx%d: %s", width, height, msg)
								failures++
							}
						}
					}
				})
			}
		}
	}
}

// checkQuestionScreen draws m at width by height and says what is wrong
// with its question, or "".
func checkQuestionScreen(m *Model, v questionVariant, path string, width, height int) string {
	mode := m.mode
	resize(m, width, height)
	m.mode = modeNormal
	want := len(strings.Split(m.View().Content, "\n"))
	m.mode = mode
	lines := strings.Split(m.View().Content, "\n")
	if len(lines) != want {
		return fmt.Sprintf("the screen is %d lines, want %d as with no question", len(lines), want)
	}
	shown, base := v.shown(path), filepath.Base(path)
	label := v.reason + ": "
	labelled := label + shown
	baseRoom := layout.Width(base) + layout.Width("…")
	// fileRoom is what the file needs beside the reason: all of it, or
	// its name after "…".
	fileRoom := min(layout.Width(shown), baseRoom)
	// Two lines whenever the grid keeps a row: below the header, the
	// footer's own line and -border's three lines.
	gridRows := height - 2
	gridRows -= m.borderLines()
	for i, l := range lines {
		if w := ansi.StringWidth(l); w > width {
			return fmt.Sprintf("line %d is %d wide: %q", i, w, stripANSI(l))
		}
	}
	if gridRows > 1 {
		first := strings.TrimRight(stripANSI(lines[len(lines)-2]), " ")
		keys := strings.TrimRight(stripANSI(lines[len(lines)-1]), " ")
		switch {
		case width >= layout.Width(labelled) && first != labelled:
			return fmt.Sprintf("first line = %q, want %q", first, labelled)
		case width >= layout.Width(label)+fileRoom && (!strings.HasPrefix(first, label) || !strings.HasSuffix(first, base)):
			return fmt.Sprintf("first line = %q, want the reason and the file name %q", first, base)
		case width >= baseRoom && !strings.HasSuffix(first, base):
			return fmt.Sprintf("first line = %q, want the file name %q kept", first, base)
		case width >= layout.Width(v.keys) && keys != v.keys:
			return fmt.Sprintf("keys line = %q, want %q", keys, v.keys)
		case width < layout.Width(v.keys) && width >= layout.Width(v.short) && keys != v.short:
			return fmt.Sprintf("keys line = %q, want %q", keys, v.short)
		}
		return ""
	}
	line := strings.TrimRight(stripANSI(lines[len(lines)-1]), " ")
	tail := " — " + v.short
	switch {
	case width >= layout.Width(labelled+tail) && line != labelled+tail:
		return fmt.Sprintf("line = %q, want %q", line, labelled+tail)
	case width >= layout.Width(label)+fileRoom+layout.Width(tail) && (!strings.HasPrefix(line, label) || !strings.HasSuffix(line, base+tail)):
		return fmt.Sprintf("line = %q, want the reason, then the file name and %q", line, tail)
	case width >= baseRoom+layout.Width(tail) && !strings.HasSuffix(line, base+tail):
		return fmt.Sprintf("line = %q, want it to end %q", line, base+tail)
	case width >= layout.Width(v.short) && !strings.HasSuffix(line, v.short):
		return fmt.Sprintf("line = %q, want the keys %q kept", line, v.short)
	}
	return ""
}
