//go:build linux

package l7flow

import (
	"encoding/binary"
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

func TestNativeRecoveryMultipleGapsShareOneDeadline(t *testing.T) {
	if os.Getenv("DK_EBPF_RECOVERY_FIXTURE") == "" {
		t.Skip("requires isolated native BPF maps")
	}
	makeMap := func(kind ebpf.MapType, valueSize, entries uint32) *ebpf.Map {
		t.Helper()
		mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: kind, KeySize: 4, ValueSize: valueSize, MaxEntries: entries})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := mp.Close(); err != nil {
				t.Error(err)
			}
		})
		return mp
	}
	const eachCPU = 512
	recovery := newAPIEventRecovery(nil)
	recovery.entries = makeMap(ebpf.Array, uint32(eventsHdrSize+commHdrSize+1), 2*eachCPU)
	recovery.claims = makeMap(ebpf.Hash, 16, 2*eachCPU)
	recovery.acknowledgments = makeMap(ebpf.Array, 8, 2)
	recovery.buffer = make([]byte, recovery.entries.ValueSize())
	got := map[int][]uint64{}
	recovery.handler = func(cpu int, raw []byte, _ *bpfutil.PerfStream, _ *bpfutil.Runtime) {
		event := (*CNetEventComm)(unsafe.Pointer(&raw[eventsHdrSize]))
		got[cpu] = append(got[cpu], event.meta.source_seq)
	}
	insert := func(slot, cpu uint32, sequence uint64) {
		t.Helper()
		raw := make([]byte, len(recovery.buffer))
		binary.LittleEndian.PutUint32(raw, 1)
		event := (*CNetEventComm)(unsafe.Pointer(&raw[eventsHdrSize]))
		event.rec.num, event.rec.bytes, event.meta.source_seq = 1, 1, sequence
		if err := recovery.entries.Update(&slot, raw, ebpf.UpdateAny); err != nil {
			t.Fatal(err)
		}
		owner := apiRecoveryKey{CPU: cpu, Sequence: sequence, Pad: 1}
		if err := recovery.claims.Update(&slot, &owner, ebpf.UpdateAny); err != nil {
			t.Fatal(err)
		}
	}
	for i := uint32(0); i < eachCPU; i++ {
		insert(i, 0, uint64(2*i+1))
		insert(i+eachCPU, 1, uint64(i+1))
	}
	if _, err := recovery.drain(nil, nil, false); err != nil {
		t.Fatal(err)
	}
	if len(got[0]) != 1 || len(got[1]) != eachCPU {
		t.Fatal("gap did not wait or blocked an unrelated CPU", len(got[0]), len(got[1]))
	}
	recovery.gaps[0] = time.Now().Add(-wireGapWait)
	if _, err := recovery.drain(nil, nil, false); err != nil {
		t.Fatal(err)
	}
	var cpu uint32
	var ack uint64
	if err := recovery.acknowledgments.Lookup(&cpu, &ack); err != nil || ack != 2*eachCPU-1 || len(got[0]) != eachCPU {
		t.Fatal("one expired backlog restarted its deadline at each missing record", len(got[0]), ack, err)
	}
	t.Logf("expired CPU snapshot delivered=%d, contiguous CPU delivered=%d, ACK=%d", len(got[0]), len(got[1]), ack)
	// A later independent burst must retain its own opportunity to fill a gap.
	insert(0, 0, 2*eachCPU+1)
	if _, err := recovery.drain(nil, nil, false); err != nil {
		t.Fatal(err)
	}
	if len(got[0]) != eachCPU {
		t.Fatal("previous backlog bypassed a new gap's wait", len(got[0]))
	}
}

