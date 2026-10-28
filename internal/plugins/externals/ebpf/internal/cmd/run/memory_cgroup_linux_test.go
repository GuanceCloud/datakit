//go:build linux

package run

import (
	"fmt"
	"io/fs"
	"os"
	"runtime/debug"
	"strconv"
	"testing"
)

func TestReadCgroupMemoryLimit(t *testing.T) {
	const unlimited = "9223372036854771712"
	cases := []struct {
		name, group, mounts string
		files               map[string]string
		want                int64
	}{
		{name: "v2 Pod parent is tighter", group: "0::/kubepods/pod/container", mounts: "1 0 0:1 / /sys/fs/cgroup rw - cgroup2 cgroup rw",
			files: map[string]string{"/sys/fs/cgroup/kubepods/pod/container/memory.max": "max", "/sys/fs/cgroup/kubepods/pod/memory.max": "2097152000", "/sys/fs/cgroup/memory.max": "8589934592"}, want: 2097152000},
		{name: "v1 private mount inherits parent limit", group: "4:cpu:/elsewhere\n5:memory:/kubepods/pod/container", mounts: "1 0 0:1 /kubepods/pod/container /sys/fs/cgroup/memory rw - cgroup cgroup rw,memory",
			files: map[string]string{"/sys/fs/cgroup/memory/memory.limit_in_bytes": unlimited, "/sys/fs/cgroup/memory/memory.stat": "cache 123\nhierarchical_memory_limit 2097152000\n"}, want: 2097152000},
		{name: "v2 private mount and host root", group: "0::/kubepods/pod/container", mounts: "1 0 0:1 /kubepods/pod/container /sys/fs/cgroup rw - cgroup2 cgroup rw\n2 0 0:1 / /host/sys/fs/cgroup rw - cgroup2 cgroup rw",
			files: map[string]string{"/sys/fs/cgroup/memory.max": "max", "/host/sys/fs/cgroup/kubepods/pod/memory.max": "2097152000"}, want: 2097152000},
		{name: "v2 cgroup namespace uses mount root", group: "0::/", mounts: "1 0 0:1 /kubepods/pod/container /sys/fs/cgroup rw - cgroup2 cgroup rw\n2 0 0:1 / /host/sys/fs/cgroup rw - cgroup2 cgroup rw",
			files: map[string]string{"/sys/fs/cgroup/memory.max": "max", "/host/sys/fs/cgroup/kubepods/pod/memory.max": "2097152000"}, want: 2097152000},
		{name: "namespace relative child", group: "0::/worker", mounts: "1 0 0:1 /pod/container /sys/fs/cgroup rw - cgroup2 cgroup rw",
			files: map[string]string{"/sys/fs/cgroup/worker/memory.max": "104857600", "/sys/fs/cgroup/memory.max": "2097152000"}, want: 104857600},
		{name: "unlimited", group: "0::/", mounts: "1 0 0:1 / /sys/fs/cgroup rw - cgroup2 cgroup rw", files: map[string]string{"/sys/fs/cgroup/memory.max": "max"}},
		{name: "v1 unlimited", group: "5:memory:/", mounts: "1 0 0:1 / /sys/fs/cgroup/memory rw - cgroup cgroup rw,memory", files: map[string]string{"/sys/fs/cgroup/memory/memory.limit_in_bytes": unlimited}},
		{name: "bad or nonmemory mounts", group: "5:memory:/pod", mounts: "malformed\n1 0 0:1 / /sys/fs/cgroup/cpu rw - cgroup cgroup rw,cpu", files: map[string]string{"/sys/fs/cgroup/cpu/memory.limit_in_bytes": "1"}},
		{name: "prefix is not an ancestor", group: "0::/pod1/c", mounts: "1 0 0:1 /pod /other rw - cgroup2 cgroup rw", files: map[string]string{"/other/memory.max": "1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reads := map[string]int{}
			readFile := func(path string) ([]byte, error) {
				reads[path]++
				switch path {
				case "/proc/self/cgroup":
					return []byte(tc.group), nil
				case "/proc/self/mountinfo":
					return []byte(tc.mounts), nil
				}
				if v, ok := tc.files[path]; ok {
					return []byte(v), nil
				}
				return nil, fs.ErrNotExist
			}
			if got := readCgroupMemoryLimit(readFile); got != tc.want {
				t.Fatalf("limit=%d want=%d", got, tc.want)
			}
			for path, count := range reads {
				if count > 1 {
					t.Fatalf("repeated startup read %s: %d", path, count)
				}
			}
		})
	}
	if got := readCgroupMemoryLimit(func(string) ([]byte, error) { return nil, fs.ErrPermission }); got != 0 {
		t.Fatal(got)
	}
}

func TestAutomaticGoMemoryBudgetAndExplicitOverride(t *testing.T) {
	const cgroupLimit = 2000 << 20
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprint(shared), func(t *testing.T) {
			want := int64(cgroupLimit / 100 * 70)
			if shared {
				want = cgroupLimit / 100 * 35
			}
			if got := automaticGoMemoryLimit(cgroupLimit, shared); got != want {
				t.Fatalf("budget=%d want=%d", got, want)
			}
		})
	}
	previous := debug.SetMemoryLimit(123 << 20)
	defer debug.SetMemoryLimit(previous)
	t.Setenv("GOMEMLIMIT", "123MiB")
	applyAutomaticGoMemoryLimit()
	if got := debug.SetMemoryLimit(-1); got != 123<<20 {
		t.Fatalf("explicit Go limit replaced: %d", got)
	}
}

// Invoked by the privileged local harness after placing this process in a
// dedicated real cgroup. Regular CI uses the v1/v2 filesystem fixtures above.
func TestAutomaticGoMemoryLimitRealCgroup(t *testing.T) {
	expected := os.Getenv("DK_EBPF_TEST_CGROUP_LIMIT")
	if expected == "" {
		t.Skip("requires dedicated cgroup harness")
	}
	limit, err := strconv.ParseInt(expected, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if got := readCgroupMemoryLimit(os.ReadFile); got != limit {
		t.Fatalf("detected cgroup limit=%d, want=%d", got, limit)
	}
	previous := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(previous)
	t.Setenv("GOMEMLIMIT", "")
	applyAutomaticGoMemoryLimit()
	budget := debug.SetMemoryLimit(-1)
	if budget != automaticGoMemoryLimit(limit, true) {
		t.Fatalf("DataKit child budget=%d", budget)
	}
	t.Logf("real cgroup=%d MiB, DataKit child Go budget=%.2f MiB", limit>>20, float64(budget)/(1<<20))
}
