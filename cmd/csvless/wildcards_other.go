//go:build !windows

package main

// expandWildcards leaves args alone: the shell has expanded them.
func expandWildcards(args []string) ([]string, error) { return args, nil }
