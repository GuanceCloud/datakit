//go:build linux

package bpfutil

import (
	"bytes"
	"path/filepath"
	"strconv"
	"strings"
)

// KprobeMisses reports tracefs probes belonging to one runtime. The profile
// omits group names, so correlate the ordered event list and reject concurrent
// event-list changes rather than assigning another process's loss to this one.
// PMU-only probes have no tracefs profile and return available=false.
func KprobeMisses(prefix string) (map[string]uint64, bool) {
	for _, dir := range []string{"/sys/kernel/tracing", "/sys/kernel/debug/tracing"} {
		events, err := ReadFileLimit(filepath.Join(dir, "kprobe_events"), 1<<20)
		if err != nil {
			continue
		}
		if !bytes.Contains(events, []byte(":"+prefix+"_")) {
			return nil, false
		}
		profile, err := ReadFileLimit(filepath.Join(dir, "kprobe_profile"), 1<<20)
		if err != nil {
			continue
		}
		after, err := ReadFileLimit(filepath.Join(dir, "kprobe_events"), 1<<20)
		if err != nil || !bytes.Equal(events, after) {
			return nil, false
		}
		return parseKprobeMisses(string(events), string(profile), prefix)
	}
	return nil, false
}
func parseKprobeMisses(events, profile, prefix string) (map[string]uint64, bool) {
	lines := strings.FieldsFunc(events, func(r rune) bool { return r == '\n' })
	samples := strings.FieldsFunc(profile, func(r rune) bool { return r == '\n' })
	if len(lines) != len(samples) {
		return nil, false
	}
	result := map[string]uint64{}
	for i, line := range lines {
		spec := strings.Fields(line)
		fields := strings.Fields(samples[i])
		if len(spec) < 2 || len(fields) != 3 {
			return nil, false
		}
		_, name, ok := strings.Cut(spec[0], ":")
		if !ok {
			return nil, false
		}
		group, event, ok := strings.Cut(name, "/")
		if !ok || event != fields[0] {
			return nil, false
		}
		if !strings.HasPrefix(group, prefix+"_") {
			continue
		}
		missed, err := strconv.ParseUint(fields[2], 10, 64)
		if err != nil {
			return nil, false
		}
		result[spec[1]] += missed
	}
	return result, len(result) > 0
}
