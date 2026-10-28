//go:build linux

package netflow

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

var traceFieldLayout = regexp.MustCompile(`offset:\s*(\d+);\s*size:\s*(\d+);`)

// Native perf tracepoints must have no tracing BPF attached: its return value
// filters every perf listener on that tracepoint. Kprobes may supplement the
// authoritative map without suppressing the independent native event stream.
func lifecycleDisabledPrograms(readFormat func(string, string) []byte) []string {
	if rawTCPLifecycle(readFormat, strconv.IntSize/8) {
		return []string{"tracepoint__inet_sock_set_state", "tracepoint__tcp_set_state", "tracepoint__tcp_destroy_sock"}
	}
	state := ""
	for _, candidate := range [][2]string{{"sock", "inet_sock_set_state"}, {"tcp", "tcp_set_state"}} {
		if validSocketTraceFormat(readFormat(candidate[0], candidate[1]), true, strconv.IntSize/8) {
			state = "tracepoint__" + candidate[1]
			break
		}
	}
	destroy := validSocketTraceFormat(readFormat("tcp", "tcp_destroy_sock"), false, strconv.IntSize/8)
	var disabled []string
	for _, name := range []string{"tracepoint__inet_sock_set_state", "tracepoint__tcp_set_state", "tracepoint__tcp_destroy_sock"} {
		if name != state && !(name == "tracepoint__tcp_destroy_sock" && destroy) {
			disabled = append(disabled, name)
		}
	}
	if state != "" {
		disabled = append(disabled, "kprobe__tcp_set_state")
	}
	if destroy {
		disabled = append(disabled, "kprobe__tcp_v4_destroy_sock")
	}
	return disabled
}

func socketTraceFormat(group, event string) []byte {
	for _, root := range []string{"/sys/kernel/tracing/events", "/sys/kernel/debug/tracing/events"} {
		if data, err := bpfutil.ReadFileLimit(filepath.Join(root, group, event, "format"), 64<<10); err == nil {
			return data
		}
	}
	return nil
}

func validSocketTraceFormat(data []byte, state bool, pointerSize int) bool {
	expected := map[string][2]int{"skaddr": {8, pointerSize}}
	if state {
		expected["oldstate"] = [2]int{8 + pointerSize, 4}
		expected["newstate"] = [2]int{12 + pointerSize, 4}
	}
	return validTraceFields(data, expected)
}

func validTraceFields(data []byte, expected map[string][2]int) bool {
	for _, line := range strings.Split(string(data), "\n") {
		for name, layout := range expected {
			if !strings.Contains(line, name+";") {
				continue
			}
			match := traceFieldLayout.FindStringSubmatch(line)
			if len(match) != 3 {
				return false
			}
			offset, err := strconv.Atoi(match[1])
			if err != nil {
				return false
			}
			size, err := strconv.Atoi(match[2])
			if err != nil || [2]int{offset, size} != layout {
				return false
			}
			delete(expected, name)
			break
		}
	}
	return len(expected) == 0
}

// inet_sock_set_state also reports other transport protocols. Read the
// declared native protocol field rather than treating every socket as TCP.
func traceProtocolOffset(data []byte) int {
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, " protocol;") {
			continue
		}
		match := traceFieldLayout.FindStringSubmatch(line)
		if len(match) != 3 || match[2] != "2" {
			return 0
		}
		offset, err := strconv.Atoi(match[1])
		if err != nil || offset < 20 || offset > 4096 {
			return 0
		}
		return offset
	}
	return 0
}

// Select one retransmit notification source. The kernel counter is sampled on
// I/O and destruction as well, so an absent tracepoint cannot corrupt totals.
func retransmitDisabledPrograms(readFormat func(string, string) []byte) []string {
	if validRetransmitTraceFormat(readFormat("tcp", "tcp_retransmit_skb"), strconv.IntSize/8) {
		return []string{"kprobe____tcp_retransmit_skb"}
	}
	return []string{"tracepoint__tcp_retransmit_skb"}
}

func validRetransmitTraceFormat(data []byte, pointerSize int) bool {
	return validTraceFields(data, map[string][2]int{
		"skbaddr": {8, pointerSize},
		"skaddr":  {8 + pointerSize, pointerSize},
	})
}
