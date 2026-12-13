package testenv

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	Main(m)
}

// TestWide_ChildSkipIsNotAFailure covers a test that skips itself in the
// wide child, for example on a platform it does not apply to: Wide looked
// only for "--- PASS:" and failed the parent with "did not run".
func TestWide_ChildSkipIsNotAFailure(t *testing.T) {
	if !Wide(t) {
		return
	}
	t.Skip("skipped in the wide child")
}

// TestWide_ChildSeesWideSetting checks the child's environment itself.
func TestWide_ChildSeesWideSetting(t *testing.T) {
	if !Wide(t) {
		return
	}
	if got := os.Getenv(ambiguousEnv); got != "1" {
		t.Errorf("%s = %q in the wide child, want \"1\"", ambiguousEnv, got)
	}
}

// TestWithout_MatchesNamesLikeTheOS covers Windows, where environment
// variable names are case-insensitive: os.Getenv finds
// "runewidth_eastasian", so without has to drop it too, or the rerun
// meant to be narrow still runs wide.
func TestWithout_MatchesNamesLikeTheOS(t *testing.T) {
	env := []string{"runewidth_eastasian=1", "RUNEWIDTH_EASTASIAN=1", "PATH=/bin"}
	got := withoutOn(env, true, ambiguousEnv)
	if want := []string{"PATH=/bin"}; !slices.Equal(got, want) {
		t.Errorf("case-insensitive: without = %q, want %q", got, want)
	}
	got = withoutOn(env, false, ambiguousEnv)
	if want := []string{"runewidth_eastasian=1", "PATH=/bin"}; !slices.Equal(got, want) {
		t.Errorf("case-sensitive: without = %q, want %q", got, want)
	}
}

// TestChildArgs_ForwardsShortAndTheRemainingTimeout covers a wide child
// started with fresh arguments: it ran without -short and without a
// deadline, under different constraints than the parent was given.
func TestChildArgs_ForwardsShortAndTheRemainingTimeout(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	args := childArgs("TestX", true, deadline, true)
	if !slices.Contains(args, "-test.short") {
		t.Errorf("childArgs = %q, want -test.short", args)
	}
	i := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "-test.timeout=") })
	if i < 0 {
		t.Fatalf("childArgs = %q, want -test.timeout", args)
	}
	d, err := time.ParseDuration(strings.TrimPrefix(args[i], "-test.timeout="))
	if err != nil || d <= 0 || d > time.Minute {
		t.Errorf("timeout %q, want the time left before the parent's deadline", args[i])
	}
	args = childArgs("TestX", false, time.Time{}, false)
	for _, a := range args {
		if a == "-test.short" || strings.HasPrefix(a, "-test.timeout=") {
			t.Errorf("childArgs without -short or deadline = %q", args)
		}
	}
}

// TestChildResult_MatchesTheTopLevelTestOnly covers a child whose subtest
// skipped while the test itself passed: Wide matched "--- SKIP: TestX"
// inside "--- SKIP: TestX/optional" and skipped the parent.
func TestChildResult_MatchesTheTopLevelTestOnly(t *testing.T) {
	out := "=== RUN   TestX\n=== RUN   TestX/optional\n    --- SKIP: TestX/optional (0.00s)\n--- PASS: TestX (0.00s)\nPASS\n"
	if got := childResult(out, "TestX"); got != "PASS" {
		t.Errorf("childResult = %q, want PASS", got)
	}
	if got := childResult("--- SKIP: TestX (0.00s)\n", "TestX"); got != "SKIP" {
		t.Errorf("childResult = %q, want SKIP", got)
	}
	if got := childResult("--- PASS: TestXY (0.00s)\n", "TestX"); got != "" {
		t.Errorf("childResult = %q for another test, want \"\"", got)
	}
}
