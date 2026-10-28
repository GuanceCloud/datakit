//go:build linux

package netflow

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func testFlow(socket, birth uint64, sport, dport uint16) (flowKey, ConnectionInfo) {
	k := flowKey{Socket: socket, Birth: birth, Conn: ConnectionInfoC{saddr: [4]uint32{0, 0, 0, 0x0100170a}, daddr: [4]uint32{0, 0, 0, 0x0200170a}, sport: sport, dport: dport, pid: 42, netns: 9}}
	return k, ReadConnInfo(&k.Conn, [4]uint32{}, 0)
}
func TestCoreReusedTupleAndDuplicatedRecovery(t *testing.T) {
	c := &flowCore{state: newCoreState(), maxFlows: 16}
	k, info := testFlow(10, 100, 40000, 80)
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, recv_bytes: 50, direction: ConnDirectionOutgoing}, Lifecycle: 3}
	for i := 0; i < 3; i++ {
		if err := c.observe(&c.state, k, raw, info, true); err != nil {
			t.Fatal(err)
		}
	}
	k.Birth++
	if err := c.observe(&c.state, k, raw, info, true); err != nil {
		t.Fatal(err)
	}
	for _, f := range c.state.Frames {
		if f.Stats.Stats.SentBytes != 200 || f.Stats.Stats.RecvBytes != 100 || f.Stats.TotalClosed != 2 {
			t.Fatalf("duplicate/reuse accounting: %+v", f)
		}
	}
}
func TestCoreIndependentWatermarksAndRoleFacts(t *testing.T) {
	c := &flowCore{state: newCoreState(), maxFlows: 16}
	k, info := testFlow(10, 100, 20000, 40000)
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, recv_bytes: 70, sent_packets: 10, recv_packets: 8, direction: ConnDirectionOutgoing}}
	if err := c.observe(&c.state, k, raw, info, false); err != nil {
		t.Fatal(err)
	}
	raw.Stats.sent_bytes = 150
	raw.Stats.recv_bytes = 100
	raw.Stats.sent_packets = 9
	raw.Stats.direction = ConnDirectionUnknown
	if err := c.observe(&c.state, k, raw, info, false); err != nil {
		t.Fatal(err)
	}
	raw.Stats.sent_packets = 11
	if err := c.observe(&c.state, k, raw, info, false); err != nil {
		t.Fatal(err)
	}
	for _, f := range c.state.Frames {
		if f.Stats.Stats.SentBytes != 150 || f.Stats.Stats.RecvBytes != 100 || f.Stats.Stats.SentPackets != 11 || f.Stats.Stats.Direction != ConnDirectionOutgoing || f.Info.Sport != math.MaxUint32 || f.Info.Dport != 40000 {
			t.Fatalf("watermarks/role: %+v", f)
		}
	}
	if got := packetCounter(4, (uint64(1)<<32)-2, true); got != (uint64(1)<<32)+4 {
		t.Fatalf("packet wrap: %d", got)
	}
}
func TestCoreUDPWindowsAndPeers(t *testing.T) {
	c := &flowCore{state: newCoreState(), maxFlows: 16}
	k, info := testFlow(10, 100, 18081, 40000)
	k.Conn.meta = ConnL4UDP
	info.Meta = ConnL4UDP
	k.Epoch = 7
	raw := flowSnapshot{Stats: ConnectionStatsC{recv_bytes: 80, recv_packets: 1, direction: ConnDirectionUnknown}}
	if err := c.observe(&c.state, k, raw, info, true); err != nil {
		t.Fatal(err)
	}
	k.Epoch++
	if err := c.observe(&c.state, k, raw, info, true); err != nil {
		t.Fatal(err)
	}
	k.Conn.daddr[3]++
	info.Daddr[3]++
	raw.Stats.recv_bytes = 0 // a successful zero-length datagram still counts
	if err := c.observe(&c.state, k, raw, info, true); err != nil {
		t.Fatal(err)
	}
	var bytes, packets uint64
	for _, f := range c.state.Frames {
		bytes += f.Stats.Stats.RecvBytes
		packets += f.Stats.Stats.RecvPackets
		if f.Stats.TotalClosed != 0 {
			t.Fatal("UDP emitted TCP close")
		}
	}
	if bytes != 160 || packets != 3 {
		t.Fatalf("UDP accounting: %d/%d", bytes, packets)
	}
}
func TestOutputQueueLimitsPreserveOldestPayload(t *testing.T) {
	c := newFlowCore(16)
	c.maxOutboxBytes = 4
	c.maxOutboxBatches = 2
	first := []byte{0, 1, 2}
	if !c.enqueue(&c.state, first, 3) {
		t.Fatal("first payload rejected")
	}
	if c.enqueue(&c.state, []byte{3, 4}, 2) {
		t.Fatal("byte limit exceeded")
	}
	if !c.enqueue(&c.state, []byte{5}, 1) {
		t.Fatal("remaining capacity unavailable")
	}
	c.maxOutboxBytes = 100
	if c.enqueue(&c.state, []byte{6}, 1) {
		t.Fatal("batch limit exceeded")
	}
	if c.state.OutboxBytes != 4 || len(c.state.Outbox) != 2 || c.state.Dropped.QueueFullBatches != 2 || c.state.Dropped.QueueFullPoints != 3 {
		t.Fatalf("queue limits/drop accounting: %+v", c.state)
	}
	if c.acknowledge(99) {
		t.Fatal("foreign acknowledgement changed queue")
	}
	if !c.acknowledge(1) || c.state.OutboxBytes != 1 {
		t.Fatal("ack failed to release capacity")
	}
	if !c.enqueue(&c.state, []byte{7}, 1) {
		t.Fatal("capacity did not recover")
	}
	if first[0] != 0 || c.state.Outbox[0].ID != 2 || c.state.Outbox[1].ID != 3 {
		t.Fatal("ack mutated payload or queue order")
	}
}
func TestNotificationBurstIsBounded(t *testing.T) {
	tracer := NewNetFlowTracer(nil)
	for i := 0; i < 10000; i++ {
		tracer.ClosedEventHandler(0, make([]byte, 72), nil, nil)
	}
	if len(tracer.wakeup) != 1 {
		t.Fatal("notifications should coalesce")
	}
}

