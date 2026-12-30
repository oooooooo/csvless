package main

import (
	"errors"
	"io/fs"
	"slices"
	"strings"

	"golang.org/x/sys/windows"
)

// expandWildcards replaces each argument whose last part has a * or ? with
// the files it matches, as less does: Windows's shells leave that to the
// program. Windows does the matching, so case is ignored and "[" is itself
// (filepath.Glob minds case and gives "[" a meaning). Matching nothing is
// an error, as for a file that isn't there.
func expandWildcards(args []string) ([]string, error) {
	var out []string
	for _, arg := range args {
		dir := arg[:strings.LastIndexAny(arg, `\/:`)+1]
		if !strings.ContainsAny(arg[len(dir):], "*?") {
			out = append(out, arg)
			continue
		}
		names, err := matching(arg)
		if err != nil {
			return nil, &fs.PathError{Op: "open", Path: arg, Err: err}
		}
		for _, name := range names {
			out = append(out, dir+name)
		}
	}
	return out, nil
}

// matching is the names Windows finds for pattern, sorted: NTFS sorts them
// itself, FAT doesn't.
func matching(pattern string) ([]string, error) {
	p, err := windows.UTF16PtrFromString(pattern)
	if err != nil {
		return nil, err
	}
	var data windows.Win32finddata
	h, err := windows.FindFirstFile(p, &data)
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.FindClose(h) }()
	var names []string
	for ; err == nil; err = windows.FindNextFile(h, &data) {
		if name := windows.UTF16ToString(data.FileName[:]); name != "." && name != ".." {
			names = append(names, name)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	if len(names) == 0 { // "*" in an empty folder
		return nil, windows.ERROR_FILE_NOT_FOUND
	}
	slices.SortFunc(names, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	return names, nil
}
