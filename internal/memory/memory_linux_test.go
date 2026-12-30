package memory

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAvailable_Linux(t *testing.T) {
	const gib = 1 << 30
	meminfo := "MemTotal: 16777216 kB\nMemFree: 1 kB\nMemAvailable: 8388608 kB\nSwapFree: 1048576 kB\n"
	inUnit := "0::/a.slice/b.scope\n"
	for name, tc := range map[string]struct {
		files map[string]string
		want  uint64
		known bool
	}{
		"no cgroup": {map[string]string{"proc/meminfo": meminfo}, 9 * gib, true},
		"no limit": {map[string]string{
			"proc/meminfo": meminfo, "proc/self/cgroup": inUnit,
			"cg/a.slice/b.scope/memory.max": "max\n", "cg/a.slice/b.scope/memory.current": "5\n",
		}, 9 * gib, true},
		"its own limit": {map[string]string{
			"proc/meminfo": meminfo, "proc/self/cgroup": inUnit,
			"cg/a.slice/b.scope/memory.max": "4294967296\n", "cg/a.slice/b.scope/memory.current": "3221225472\n",
			"cg/a.slice/b.scope/memory.swap.max": "0\n",
		}, 1 * gib, true},
		"its slice's limit": {map[string]string{
			"proc/meminfo": meminfo, "proc/self/cgroup": inUnit,
			"cg/a.slice/b.scope/memory.max": "max\n", "cg/a.slice/b.scope/memory.current": "5\n",
			"cg/a.slice/memory.max": "4294967296\n", "cg/a.slice/memory.current": "4294967296\n",
			// file counts shared memory too, which can't be emptied.
			"cg/a.slice/memory.stat":     "anon 1\nfile 4294967296\ninactive_file 1073741824\nactive_file 1073741824\n",
			"cg/a.slice/memory.swap.max": "0\n",
		}, 2 * gib, true},
		"swap of its own": {map[string]string{
			"proc/meminfo": meminfo, "proc/self/cgroup": inUnit,
			"cg/a.slice/memory.max": "1073741824\n", "cg/a.slice/memory.current": "1073741824\n",
			"cg/a.slice/memory.swap.max": "805306368\n", "cg/a.slice/memory.swap.current": "268435456\n",
		}, gib / 2, true},
		"past its limit": {map[string]string{
			"proc/meminfo": meminfo, "proc/self/cgroup": inUnit,
			"cg/a.slice/memory.max": "1073741824\n", "cg/a.slice/memory.current": "2147483648\n",
			"cg/a.slice/memory.swap.max": "0\n",
		}, 0, true},
		"memory limited above, swap below": {map[string]string{
			"proc/meminfo": meminfo, "proc/self/cgroup": inUnit,
			"cg/a.slice/b.scope/memory.max": "max\n", "cg/a.slice/b.scope/memory.swap.max": "0\n",
			"cg/a.slice/memory.max": "2147483648\n", "cg/a.slice/memory.current": "1073741824\n",
		}, gib, true},
		"memory limited below, swap above": {map[string]string{
			"proc/meminfo": meminfo, "proc/self/cgroup": inUnit,
			"cg/a.slice/b.scope/memory.max": "1073741824\n", "cg/a.slice/b.scope/memory.current": "0\n",
			"cg/a.slice/memory.swap.max": "0\n",
		}, gib, true},
		"only swap limited": {map[string]string{
			"proc/meminfo": meminfo, "proc/self/cgroup": inUnit,
			"cg/a.slice/b.scope/memory.swap.max": "0\n",
		}, 8 * gib, true},
		// In a container the group's own files are at the root.
		"at the root": {map[string]string{
			"proc/meminfo": meminfo, "proc/self/cgroup": "0::/\n",
			"cg/memory.max": "1073741824\n", "cg/memory.current": "0\n", "cg/memory.swap.max": "0\n",
		}, gib, true},
		"version 1":        {map[string]string{"proc/meminfo": meminfo, "proc/self/cgroup": "4:memory:/x\n"}, 9 * gib, true},
		"no MemAvailable":  {map[string]string{"proc/meminfo": "MemTotal: 1 kB\n"}, 0, false},
		"no /proc at all":  {nil, 0, false},
		"above its cgroup": {map[string]string{"proc/meminfo": meminfo, "proc/self/cgroup": "0::/../x\n"}, 9 * gib, true},
	} {
		dir := t.TempDir()
		for file, content := range tc.files {
			path := filepath.Join(dir, file)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got, known := available(filepath.Join(dir, "proc"), filepath.Join(dir, "cg")); got != tc.want || known != tc.known {
			t.Errorf("%s: %d, %v; want %d, %v", name, got, known, tc.want, tc.known)
		}
	}
}
