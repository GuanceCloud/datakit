//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// Copyright 2021-present Guance, Inc.

package procwatch

import (
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	"github.com/cilium/ebpf/link"
	"golang.org/x/sys/unix"
)

type syscallTestCloser struct {
	closed int
	fail   bool
}

func (c *syscallTestCloser) Close() error {
	c.closed++
	if c.fail {
		return errors.New("close failure")
	}
	return nil
}

func TestGoSyscallHooksAtomicFallback(t *testing.T) {
	for _, failClose := range []bool{false, true} {
		var opened []*syscallTestCloser
		raw := 0
		hooks, err := attachGoSyscallHooks("amd64", func(group, name string) (io.Closer, error) {
			if group == "raw_syscalls" {
				raw++
				return &syscallTestCloser{}, nil
			}
			if name == "sys_enter_close" {
				return nil, errors.New("tracepoint unavailable")
			}
			c := &syscallTestCloser{fail: failClose}
			opened = append(opened, c)
			return c, nil
		})
		for _, c := range opened {
			if c.closed != 1 {
				t.Fatal("partial named set retained")
			}
		}
		if failClose {
			if err == nil || hooks != nil || raw != 0 {
				t.Fatal("fallback overlapped failed cleanup", err)
			}
		} else {
			if err != nil || hooks == nil || !hooks.raw || raw != 1 || len(hooks.links) != 1 {
				t.Fatal("incomplete fallback", err)
			}
			if err := hooks.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestGoSyscallTracepointsAndAliases(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64", "386"} {
		seen := map[int32]bool{}
		for _, call := range goTrackedSyscalls(arch) {
			if seen[call.id] || len(call.events) == 0 {
				t.Fatal("ambiguous syscall", arch, call)
			}
			seen[call.id] = true
			for _, name := range call.events {
				if !strings.HasPrefix(name, "sys_enter_") {
					t.Fatal(name)
				}
			}
		}
		if len(seen) != 19 {
			t.Fatal("ABI lost syscall coverage", arch, len(seen))
		}
	}
	count := 0
	hooks, err := attachGoSyscallHooks("amd64", func(group, name string) (io.Closer, error) {
		if group != "syscalls" {
			t.Fatal("alias caused raw fallback")
		}
		if name == "sys_enter_sendfile64" {
			return nil, errors.New("older name")
		}
		count++
		return &syscallTestCloser{}, nil
	})
	if err != nil || hooks.raw || count != 19 {
		t.Fatal("sendfile alias lost coverage", err, count)
	}
	if err := hooks.Close(); err != nil {
		t.Fatal(err)
	}
}

// Count actual callbacks on one locked native test thread. Other runtime
// threads may perform unrelated I/O; they must not contaminate the predicate.
func TestNativeGoSyscallHookScope(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_HOOK_TESTS") != "1" {
		t.Skip("disposable native guest only")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	thread := uint64(uint32(unix.Getpid()))<<32 | uint64(uint32(unix.Gettid()))
	counts, err := ebpf.NewMap(&ebpf.MapSpec{Name: "syscall_calls", Type: ebpf.Array, KeySize: 4, ValueSize: 8, MaxEntries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer counts.Close() //nolint:errcheck
	program, err := ebpf.NewProgram(&ebpf.ProgramSpec{Name: "syscall_scope", Type: ebpf.TracePoint, License: "GPL", Instructions: asm.Instructions{
		asm.FnGetCurrentPidTgid.Call(), asm.LoadImm(asm.R1, int64(thread), asm.DWord), asm.JNE.Reg(asm.R0, asm.R1, "done"),
		asm.StoreImm(asm.R10, -4, 0, asm.Word), asm.LoadMapPtr(asm.R1, counts.FD()), asm.Mov.Reg(asm.R2, asm.R10), asm.Add.Imm(asm.R2, -4), asm.FnMapLookupElem.Call(),
		asm.JEq.Imm(asm.R0, 0, "done"), asm.Mov.Imm(asm.R1, 1), asm.StoreXAdd(asm.R0, asm.R1, asm.DWord),
		asm.Mov.Imm(asm.R0, 0).WithSymbol("done"), asm.Return(),
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer program.Close() //nolint:errcheck
	attach := func(group, name string) (io.Closer, error) { return link.Tracepoint(group, name, program, nil) }
	fdCount := func() int {
		t.Helper()
		files, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		return len(files)
	}
	baseFD := fdCount()
	named, err := attachGoSyscallHooks(runtime.GOARCH, attach)
	if err != nil {
		t.Fatal(err)
	}
	defer named.Close() //nolint:errcheck
	if named.raw {
		t.Fatal("guest lacks complete named syscall set")
	}
	namedFD := fdCount() - baseFD
	readCount := func() uint64 {
		t.Helper()
		var value uint64
		if err := counts.Lookup(uint32(0), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := readCount()
	for n := 0; n < 10000; n++ {
		unix.RawSyscall(unix.SYS_GETPID, 0, 0, 0)
	}
	after := readCount()
	if after != before {
		t.Fatalf("unrelated getpid syscalls invoked named program: %d", after-before)
	}
	for _, call := range goTrackedSyscalls(runtime.GOARCH) {
		before := readCount()
		// An invalid FD (or socketcall operation) exercises only the native
		// entry/ABI mapping, without touching a real socket or user buffer.
		unix.RawSyscall6(uintptr(call.id), ^uintptr(0), 0, 0, 0, 0, 0)
		if delta := readCount() - before; delta != 1 {
			t.Fatalf("syscall %d named entry callbacks=%d want=1", call.id, delta)
		}
	}
	fd, err := unix.Open("/dev/null", unix.O_WRONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unix.Write(fd, []byte{1}); err != nil {
		t.Fatal(err)
	}
	if err := unix.Close(fd); err != nil {
		t.Fatal(err)
	}
	if readCount() <= after {
		t.Fatal("named I/O hook did not execute")
	}
	if err := named.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := attach("raw_syscalls", "sys_enter")
	if err != nil {
		t.Fatal(err)
	}
	rawFD := fdCount() - baseFD
	before = readCount()
	for n := 0; n < 10000; n++ {
		unix.RawSyscall(unix.SYS_GETPID, 0, 0, 0)
	}
	after = readCount()
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if after-before < 10000 {
		t.Fatalf("raw positive control did not execute: %d", after-before)
	}
	if remaining := fdCount(); remaining != baseFD {
		t.Fatalf("syscall hooks retained FDs: before=%d after=%d", baseFD, remaining)
	}
	t.Logf("10000 unrelated getpid syscalls: named=0 program executions, raw=%d; all 19 named I/O entries and valid write passed; named_FDs=%d raw_FDs=%d; final FDs balanced", after-before, namedFD, rawFD)
}
