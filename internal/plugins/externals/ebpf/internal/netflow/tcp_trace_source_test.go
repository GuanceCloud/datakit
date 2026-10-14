//go:build linux

package netflow

import (
	"encoding/binary"
	"os"
	"sync/atomic"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

func traceSample(pointerSize int, socket, stamp uint64, state uint32, destroy bool) []byte {
	rawSize := 16 + pointerSize
	raw := make([]byte, rawSize)
	if pointerSize == 4 {
		binary.LittleEndian.PutUint32(raw[8:12], uint32(socket))
	} else {
		binary.LittleEndian.PutUint64(raw[8:16], socket)
	}
	binary.LittleEndian.PutUint32(raw[12+pointerSize:16+pointerSize], state)
	if state == TCP_CLOSE {
		binary.LittleEndian.PutUint32(raw[8+pointerSize:12+pointerSize], TCP_SYN_SENT)
	}
	sample := make([]byte, 20+rawSize)
	binary.LittleEndian.PutUint32(sample[:4], unix.PERF_RECORD_SAMPLE)
	binary.LittleEndian.PutUint16(sample[6:8], uint16(len(sample)))
	binary.LittleEndian.PutUint64(sample[8:16], stamp)
	binary.LittleEndian.PutUint32(sample[16:20], uint32(rawSize))
	copy(sample[20:], raw)
	return sample
}
func TestNativeTraceDecodePreservesPointersAndClock(t *testing.T) {
	for _, width := range []int{4, 8} {
		socket := uint64(0xf0001234)
		if width == 8 {
			socket = 0xffff888012345678
		}
		sample := traceSample(width, socket, 123456789, 8, false)
		event, err := decodeTCPTraceRecord(sample, false, width)
		if err != nil || event.Socket != socket || event.Time != 123456789 || event.State != 8 {
			t.Fatalf("foreign tracepoint ABI: %+v %v", event, err)
		}
		if _, err := decodeTCPTraceRecord(sample[:len(sample)-1], false, width); err == nil {
			t.Fatal("truncated record accepted")
		}
	}
}
func TestNativePerfRingWrapAndLostRecord(t *testing.T) {
	ring := &nativePerfRing{memory: make([]byte, 2*os.Getpagesize()), pointerSize: 4}
	data := ring.memory[os.Getpagesize():]
	tail := uint64(len(data) - 13)
	sample := traceSample(4, 0xf1234000, 17, 7, false)
	lost := make([]byte, 24)
	binary.LittleEndian.PutUint32(lost[:4], unix.PERF_RECORD_LOST)
	binary.LittleEndian.PutUint16(lost[6:8], 24)
	binary.LittleEndian.PutUint64(lost[16:24], 12)
	records := append(sample, lost...)
	for i, b := range records {
		data[(int(tail)+i)%len(data)] = b
	}
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&ring.memory[1024])), tail+uint64(len(records)))
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&ring.memory[1032])), tail)
	events, count, err := ring.read(0)
	if err != nil || count != 12 || len(events) != 1 || events[0].Socket != 0xf1234000 || events[0].State != 7 {
		t.Fatalf("wrapped perf data lost: %v %d %v", events, count, err)
	}
	events, count, err = ring.read(0)
	if err != nil || count != 0 || len(events) != 0 {
		t.Fatal("record replayed after publishing tail")
	}
}
func TestNativeLifecycleReclaimsActualDestroyAndPreservesBytes(t *testing.T) {
	key, info := testFlow(9, 100, 40000, 80)
	source := &tcpTraceSource{history: map[flowKey]tcpTraceEvidence{key: {Birth: key.Birth, Events: []tcpTraceEvent{
		{Socket: key.Socket, Time: 101, State: 1}, {Socket: key.Socket, Time: 200, State: 8}, {Socket: key.Socket, Time: 1200, State: 9},
		{Socket: key.Socket, Time: 1300, State: 7}, {Socket: key.Socket, Time: 1301, Destroy: true},
	}}}}
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 39, recv_bytes: 40, direction: ConnDirectionOutgoing}, AppClose: 1200, Lifecycle: 1}
	merged := source.merge(key, raw)
	if merged.Destroy != 1301 || merged.Lifecycle != 3 || merged.Diagnostics.CloseWaitEnd-merged.Diagnostics.CloseWaitStart != 1000 || merged.Stats.sent_bytes != 39 {
		t.Fatalf("incorrect lifecycle reconciliation: %+v", merged)
	}
	core := newFlowCore(8)
	if err := core.observe(&core.state, key, merged, info, true); err != nil {
		t.Fatal(err)
	}
	if err := core.observe(&core.state, key, source.merge(key, raw), info, true); err != nil {
		t.Fatal(err)
	}
	for _, frame := range core.state.Frames {
		if frame.Stats.TotalClosed != 1 || frame.Stats.Stats.SentBytes != 39 {
			t.Fatal("reconciled close replayed counters")
		}
	}
	reused := key
	reused.Birth = 1400
	if got := source.merge(reused, raw); got.Destroy != 0 || got.Diagnostics.State != 0 {
		t.Fatal("old native event reassigned to a reused socket")
	}
}
func TestLegacyNativeLifecycleRequiresBothValidatedFormats(t *testing.T) {
	read := func(group, event string) []byte { return socketFormat(4) }
	if !rawTCPLifecycle(read, 4) || rawTCPLifecycle(read, 8) {
		t.Fatal("native ABI lifecycle selection")
	}
	if !rawTCPLifecycle(func(group, event string) []byte { return socketFormat(8) }, 8) {
		t.Fatal("native 64-bit lifecycle formats rejected")
	}
	if rawTCPLifecycle(func(group, event string) []byte {
		if event == "tcp_destroy_sock" {
			return nil
		}
		return socketFormat(4)
	}, 4) {
		t.Fatal("incomplete lifecycle source accepted")
	}
}

