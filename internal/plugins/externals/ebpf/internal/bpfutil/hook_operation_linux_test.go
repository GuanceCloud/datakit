//go:build linux

package bpfutil

import (
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	"golang.org/x/sys/unix"
)

func TestPendingHookDoesNotBlockRuntimeCloseOrMapLookup(t *testing.T) {
	r := &Runtime{}
	entered, unblock, result := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var releases, cleanups atomic.Int32
	spec := HookSpec{ID: HookID{UID: "blocked", Program: "uprobe"}}
	go func() {
		result <- r.attachHook(spec, func(s HookSpec) (*attachedProbe, func(), error) {
			return &attachedProbe{ProbeSpec: s}, func() { releases.Add(1) }, nil
		}, func(*attachedProbe) error { close(entered); <-unblock; return nil }, func(*attachedProbe) error { cleanups.Add(1); return nil })
	}()
	<-entered
	defer func() {
		close(unblock)
		if err := <-result; !errors.Is(err, errHookCanceled) {
			t.Errorf("late attach: %v", err)
		}
	}()
	done := make(chan error, 1)
	go func() { _, _ = r.LookupMap("missing"); done <- r.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("runtime blocked behind file I/O")
	}
	if releases.Load() != 0 || cleanups.Load() != 0 {
		t.Fatal("pending operation ownership released early")
	}
	if _, ok := r.LookupHook(spec.ID); ok {
		t.Fatal("pending hook advertised as active")
	}
	if err := r.AttachHook(spec); !errors.Is(err, errHookCanceled) {
		t.Fatalf("closed runtime admitted hook: %v", err)
	}
}

func TestHookCancellationKeepsKeyAndAdmissionUntilCompletion(t *testing.T) {
	r := &Runtime{}
	entered, unblock, result := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var releases, cleanups atomic.Int32
	spec := HookSpec{ID: HookID{UID: "same", Program: "uprobe"}}
	prepare := func(s HookSpec) (*attachedProbe, func(), error) {
		return &attachedProbe{ProbeSpec: s}, func() { releases.Add(1) }, nil
	}
	attach := func(*attachedProbe) error { close(entered); <-unblock; return nil }
	detach := func(*attachedProbe) error { cleanups.Add(1); return nil }
	go func() { result <- r.attachHook(spec, prepare, attach, detach) }()
	<-entered
	if err := r.DetachHookSpec(spec.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.attachHook(spec, prepare, attach, detach); !errors.Is(err, errHookBusy) {
		t.Fatalf("canceled pending key reused: %v", err)
	}
	close(unblock)
	if err := <-result; !errors.Is(err, errHookCanceled) {
		t.Fatal(err)
	}
	if releases.Load() != 1 || cleanups.Load() != 1 {
		t.Fatalf("ownership released %d cleanup %d", releases.Load(), cleanups.Load())
	}
	if _, ok := r.LookupHook(spec.ID); ok {
		t.Fatal("canceled hook published")
	}
	if err := r.attachHook(spec, prepare, func(*attachedProbe) error { return nil }, detach); err != nil {
		t.Fatal(err)
	}
	if releases.Load() != 2 {
		t.Fatal("program duplicate retained after successful attachment")
	}
}

func TestHookGlobalBudgetSurvivesCanceledOperations(t *testing.T) {
	const capacity = 8
	unblock := make(chan struct{})
	entered := make(chan struct{}, capacity)
	results := make(chan error, capacity)
	runtimes := make([]*Runtime, capacity)
	prepare := func(s HookSpec) (*attachedProbe, func(), error) { return &attachedProbe{ProbeSpec: s}, func() {}, nil }
	attach := func(*attachedProbe) error { entered <- struct{}{}; <-unblock; return nil }
	detach := func(*attachedProbe) error { return nil }
	spec := HookSpec{ID: HookID{UID: "budget", Program: "uprobe"}}
	for i := range runtimes {
		runtimes[i] = &Runtime{}
		r := runtimes[i]
		go func() { results <- r.attachHook(spec, prepare, attach, detach) }()
	}
	for range capacity {
		<-entered
	}
	for _, r := range runtimes {
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
	}
	extra := &Runtime{}
	if err := extra.attachHook(spec, prepare, attach, detach); !errors.Is(err, errHookBusy) {
		t.Fatalf("budget reset by cancellation: %v", err)
	}
	close(unblock)
	for range capacity {
		if err := <-results; !errors.Is(err, errHookCanceled) {
			t.Fatal(err)
		}
	}
	if err := extra.attachHook(spec, prepare, func(*attachedProbe) error { return nil }, detach); err != nil {
		t.Fatalf("budget did not recover: %v", err)
	}
}

func TestHookReplacementDetachesOutsideRuntimeLock(t *testing.T) {
	spec := HookSpec{ID: HookID{UID: "replace", Program: "uprobe"}, BinaryPath: "new"}
	old := &attachedProbe{ProbeSpec: HookSpec{ID: spec.ID, BinaryPath: "old"}}
	r := &Runtime{dynamicProbes: map[string]*attachedProbe{probeKey(spec.ID): old}}
	detachErr := errors.New("detach failed")
	var cleanups int
	err := r.attachHook(spec, func(s HookSpec) (*attachedProbe, func(), error) { return &attachedProbe{ProbeSpec: s}, func() {}, nil }, func(*attachedProbe) error { t.Fatal("attached after failed replacement detach"); return nil }, func(p *attachedProbe) error {
		_, _ = r.LookupMap("missing")
		cleanups++
		if p == old {
			return detachErr
		}
		return nil
	})
	if !errors.Is(err, detachErr) || cleanups != 2 {
		t.Fatalf("replacement cleanup %d: %v", cleanups, err)
	}
	if _, ok := r.LookupHook(spec.ID); ok {
		t.Fatal("failed replacement advertised")
	}
}

func TestNativeDynamicSocketHookOwnsDescriptors(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_HOOK_TESTS") != "1" {
		t.Skip("disposable native VM only")
	}
	program, err := ebpf.NewProgram(&ebpf.ProgramSpec{Name: "hook_ownership", Type: ebpf.SocketFilter, License: "MIT", Instructions: asm.Instructions{asm.Mov.Imm(asm.R0, 1), asm.Return()}})
	if err != nil {
		if errors.Is(err, unix.EPERM) || errors.Is(err, unix.ENOSYS) {
			t.Skipf("native BPF unavailable: %v", err)
		}
		t.Fatal(err)
	}
	r := &Runtime{collection: &ebpf.Collection{Programs: map[string]*ebpf.Program{"filter": program}}, spec: &ebpf.CollectionSpec{Programs: map[string]*ebpf.ProgramSpec{"filter": {SectionName: "socket"}}}}
	defer r.Close() //nolint:errcheck
	before, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for range 100 {
		fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		spec := HookSpec{ID: HookID{UID: "socket", Program: "filter"}, SocketFD: fd}
		err = r.AttachHook(spec)
		_ = unix.Close(fd)
		if err != nil {
			t.Fatal(err)
		}
		if err = r.DetachHookSpec(spec.ID); err != nil {
			t.Fatalf("closed caller FD broke owned socket: %v", err)
		}
	}
	after, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("FD leak: before=%d after=%d", len(before), len(after))
	}
}

