package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// TestView_ComposesHalfwidthVoicedKanaOutsideTheGrid covers text that
// reaches the frame without going through a grid cell: here the file name
// in the footer. The renderer, which csvless runs at grapheme width, joins
// "ﾃﾞ" into one cluster it counts as 1 cell while terminals draw it in 2,
// so a footer naming "ﾃﾞｰﾀ.csv" put every later update on its line one
// cell short. The precomposed "デ" is 2 cells to everyone.
func TestView_ComposesHalfwidthVoicedKanaOutsideTheGrid(t *testing.T) {
	_, m := newTestModelAt(t, "ﾃﾞｰﾀ.csv", "a,b\n1,2\n")
	got := m.View().Content
	if strings.ContainsRune(got, 'ﾞ') {
		t.Errorf("frame still holds a halfwidth voiced mark: %q", ansi.Strip(got))
	}
	if !strings.Contains(got, "デｰﾀ.csv") {
		t.Errorf("frame does not show the composed file name: %q", ansi.Strip(got))
	}
}
