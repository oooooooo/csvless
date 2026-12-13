//go:build race

package tui

// raceSlowdown is how many times longer a time limit is with -race,
// which slows the code down by about that much.
const raceSlowdown = 10
