package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/oooooooo/csvless/internal/csvindex"
)

// consoleChildEnv marks a process a console test started: this test binary,
// run as csvless or as its $EDITOR.
const consoleChildEnv = "CSVLESS_CONSOLE_CHILD"

// console is a pseudo console (the one a terminal such as Windows Terminal
// makes) and the command running in it.
type console struct {
	t       *testing.T
	pc      windows.Handle
	in      *os.File
	process windows.Handle

	mu  sync.Mutex
	out strings.Builder
}

// startConsole runs a command line of cmd.exe's in a new 80x8 console, in
// dir.
func startConsole(t *testing.T, dir, commandLine string) *console {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var inR, inW, outR, outW windows.Handle
	check(windows.CreatePipe(&inR, &inW, nil, 0))
	check(windows.CreatePipe(&outR, &outW, nil, 0))
	c := &console{t: t, in: os.NewFile(uintptr(inW), "console input")}
	check(windows.CreatePseudoConsole(windows.Coord{X: 80, Y: 8}, inR, outW, 0, &c.pc))
	// The console has its own copies.
	check(windows.CloseHandle(inR))
	check(windows.CloseHandle(outW))
	out := os.NewFile(uintptr(outR), "console output")
	read := make(chan struct{})
	go func() {
		defer close(read)
		b := make([]byte, 4096)
		for {
			n, err := out.Read(b)
			c.mu.Lock()
			c.out.Write(b[:n])
			c.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()

	attrs, err := windows.NewProcThreadAttributeList(1)
	check(err)
	defer attrs.Delete()
	// The attribute is the handle itself, not a pointer to it.
	check(attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&c.pc)), unsafe.Sizeof(c.pc)))
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	// Without this the child gets this process's standard handles.
	si.Flags = windows.STARTF_USESTDHANDLES
	line, err := windows.UTF16PtrFromString(`cmd.exe /s /c "` + commandLine + `"`)
	check(err)
	dirPtr, err := windows.UTF16PtrFromString(dir)
	check(err)
	var pi windows.ProcessInformation
	check(windows.CreateProcess(nil, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, dirPtr, &si.StartupInfo, &pi))
	_ = windows.CloseHandle(pi.Thread)
	c.process = pi.Process
	t.Cleanup(func() {
		windows.ClosePseudoConsole(c.pc) // ends what still runs in it
		<-read
		_ = c.in.Close()
		_ = out.Close()
		_ = windows.CloseHandle(c.process)
	})
	return c
}

// output is what the console has drawn so far.
func (c *console) output() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.String()
}

// after does something and waits for the console to draw want after it.
func (c *console) after(do func(), want string) {
	c.t.Helper()
	from := len(c.output())
	do()
	c.draws(from, want)
}

// draws waits for the console to draw want past the first from bytes.
func (c *console) draws(from int, want string) {
	c.t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if strings.Contains(c.output()[from:], want) {
			return
		}
	}
	c.t.Fatalf("%q was not drawn; drawn: %q", want, c.output()[from:])
}

func (c *console) typeKeys(keys string) {
	c.t.Helper()
	if _, err := c.in.WriteString(keys); err != nil {
		c.t.Fatal(err)
	}
}

// ends waits for the command to end by itself.
func (c *console) ends() {
	c.t.Helper()
	if w, _ := windows.WaitForSingleObject(c.process, 10_000); w != windows.WAIT_OBJECT_0 {
		c.t.Fatal("csvless is still running 10 s after it was told to quit")
	}
	var code uint32
	if err := windows.GetExitCodeProcess(c.process, &code); err != nil || code != 0 {
		c.t.Fatalf("exit code %d, %v; drawn: %q", code, err, c.output())
	}
}

// startPiped starts "type data.csv | csvless" and waits for its first
// screen.
func startPiped(t *testing.T) *console {
	return startChild(t, `type data.csv | %s`, "piped")
}

// startChild starts csvless, in the place of %s in a command line of
// cmd.exe's, in a folder with data.csv.
func startChild(t *testing.T, commandLine, mode string) *console {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "data.csv"), []byte("name,city\naa,Tokyo\nbb,Osaka\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	t.Setenv(consoleChildEnv, mode)
	// By its name alone: EDITOR is split at spaces, and its folder may have
	// one.
	t.Setenv("PATH", filepath.Dir(program)+";"+os.Getenv("PATH"))
	t.Setenv("EDITOR", filepath.Base(program)+" -test.run=TestConsoleEditor")
	c := startConsole(t, dir, fmt.Sprintf(commandLine, `"`+program+`" -test.run=TestConsoleChild`))
	c.draws(0, "[H]")
	return c
}

// TestConsoleChild is csvless in the console tests.
func TestConsoleChild(t *testing.T) {
	var err error
	switch os.Getenv(consoleChildEnv) {
	case "piped":
		err = runStdin(context.Background(), false, false, false, false, false, csvindex.Options{})
	case "file":
		err = runFile(context.Background(), "data.csv", false, false, false, false, false, csvindex.Options{})
	default:
		t.Skip("run by the console tests")
	}
	if err != nil {
		t.Fatal(err)
	}
}

// TestConsoleEditor is $EDITOR in the console tests: it asks for a line and
// makes it the cell.
func TestConsoleEditor(t *testing.T) {
	if os.Getenv(consoleChildEnv) == "" {
		t.Skip("run by the console tests")
	}
	fmt.Print("cell?")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	path := os.Args[len(os.Args)-1]
	if err := os.WriteFile(path, []byte("<"+strings.TrimSpace(line)+">\n"), 0o666); err != nil {
		t.Fatal(err)
	}
}

// TestConsole_QuitEnds: with its input redirected, csvless went on running
// after q until another key was pressed.
func TestConsole_QuitEnds(t *testing.T) {
	t.Run("piped", func(t *testing.T) {
		c := startPiped(t)
		c.typeKeys("q")
		c.ends()
	})
	t.Run("file, input from a file", func(t *testing.T) {
		c := startChild(t, `%s < data.csv`, "file")
		c.typeKeys("q")
		c.ends()
	})
	t.Run("file", func(t *testing.T) {
		c := startChild(t, `%s`, "file")
		c.typeKeys("q")
		c.ends()
	})
}

// TestConsole_PipedResize: a new size of the window was never noticed with
// piped input, which left the footer cut and rows missing.
func TestConsole_PipedResize(t *testing.T) {
	c := startPiped(t)
	c.after(func() {
		if err := windows.ResizePseudoConsole(c.pc, windows.Coord{X: 50, Y: 6}); err != nil {
			t.Fatal(err)
		}
	}, "[H]")
	c.typeKeys("q")
	c.ends()
}

// TestConsole_PipedEditor: with piped input, the keys typed into $EDITOR
// went to csvless, and the cell came back empty.
func TestConsole_PipedEditor(t *testing.T) {
	c := startPiped(t)
	c.after(func() { c.typeKeys("v") }, "cell?")
	c.after(func() { c.typeKeys("hello\r") }, "<hello>")
	c.after(func() { c.typeKeys("q") }, "unsaved")
	c.typeKeys("y")
	c.ends()
}
