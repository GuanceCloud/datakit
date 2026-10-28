//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package procwatch

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	"github.com/cilium/ebpf/link"

	"golang.org/x/sys/unix"
)

// This fixture attaches only to explicitly supplied test binaries. It never
// bootstraps process watching or probes arbitrary applications on the host.
func TestNativeGoIDAndSchedulerCost(t *testing.T) {
	path := os.Getenv("DK_EBPF_TEST_GO_BIN")
	if path == "" {
		t.Skip("set explicit isolated Go fixture path")
	}
	if os.Geteuid() != 0 {
		t.Skip("isolated BPF test needs privilege")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	catalog := NewCatalog(ctx, WithSelfPID(os.Getpid()), WithTracing(true), WithTraceAllProc(true))
	watcher, err := NewProbeWatcher(catalog)
	if err != nil {
		t.Fatal(err)
	}
	watcher.forceScheduler = os.Getenv("DK_EBPF_TEST_SCHEDULER") == "1"
	defer func() {
		cancel()
		if err := watcher.Stop(); err != nil {
			t.Error(err)
		}
	}()
	mp, err := watcher.Runtime.LookupMap(mapTidToGoID)
	if err != nil {
		t.Fatal(err)
	}
	run := func(mode string, attached bool, loops int) map[string]uint64 {
		if !attached {
			if err := watcher.closeGoSyscallTracking(); err != nil {
				t.Fatal(err)
			}
			watcher.goSyscallTried = false
			state, key, _, err := watcher.binaries.Check(path)
			if err != nil {
				t.Fatal(err)
			}
			watcher.detachBinary(state, "test fixture")
			watcher.binaries.ClearInject(key)
		}
		fd, err := unix.Dup(mp.FD())
		if err != nil {
			t.Fatal(err)
		}
		mapFile := os.NewFile(uintptr(fd), "test-map")
		defer mapFile.Close()
		cmd := exec.Command(path, "-mode="+mode, "-loops="+strconv.Itoa(loops))
		if os.Getenv("DK_EBPF_TEST_CPU0") == "1" {
			cmd = exec.Command("/usr/bin/taskset", "1", path, "-mode="+mode, "-loops="+strconv.Itoa(loops))
		}
		sink, err := os.OpenFile("/dev/null", os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer sink.Close()
		cmd.ExtraFiles = []*os.File{mapFile, sink}
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stderr = os.Stderr
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		}()
		reader := bufio.NewReader(out)
		line, err := reader.ReadString('\n')
		if err != nil || line != "GOID_READY\n" {
			t.Fatal("fixture readiness", line, err)
		}
		var rawMap *ebpf.Map
		if mode == "verify" && os.Getenv("DK_EBPF_TEST_KERNEL_PID_CHECK") == "1" {
			rawMap = probeFixtureKernelPID(t, path)
		}
		if attached {
			if err = watcher.attachProcess(attachRequest{pid: cmd.Process.Pid, procDirFD: -1}); err != nil {
				t.Fatal(err)
			}
			if watcher.goSyscall != nil {
				t.Logf("GoID hooks=%d raw_fallback=%t", len(watcher.goSyscall.links), watcher.goSyscall.raw)
				if os.Getenv("DK_EBPF_TEST_REQUIRE_NAMED_SYSCALLS") == "1" && watcher.goSyscall.raw {
					t.Fatal("native named syscall set unexpectedly unavailable")
				}
			}
			pid := uint32(cmd.Process.Pid)
			var inject procInjectInfo
			injection, _ := watcher.Runtime.LookupMap(mapProcInject)
			if err := injection.Lookup(&pid, unsafe.Pointer(&inject)); err != nil {
				t.Fatal(err)
			}
			t.Logf("inject pid=%d value=%+v", pid, inject)
			path, err := os.Readlink("/proc/" + strconv.Itoa(cmd.Process.Pid) + "/exe")
			if err != nil {
				t.Fatal(err)
			}
			resolved, err := buildBinaryResolveResult(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("resolved fixture: %+v", resolved)
			watcher.Lock()
			info, ok := watcher.bindings[cmd.Process.Pid]
			watcher.Unlock()
			if !ok || !info.probeRef {
				t.Fatal("fixture was not attached")
			}
		}
		if _, err = in.Write([]byte("run\n")); err != nil {
			t.Fatal(err)
		}
		if err = in.Close(); err != nil {
			t.Fatal(err)
		}
		var result map[string]uint64
		var raw map[string]json.RawMessage
		if err = json.NewDecoder(reader).Decode(&raw); err != nil {
			t.Fatal(err)
		}
		result = make(map[string]uint64)
		for key, value := range raw {
			if key == "mode" {
				continue
			}
			var number uint64
			if err = json.Unmarshal(value, &number); err != nil {
				t.Fatal(err)
			}
			result[key] = number
		}
		if err = cmd.Wait(); err != nil {
			if rawMap != nil {
				var key uint32
				var value uint64
				if e := rawMap.Lookup(&key, &value); e != nil {
					t.Fatal(e)
				}
				t.Logf("raw kernel PID_TGID=%d tgid=%d expected local PID=%d", value, value>>32, cmd.Process.Pid)
				if value == 0 {
					t.Fatal("raw fixture uprobe never fired")
				}
				if value>>32 != uint64(cmd.Process.Pid) {
					t.Skip("fixture is inside a PID namespace: use native guest acceptance")
				}
			}
			var key, value uint64
			it := mp.Iterate()
			for n := 0; n < 8 && it.Next(&key, &value); n++ {
				t.Logf("map key=%d value=%d", key, value)
			}
			t.Fatal("fixture", result, err)
		}
		if attached {
			watcher.releaseProcess(cmd.Process.Pid)
		}
		t.Logf("Go fixture %s attached=%v: %+v", mode, attached, result)
		return result
	}
	verified := run("verify", true, 128)
	if verified["checks"] != 4096 || verified["failures"] != 0 {
		t.Fatal("GoID mismatch", verified)
	}
	if w := watcher; w.goSyscall != nil {
		// Neither a restart grace entry nor a queued target may lose tracking.
		w.closeIdleGoSyscallTracking()
		if w.goSyscall == nil {
			t.Fatal("tracking closed inside restart grace")
		}
		for _, state := range w.binaries.CollectExpired(time.Now().Add(time.Minute)) {
			w.detachBinary(state, "idle fixture")
		}
		w.pendingAttach[123456] = attachRequest{pid: 123456, procDirFD: -1}
		w.closeIdleGoSyscallTracking()
		if w.goSyscall == nil {
			t.Fatal("pending target lost tracking")
		}
		delete(w.pendingAttach, 123456)
		program := w.goSyscallProgram
		w.closeIdleGoSyscallTracking()
		if w.goSyscall != nil || w.goSyscallProgram != nil || w.goSyscallTried || program.FD() != -1 {
			t.Fatal("idle global syscall tracking was retained")
		}
		t.Log("idle global syscall hook removed; next target must reinstall and verify GoIDs")
	}
	rawVerified := run("rawverify", true, 128)
	if rawVerified["checks"] != 4096 || rawVerified["failures"] != 0 {
		t.Fatal("raw syscall GoID mismatch", rawVerified)
	}
	if os.Getenv("DK_EBPF_TEST_CGO") == "1" {
		cgo := run("cgoverify", true, 128)
		if cgo["checks"] != 4096 || cgo["failures"] != 0 {
			t.Fatalf("C I/O GoID association failed: %v", cgo)
		}
	}

	for n := 0; n < 3; n++ {
		off := run("bench", false, 4000)
		on := run("bench", true, 4000)
		t.Logf("SCHEDULER_COMPARE iteration=%d off_cpu_ns=%d on_cpu_ns=%d off_wall_ns=%d on_wall_ns=%d", n, off["cpu_ns"], on["cpu_ns"], off["wall_ns"], on["wall_ns"])
	}
	off := run("syscall", false, 4000)
	on := run("syscall", true, 4000)
	t.Logf("NON_IO_SYSCALL_COMPARE off_cpu_ns=%d on_cpu_ns=%d", off["cpu_ns"], on["cpu_ns"])
	// Caller-owned fixture directories can provide an alias to the same inode.
	if alias := os.Getenv("DK_EBPF_TEST_GO_ALIAS"); alias != "" {
		first, _, _, err := watcher.binaries.Check(path)
		if err != nil {
			t.Fatal(err)
		}
		second, _, fresh, err := watcher.binaries.Check(alias)
		if err != nil || fresh || first != second {
			t.Fatal("same-inode aliases duplicated a uprobe", err)
		}
	}
}

func probeFixtureKernelPID(t *testing.T, path string) *ebpf.Map {
	t.Helper()
	mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.Array, KeySize: 4, ValueSize: 8, MaxEntries: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mp.Close(); err != nil {
			t.Error(err)
		}
	})
	prog, err := ebpf.NewProgram(&ebpf.ProgramSpec{Type: ebpf.Kprobe, License: "GPL", Instructions: asm.Instructions{
		asm.FnGetCurrentPidTgid.Call(), asm.StoreMem(asm.R10, -16, asm.R0, asm.DWord), asm.StoreImm(asm.R10, -4, 0, asm.Word), asm.LoadMapPtr(asm.R1, mp.FD()), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -4), asm.Mov.Reg(asm.R3, asm.R10), asm.Add.Imm(asm.R3, -16), asm.Mov.Imm(asm.R4, 0), asm.FnMapUpdateElem.Call(), asm.Mov.Imm(asm.R0, 0), asm.Return()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := prog.Close(); err != nil {
			t.Error(err)
		}
	})
	result, err := buildBinaryResolveResult(path)
	if err != nil {
		t.Fatal(err)
	}
	ex, err := link.OpenExecutable(path)
	if err != nil {
		t.Fatal(err)
	}
	hook, err := ex.Uprobe("runtime.execute", prog, &link.UprobeOptions{Address: result.symbol.Start})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := hook.Close(); err != nil {
			t.Error(err)
		}
	})
	return mp
}

