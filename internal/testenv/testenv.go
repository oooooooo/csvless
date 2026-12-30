// Package testenv lets tests pin how wide East Asian Ambiguous characters
// ("…", "─", "▲") are, which RUNEWIDTH_EASTASIAN decides once per process:
// both internal/layout and the renderer (charmbracelet/x/ansi) read it at
// package initialization, before any test code can change it.
package testenv

import (
	"errors"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	ambiguousEnv = "RUNEWIDTH_EASTASIAN"
	// childEnv marks a process this package started, so it neither
	// restarts itself nor reruns a test it is already running.
	childEnv = "CSVLESS_TESTENV_CHILD"
)

// Main runs the package's tests with ambiguous characters 1 cell wide,
// the width their expectations are written for. When the developer's
// environment sets RUNEWIDTH_EASTASIAN, the test binary reruns itself
// with the variable removed and exits with the rerun's status.
func Main(m *testing.M) {
	if os.Getenv(childEnv) == "" && os.Getenv(ambiguousEnv) != "" {
		cmd := Command(os.Args[1:]...)
		cmd.Env = append(without(os.Environ(), ambiguousEnv), childEnv+"=narrow")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		os.Exit(exitCode(cmd.Run()))
	}
	os.Exit(m.Run())
}

// Command runs the test program itself with args, by its full path: under
// "go test" os.Args[0] can be relative, which Windows refuses to run.
func Command(args ...string) *exec.Cmd {
	program, err := os.Executable()
	if err != nil {
		program = os.Args[0]
	}
	return exec.Command(program, args...)
}

// Wide reports whether the calling test runs with ambiguous characters
// 2 cells wide. When it does not, Wide reruns that test alone in a child
// process with RUNEWIDTH_EASTASIAN=1, fails t if the child fails, and
// returns false; the test then returns without checking anything itself.
//
//	if !testenv.Wide(t) {
//		return
//	}
func Wide(t *testing.T) bool {
	t.Helper()
	if os.Getenv(childEnv) == "wide" {
		return true
	}
	if strings.Contains(t.Name(), "/") {
		t.Fatalf("testenv.Wide must be called from a top-level test, not %s", t.Name())
	}
	deadline, hasDeadline := t.Deadline()
	cmd := Command(childArgs(t.Name(), testing.Short(), deadline, hasDeadline)...)
	cmd.Env = append(without(os.Environ(), ambiguousEnv, childEnv), ambiguousEnv+"=1", childEnv+"=wide")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s failed with %s=1: %v\n%s", t.Name(), ambiguousEnv, err, out)
	}
	switch childResult(string(out), t.Name()) {
	case "PASS":
	case "SKIP":
		t.Skipf("skipped with %s=1:\n%s", ambiguousEnv, out)
	default:
		t.Fatalf("%s did not run with %s=1:\n%s", t.Name(), ambiguousEnv, out)
	}
	return false
}

// childArgs runs the test named alone, verbosely so childResult can read
// its outcome, under the parent's -short and within the time the parent
// has left.
func childArgs(name string, short bool, deadline time.Time, hasDeadline bool) []string {
	args := []string{"-test.run=^" + regexp.QuoteMeta(name) + "$", "-test.count=1", "-test.v"}
	if short {
		args = append(args, "-test.short")
	}
	if hasDeadline {
		args = append(args, "-test.timeout="+max(time.Until(deadline), time.Second).String())
	}
	return args
}

// childResult is the outcome ("PASS", "SKIP", "FAIL") the verbose output
// out reports for the top-level test name, or "" when it reports none; a
// subtest's line ("--- SKIP: name/sub") is not the test's own.
func childResult(out, name string) string {
	for line := range strings.Lines(out) {
		for _, result := range []string{"PASS", "SKIP", "FAIL"} {
			if strings.HasPrefix(line, "--- "+result+": "+name+" (") {
				return result
			}
		}
	}
	return ""
}

// without returns env minus the variables named, matching names the way
// this OS does: case-insensitively on Windows.
func without(env []string, names ...string) []string {
	return withoutOn(env, runtime.GOOS == "windows", names...)
}

func withoutOn(env []string, foldCase bool, names ...string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.ContainsFunc(names, func(n string) bool {
			return name == n || foldCase && strings.EqualFold(name, n)
		}) {
			out = append(out, kv)
		}
	}
	return out
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode()
	}
	return 1
}
