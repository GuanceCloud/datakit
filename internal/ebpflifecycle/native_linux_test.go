// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpflifecycle

import (
	"context"
	"debug/elf"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func nativeRoot(t *testing.T) string {
	t.Helper()
	if os.Getenv("DK_EBPF_NATIVE_LIFECYCLE") != "1" {
		t.Skip("requires an explicitly disposable native Linux kernel")
	}
	for _, root := range []string{"/sys/kernel/tracing", "/sys/kernel/debug/tracing"} {
		if _, err := os.Stat(filepath.Join(root, "kprobe_events")); err == nil {
			return root
		}
	}
	t.Fatal("tracefs missing")
	return ""
}

func nativeWrite(t *testing.T, control, command string) {
	t.Helper()
	f, err := os.OpenFile(control, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(command + "\n")
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("tracefs write: %v %v (%s)", err, closeErr, command)
	}
}

func nativeUprobeTarget(t *testing.T) string {
	t.Helper()
	f, err := elf.Open("/bin/busybox")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck
	section := f.Section(".text")
	if section == nil {
		t.Fatal("busybox .text unavailable")
	}
	return fmt.Sprintf("/bin/busybox:0x%x", section.Offset)
}

func nativePerf(t *testing.T, root, id string) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "events", id, "id"))
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	attr := unix.PerfEventAttr{Type: unix.PERF_TYPE_TRACEPOINT, Size: unix.PERF_ATTR_SIZE_VER1, Config: n, Bits: unix.PerfBitDisabled}
	fd, err := unix.PerfEventOpen(&attr, -1, 0, -1, unix.PERF_FLAG_FD_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	return fd
}

type nativeState struct {
	Owner            Owner
	KernelID, UserID string
}

func nativeChild(t *testing.T, root, mode string, newNamespace bool) (*exec.Cmd, nativeState, string) {
	t.Helper()
	statePath := filepath.Join(t.TempDir(), "state")
	cmd := exec.Command(os.Args[0], "-test.run=^TestNativeLifecycleChild$")
	cmd.Env = append(os.Environ(), "DK_NATIVE_CHILD="+mode, "DK_NATIVE_STATE="+statePath, "DK_NATIVE_ROOT="+root)
	hostProc := t.TempDir()
	if err := unix.Mount("/proc", hostProc, "", unix.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Unmount(hostProc, 0) }) //nolint:errcheck
	cmd.Env = append(cmd.Env, "HOST_PROC="+hostProc)
	cmd.Stderr = os.Stderr
	if newNamespace {
		cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: unix.CLONE_NEWPID | unix.CLONE_NEWNS}
		cmd.Env = append(cmd.Env, "DK_NATIVE_NEWNS=1")
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}) //nolint:errcheck
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(statePath)
		if err == nil {
			var state nativeState
			if err := json.Unmarshal(b, &state); err == nil {
				return cmd, state, statePath
			}
		}
		time.Sleep(time.Millisecond * 5)
	}
	t.Fatal("native child did not register probes")
	return nil, nativeState{}, ""
}

func TestNativeLifecycleChild(t *testing.T) {
	mode := os.Getenv("DK_NATIVE_CHILD")
	if mode == "" {
		return
	}
	if os.Getenv("DK_NATIVE_NEWNS") == "1" {
		if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
			t.Fatal(err)
		}
		if err := unix.Mount("proc", "/proc", "proc", 0, ""); err != nil {
			t.Fatal(err)
		}
	}
	root := os.Getenv("DK_NATIVE_ROOT")
	owner, err := CurrentOwner()
	if err != nil {
		t.Fatal(err)
	}
	prefix, err := owner.Prefix("test")
	if err != nil {
		t.Fatal(err)
	}
	state := nativeState{Owner: owner, KernelID: prefix + "_0123456789abcdef/kernel", UserID: prefix + "_fedcba9876543210/user"}
	nativeWrite(t, filepath.Join(root, "kprobe_events"), "r128:"+state.KernelID+" tcp_recvmsg")
	nativeWrite(t, filepath.Join(root, "uprobe_events"), "p:"+state.UserID+" "+nativeUprobeTarget(t))
	fd := nativePerf(t, root, state.KernelID)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	b, _ := json.Marshal(state)
	path := os.Getenv("DK_NATIVE_STATE")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if mode == "oom" {
		for {
			if _, err := os.Stat(path + ".allocate"); err == nil {
				break
			}
			time.Sleep(time.Millisecond * 5)
		}
		var held [][]byte
		for {
			b := make([]byte, 8<<20)
			for i := 0; i < len(b); i += 4096 {
				b[i] = 1
			}
			held = append(held, b)
			if len(held) > 100 {
				t.Fatal("OOM fixture exceeded allocation bound")
			}
		}
	}
	<-ctx.Done()
	if err := unix.Close(fd); err != nil {
		t.Fatal(err)
	}
	if report, err := Recover(context.Background(), Options{Apply: true, Self: true}); err != nil || report.Removed != 2 {
		t.Fatalf("child graceful recovery: %s %v", report, err)
	}
}

