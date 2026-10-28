//go:build linux

package bpfutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// A tracefs event survives SIGKILL even after its perf FD has closed. Include
// the PID namespace so a later collector can identify dead owners without
// mistaking another container's PID for a dead process in its own namespace.
var tracefsPIDNamespace = pidNamespace("/proc/self/ns/pid")

func pidNamespace(path string) uint64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0
	}
	return stat.Ino
}

func TraceFSOwnerPrefix(component string) string {
	prefix := component + "_" + strconv.Itoa(os.Getpid())
	if tracefsPIDNamespace != 0 {
		prefix += "_n" + strconv.FormatUint(tracefsPIDNamespace, 10)
	}
	return prefix
}

// CleanupStaleKprobes runs at startup, never in a capture loop. Live PIDs and
// other PID namespaces are left untouched. The kernel also refuses removal
// while an event still has an active perf/trace attachment.
func CleanupStaleKprobes(component string) (int, error) {
	if tracefsPIDNamespace == 0 {
		return 0, nil
	}
	hostProc := os.Getenv("HOST_PROC")
	if hostProc == "" || hostProc == "/proc" {
		hostProc = "/host/proc"
	}
	// Legacy groups did not record their namespace. Only a separately mounted
	// host procfs can prove that their PID numbers use our current namespace.
	legacy := filepath.Clean(hostProc) != "/proc" &&
		pidNamespace(filepath.Join(hostProc, "1/ns/pid")) == tracefsPIDNamespace
	for _, dir := range []string{"/sys/kernel/tracing", "/sys/kernel/debug/tracing"} {
		path := filepath.Join(dir, "kprobe_events")
		events, err := ReadFileLimit(path, 1<<20)
		if err != nil {
			continue
		}
		stale := staleKprobeEvents(string(events), component, tracefsPIDNamespace, legacy, func(pid int) bool {
			_, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid)))
			return errors.Is(err, os.ErrNotExist)
		})
		if len(stale) == 0 {
			return 0, nil
		}
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			return 0, err
		}
		removed := 0
		var result error
		for _, event := range stale {
			if _, err := file.WriteString("-:" + event + "\n"); err != nil {
				if !errors.Is(err, syscall.EBUSY) && !errors.Is(err, syscall.ENOENT) {
					result = errors.Join(result, fmt.Errorf("remove stale kprobe %s: %w", event, err))
				}
			} else {
				removed++
			}
		}
		return removed, errors.Join(result, file.Close())
	}
	return 0, nil
}

func staleKprobeEvents(events, component string, namespace uint64, legacy bool, dead func(int) bool) []string {
	var stale []string
	for _, line := range strings.Split(events, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		kind, name, ok := strings.Cut(fields[0], ":")
		if !ok || (kind != "p" && !strings.HasPrefix(kind, "r")) {
			continue
		}
		group, event, ok := strings.Cut(name, "/")
		if !ok || !tracefsIdentifier(event) {
			continue
		}
		parts := strings.Split(group, "_")
		if len(parts) < 3 || parts[0] != component {
			continue
		}
		pid, err := strconv.Atoi(parts[1])
		if err != nil || pid <= 0 {
			continue
		}
		switch len(parts) {
		case 4:
			if parts[2] != "n"+strconv.FormatUint(namespace, 10) {
				continue
			}
		case 3:
			if !legacy {
				continue
			}
		default:
			continue
		}
		suffix := parts[len(parts)-1]
		if len(suffix) != 16 {
			continue
		}
		if _, err := strconv.ParseUint(suffix, 16, 64); err != nil {
			continue
		}
		if dead(pid) {
			stale = append(stale, group+"/"+event)
		}
	}
	return stale
}

func tracefsIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c != '_' && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && !(c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
