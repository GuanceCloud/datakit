//go:build linux

package netflow

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func socketFormat(pointerSize int) []byte {
	return []byte(fmt.Sprintf("field:const void * skaddr; offset:8; size:%d; signed:0;\nfield:int oldstate; offset:%d; size:4; signed:1;\nfield:int newstate; offset:%d; size:4; signed:1;\nfield:__u16 protocol; offset:%d; size:2; signed:0;", pointerSize, 8+pointerSize, 12+pointerSize, 22+pointerSize))
}
func TestSocketTraceFormatRejectsForeignABI(t *testing.T) {
	for _, size := range []int{4, 8} {
		data := socketFormat(size)
		if !validSocketTraceFormat(data, true, size) || validSocketTraceFormat(data, true, 12-size) {
			t.Fatal("native pointer layout not enforced")
		}
		if validSocketTraceFormat([]byte(strings.ReplaceAll(string(data), "newstate;", "different;")), true, size) {
			t.Fatal("missing state field accepted")
		}
	}
}
func TestLifecycleTracepointSelectionKeepsOneStateAndDestroySource(t *testing.T) {
	for _, group := range []string{"sock", "tcp", "missing"} {
		disabled := lifecycleDisabledPrograms(func(g, e string) []byte {
			if g == group || (group != "missing" && e == "tcp_destroy_sock") {
				return socketFormat(strconv.IntSize / 8)
			}
			return nil
		})
		set := map[string]bool{}
		for _, n := range disabled {
			set[n] = true
		}
		if group == "missing" {
			if set["kprobe__tcp_set_state"] || set["kprobe__tcp_v4_destroy_sock"] {
				t.Fatal("fallback removed")
			}
			continue
		}
		state := "tracepoint__" + map[string]string{"tcp": "tcp_set_state", "sock": "inet_sock_set_state"}[group]
		if !set[state] || !set["tracepoint__tcp_destroy_sock"] || set["kprobe__tcp_set_state"] || set["kprobe__tcp_v4_destroy_sock"] {
			t.Fatal("native perf was filtered by BPF or its kprobe supplement removed")
		}
	}
}

func TestPartialLifecycleKeepsValidatedBPFStateFallback(t *testing.T) {
	disabled := lifecycleDisabledPrograms(func(group, event string) []byte {
		if group == "sock" {
			return socketFormat(strconv.IntSize / 8)
		}
		return nil
	})
	set := map[string]bool{}
	for _, name := range disabled {
		set[name] = true
	}
	if set["tracepoint__inet_sock_set_state"] || !set["kprobe__tcp_set_state"] || set["kprobe__tcp_v4_destroy_sock"] {
		t.Fatal("partial lifecycle fallback removed a supported source")
	}
}
