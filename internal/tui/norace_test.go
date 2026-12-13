//go:build !race

package tui

// raceSlowdown is how many times longer a time limit is with -race (see
// race_test.go).
const raceSlowdown = 1
