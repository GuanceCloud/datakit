//go:build linux

package l7flow

import (
	"errors"
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
	"github.com/cilium/ebpf/perf"
	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

func TestNativeRecoveryPublicationCapacityAndAck(t *testing.T) {
	path := os.Getenv("DK_EBPF_RECOVERY_FIXTURE")
	if path == "" {
		t.Skip("isolated production-helper fixture only")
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
	defer func() {
		if err := unix.SchedSetaffinity(0, &original); err != nil {
			t.Error(err)
		}
	}()
	spec, err := ebpf.LoadCollectionSpec(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, mp := range spec.Maps {
		if name == "mp_apiflow_recovery" || name == "mp_apiflow_recovery_claims" || name == "mp_apiflow_failures" || name == "mp_upload_netwrk_events" {
			continue
		}
		mp.MaxEntries = 1
	}
	collection, err := ebpf.NewCollection(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Close()
	recovery := newAPIEventRecovery(nil)
	recovery.entries = collection.Maps["mp_apiflow_recovery"]
	recovery.claims = collection.Maps["mp_apiflow_recovery_claims"]
	recovery.acknowledgments = collection.Maps["mp_apiflow_recovery_ack"]
	recovery.buffer = make([]byte, recovery.entries.ValueSize())
	recovery.keys = make([]apiRecoverySlot, 0, 2048)
	delivered := uint64(0)
	recovery.handler = func(cpu int, raw []byte, _ *bpfutil.PerfStream, _ *bpfutil.Runtime) {
		event := (*CNetEventComm)(unsafe.Pointer(&raw[eventsHdrSize]))
		delivered++
		if cpu != 0 || event.meta.source_seq != delivered || len(raw) != eventsHdrSize+commHdrSize+1 || raw[len(raw)-1] != 42 {
			t.Error("replayed uninitialized, reordered or oversized envelope", cpu, event.meta.source_seq, len(raw))
		}
	}
	attach := func(prog *ebpf.Program) link.Link {
		var last error
		for _, name := range []string{"__x64_sys_getpgid", "__ia32_sys_getpgid", "SyS_getpgid", "sys_getpgid"} {
			hook, err := link.Kprobe(name, prog, nil)
			if err == nil {
				return hook
			}
			last = err
		}
		t.Fatal("attach isolated syscall fixture", last)
		return nil
	}
	hook := attach(collection.Programs["recovery_fixture"])
	emit := func() {
		if _, err := unix.Getpgid(0); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2049; i++ {
		emit()
	}
	counts := map[uint32]uint64{3: 1, 9: 2048, 10: 1, 12: 1}
	for key, want := range counts {
		var got uint64
		if err := collection.Maps["mp_apiflow_failures"].Lookup(&key, &got); err != nil || got != want {
			t.Fatal("capacity did not retain all admitted events or report overflow", key, got, want, err)
		}
	}
	if _, err := recovery.drain(nil, nil, false); err != nil {
		t.Fatal(err)
	}
	var zero uint32
	var ack uint64
	if err := recovery.acknowledgments.Lookup(&zero, &ack); err != nil || ack != 2048 || delivered != 2048 {
		t.Fatal("ACK preceded complete ordered delivery", ack, delivered, err)
	}

	// With a live perf reader, queued records still gate the producer until ACK.
	// A failed ACK must leave it gated, even though the consumer owns that record.
	if err := hook.Close(); err != nil {
		t.Fatal(err)
	}
	collection.Close()
	collection, err = ebpf.NewCollection(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Close()
	hook = attach(collection.Programs["recovery_fixture"])
	defer hook.Close() //nolint:errcheck
	emit()
	reader, err := perf.NewReader(collection.Maps["mp_upload_netwrk_events"], 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close() //nolint:errcheck
	recovery = newAPIEventRecovery(nil)
	recovery.entries = collection.Maps["mp_apiflow_recovery"]
	recovery.claims = collection.Maps["mp_apiflow_recovery_claims"]
	recovery.acknowledgments = collection.Maps["mp_apiflow_recovery_ack"]
	recovery.buffer = make([]byte, recovery.entries.ValueSize())
	if err := recovery.acknowledgments.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := recovery.drain(nil, nil, false); err == nil {
		t.Fatal("failed ACK was ignored")
	}
	emit()
	reader.SetDeadline(time.Now().Add(20 * time.Millisecond))
	var record perf.Record
	if err := reader.ReadInto(&record); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("producer reopened before ACK", err)
	}
}
