//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l7flow

import (
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

func TestNativeRecoveryDrainsBeforeBurstExhaustsBackup(t *testing.T) {
	path := os.Getenv("DK_EBPF_RECOVERY_FIXTURE")
	if path == "" {
		t.Skip("requires isolated production recovery helper")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var original, one unix.CPUSet
	if err := unix.SchedGetaffinity(0, &original); err != nil {
		t.Fatal(err)
	}
	one.Set(0)
	if err := unix.SchedSetaffinity(0, &one); err != nil {
		t.Fatal(err)
	}
	defer unix.SchedSetaffinity(0, &original) //nolint:errcheck
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck
	spec, err := ebpf.LoadCollectionSpec(path)
	if err != nil {
		t.Fatal(err)
	}
	limits := make(map[string]uint32)
	for name := range spec.Maps {
		if name != "mp_apiflow_recovery" && name != "mp_apiflow_recovery_claims" && name != "mp_apiflow_failures" && name != "mp_upload_netwrk_events" {
			limits[name] = 1
		}
	}
	first, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	var delivered, previous atomic.Uint64
	var corrupt atomic.Bool
	recovery := newAPIEventRecovery(func(cpu int, raw []byte, _ *bpfutil.PerfStream, _ *bpfutil.Runtime) {
		if delivered.Load() == 0 {
			close(first)
			<-release
		}
		event := (*CNetEventComm)(unsafe.Pointer(&raw[eventsHdrSize]))
		if cpu != 0 || event.meta.source_seq != previous.Load()+1 {
			corrupt.Store(true)
		}
		previous.Store(event.meta.source_seq)
		delivered.Add(1)
	})
	rt, err := bpfutil.LoadRuntimeFromReader(f, bpfutil.LoadOptions{MapMaxEntries: limits}, nil, []bpfutil.PerfReaderSpec{{
		MapName: "mp_upload_netwrk_events", BufferSize: os.Getpagesize(), PollInterval: 100 * time.Millisecond,
		DataHandler: recovery.handle, DrainHandler: recovery.drain,
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		releaseOnce.Do(func() { close(release) })
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	prog, err := rt.LookupProgram("recovery_fixture")
	if err != nil {
		t.Fatal(err)
	}
	var hook link.Link
	for _, name := range []string{"__x64_sys_getpgid", "__ia32_sys_getpgid", "SyS_getpgid", "sys_getpgid"} {
		hook, err = link.Kprobe(name, prog, nil)
		if err == nil {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	defer hook.Close() //nolint:errcheck
	emit := func(n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			if _, err := unix.Getpgid(0); err != nil {
				t.Fatal(err)
			}
		}
	}
	emit(1)
	select {
	case <-first:
	case <-time.After(time.Second):
		t.Fatal("initial perf record missing")
	}
	// Emulate one short consumer scheduling pause, then keep producing a paced
	// burst. Backup must be drained as soon as the perf consumer runs again,
	// rather than waiting an idle polling period while producers are ACK-gated.
	emit(1024)
	releaseOnce.Do(func() { close(release) })
	const bursts = 64
	for i := 0; i < bursts; i++ {
		emit(64)
		time.Sleep(time.Millisecond)
	}
	const want = 1 + 1024 + bursts*64
	end := time.Now().Add(3 * time.Second)
	for delivered.Load() != want && time.Now().Before(end) {
		time.Sleep(10 * time.Millisecond)
	}
	failures, err := rt.LookupMap("mp_apiflow_failures")
	if err != nil {
		t.Fatal(err)
	}
	var reason uint32 = 12
	var rejected uint64
	if err := failures.Lookup(&reason, &rejected); err != nil {
		t.Fatal(err)
	}
	t.Logf("produced=%d delivered=%d rejected=%d corrupt=%t", want, delivered.Load(), rejected, corrupt.Load())
	if delivered.Load() != want || rejected != 0 || corrupt.Load() {
		t.Fatal("recovery polling lost or reordered the resumed burst")
	}
}

func BenchmarkNativeRecoveryIdle(b *testing.B) {
	if os.Getenv("DK_EBPF_RECOVERY_FIXTURE") == "" {
		b.Skip("requires isolated BPF maps")
	}
	makeMap := func(kind ebpf.MapType, size uint32) *ebpf.Map {
		b.Helper()
		mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: kind, KeySize: 4, ValueSize: size, MaxEntries: 1})
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() {
			if err := mp.Close(); err != nil {
				b.Error(err)
			}
		})
		return mp
	}
	r := newAPIEventRecovery(nil)
	r.entries = makeMap(ebpf.Array, uint32(eventsHdrSize+commHdrSize))
	r.claims = makeMap(ebpf.Hash, 16)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if more, err := r.drain(nil, nil, false); err != nil || more {
			b.Fatal(more, err)
		}
	}
}