func BenchmarkStateHandoffTenThousandActiveFlows(b *testing.B) {
	c := newFlowCore(20000)
	keys := make([]flowKey, 10000)
	for i := range keys {
		k, info := testFlow(uint64(i+1), uint64(i+1), 40000, 80)
		keys[i] = k
		if err := c.observe(&c.state, k, flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, direction: ConnDirectionOutgoing}}, info, false); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		next := c.state.clone()
		for _, k := range keys {
			v := next.Flows[k]
			v.Last.Stats.SentBytes++
			next.Flows[k] = v
		}
		c.state = next
	}
}

func TestLedgerCumulativeLifecycleCounts(t *testing.T) {
	c := newFlowCore(10)
	var raw flowSnapshot
	raw.TCP.state_transitions = 1 << TCP_ESTABLISHED
	raw.TCP.connect_attempts = 1
	raw.Lifecycle = 1
	key := flowKey{Birth: 1}
	info := ConnectionInfo{Meta: ConnL4TCP}
	if err := c.observe(&c.state, key, raw, info, false); err != nil {
		t.Fatal(err)
	}
	if err := c.observe(&c.state, key, raw, info, false); err != nil {
		t.Fatal(err)
	}
	last := c.state.Flows[key].Last
	if last.TotalEstablished != 1 || last.TotalClosed != 1 {
		t.Fatalf("cumulative lifecycle counts: %+v", last)
	}
}

func (s coreState) clone() coreState {
	n := s
	n.Finals = append([]flowKey(nil), s.Finals...)
	n.Flows = make(map[flowKey]flowLedger, len(s.Flows))
	for k, v := range s.Flows {
		if v.Contribution != nil {
			copy := *v.Contribution
			v.Contribution = &copy
		}
		n.Flows[k] = v
	}
	n.Frames = make(map[frameKey]flowFrame, len(s.Frames))
	for k, v := range s.Frames {
		n.Frames[k] = v
	}
	n.Outbox = append([]encodedOutput(nil), s.Outbox...)
	return n
}

