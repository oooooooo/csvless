// Package memory tells how much more memory csvless can take before the
// system kills it for it.
package memory

import (
	"bytes"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// Available is how many bytes csvless can still take: memory not in use,
// what the kernel can empty of file contents, and free swap, as qsv counts
// it, and no more than any cgroup csvless is in leaves (a container, a
// systemd unit). known is false where that can't be told.
//
// Version 1 cgroups are not read; nor is a limit on addresses (ulimit -v),
// nor the cgroups below the one mounted where only a part of the tree is.
func Available() (free uint64, known bool) { return available("/proc", "/sys/fs/cgroup") }

func available(proc, cgroups string) (free uint64, known bool) {
	info := fields(filepath.Join(proc, "meminfo"))
	free, known = info["MemAvailable:"]
	if !known {
		return 0, false
	}
	free <<= 10
	swap := info["SwapFree:"] << 10

	// A limit holds for all cgroups below it, so each one up to the root
	// counts: a unit's own is often "max" where its slice's isn't.
	own, _ := os.ReadFile(filepath.Join(proc, "self/cgroup"))
	for line := range strings.Lines(string(own)) {
		group, ok := strings.CutPrefix(strings.TrimSpace(line), "0::")
		if !ok {
			continue
		}
		for {
			ram, swapLeft := groupLeaves(filepath.Join(cgroups, group))
			free, swap = min(free, ram), min(swap, swapLeft)
			if group == "/" || group == "." {
				break
			}
			group = path.Dir(group)
		}
	}
	return free + swap, true
}

// groupLeaves is the memory and the swap the cgroup at dir leaves its
// programs, math.MaxUint64 where it doesn't limit them. File contents count
// as in use there until the limit is reached, and are emptied then; shared
// memory, a tmpfs's files among it, can't be.
func groupLeaves(dir string) (ram, swap uint64) {
	left := func(name string, canEmpty uint64) uint64 {
		limit, limited := number(dir, name+".max")
		used, known := number(dir, name+".current")
		if !limited || !known && limit > 0 {
			return math.MaxUint64
		}
		return less(limit, less(used, canEmpty))
	}
	stat := fields(filepath.Join(dir, "memory.stat"))
	return left("memory", stat["active_file"]+stat["inactive_file"]), left("memory.swap", 0)
}

func less(a, b uint64) uint64 { return a - min(a, b) }

// number is the number in dir's file name, not ok if there is no file or
// it says "max".
func number(dir, name string) (n uint64, ok bool) {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return 0, false
	}
	n, err = strconv.ParseUint(string(bytes.TrimSpace(b)), 10, 64)
	return n, err == nil
}

// fields are the first two words of each line of the file at path, a name
// and a number.
func fields(path string) map[string]uint64 {
	b, _ := os.ReadFile(path)
	found := map[string]uint64{}
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) >= 2 {
			if n, err := strconv.ParseUint(f[1], 10, 64); err == nil {
				found[f[0]] = n
			}
		}
	}
	return found
}
