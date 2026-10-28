//go:build linux

package run

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
)

// The limit is shared with DataKit and with packet/perf mappings outside Go.
// Leave headroom for both; an explicit GOMEMLIMIT or resource limit wins.
func automaticGoMemoryLimit(cgroupLimit int64, dataKitChild bool) int64 {
	if dataKitChild {
		return cgroupLimit / 100 * 35
	}
	return cgroupLimit / 100 * 70
}

func applyAutomaticGoMemoryLimit() {
	if strings.TrimSpace(os.Getenv("GOMEMLIMIT")) != "" {
		return
	}
	limit := readCgroupMemoryLimit(os.ReadFile)
	if limit <= 0 {
		return
	}
	parent, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(os.Getppid()), "comm")) //nolint:gosec
	shared := err != nil || strings.TrimSpace(string(parent)) == "datakit"
	budget := automaticGoMemoryLimit(limit, shared)
	debug.SetMemoryLimit(budget)
	log.Infof("set automatic Go memory limit %.3fMiB (cgroup %.3fMiB, DataKit child=%t; excludes packet/perf mappings)",
		float64(budget)/(1024*1024), float64(limit)/(1024*1024), shared)
}

type memoryCgroupMount struct{ root, path, version string }

func cgroupMounts(content string) []memoryCgroupMount {
	var mounts []memoryCgroupMount
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		sep := -1
		for i, field := range fields {
			if field == "-" {
				sep = i
				break
			}
		}
		if sep < 6 || sep+3 >= len(fields) {
			continue
		}
		version := fields[sep+1]
		if version != "cgroup2" && !(version == "cgroup" && hasCgroupController(fields[sep+3], "memory")) {
			continue
		}
		mounts = append(mounts, memoryCgroupMount{root: unescapeMount(fields[3]), path: unescapeMount(fields[4]), version: version})
	}
	return mounts
}

func unescapeMount(value string) string {
	slash := string(rune(92))
	return strings.NewReplacer(slash+"040", " ", slash+"011", "	", slash+"012", "\n", slash+"134", slash).Replace(value)
}

func hasCgroupController(controllers, target string) bool {
	for _, controller := range strings.Split(controllers, ",") {
		if controller == target {
			return true
		}
	}
	return false
}

func cgroupMemoryPath(content, version string) string {
	for _, line := range strings.Split(content, "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 || !strings.HasPrefix(parts[2], "/") {
			continue
		}
		if (version == "cgroup2" && parts[1] == "") || (version == "cgroup" && hasCgroupController(parts[1], "memory")) {
			return filepath.Clean(parts[2])
		}
	}
	return ""
}

// mountinfo roots matter in containers: /sys/fs/cgroup may start at the
// container, while a host bind mount exposes the Pod's tighter parent limit.
// Read once at startup; do not scan /proc or cgroups on the collection path.
func readCgroupMemoryLimit(readFile func(string) ([]byte, error)) int64 {
	groups, err := readFile("/proc/self/cgroup")
	if err != nil {
		return 0
	}
	info, err := readFile("/proc/self/mountinfo")
	if err != nil {
		return 0
	}
	mounts := cgroupMounts(string(info))
	var limit int64
	visited := make(map[string]bool)
	for _, version := range []string{"cgroup2", "cgroup"} {
		group := cgroupMemoryPath(string(groups), version)
		if group == "" {
			continue
		}
		// A private cgroup namespace reports a path relative to its root. The
		// conventional cgroup mount supplies the corresponding global root.
		for _, mount := range mounts {
			if mount.version != version || !strings.HasPrefix(mount.path, "/sys/fs/cgroup") {
				continue
			}
			if mount.root != "/" && !pathWithin(group, mount.root) {
				group = filepath.Join(mount.root, group)
				break
			}
		}
		for _, mount := range mounts {
			if mount.version != version || !pathWithin(group, mount.root) {
				continue
			}
			rel, err := filepath.Rel(mount.root, group)
			if err != nil {
				continue
			}
			dir := filepath.Join(mount.path, rel)
			for {
				if !visited[dir] {
					visited[dir] = true
					name := "memory.max"
					if version == "cgroup" {
						name = "memory.limit_in_bytes"
					}
					if data, err := readFile(filepath.Join(dir, name)); err == nil {
						limit = smallerMemoryLimit(limit, string(data))
					}
					if version == "cgroup" {
						// Also works when ancestors are outside the mounted subtree.
						if data, err := readFile(filepath.Join(dir, "memory.stat")); err == nil {
							for _, line := range strings.Split(string(data), "\n") {
								fields := strings.Fields(line)
								if len(fields) == 2 && fields[0] == "hierarchical_memory_limit" {
									limit = smallerMemoryLimit(limit, fields[1])
								}
							}
						}
					}
				}
				if dir == mount.path {
					break
				}
				dir = filepath.Dir(dir)
			}
		}
	}
	return limit
}

func pathWithin(path, root string) bool {
	return root == "/" || path == root || strings.HasPrefix(path, root+"/")
}

func smallerMemoryLimit(current int64, value string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	// cgroup v1 uses a near-MaxInt sentinel; v2 uses the string "max".
	if err != nil || n <= 0 || n >= 1<<60 {
		return current
	}
	if current == 0 || n < current {
		return n
	}
	return current
}