func TestNativeSharedBinaryInjection(t *testing.T) {
	path := os.Getenv("DK_EBPF_TEST_GO_BIN")
	if path == "" || os.Geteuid() != 0 {
		t.Skip("explicit isolated Go fixture and BPF privilege required")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := NewCatalog(ctx, WithSelfPID(os.Getpid()), WithTracing(true), WithTraceAllProc(true))
	w, err := NewProbeWatcher(c)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		if err := w.Stop(); err != nil {
			t.Error(err)
		}
	}()
	mp, err := w.Runtime.LookupMap(mapTidToGoID)
	if err != nil {
		t.Fatal(err)
	}
	type child struct {
		cmd    *exec.Cmd
		input  io.WriteCloser
		reader *bufio.Reader
	}
	var children []child
	for index := 0; index < 2; index++ {
		selected := path
		if index == 1 && os.Getenv("DK_EBPF_TEST_GO_ALIAS") != "" {
			selected = os.Getenv("DK_EBPF_TEST_GO_ALIAS")
		}
		fd, err := unix.Dup(mp.FD())
		if err != nil {
			t.Fatal(err)
		}
		file := os.NewFile(uintptr(fd), "map")
		defer file.Close()
		cmd := exec.Command(selected, "-mode=verify", "-hold", "-loops=128")
		sink, err := os.OpenFile("/dev/null", os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer sink.Close()
		cmd.ExtraFiles = []*os.File{file, sink}
		cmd.Stderr = os.Stderr
		input, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		output, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		}()
		reader := bufio.NewReader(output)
		line, err := reader.ReadString('\n')
		if err != nil || line != "GOID_READY\n" {
			t.Fatal(line, err)
		}
		if err = w.attachProcess(attachRequest{pid: cmd.Process.Pid, procDirFD: -1}); err != nil {
			t.Fatal(err)
		}
		children = append(children, child{cmd, input, reader})
	}
	if len(w.binaries.records) != 1 || len(w.bindings) != 2 {
		t.Fatal("shared inode did not reuse one probe", len(w.binaries.records), len(w.bindings))
	}
	for _, child := range children {
		if _, err = child.input.Write([]byte("run\n")); err != nil {
			t.Fatal(err)
		}
	}
	for _, child := range children {
		var result struct {
			Checks   uint64 `json:"checks"`
			Failures uint64 `json:"failures"`
		}
		if err = json.NewDecoder(child.reader).Decode(&result); err != nil {
			t.Fatal(err)
		}
		if result.Checks != 4096 || result.Failures != 0 {
			t.Fatal("shared binary injection corrupted GoID", child.cmd.Process.Pid, result)
		}
		t.Logf("shared PID=%d verified GoIDs=%d", child.cmd.Process.Pid, result.Checks)
	}
	// Probe ownership must remain valid even if all process labels are evicted.
	for _, child := range children {
		c.active.Del(child.cmd.Process.Pid)
		w.releaseProcess(child.cmd.Process.Pid)
		if err = child.input.Close(); err != nil {
			t.Fatal(err)
		}
		if err = child.cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	if len(w.bindings) != 0 {
		t.Fatal("evicted metadata leaked probe ownership")
	}
	for _, state := range w.binaries.records {
		if state.refCnt != 0 {
			t.Fatal("binary refs were owned by evictable metadata")
		}
	}
}