func TestRuntimeStartDoesNotReviveStoppedProbes(t *testing.T) {
	r := &Runtime{}
	if err := r.DetachProbes(); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(); !errors.Is(err, errHookCanceled) {
		t.Fatalf("revived stopped runtime: %v", err)
	}
	r = &Runtime{starting: true}
	if err := r.Start(); !errors.Is(err, errHookBusy) {
		t.Fatalf("concurrent start admitted: %v", err)
	}
}

func TestHookKeyStaysReservedThroughCanceledCleanup(t *testing.T) {
	r := &Runtime{}
	entered, attachRelease, cleanupEntered, cleanupRelease := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	spec := HookSpec{ID: HookID{UID: "cleanup", Program: "uprobe"}}
	prepare := func(s HookSpec) (*attachedProbe, func(), error) { return &attachedProbe{ProbeSpec: s}, func() {}, nil }
	go func() {
		result <- r.attachHook(spec, prepare, func(*attachedProbe) error { close(entered); <-attachRelease; return nil }, func(*attachedProbe) error { close(cleanupEntered); <-cleanupRelease; return nil })
	}()
	<-entered
	if err := r.DetachHookSpec(spec.ID); err != nil {
		t.Fatal(err)
	}
	close(attachRelease)
	<-cleanupEntered
	err := r.attachHook(spec, prepare, func(*attachedProbe) error { return nil }, func(*attachedProbe) error { return nil })
	close(cleanupRelease)
	if !errors.Is(err, errHookBusy) {
		t.Errorf("same key reused before canceled socket detach: %v", err)
	}
	if err := <-result; !errors.Is(err, errHookCanceled) {
		t.Fatal(err)
	}
}

func TestActiveDetachReservesKeyWithoutBlockingRuntime(t *testing.T) {
	spec := HookSpec{ID: HookID{UID: "detach", Program: "uprobe"}}
	probe := &attachedProbe{ProbeSpec: spec}
	r := &Runtime{dynamicProbes: map[string]*attachedProbe{probeKey(spec.ID): probe}}
	probe.mu.Lock()
	locked := true
	defer func() {
		if locked {
			probe.mu.Unlock()
		}
	}()
	result := make(chan error, 1)
	go func() { result <- r.DetachHookSpec(spec.ID) }()
	deadline := time.Now().Add(time.Second)
	for {
		r.mu.RLock()
		pending := r.pendingHooks[probeKey(spec.ID)] != nil
		r.mu.RUnlock()
		if pending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("detach did not release runtime lock")
		}
		time.Sleep(time.Millisecond)
	}
	err := r.attachHook(spec, func(s HookSpec) (*attachedProbe, func(), error) { return &attachedProbe{ProbeSpec: s}, func() {}, nil }, func(*attachedProbe) error { return nil }, func(*attachedProbe) error { return nil })
	if !errors.Is(err, errHookBusy) {
		t.Fatalf("reused key while socket detach pending: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	probe.mu.Unlock()
	locked = false
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}