func TestNativeLifecycleGracefulKillNamespaceAndBusy(t *testing.T) {
	root := nativeRoot(t)
	control := fmt.Sprintf("dk_lifecycle_control_%d/keep", os.Getpid())
	nativeWrite(t, filepath.Join(root, "kprobe_events"), "p:"+control+" tcp_recvmsg")
	defer nativeWrite(t, filepath.Join(root, "kprobe_events"), "-:"+control)
	for _, mode := range []string{"term", "kill", "namespace", "busy"} {
		t.Run(mode, func(t *testing.T) {
			cmd, state, _ := nativeChild(t, root, "hold", mode == "namespace")
			if mode == "namespace" {
				actualNS, err := namespace(fmt.Sprintf("/proc/%d/ns/pid", cmd.Process.Pid))
				if err != nil || actualNS == state.Owner.Namespace || state.Owner.PID != uint32(cmd.Process.Pid) {
					t.Fatalf("owner did not retain host PID scope: %+v namespace=%d %v", state.Owner, actualNS, err)
				}
			}
			report, err := Recover(context.Background(), Options{Apply: true, HostProc: "/proc"})
			if err != nil || report.Live != 2 || report.Removed != 0 {
				t.Fatalf("live owner: %s %v", report, err)
			}
			fd := -1
			if mode == "busy" {
				fd = nativePerf(t, root, state.KernelID)
				defer func() {
					if fd >= 0 {
						unix.Close(fd)
					}
				}()
			} //nolint:errcheck
			if mode == "term" {
				err = cmd.Process.Signal(syscall.SIGTERM)
			} else {
				err = cmd.Process.Kill()
			}
			if err != nil {
				t.Fatal(err)
			}
			err = cmd.Wait()
			if mode == "term" && err != nil {
				t.Fatal(err)
			}
			report, err = Recover(context.Background(), Options{Apply: true, HostProc: "/proc"})
			switch mode {
			case "term":
				if err != nil || report.Removed != 0 {
					t.Fatalf("graceful leftovers: %s %v", report, err)
				}
			case "busy":
				if !errors.Is(err, ErrUnresolved) || report.Busy != 1 || report.Removed != 1 {
					t.Fatalf("busy protection: %s %v", report, err)
				}
				if err := unix.Close(fd); err != nil {
					t.Fatal(err)
				}
				fd = -1
				report, err = Recover(context.Background(), Options{Apply: true, HostProc: "/proc"})
				if err != nil || report.Removed != 1 {
					t.Fatalf("busy retry: %s %v", report, err)
				}
			default:
				if err != nil || report.Removed != 2 {
					t.Fatalf("orphan recovery: %s %v", report, err)
				}
			}
		})
	}
	data, err := os.ReadFile(filepath.Join(root, "kprobe_events"))
	if err != nil || !strings.Contains(string(data), control) {
		t.Fatal("unrelated control removed")
	}
}