func TestNativeTraceAssociatesShortLivedGenerations(t *testing.T) {
	first, _ := testFlow(9, 100, 40000, 80)
	second, _ := testFlow(9, 200, 40001, 80)
	keys := []tcpTraceGeneration{{Key: first, End: 200}, {Key: second, End: 300}}
	for _, tc := range []struct {
		stamp uint64
		birth uint64
	}{{99, 0}, {100, 100}, {199, 100}, {200, 200}, {300, 200}, {301, 0}} {
		key, ok := traceGeneration(keys, tc.stamp)
		if key.Birth != tc.birth || ok != (tc.birth != 0) {
			t.Fatalf("event at %d reassigned across allocation boundaries: %+v %v", tc.stamp, key, ok)
		}
	}
}

func TestNativeTraceFailedConnectDoesNotBecomeEstablished(t *testing.T) {
	key, _ := testFlow(9, 100, 40000, 80)
	source := &tcpTraceSource{history: map[flowKey]tcpTraceEvidence{key: {Birth: 100, Events: []tcpTraceEvent{
		{Socket: 9, Time: 200, State: 7, OldState: TCP_SYN_SENT}, {Socket: 9, Time: 201, Destroy: true},
	}}}}
	raw := flowSnapshot{TCP: ConnectionTCPStatsC{state_transitions: 1 << 2, connect_attempts: 1}, Stats: ConnectionStatsC{direction: ConnDirectionOutgoing}}
	got := source.merge(key, raw)
	if got.TCP.connect_failures != 1 || got.TCP.state_transitions&(1<<1) != 0 || got.Diagnostics.Established != 0 || got.Destroy != 201 {
		t.Fatalf("refusal evidence changed: %+v", got)
	}
}