func TestProvenTCPNATDoesNotDisappearWithinGeneration(t *testing.T) {
	core := newFlowCore(16)
	key, info := testFlow(10, 100, 40000, 80)
	info.NATDaddr, info.NATDport = [4]uint32{0, 0, 0, 0x0300000a}, 8080
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, direction: ConnDirectionOutgoing, timestamp: 200}}
	require.NoError(t, core.observe(&core.state, key, raw, info, false))
	info.NATDaddr, info.NATDport = [4]uint32{}, 0
	raw.Stats.sent_bytes, raw.Stats.timestamp = 200, 300
	require.NoError(t, core.observe(&core.state, key, raw, info, true))
	require.Len(t, core.state.Frames, 1)
	require.Equal(t, uint32(8080), core.state.Flows[key].Info.NATDport)
	key.Birth++
	require.NoError(t, core.observe(&core.state, key, raw, info, true))
	require.Zero(t, core.state.Flows[key].Info.NATDport)
}

func TestLateTCPNATMovesWholeReportingContribution(t *testing.T) {
	c := newFlowCore(1)
	key, info := testFlow(10, 100, 40000, 80)
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, recv_bytes: 50, direction: ConnDirectionOutgoing, timestamp: 200}, TCP: ConnectionTCPStatsC{state_transitions: 1 << TCP_ESTABLISHED, connect_attempts: 1, rtt: 80, rtt_var: 20}}
	require.NoError(t, c.observe(&c.state, key, raw, info, false))
	info.NATDaddr, info.NATDport = [4]uint32{0, 0, 0, 3}, 8080
	raw.Stats.sent_bytes, raw.Stats.timestamp = 150, 300
	raw.TCP.rtt, raw.TCP.rtt_var = 100, 30
	require.NoError(t, c.observe(&c.state, key, raw, info, true))
	require.Len(t, c.state.Frames, 1)
	for _, frame := range c.state.Frames {
		require.Equal(t, uint32(8080), frame.Info.NATDport)
		require.Equal(t, uint64(150), frame.Stats.Stats.SentBytes)
		require.Equal(t, int64(1), frame.Stats.TotalEstablished)
		require.Equal(t, int64(1), frame.Stats.TotalClosed)
		require.Equal(t, uint64(1), frame.Samples)
		require.Equal(t, uint64(100), frame.RTT)
		require.Equal(t, uint64(1), frame.Extra.Roles[0])
	}
	require.NoError(t, c.observe(&c.state, key, raw, info, true))
	for _, frame := range c.state.Frames {
		require.Equal(t, uint64(150), frame.Stats.Stats.SentBytes)
	}
}

func TestMigratedTCPMaximaRespectFinalizedContributors(t *testing.T) {
	c := newFlowCore(16)
	old, info := testFlow(10, 100, 40000, 80)
	moved, _ := testFlow(11, 100, 40001, 80)
	low := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, direction: ConnDirectionOutgoing, timestamp: 200}, TCP: ConnectionTCPStatsC{state_transitions: 1 << TCP_ESTABLISHED, rtt: 10}, Faults: flowFaults{Flags: 4, SampledAt: 200}, Diagnostics: flowTCPDiagnostics{Established: 10100}}
	high := low
	high.TCP.rtt = 100
	high.Diagnostics.Established = 100100
	require.NoError(t, c.observe(&c.state, old, low, info, true))
	require.NoError(t, c.observe(&c.state, moved, high, info, false))
	foldFinalContribution(&c.state, c.state.Flows[old])
	delete(c.state.Flows, old)
	info.NATDaddr, info.NATDport = [4]uint32{0, 0, 0, 3}, 8080
	require.NoError(t, c.observe(&c.state, moved, high, info, true))
	refreshFrameMaxima(&c.state)
	require.Len(t, c.state.Frames, 2)
	for _, frame := range c.state.Frames {
		if frame.Info.NATDport == 0 {
			require.Equal(t, uint64(10), frame.Extra.SRTTMaxUS)
			require.Equal(t, uint64(10), frame.Extra.ConnectDurationMaxUS)
			require.Equal(t, uint64(1), frame.Samples)
		} else {
			require.Equal(t, uint64(100), frame.Extra.SRTTMaxUS)
			require.Equal(t, uint64(100), frame.Extra.ConnectDurationMaxUS)
			require.Equal(t, uint64(1), frame.Samples)
		}
	}
}