func TestNativeLegacyMigrationAndRootfsAlias(t *testing.T) {
	root := nativeRoot(t)
	alias := "/rootfs/sys/kernel/tracing"
	if err := os.MkdirAll(alias, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mount(root, alias, "", unix.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	defer unix.Unmount(alias, 0) //nolint:errcheck
	suffix := fmt.Sprintf("%016x", os.Getpid())
	owner, err := CurrentOwner()
	if err != nil {
		t.Fatal(err)
	}
	ks := []string{"dknf_4194304_" + suffix + "/legacy", fmt.Sprintf("dknf_4194304_n%d_%s/legacy_ns", owner.Namespace, suffix), "datakit_api_order_" + suffix + "/legacy", "ebpf_" + suffix + "/legacy", "kprobes/r_udp_recvmsg__1",
		"kprobes/p_tcp_close_tcp_close_apiflow_42", "kprobes/r_tcp_recvmsg_0"}
	for _, id := range ks {
		kind := "r128:"
		if strings.Contains(id, "/p_") {
			kind = "p:"
		}
		nativeWrite(t, filepath.Join(root, "kprobe_events"), kind+id+" tcp_recvmsg")
	}
	us := []string{"ebpf_" + suffix + "/legacy_user", "uprobes/r_readline__1",
		"uprobes/p_SSL_write_2r0hspz0u4u21_42", "uprobes/p_runtime_execute_3a74n6j2l_1"}
	for _, id := range us {
		kind := "p:"
		if strings.Contains(id, "/r_") {
			kind = "r:"
		}
		nativeWrite(t, filepath.Join(root, "uprobe_events"), kind+id+" "+nativeUprobeTarget(t))
	}
	total := len(ks) + len(us)
	report, err := Recover(context.Background(), Options{Apply: true, HostProc: "/proc"})
	if err != nil || report.Removed != 3 || report.Ambiguous != total-3 || report.Scanned != total {
		t.Fatalf("legacy defaults/alias: %s %v", report, err)
	}
	report, err = Recover(context.Background(), Options{Apply: true, HostProc: "/proc", LegacyGeneric: true})
	if err != nil || report.Removed != total-3 {
		t.Fatalf("explicit legacy migration: %s %v", report, err)
	}
	report, err = Recover(context.Background(), Options{Apply: true, HostProc: "/proc", LegacyGeneric: true})
	if err != nil || report.Removed != 0 {
		t.Fatalf("idempotent migration: %s %v", report, err)
	}
}

func TestNativeRecoveryPreservesEnabledHistoricalProbes(t *testing.T) {
	root := nativeRoot(t)
	suffix := fmt.Sprintf("%016x", os.Getpid())
	type probe struct{ control, id, kind, target string }
	probes := []probe{
		{"kprobe_events", "kprobes/p_tcp_close_tcp_close_apiflow_4194304", "p", "tcp_close"},
		{"uprobe_events", "uprobes/r_readline__4194304", "r", nativeUprobeTarget(t)},
		{"kprobe_events", "ebpf_" + suffix + "/kernel_history", "r128", "tcp_recvmsg"},
		{"uprobe_events", "ebpf_" + suffix + "/user_history", "p", nativeUprobeTarget(t)},
	}
	for _, candidate := range probes {
		nativeWrite(t, filepath.Join(root, candidate.control), candidate.kind+":"+candidate.id+" "+candidate.target)
		enable := filepath.Join(root, "events", candidate.id, "enable")
		t.Cleanup(func() {
			if _, err := os.Stat(enable); err == nil {
				nativeWrite(t, enable, "0")
				nativeWrite(t, filepath.Join(root, candidate.control), "-:"+candidate.id)
			} else if !os.IsNotExist(err) {
				t.Error(err)
			}
		})
		nativeWrite(t, enable, "1")
	}
	report, err := Recover(context.Background(), Options{Apply: true, HostProc: "/proc", LegacyGeneric: true})
	if !errors.Is(err, ErrUnresolved) || report.Removed != 0 || !strings.Contains(report.String(), "enabled=4") {
		t.Fatalf("enabled historical probes must be rejected before kernel deletion: %s %v", report, err)
	}
	for _, candidate := range probes {
		nativeWrite(t, filepath.Join(root, "events", candidate.id, "enable"), "0")
	}
	report, err = Recover(context.Background(), Options{Apply: true, HostProc: "/proc", LegacyGeneric: true})
	if err != nil || report.Removed != len(probes) {
		t.Fatalf("disabled historical retry: %s %v", report, err)
	}
	report, err = Recover(context.Background(), Options{Apply: true, HostProc: "/proc", LegacyGeneric: true})
	if err != nil || report.Removed != 0 {
		t.Fatalf("historical retry is not idempotent: %s %v", report, err)
	}
	t.Log("old manager and cilium kernel/user probes: enabled preservation, disabled retry and idempotence passed")
}

func TestNativeGenericCleanupTool(t *testing.T) {
	root := nativeRoot(t)
	tool := os.Getenv("DK_EBPF_NATIVE_BINARY")
	if tool == "" {
		t.Skip("explicit datakit-ebpf binary required")
	}
	group := fmt.Sprintf("foreign_profiler_%d", os.Getpid())
	keep := fmt.Sprintf("other_profiler_%d/keep", os.Getpid())
	nativeWrite(t, filepath.Join(root, "kprobe_events"), "p:"+keep+" tcp_sendmsg")
	t.Cleanup(func() { nativeWrite(t, filepath.Join(root, "kprobe_events"), "-:"+keep) })
	ids := []string{group + "/free_kernel", group + "/busy_kernel", group + "/free_user", group + "/enabled_user"}
	for i, id := range ids {
		file, target := "kprobe_events", "tcp_recvmsg"
		if i >= 2 {
			file, target = "uprobe_events", nativeUprobeTarget(t)
		}
		nativeWrite(t, filepath.Join(root, file), "p:"+id+" "+target)
	}
	fd := nativePerf(t, root, ids[1])
	defer func() {
		if fd >= 0 {
			unix.Close(fd)
		}
	}() //nolint:errcheck
	enable := filepath.Join(root, "events", ids[3], "enable")
	nativeWrite(t, enable, "1")
	run := func(apply bool) (string, error) {
		args := []string{"tracefs-cleanup", "--tracefs", root, "--group", group}
		if apply {
			args = append(args, "--apply")
		}
		b, err := exec.Command(tool, args...).CombinedOutput()
		return string(b), err
	}
	if output, err := run(false); err != nil || !strings.Contains(output, "selected=4") || !strings.Contains(output, "extra_definitions=2") {
		t.Fatalf("preview/stats: %v %s", err, output)
	}
	for _, pattern := range []string{"**", "?*", "[a-zA-Z_]*"} {
		output, err := exec.Command(tool, "tracefs-cleanup", "--tracefs", root, "--group", pattern, "--apply").CombinedOutput()
		if err == nil || !strings.Contains(string(output), "requires a specific") {
			t.Fatalf("wildcard-only apply was not rejected before deletion: %q: %v %s", pattern, err, output)
		}
	}
	if output, err := run(false); err != nil || !strings.Contains(output, "selected=4") {
		t.Fatalf("scope rejection changed selected events: %v %s", err, output)
	}
	if output, err := run(true); err == nil || !strings.Contains(output, "removed=2") || !strings.Contains(output, "enabled=1") || !strings.Contains(output, "busy=1") {
		t.Fatalf("enabled/perf reference protection: %v %s", err, output)
	}
	if err := unix.Close(fd); err != nil {
		t.Fatal(err)
	}
	fd = -1
	nativeWrite(t, enable, "0")
	if output, err := run(true); err != nil || !strings.Contains(output, "removed=2") {
		t.Fatalf("retry: %v %s", err, output)
	}
	if output, err := run(true); err != nil || !strings.Contains(output, "selected=0") {
		t.Fatalf("idempotence: %v %s", err, output)
	}
	data, err := os.ReadFile(filepath.Join(root, "kprobe_events"))
	if err != nil || !strings.Contains(string(data), keep) {
		t.Fatal("unselected control removed", err)
	}
	t.Log("generic non-DK kernel/user events: preview, duplicate statistics, enabled/busy preservation and retry passed")
}

func TestNativeTwoCollectorsKeepIndependentOwnership(t *testing.T) {
	root := nativeRoot(t)
	a, _, _ := nativeChild(t, root, "hold", false)
	b, _, _ := nativeChild(t, root, "hold", true)
	if err := a.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	a.Wait() //nolint:errcheck
	report, err := Recover(context.Background(), Options{Apply: true, HostProc: "/proc"})
	if err != nil || report.Removed != 2 || report.Live != 2 {
		t.Fatalf("another collector's hooks affected: %s %v", report, err)
	}
	if err := b.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := b.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestNativeCgroupOOMRecovery(t *testing.T) {
	root := nativeRoot(t)
	mount := t.TempDir()
	if err := unix.Mount("cgroup", mount, "cgroup", 0, "memory"); err != nil {
		t.Fatal(err)
	}
	defer unix.Unmount(mount, 0) //nolint:errcheck
	group := filepath.Join(mount, "dk-lifecycle-oom")
	if err := os.Mkdir(group, 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(group) //nolint:errcheck
	if err := os.WriteFile(filepath.Join(group, "memory.limit_in_bytes"), []byte("67108864"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd, _, state := nativeChild(t, root, "oom", false)
	if err := os.WriteFile(filepath.Join(group, "tasks"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state+".allocate", []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("expected kernel OOM SIGKILL: %v", err)
	}
	control, err := os.ReadFile(filepath.Join(group, "memory.oom_control"))
	if err != nil || !strings.Contains(string(control), "oom_kill 1") {
		t.Fatalf("OOM not verified: %s %v", control, err)
	}
	report, err := Recover(context.Background(), Options{Apply: true, HostProc: "/proc"})
	if err != nil || report.Removed != 2 {
		t.Fatalf("OOM orphan recovery: %s %v", report, err)
	}
}
