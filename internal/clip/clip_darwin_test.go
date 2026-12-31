package clip

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestTextIsUTF8WhateverTheLocale: pbcopy and pbpaste take the clipboard's
// text to be in the locale's encoding. Where it isn't UTF-8, such as with
// no LANG, "日本語" was copied as "Êó•Êú¨Ë™û" and pasted as "???".
func TestTextIsUTF8WhateverTheLocale(t *testing.T) {
	bin := t.TempDir()
	said := filepath.Join(bin, "said")
	const say = `echo "LC_CTYPE=$LC_CTYPE LC_ALL=${LC_ALL-unset}"`
	for name, script := range map[string]string{
		"pbcopy":  "#!/bin/sh\n/bin/cat > /dev/null\n" + say + ` > "${0%/*}/said"` + "\n",
		"pbpaste": "#!/bin/sh\n" + say + "\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("LANG", "C")
	t.Setenv("LC_CTYPE", "C")
	t.Setenv("LC_ALL", "C")
	const want = "LC_CTYPE=UTF-8 LC_ALL=unset\n"
	if err := Write(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(said); err != nil || string(got) != want {
		t.Errorf("pbcopy ran with %q, %v; want %q", got, err, want)
	}
	if got, err := Read(context.Background()); err != nil || got != want {
		t.Errorf("pbpaste ran with %q, %v; want %q", got, err, want)
	}
}
