// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package bpfutil

import (
	"debug/elf"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	"golang.org/x/sys/unix"
)

func TestNativePMUHandlesCloseWithoutTracefs(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_HOOK_TESTS") != "1" {
		t.Skip("disposable native VM with kprobe/uprobe PMUs only")
	}
	// Run in a separate test process from the forced-fallback fixture: the
	// SDK caches feature detection. No maxactive override is requested here.
	tracefsSnapshot := func() string {
		var snapshot strings.Builder
		for _, name := range []string{"kprobe_events", "uprobe_events"} {
			data, err := os.ReadFile(filepath.Join("/sys/kernel/tracing", name))
			if err != nil {
				t.Fatal(err)
			}
			snapshot.WriteString(name + "\n")
			snapshot.Write(data)
		}
		return snapshot.String()
	}
	perfFDs := func() int {
		files, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, file := range files {
			target, err := os.Readlink(filepath.Join("/proc/self/fd", file.Name()))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if strings.Contains(target, "perf_event") {
				count++
			}
		}
		return count
	}
	f, err := elf.Open("/bin/busybox")
	if err != nil {
		t.Fatal(err)
	}
	offset := f.Section(".text").Offset
	f.Close() //nolint:errcheck
	program, err := ebpf.NewProgram(&ebpf.ProgramSpec{Name: "lifecycle_pmu", Type: ebpf.Kprobe, License: "GPL", Instructions: asm.Instructions{asm.Mov.Imm(asm.R0, 0), asm.Return()}})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{collection: &ebpf.Collection{Programs: map[string]*ebpf.Program{"probe": program}}}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	r.staticProbes = []*attachedProbe{
		{program: program, sectionName: "kprobe/tcp_recvmsg"},
		{program: program, sectionName: "kretprobe/tcp_recvmsg"},
		{program: program, sectionName: "uprobe/fixture_entry", ProbeSpec: ProbeSpec{BinaryPath: "/bin/busybox", UprobeOffset: offset}},
		{program: program, sectionName: "uretprobe/fixture_return", ProbeSpec: ProbeSpec{BinaryPath: "/bin/busybox", UprobeOffset: offset}},
	}
	before, fdBefore := tracefsSnapshot(), perfFDs()
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	if got := perfFDs(); got != fdBefore+4 {
		t.Fatalf("expected four PMU perf FDs: before=%d active=%d", fdBefore, got)
	}
	if tracefsSnapshot() != before {
		t.Fatal("PMU attachment created a tracefs definition")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if perfFDs() != fdBefore || tracefsSnapshot() != before {
		t.Fatal("PMU close retained perf FDs or changed tracefs")
	}
	t.Log("four PMU entry/return kernel/user probes: no tracefs definitions; perf FDs restored after Close")
}

