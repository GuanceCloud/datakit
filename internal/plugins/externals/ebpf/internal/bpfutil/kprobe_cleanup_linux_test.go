//go:build linux

package bpfutil

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func TestStaleKprobesRequireDeadOwnerAndNamespace(t *testing.T) {
	const suffix = "0123456789abcdef"
	events := fmt.Sprintf("r4096:dknf_10_n123_%s/tcp_sendmsg tcp_sendmsg\n"+
		"r4096:dknf_11_n123_%s/tcp_recvmsg tcp_recvmsg\n"+
		"r4096:dknf_12_n456_%s/tcp_sendmsg tcp_sendmsg\n"+
		"r4096:other_10_n123_%s/tcp_sendmsg tcp_sendmsg\n"+
		"r4096:dknf_10_%s/inet_csk_accept inet_csk_accept\n"+
		"r4096:dknf_10_n123_notrandom/tcp_recvmsg tcp_recvmsg\n"+
		"r4096:dknf_10_n123_%s/../bad tcp_recvmsg\n"+
		"r4096:dknf_0_n123_%s/tcp_recvmsg tcp_recvmsg\n",
		suffix, suffix, suffix, suffix, suffix, suffix, suffix)
	dead := func(pid int) bool { return pid == 10 || pid == 12 }
	want := []string{"dknf_10_n123_" + suffix + "/tcp_sendmsg"}
	if got := staleKprobeEvents(events, "dknf", 123, false, dead); !reflect.DeepEqual(got, want) {
		t.Fatalf("unsafe stale probe selection: %v", got)
	}
	want = append(want, "dknf_10_"+suffix+"/inet_csk_accept")
	if got := staleKprobeEvents(events, "dknf", 123, true, dead); !reflect.DeepEqual(got, want) {
		t.Fatalf("verified host namespace did not select legacy orphans: %v", got)
	}
	if got := staleKprobeEvents(events, "dknf", 123, true, func(int) bool { return false }); len(got) != 0 {
		t.Fatal("live/uncertain owners were selected", got)
	}
}

func TestOwnerPrefixKeepsProbeMissesScopedToRuntime(t *testing.T) {
	prefix := TraceFSOwnerPrefix("dknf")
	group := prefix + "_0123456789abcdef"
	events := "r4096:" + group + "/tcp_recvmsg tcp_recvmsg\n"
	misses, ok := parseKprobeMisses(events, "tcp_recvmsg 10 2\n", prefix)
	if !ok || misses["tcp_recvmsg"] != 2 {
		t.Fatal("namespace ownership broke probe loss attribution", misses, ok)
	}
}

func TestNativeKprobeOrphanCleanup(t *testing.T) {
	if os.Getenv("DK_EBPF_PROBE_CLEANUP_TEST") != "1" {
		t.Skip("requires privileged disposable kernel")
	}
	var path string
	for _, dir := range []string{"/sys/kernel/tracing", "/sys/kernel/debug/tracing"} {
		candidate := filepath.Join(dir, "kprobe_events")
		if _, err := os.Stat(candidate); err == nil {
			path = candidate
			break
		}
	}
	if path == "" {
		t.Fatal("tracefs unavailable")
	}
	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			if err := child.Process.Kill(); err != nil {
				t.Error(err)
			}
			if err := child.Wait(); err == nil {
				t.Error("child unexpectedly succeeded")
			}
		}
	}()
	group := fmt.Sprintf("dktest_%d_n%d_%016x", child.Process.Pid, tracefsPIDNamespace, time.Now().UnixNano())
	event := group + "/tcp_v4_connect"
	write := func(command string) error {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			return err
		}
		_, err = f.WriteString(command + "\n")
		return errors.Join(err, f.Close())
	}
	if err := write("r4:" + event + " tcp_v4_connect"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := write("-:" + event); err != nil && !errors.Is(err, unix.ENOENT) {
			t.Error(err)
		}
	}()
	idBytes, err := os.ReadFile(filepath.Join(filepath.Dir(path), "events", group, "tcp_v4_connect/id"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := strconv.ParseUint(strings.TrimSpace(string(idBytes)), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	attr := unix.PerfEventAttr{Type: unix.PERF_TYPE_TRACEPOINT, Config: id, Sample: 1, Bits: unix.PerfBitDisabled}
	attr.Size = uint32(unsafe.Sizeof(attr))
	fd, err := unix.PerfEventOpen(&attr, -1, 0, -1, unix.PERF_FLAG_FD_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if fd >= 0 {
			if err := unix.Close(fd); err != nil {
				t.Error(err)
			}
		}
	}()
	if err := unix.IoctlSetInt(fd, unix.PERF_EVENT_IOC_ENABLE, 0); err != nil {
		t.Fatal(err)
	}
	if n, err := CleanupStaleKprobes("dktest"); err != nil || n != 0 {
		t.Fatalf("live owner removed: %d %v", n, err)
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err == nil {
		t.Fatal("SIGKILL control unexpectedly succeeded")
	}
	waited = true
	if n, err := CleanupStaleKprobes("dktest"); err != nil || n != 0 {
		t.Fatalf("active perf attachment removed: %d %v", n, err)
	}
	if err := unix.Close(fd); err != nil {
		t.Fatal(err)
	}
	fd = -1
	if n, err := CleanupStaleKprobes("dktest"); err != nil || n != 1 {
		t.Fatalf("orphan was not removed: %d %v", n, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), group) {
		t.Fatal("kernel retained dead event")
	}
	t.Log("live owner preserved; busy perf attachment preserved; SIGKILL orphan removed after final FD close")
}