func TestNativeTraceIgnoresUntrackedReuseAfterDestruction(t *testing.T) {
	old, _ := testFlow(9, 100, 40000, 80)
	current, _ := testFlow(9, 250, 40001, 80)
	source := &tcpTraceSource{maxEntries: 2, history: map[flowKey]tcpTraceEvidence{}}
	keys := []tcpTraceGeneration{{Key: old}, {Key: current}}
	for _, event := range []tcpTraceEvent{
		{Socket: 9, Time: 150, State: 7, OldState: TCP_SYN_SENT}, {Socket: 9, Time: 160, Destroy: true},
		// The intervening untracked socket must not establish the failed one.
		{Socket: 9, Time: 200, State: 1}, {Socket: 9, Time: 210, Destroy: true},
		{Socket: 9, Time: 255, State: 1},
	} {
		source.observeEvent(keys, event)
	}
	raw := flowSnapshot{TCP: ConnectionTCPStatsC{state_transitions: 1 << 2, connect_attempts: 1}, Stats: ConnectionStatsC{direction: ConnDirectionOutgoing}}
	failed := source.merge(old, raw)
	if failed.Destroy != 160 || failed.TCP.connect_failures != 1 || failed.TCP.state_transitions&(1<<1) != 0 || failed.Diagnostics.Established != 0 {
		t.Fatalf("untracked socket changed a completed generation: %+v", failed)
	}
	if active := source.merge(current, raw); active.Diagnostics.Established != 255 || active.TCP.connect_failures != 0 || active.Destroy != 0 {
		t.Fatalf("new tracked socket lost its own state: %+v", active)
	}
}

func TestNativePerfHeadWrapsAtFourGiB(t *testing.T) {
	ring := &nativePerfRing{memory: make([]byte, 2*os.Getpagesize()), pointerSize: 4}
	data := ring.memory[os.Getpagesize():]
	tail := uint64(1<<32) - 13
	sample := traceSample(4, 0xf1234000, 17, 7, false)
	for i, b := range sample {
		data[(int(tail%uint64(len(data)))+i)%len(data)] = b
	}
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&ring.memory[1024])), uint64(uint32(tail+uint64(len(sample)))))
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&ring.memory[1032])), tail)
	events, lost, err := ring.read(0)
	if err != nil || lost != 0 || len(events) != 1 || events[0].Socket != 0xf1234000 {
		t.Fatalf("native kernel counter wrap corrupted the ring: %+v %d %v", events, lost, err)
	}
	if events, _, err := ring.read(0); err != nil || len(events) != 0 {
		t.Fatal("native counter wrap replayed the last record")
	}
}

func TestNativeRingsShareAClockBoundary(t *testing.T) {
	makeRing := func(events ...tcpTraceEvent) *nativePerfRing {
		ring := &nativePerfRing{memory: make([]byte, 2*os.Getpagesize()), pointerSize: 4}
		data := ring.memory[os.Getpagesize():]
		var head int
		for _, event := range events {
			sample := traceSample(4, event.Socket, event.Time, event.State, event.Destroy)
			copy(data[head:], sample)
			head += len(sample)
		}
		atomic.StoreUint64((*uint64)(unsafe.Pointer(&ring.memory[1024])), uint64(head))
		return ring
	}
	state := makeRing(tcpTraceEvent{Socket: 9, Time: 110, State: 7})
	destroy := makeRing(tcpTraceEvent{Socket: 9, Time: 111, Destroy: true})
	destroy.destroy = true
	source := &tcpTraceSource{rings: []*nativePerfRing{state, destroy}, cutoff: 100, history: map[flowKey]tcpTraceEvidence{}, maxEntries: 2}
	if events := source.readRings(100); len(events) != 0 {
		t.Fatal("future destruction crossed the collector boundary")
	}
	key, _ := testFlow(9, 90, 40000, 80)
	raw := flowSnapshot{TCP: ConnectionTCPStatsC{state_transitions: 1 << 2}, Destroy: 112, Lifecycle: 3}
	if got := source.merge(key, raw); got.Lifecycle&2 != 0 || got.Destroy != 0 {
		t.Fatal("address reuse retired a flow before its lifecycle evidence")
	}
	events := source.readRings(120)
	if len(events) != 2 || events[0].State != 7 || !events[1].Destroy {
		t.Fatalf("deferred native records lost: %+v", events)
	}
	for _, event := range events {
		source.observeEvent([]tcpTraceGeneration{{Key: key}}, event)
	}
	if got := source.merge(key, raw); got.TCP.connect_failures != 1 || got.Destroy != 111 || got.Lifecycle != 3 {
		t.Fatalf("cross-CPU close lost failure evidence: %+v", got)
	}
}