func TestNativeTraceFSRemoveRetriesAfterPerfClose(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_HOOK_TESTS") != "1" {
		t.Skip("disposable native VM only")
	}
	program, err := ebpf.NewProgram(&ebpf.ProgramSpec{Name: "lifecycle_retry", Type: ebpf.Kprobe, License: "GPL", Instructions: asm.Instructions{asm.Mov.Imm(asm.R0, 0), asm.Return()}})
	if err != nil {
		t.Fatal(err)
	}
	defer program.Close() //nolint:errcheck
	probe := &attachedProbe{program: program, sectionName: "kretprobe/tcp_close", ProbeSpec: ProbeSpec{KProbeMaxActive: 128}}
	if err := attachProbe(probe); err != nil {
		t.Fatal(err)
	}
	const root = "/sys/kernel/tracing"
	control := filepath.Join(root, "kprobe_events")
	lines, err := os.ReadFile(control)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Fields(string(lines))
	if len(parts) != 2 {
		t.Fatalf("expected one forced tracefs event: %q", lines)
	}
	_, event, _ := strings.Cut(parts[0], ":")
	path := filepath.Join(root, "events", event)
	idText, err := os.ReadFile(filepath.Join(path, "id"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := strconv.ParseUint(strings.TrimSpace(string(idText)), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	attr := unix.PerfEventAttr{Type: unix.PERF_TYPE_TRACEPOINT, Size: unix.PERF_ATTR_SIZE_VER1, Config: id, Bits: unix.PerfBitDisabled}
	fd, err := unix.PerfEventOpen(&attr, -1, 0, -1, 0)
	if err != nil {
		t.Fatal(err)
	}
	hook := HookID{Program: "held"}
	runtime := &Runtime{dynamicProbes: map[string]*attachedProbe{probeKey(hook): probe}}
	busy := runtime.DetachHookSpec(hook)
	if err := unix.Close(fd); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(busy, unix.EBUSY) {
		t.Fatalf("expected kernel perf protection, got %v", busy)
	}
	if err := runtime.attachHook(HookSpec{}, func(HookSpec) (*attachedProbe, func(), error) {
		return &attachedProbe{}, func() {}, nil
	}, func(*attachedProbe) error { return nil }, detachProbe); err != nil {
		t.Fatalf("released perf reference still blocked new hooks: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("retry did not remove tracefs event %q: %v", event, err)
	}
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestNativeTraceFSRemoveRetriesAfterOpenFailure(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_HOOK_TESTS") != "1" {
		t.Skip("disposable native VM only")
	}
	program, err := ebpf.NewProgram(&ebpf.ProgramSpec{Name: "lifecycle_retry", Type: ebpf.Kprobe, License: "GPL", Instructions: asm.Instructions{asm.Mov.Imm(asm.R0, 0), asm.Return()}})
	if err != nil {
		t.Fatal(err)
	}
	defer program.Close() //nolint:errcheck
	newProbe := func() *attachedProbe {
		t.Helper()
		probe := &attachedProbe{program: program, sectionName: "kretprobe/tcp_close", ProbeSpec: ProbeSpec{KProbeMaxActive: 128}}
		if err := attachProbe(probe); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := detachProbe(probe); err != nil {
				t.Error(err)
			}
		})
		return probe
	}
	probe, sibling := newProbe(), newProbe()
	const control = "/sys/kernel/tracing/kprobe_events"
	if err := unix.Mount(control, control, "", unix.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	mounted := true
	t.Cleanup(func() {
		if mounted {
			if err := unix.Unmount(control, 0); err != nil {
				t.Error(err)
			}
		}
	})
	if err := unix.Mount("", control, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY, ""); err != nil {
		t.Fatal(err)
	}
	hook := HookID{Program: "target"}
	runtime := &Runtime{dynamicProbes: map[string]*attachedProbe{probeKey(hook): probe}}
	if err := runtime.DetachHookSpec(hook); !errors.Is(err, unix.EROFS) {
		t.Fatalf("expected read-only control to fail open: %v", err)
	}
	retry, ok := probe.link.(*traceFSRemoval)
	if !ok {
		t.Fatal("tracefs retry was not installed")
	}
	if err := runtime.retryRetiredProbes(); !errors.Is(err, unix.EROFS) || retry.event.Control != control {
		t.Fatalf("read-only control lost the resolved event: %v", err)
	}
	resolved := retry.event
	if err := runtime.retryRetiredProbes(); !errors.Is(err, unix.EROFS) || retry.event != resolved {
		t.Fatalf("repeated read-only failure did not reuse the event: %v", err)
	}
	if err := unix.Unmount(control, 0); err != nil {
		t.Fatal(err)
	}
	mounted = false
	if err := unix.Mount("/sys/kernel/tracing/uprobe_events", control, "", unix.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	mounted = true
	var pathErr *os.PathError
	if err := runtime.retryRetiredProbes(); !errors.As(err, &pathErr) || pathErr.Op != "verify" || retry.event.Control != "" {
		t.Fatalf("changed control file did not invalidate the event: %v", err)
	}
	if err := unix.Unmount(control, 0); err != nil {
		t.Fatal(err)
	}
	mounted = false
	if err := runtime.attachHook(HookSpec{}, func(HookSpec) (*attachedProbe, func(), error) {
		return &attachedProbe{}, func() {}, nil
	}, func(*attachedProbe) error { return nil }, detachProbe); err != nil {
		t.Fatalf("writable control did not restore hook admission: %v", err)
	}
	data, err := os.ReadFile(control)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), ":"+probe.traceFSPrefix+"_") || !strings.Contains(string(data), ":"+sibling.traceFSPrefix+"_") {
		t.Fatalf("retry did not isolate the failed attachment: %s", data)
	}
}

func TestNativeOwnedStaticHooksAndRollback(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_HOOK_TESTS") != "1" {
		t.Skip("disposable native VM only")
	}
	// Force both PMU fallbacks in this isolated mount namespace. In particular,
	// uprobes must also receive an owner prefix, not the library's generic one.
	for _, kind := range []string{"kprobe", "uprobe"} {
		path := "/sys/bus/event_source/devices/" + kind
		if err := unix.Mount(t.TempDir(), path, "", unix.MS_BIND, ""); err != nil {
			t.Fatal(err)
		}
		defer unix.Unmount(path, 0) //nolint:errcheck
	}
	f, err := elf.Open("/bin/busybox")
	if err != nil {
		t.Fatal(err)
	}
	offset := f.Section(".text").Offset
	f.Close() //nolint:errcheck
	root := "/sys/kernel/tracing"
	countOwned := func() int {
		count := 0
		for _, file := range []string{"kprobe_events", "uprobe_events"} {
			data, err := os.ReadFile(filepath.Join(root, file))
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(string(data), "\n") {
				if strings.Contains(line, ":dk1_") {
					count++
				}
			}
		}
		return count
	}
	for _, rollback := range []bool{false, true} {
		program, err := ebpf.NewProgram(&ebpf.ProgramSpec{Name: "lifecycle_owned", Type: ebpf.Kprobe, License: "GPL", Instructions: asm.Instructions{asm.Mov.Imm(asm.R0, 0), asm.Return()}})
		if err != nil {
			t.Fatal(err)
		}
		r := &Runtime{collection: &ebpf.Collection{Programs: map[string]*ebpf.Program{"probe": program}}}
		r.staticProbes = []*attachedProbe{
			{program: program, sectionName: "kprobe/tcp_recvmsg"},
			{program: program, sectionName: "kretprobe/tcp_recvmsg", ProbeSpec: ProbeSpec{KProbeMaxActive: 128, TraceFSPrefix: TraceFSOwnerPrefix("dknf")}},
			{program: program, sectionName: "kretprobe/tcp_recvmsg", ProbeSpec: ProbeSpec{KProbeMaxActive: 128, TraceFSPrefix: TraceFSOwnerPrefix("api")}},
			{program: program, sectionName: "uprobe/fixture_entry", ProbeSpec: ProbeSpec{BinaryPath: "/bin/busybox", UprobeOffset: offset}},
			{program: program, sectionName: "uretprobe/fixture_return", ProbeSpec: ProbeSpec{BinaryPath: "/bin/busybox", UprobeOffset: offset}},
		}
		if rollback {
			r.staticProbes = append(r.staticProbes, &attachedProbe{program: program, sectionName: "unsupported"})
		}
		err = r.Start()
		if rollback {
			if err == nil || countOwned() != 0 {
				t.Fatalf("failed initialization left hooks: %d %v", countOwned(), err)
			}
		} else if err != nil || countOwned() != 5 {
			t.Fatalf("all attachment families not owned: %d %v", countOwned(), err)
		}
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		if countOwned() != 0 {
			t.Fatal("runtime close left owned tracefs events")
		}
	}
}
