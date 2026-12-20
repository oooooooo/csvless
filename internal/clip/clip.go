// Package clip copies to and pastes from the system clipboard under a
// context, so a clipboard that never answers can be given up on.
//
// atotto/clipboard, which csvless used directly, runs the helper program
// (wl-copy, xclip, pbcopy, ...) and waits for it with no way to stop: a
// helper that never returned held up the screen, and q and SIGTERM with it
// (issue #3). Neovim, Helix and micro wait the same way (Helix's has
// "TODO: add timer?"). Here the helper is chosen as atotto chooses it,
// with Neovim's and Helix's changes, and killed, with any child it
// started, when the context ends. On Windows, where atotto calls the
// Win32 API, calls run one at a time instead (see clip_windows.go).
package clip

// TimeoutError is the error of a call whose context's deadline passed
// before the helper finished. The helper was killed.
type TimeoutError struct {
	Helper string // the helper's program name, such as "wl-copy"
}

func (e *TimeoutError) Error() string {
	return e.Helper + " did not finish in time"
}