func TestNativeStateRingRejectsOtherTransportProtocols(t *testing.T) {
	ring := &nativePerfRing{memory: make([]byte, 2*os.Getpagesize()), pointerSize: 4, protocolOffset: 20}
	var head int
	for _, protocol := range []uint16{unix.IPPROTO_SCTP, unix.IPPROTO_TCP} {
		sample := traceSample(4, 9, 100, 1, false)
		sample = append(sample, 0, 0)
		binary.LittleEndian.PutUint16(sample[6:8], uint16(len(sample)))
		binary.LittleEndian.PutUint32(sample[16:20], uint32(len(sample)-20))
		binary.LittleEndian.PutUint16(sample[40:42], protocol)
		copy(ring.memory[os.Getpagesize()+head:], sample)
		head += len(sample)
	}
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&ring.memory[1024])), uint64(head))
	if events, _, err := ring.read(100); err != nil || len(events) != 1 {
		t.Fatalf("foreign transport state contaminated TCP: %+v %v", events, err)
	}
}

func TestAccuracyAuditLostEstablishmentCannotFabricateFailure(t *testing.T) {
	key, _ := testFlow(9, 100, 40000, 80)
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 39, recv_bytes: 40, direction: ConnDirectionOutgoing}, TCP: ConnectionTCPStatsC{state_transitions: 1 << TCP_SYN_SENT}}
	source := &tcpTraceSource{lost: 1, history: map[flowKey]tcpTraceEvidence{key: {Birth: key.Birth, Events: []tcpTraceEvent{{Socket: key.Socket, Time: 1300, State: 7}, {Socket: key.Socket, Time: 1301, Destroy: true}}}}}
	got := source.merge(key, raw)
	if got.TCP.connect_failures != 0 {
		t.Fatalf("successful data exchange mislabeled as failed connect after missing ESTABLISHED: failures=%d sent=%d received=%d native_lost=%d", got.TCP.connect_failures, got.Stats.sent_bytes, got.Stats.recv_bytes, source.lost)
	}
}
func TestAccuracyAuditFastOpenCopiedBytesCannotProveHandshake(t *testing.T) {
	got := observedTCPEstablishment(ConnectionStats{SentBytes: 100}, ConnectionTCPStats{StateTransitions: 1 << TCP_SYN_SENT})
	if got != 0 {
		t.Fatalf("SYN_SENT with queued Fast Open data counted as established: got=%d", got)
	}
}

func TestNativeRetirementCannotDeleteReusedSocketIdentity(t *testing.T) {
	key, _ := testFlow(9, 100, 40000, 80)
	source := &tcpTraceSource{history: map[flowKey]tcpTraceEvidence{key: {Birth: key.Birth}}}
	source.retire(key)
	if len(source.history) != 0 {
		t.Fatal("retired evidence retained")
	}
	// No socket-map access is needed: only allocation hooks may delete identities.
}

func TestNativeCPUDiscoveryPreservesExistingRings(t *testing.T) {
	source := &tcpTraceSource{traceIDs: [2]uint64{11, 12}}
	calls := 0
	open := func(id uint64, cpu, pages int, destroy bool) (*nativePerfRing, error) {
		calls++
		return &nativePerfRing{cpu: cpu, destroy: destroy}, nil
	}
	if err := source.addCPUs([]int{0, 2}, open); err != nil {
		t.Fatal(err)
	}
	original := source.rings[0]
	if err := source.addCPUs([]int{0, 1, 2}, open); err != nil {
		t.Fatal(err)
	}
	if calls != 6 || len(source.rings) != 6 || source.rings[0] != original {
		t.Fatal("CPU refresh replaced unread rings or duplicated listeners")
	}
}

func TestNativeRingBudgetIncludesOfflineCPUsAndMetadata(t *testing.T) {
	for _, cpus := range []int{1, 4, 128, 1024} {
		pages, err := tcpTraceRingPages(cpus, 4096)
		if err != nil || pages < 1 || pages&(pages-1) != 0 || (pages+1)*4096*cpus*2 > 16<<20 {
			t.Fatalf("CPUs=%d pages=%d err=%v", cpus, pages, err)
		}
	}
	for _, cpus := range []int{0, 1025, 65536} {
		if _, err := tcpTraceRingPages(cpus, 4096); err == nil {
			t.Fatal("unbounded topology admitted", cpus)
		}
	}
}