func TestNativePerfOverflowRecovery(t *testing.T) {
	path := os.Getenv("DK_EBPF_RECOVERY_FIXTURE")
	if path == "" {
		t.Skip("requires isolated production-helper fixture")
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
		if name != "mp_apiflow_recovery" && name != "mp_apiflow_recovery_claims" && name != "mp_apiflow_failures" && name != "mp_upload_netwrk_events" {
			mp.MaxEntries = 1
		}
	}
	collection, err := ebpf.NewCollection(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Close()
	reader, err := perf.NewReader(collection.Maps["mp_upload_netwrk_events"], os.Getpagesize())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close() //nolint:errcheck
	var hook link.Link
	for _, name := range []string{"__x64_sys_getpgid", "__ia32_sys_getpgid", "SyS_getpgid", "sys_getpgid"} {
		hook, err = link.Kprobe(name, collection.Programs["recovery_fixture"], nil)
		if err == nil {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	defer hook.Close() //nolint:errcheck
	recovery := newAPIEventRecovery(nil)
	recovery.entries = collection.Maps["mp_apiflow_recovery"]
	recovery.claims = collection.Maps["mp_apiflow_recovery_claims"]
	recovery.acknowledgments = collection.Maps["mp_apiflow_recovery_ack"]
	recovery.buffer = make([]byte, recovery.entries.ValueSize())
	var delivered, lost, previousSequence uint64
	tracer := &Tracer{}
	recovery.onGap = tracer.markLoss
	legacy := os.Getenv("DK_EBPF_PERF_IGNORES_OVERFLOW") == "1"
	recovery.handler = func(cpu int, raw []byte, _ *bpfutil.PerfStream, _ *bpfutil.Runtime) {
		event := (*CNetEventComm)(unsafe.Pointer(&raw[eventsHdrSize]))
		delivered++
		if cpu != 0 || event.meta.source_seq <= previousSequence || !legacy && event.meta.source_seq != delivered || raw[eventsHdrSize+commHdrSize] != 42 {
			t.Fatal("recovered event was lost, duplicated or reordered", cpu, event.meta.source_seq, delivered)
		}
		previousSequence = event.meta.source_seq
		tracer.observeSource(cpu, event.meta.source_seq, event.meta.loss_epoch)
	}
	emit := func() {
		if _, err := unix.Getpgid(0); err != nil {
			t.Fatal(err)
		}
	}
	readAvailable := func() {
		reader.SetDeadline(time.Now().Add(20 * time.Millisecond))
		var record perf.Record
		for {
			if err := reader.ReadInto(&record); err != nil {
				if errors.Is(err, os.ErrDeadlineExceeded) {
					return
				}
				t.Fatal(err)
			}
			if record.LostSamples > 0 {
				lost += record.LostSamples
			} else {
				recovery.handle(record.CPU, record.RawSample, nil, nil)
			}
		}
	}
	const events = 1024
	for i := 0; i < events; i++ {
		emit()
	}
	readAvailable()
	fromPerf := delivered
	if _, err := recovery.drain(nil, nil, false); err != nil {
		t.Fatal(err)
	}
	if (!legacy && delivered != events) || fromPerf == 0 || fromPerf == events {
		t.Fatal("small perf ring did not recover the entire burst", fromPerf, delivered, events)
	}
	// ACK reopens perf. Its pending LOST notification describes transport loss,
	// while all original records have already reached the ordered consumer.
	emit()
	readAvailable()
	var reason uint32 = 3 // API_OUTPUT_FAILED
	var failures uint64
	if err := collection.Maps["mp_apiflow_failures"].Lookup(&reason, &failures); err != nil {
		t.Fatal(err)
	}
	if legacy {
		if delivered != fromPerf+1 || lost != events-fromPerf || failures != 0 || tracer.lossEpoch.Load() != 1 {
			t.Fatal("legacy helper loss was not visible and invalidated", delivered, fromPerf, lost, failures, tracer.lossEpoch.Load())
		}
		t.Logf("legacy perf=%d delivered=%d transport_lost=%d invalidations=%d", fromPerf, delivered, lost, tracer.lossEpoch.Load())
		return
	}
	if delivered != events+1 || lost == 0 || failures != 0 || tracer.lossEpoch.Load() != 0 {
		t.Fatal("transport notification invalidated recovered data or producer did not resume", delivered, lost, failures, tracer.lossEpoch.Load())
	}
	t.Logf("perf=%d recovered=%d delivered=%d transport_lost=%d unrecoverable=%d", fromPerf, events-fromPerf, delivered, lost, failures)
}