func TestUDPBackendChangesKeepObservationScopedBytes(t *testing.T) {
	c := newFlowCore(16)
	key, info := testFlow(10, 100, 40000, 80)
	key.Conn.meta = ConnL4UDP
	info.Meta = ConnL4UDP
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, direction: ConnDirectionOutgoing, timestamp: 200}}
	require.NoError(t, c.observe(&c.state, key, raw, info, false))
	info.NATDaddr, info.NATDport = [4]uint32{0, 0, 0, 3}, 8080
	raw.Stats.sent_bytes, raw.Stats.timestamp = 150, 300
	require.NoError(t, c.observe(&c.state, key, raw, info, false))
	require.Len(t, c.state.Frames, 2)
	for _, frame := range c.state.Frames {
		want := uint64(100)
		if frame.Info.NATDport != 0 {
			want = 50
		}
		require.Equal(t, want, frame.Stats.Stats.SentBytes)
	}
	require.Nil(t, c.state.Flows[key].Contribution)
}

func TestLateNATAfterReportDoesNotReplayPriorWindow(t *testing.T) {
	c := newFlowCore(16)
	key, info := testFlow(10, 100, 40000, 80)
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, direction: ConnDirectionOutgoing, timestamp: 200}, TCP: ConnectionTCPStatsC{state_transitions: 1 << TCP_ESTABLISHED, rtt: 80}}
	require.NoError(t, c.observe(&c.state, key, raw, info, false))
	tracer := &NetFlowTracer{}
	require.NoError(t, tracer.prepareOutput(c, nil))
	require.Len(t, c.state.Outbox, 1)
	immutable := append([]byte(nil), c.state.Outbox[0].Payload...)
	info.NATDaddr, info.NATDport = [4]uint32{0, 0, 0, 3}, 8080
	raw.Stats.sent_bytes, raw.Stats.timestamp = 150, 300
	require.NoError(t, c.observe(&c.state, key, raw, info, true))
	require.Len(t, c.state.Frames, 1)
	for _, frame := range c.state.Frames {
		require.Equal(t, uint64(50), frame.Stats.Stats.SentBytes)
		require.Equal(t, int64(0), frame.Stats.TotalEstablished)
		require.Equal(t, int64(1), frame.Stats.TotalClosed)
	}
	require.NoError(t, tracer.prepareOutput(c, nil))
	require.Equal(t, immutable, c.state.Outbox[0].Payload)
	require.Len(t, c.state.Outbox, 2)
}

func TestRetiredKernelRecordRefinesNATWithoutReplayingCounters(t *testing.T) {
	c := newFlowCore(1)
	key, info := testFlow(10, 100, 40000, 80)
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, recv_bytes: 50, direction: ConnDirectionOutgoing, timestamp: 200}, TCP: ConnectionTCPStatsC{state_transitions: 1 << TCP_ESTABLISHED, connect_attempts: 1, rtt: 80}, Destroy: 210}
	require.NoError(t, c.observe(&c.state, key, raw, info, true))
	c.scanSeen = make(map[flowKey]bool)
	c.scanFrameDelta = make(map[frameKey]int64)
	c.stageRetiredNAT(func(info *ConnectionInfo, birth, at uint64) {
		require.Equal(t, uint64(100), birth)
		require.Equal(t, uint64(210), at)
		info.NATDaddr, info.NATDport = [4]uint32{0, 0, 0, 3}, 8080
	})
	require.Len(t, c.scanRows, 1)
	require.NoError(t, c.validateProjection())
	for _, row := range c.scanRows {
		require.NoError(t, c.observeWithLimits(&c.state, row.Key, row.Raw, row.Info, row.Final, false))
	}
	require.Len(t, c.state.Frames, 1)
	for _, frame := range c.state.Frames {
		require.Equal(t, uint32(8080), frame.Info.NATDport)
		require.Equal(t, uint64(100), frame.Stats.Stats.SentBytes)
		require.Equal(t, int64(1), frame.Stats.TotalEstablished)
		require.Equal(t, int64(1), frame.Stats.TotalClosed)
		require.Equal(t, uint64(1), frame.Samples)
	}
}
