//go:build linux

package netflow

import (
	"context"
	"errors"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
)

type fakeFlowStore struct {
	rows      map[flowKey]flowSnapshot
	scanErr   error
	deleteErr error
}

func (s *fakeFlowStore) capacity() uint32 { return 16 }
func (s *fakeFlowStore) remove(k flowKey) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	delete(s.rows, k)
	return nil
}
func (s *fakeFlowStore) scan(visit func(flowKey, flowSnapshot) error) (uint32, error) {
	var count uint32
	for k, v := range s.rows {
		count++
		if err := visit(k, v); err != nil {
			return count, err
		}
	}
	return count, s.scanErr
}
func TestKernelHandoffRequiresCompleteScanAndToleratesDeleteRetry(t *testing.T) {
	c := newFlowCore(1)
	k, _ := testFlow(10, 100, 40000, 80)
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 123, direction: ConnDirectionOutgoing}, Lifecycle: 3}
	second := k
	second.Socket++
	store := &fakeFlowStore{rows: map[flowKey]flowSnapshot{k: raw, second: raw}}
	tracer := NewNetFlowTracer(nil)
	require.Error(t, tracer.recoverFromStore(c, store))
	require.Len(t, store.rows, 2)
	require.Empty(t, c.state.Flows)
	c.maxFlows = 32
	delete(store.rows, second)
	store.scanErr = errors.New("iteration aborted")
	require.Error(t, tracer.recoverFromStore(c, store))
	require.Len(t, store.rows, 1)
	require.Empty(t, c.state.Frames)
	store.scanErr = nil
	store.deleteErr = errors.New("delete failed")
	require.NoError(t, tracer.recoverFromStore(c, store))
	require.Len(t, store.rows, 1)
	require.NoError(t, tracer.recoverFromStore(c, store))
	for _, f := range c.state.Frames {
		require.Equal(t, uint64(123), f.Stats.Stats.SentBytes)
		require.Equal(t, int64(1), f.Stats.TotalClosed)
	}
	store.deleteErr = nil
	require.NoError(t, tracer.recoverFromStore(c, store))
	require.Empty(t, store.rows)
	require.NoError(t, tracer.prepareOutput(c, nil))
	require.Len(t, c.state.Outbox, 1)
	lp, err := point.PB2LP(c.state.Outbox[0].Payload)
	require.NoError(t, err)
	require.Contains(t, string(lp), "bytes_written=123i")
	require.NoError(t, tracer.recoverFromStore(c, store))
	require.Empty(t, c.state.Flows)
	require.Empty(t, c.state.Frames)
	require.Len(t, c.state.Outbox, 1)
}
func TestActiveWatermarkSurvivesConcurrentScanOmission(t *testing.T) {
	c := newFlowCore(32)
	k, _ := testFlow(10, 100, 40000, 80)
	store := &fakeFlowStore{rows: map[flowKey]flowSnapshot{k: {Stats: ConnectionStatsC{sent_bytes: 123, direction: ConnDirectionOutgoing}}}}
	tracer := NewNetFlowTracer(nil)
	require.NoError(t, tracer.recoverFromStore(c, store))
	row := store.rows[k]
	delete(store.rows, k)
	require.NoError(t, tracer.recoverFromStore(c, store))
	require.Len(t, c.state.Flows, 1)
	row.Stats.sent_bytes = 150
	store.rows[k] = row
	require.NoError(t, tracer.recoverFromStore(c, store))
	for _, f := range c.state.Frames {
		require.Equal(t, uint64(150), f.Stats.Stats.SentBytes)
	}
}

func TestQueueOverflowDropsNewPeriodWithoutReplayingStats(t *testing.T) {
	c := newFlowCore(32)
	c.maxOutboxBatches = 1
	tracer := NewNetFlowTracer(nil)
	k, info := testFlow(10, 100, 40000, 80)
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 123, direction: ConnDirectionOutgoing}}
	require.NoError(t, c.observe(&c.state, k, raw, info, false))
	require.NoError(t, tracer.prepareOutput(c, nil))
	require.Len(t, c.state.Outbox, 1)
	original := append([]byte(nil), c.state.Outbox[0].Payload...)
	raw.Stats.sent_bytes = 200
	require.NoError(t, c.observe(&c.state, k, raw, info, false))
	require.NoError(t, tracer.prepareOutput(c, nil))
	require.Len(t, c.state.Outbox, 1)
	require.Equal(t, original, c.state.Outbox[0].Payload)
	require.Equal(t, uint64(1), c.state.Dropped.QueueFullBatches)
	require.Equal(t, uint64(1), c.state.Dropped.QueueFullPoints)
	require.Empty(t, c.state.Frames)
	require.True(t, c.acknowledge(c.state.Outbox[0].ID))
	raw.Stats.sent_bytes = 300
	require.NoError(t, c.observe(&c.state, k, raw, info, false))
	require.NoError(t, tracer.prepareOutput(c, nil))
	require.Len(t, c.state.Outbox, 1)
	lp, err := point.PB2LP(c.state.Outbox[0].Payload)
	require.NoError(t, err)
	require.Contains(t, string(lp), "bytes_written=100i")
	require.Equal(t, uint64(1), c.state.Dropped.QueueFullBatches)
}
func TestShutdownDrainAcknowledgesOnlySuccessfulPosts(t *testing.T) {
	c := newFlowCore(16)
	require.True(t, c.enqueue(&c.state, []byte("first"), 2))
	require.True(t, c.enqueue(&c.state, []byte("second"), 3))
	original := append([]byte(nil), c.state.Outbox[1].Payload...)
	calls := 0
	post := func(_ context.Context, batch encodedOutput) error {
		calls++
		if batch.ID == 2 {
			return errors.New("503")
		}
		return nil
	}
	require.Error(t, drainOutput(context.Background(), c, post))
	require.Equal(t, 2, calls)
	require.Len(t, c.state.Outbox, 1)
	require.Equal(t, original, c.state.Outbox[0].Payload)
	require.Equal(t, 6, c.state.OutboxBytes)
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, drainOutput(canceledCtx, c, post), context.Canceled)
	require.Equal(t, 2, calls)
	c.state.Frames[frameKey{}] = flowFrame{}
	points, frames := c.discardPending()
	require.Equal(t, 3, points)
	require.Equal(t, 1, frames)
	require.Empty(t, c.state.Outbox)
	require.Empty(t, c.state.Frames)
	require.Zero(t, c.state.OutboxBytes)
	require.Equal(t, uint64(3), c.state.Dropped.ShutdownPoints)
	require.Equal(t, uint64(1), c.state.Dropped.ShutdownFrames)
}

func TestProcessEnrichmentKeepsPendingConnectAttemptWithFailure(t *testing.T) {
	c := newFlowCore(16)
	k, info := testFlow(10, 100, 40000, 18083)
	raw := flowSnapshot{Stats: ConnectionStatsC{direction: ConnDirectionOutgoing, timestamp: 100}, TCP: ConnectionTCPStatsC{connect_attempts: 1}}
	info.ProcessName = "fixture"
	require.NoError(t, c.observe(&c.state, k, raw, info, false))
	info.ServiceName = "app"
	raw.Stats.timestamp = 500
	raw.Stats.sent_packets = 3
	raw.TCP.connect_failures = 1
	raw.TCP.retransmits = 2
	raw.Lifecycle = 3
	require.NoError(t, c.observe(&c.state, k, raw, info, true))
	require.Len(t, c.state.Frames, 1)
	for _, frame := range c.state.Frames {
		require.Equal(t, "app", frame.Info.ServiceName)
	}
	tracer := NewNetFlowTracer(nil)
	require.NoError(t, tracer.prepareOutput(c, nil))
	require.Len(t, c.state.Outbox, 1)
	lp, err := point.PB2LP(c.state.Outbox[0].Payload)
	require.NoError(t, err)
	require.Contains(t, string(lp), "tcp_connect_attempts=1i")
	require.Contains(t, string(lp), "tcp_connect_failures=1i")
	require.Contains(t, string(lp), "tcp_established=0i")
}

func TestPendingAndFailedHandshakeCountersSurviveReportBoundaryWithoutIO(t *testing.T) {
	c := newFlowCore(16)
	k, info := testFlow(10, 100, 40000, 18083)
	tracer := NewNetFlowTracer(nil)
	raw := flowSnapshot{Stats: ConnectionStatsC{direction: ConnDirectionOutgoing}, TCP: ConnectionTCPStatsC{connect_attempts: 1}}
	require.NoError(t, c.observe(&c.state, k, raw, info, false))
	require.NoError(t, tracer.prepareOutput(c, nil))
	require.Len(t, c.state.Outbox, 1)
	lp, err := point.PB2LP(c.state.Outbox[0].Payload)
	require.NoError(t, err)
	require.Contains(t, string(lp), "tcp_connect_attempts=1i")
	raw.TCP.connect_failures = 1
	require.NoError(t, c.observe(&c.state, k, raw, info, false))
	require.NoError(t, tracer.prepareOutput(c, nil))
	require.Len(t, c.state.Outbox, 2)
	lp, err = point.PB2LP(c.state.Outbox[1].Payload)
	require.NoError(t, err)
	require.Contains(t, string(lp), "tcp_connect_attempts=0i")
	require.Contains(t, string(lp), "tcp_connect_failures=1i")
}

func TestRejectedPayloadCannotBlockLaterShutdownBatches(t *testing.T) {
	c := newFlowCore(10)
	c.enqueue(&c.state, []byte("bad"), 3)
	c.enqueue(&c.state, []byte("good"), 2)
	calls := 0
	err := drainOutput(context.Background(), c, func(ctx context.Context, batch encodedOutput) error {
		calls++
		if string(batch.Payload) == "bad" {
			return exporter.ErrBadPayload
		}
		if string(batch.Payload) != "good" {
			t.Fatal("retry changed batch contents")
		}
		return nil
	})
	if !errors.Is(err, exporter.ErrBadPayload) || calls != 2 || len(c.state.Outbox) != 0 || c.state.OutboxBytes != 0 {
		t.Fatal("permanent rejection blocked the queue")
	}
	if c.state.Dropped.RejectedPoints != 3 || c.state.Dropped.RejectedBatches != 1 {
		t.Fatal("rejected output was not counted exactly")
	}
}

func TestFailedScanDoesNotAdvanceExistingWatermarks(t *testing.T) {
	core := newFlowCore(16)
	key, _ := testFlow(10, 100, 40000, 80)
	tracer := NewNetFlowTracer(nil)
	store := &fakeFlowStore{rows: map[flowKey]flowSnapshot{key: {Stats: ConnectionStatsC{sent_bytes: 100, timestamp: 200, direction: ConnDirectionOutgoing}}}}
	require.NoError(t, tracer.recoverFromStore(core, store))
	before := core.state.clone()
	row := store.rows[key]
	row.Stats.sent_bytes, row.Stats.timestamp = 250, 300
	store.rows[key], store.scanErr = row, errors.New("late traversal failure")
	require.Error(t, tracer.recoverFromStore(core, store))
	require.Equal(t, before.Flows, core.state.Flows)
	require.Equal(t, before.Frames, core.state.Frames)
	store.scanErr = nil
	require.NoError(t, tracer.recoverFromStore(core, store))
	require.NoError(t, tracer.recoverFromStore(core, store))
	for _, frame := range core.state.Frames {
		require.Equal(t, uint64(250), frame.Stats.Stats.SentBytes)
	}
}

func TestNetflowErrorOnlyPeriodIsReportedOnce(t *testing.T) {
	c := newFlowCore(16)
	key, info := testFlow(10, 100, 40000, 80)
	key.Conn.meta, info.Meta = ConnL4TCP, ConnL4TCP
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, direction: ConnDirectionOutgoing}, TCP: ConnectionTCPStatsC{state_transitions: 1 << TCP_ESTABLISHED, connect_attempts: 1, rtt: 80},
		Faults: flowFaults{Flags: 4, SampledAt: 200}, Diagnostics: flowTCPDiagnostics{Established: 10100}}
	tracer := NewNetFlowTracer(nil)
	require.NoError(t, c.observe(&c.state, key, raw, info, false))
	require.NoError(t, tracer.prepareOutput(c, nil))
	require.Len(t, c.state.Outbox, 1)
	require.True(t, c.acknowledge(c.state.Outbox[0].ID))
	raw.Faults.SendErrors = 1
	raw.Faults.Errors[6] = 1
	require.NoError(t, c.observe(&c.state, key, raw, info, false))
	require.NoError(t, tracer.prepareOutput(c, nil))
	require.Len(t, c.state.Outbox, 1, "only-error interval was discarded")
	lp, err := point.PB2LP(c.state.Outbox[0].Payload)
	require.NoError(t, err)
	require.Contains(t, string(lp), "io_send_errors=1i")
	require.Contains(t, string(lp), "io_errors_reset=1i")
	require.Contains(t, string(lp), "bytes_written=0i")
	require.True(t, c.acknowledge(c.state.Outbox[0].ID))
	require.NoError(t, c.observe(&c.state, key, raw, info, false))
	require.NoError(t, tracer.prepareOutput(c, nil))
	require.Empty(t, c.state.Outbox, "unchanged error counter replayed")
}

func TestConnFilterKeepsExtraOnlyTCPFields(t *testing.T) {
	_, info := testFlow(1, 1, 40000, 80)
	info.Meta = ConnL4TCP
	for name, extra := range map[string]networkSummary{
		"send": {SendErrors: 1}, "receive": {RecvErrors: 1}, "socket": {SocketErrors: 1},
		"error_class": {Errors: [8]uint64{0, 0, 0, 0, 0, 0, 1}}, "role": {Roles: [3]uint64{1}},
		"outcome": {Outcomes: [4]uint64{1}}, "duration": {ConnectDurationCount: 1},
		"rto": {RTOFires: 1}, "window_probe": {Probe0Calls: 1}, "sent_reset": {ActiveResetCalls: 1},
		"received_reset": {ReceivedResets: 1}, "srtt_sample": {SRTTSamples: 1},
	} {
		t.Run(name, func(t *testing.T) {
			if !ConnNotNeedToFilter(&info, &ConnFullStats{Extra: &extra}) {
				t.Fatal("lost diagnostic-only TCP interval")
			}
		})
	}
	require.False(t, ConnNotNeedToFilter(&info, &ConnFullStats{}))
	require.False(t, ConnNotNeedToFilter(&info, &ConnFullStats{Extra: &networkSummary{}}))
	info.Meta = ConnL4UDP
	extra := networkSummary{Roles: [3]uint64{1}}
	oldUDP := enableUDP
	enableUDP = true
	defer func() { enableUDP = oldUDP }()
	require.False(t, ConnNotNeedToFilter(&info, &ConnFullStats{Extra: &extra}), "UDP fields absent from output must not create empty points")
}

func TestCompletedConnectionsReleaseAdmissionOnFullTableTurnover(t *testing.T) {
	core := newFlowCore(8)
	tracer := NewNetFlowTracer(nil)
	store := &fakeFlowStore{rows: map[flowKey]flowSnapshot{}}
	for cycle := 0; cycle < 3; cycle++ {
		for i := 0; i < 8; i++ {
			key, _ := testFlow(uint64(cycle*8+i+1), uint64(cycle*8+i+1), uint16(40000+i), 80)
			store.rows[key] = flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 10, direction: ConnDirectionOutgoing}, Lifecycle: 3}
		}
		require.NoError(t, tracer.recoverFromStore(core, store), "cycle %d", cycle)
		require.Empty(t, store.rows)
		require.Len(t, core.state.Flows, 8)
	}
	var bytes uint64
	var closed int64
	for _, frame := range core.state.Frames {
		bytes += frame.Stats.Stats.SentBytes
		closed += frame.Stats.TotalClosed
	}
	require.Equal(t, uint64(240), bytes)
	require.Equal(t, int64(24), closed)
}

func TestFullTableTurnoverDoesNotCommitFailedScan(t *testing.T) {
	core := newFlowCore(2)
	tracer := NewNetFlowTracer(nil)
	first, _ := testFlow(1, 1, 40000, 80)
	second, _ := testFlow(2, 2, 40001, 80)
	store := &fakeFlowStore{rows: map[flowKey]flowSnapshot{
		first:  {Stats: ConnectionStatsC{sent_bytes: 10, direction: ConnDirectionOutgoing}, Lifecycle: 3},
		second: {Stats: ConnectionStatsC{sent_bytes: 20, direction: ConnDirectionOutgoing}, Lifecycle: 3},
	}}
	require.NoError(t, tracer.recoverFromStore(core, store))
	before := core.state.clone()
	next, _ := testFlow(3, 3, 40002, 80)
	store.rows[next] = flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 50, direction: ConnDirectionOutgoing}}
	store.scanErr = errors.New("incomplete scan")
	require.Error(t, tracer.recoverFromStore(core, store))
	require.Equal(t, before.Flows, core.state.Flows)
	require.Equal(t, before.Frames, core.state.Frames)
	require.Equal(t, before.Finals, core.state.Finals)
	store.scanErr = nil
	require.NoError(t, tracer.recoverFromStore(core, store))
	require.Len(t, core.state.Flows, 1)
	require.Contains(t, core.state.Flows, next)
	require.Empty(t, core.state.Finals)
	for _, frame := range core.state.Frames {
		require.Equal(t, uint64(80), frame.Stats.Stats.SentBytes)
		require.Equal(t, int64(2), frame.Stats.TotalClosed)
	}
}

func TestActiveOmissionCannotReleaseConnectionAdmission(t *testing.T) {
	core := newFlowCore(1)
	tracer := NewNetFlowTracer(nil)
	first, _ := testFlow(1, 1, 40000, 80)
	next, _ := testFlow(2, 2, 40001, 80)
	store := &fakeFlowStore{rows: map[flowKey]flowSnapshot{
		first: {Stats: ConnectionStatsC{sent_bytes: 10, direction: ConnDirectionOutgoing}},
	}}
	require.NoError(t, tracer.recoverFromStore(core, store))
	delete(store.rows, first)
	store.rows[next] = flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 50, direction: ConnDirectionOutgoing}}
	require.Error(t, tracer.recoverFromStore(core, store))
	require.Len(t, core.state.Flows, 1)
	require.Contains(t, core.state.Flows, first)
	require.NotContains(t, core.state.Flows, next)
	require.Empty(t, core.state.Finals)
}

func TestFinalCandidateIsUniqueAcrossDeleteRetries(t *testing.T) {
	core := newFlowCore(2)
	tracer := NewNetFlowTracer(nil)
	key, _ := testFlow(1, 1, 40000, 80)
	store := &fakeFlowStore{rows: map[flowKey]flowSnapshot{
		key: {Stats: ConnectionStatsC{sent_bytes: 10, direction: ConnDirectionOutgoing}, Lifecycle: 3},
	}, deleteErr: errors.New("busy")}
	for i := 0; i < 8; i++ {
		require.NoError(t, tracer.recoverFromStore(core, store))
		require.Equal(t, []flowKey{key}, core.state.Finals)
	}
	store.deleteErr = nil
	require.NoError(t, tracer.recoverFromStore(core, store))
	require.NoError(t, tracer.recoverFromStore(core, store))
	require.Empty(t, core.state.Finals)
	require.Empty(t, core.state.Flows)
	for _, frame := range core.state.Frames {
		require.Equal(t, uint64(10), frame.Stats.Stats.SentBytes)
		require.Equal(t, int64(1), frame.Stats.TotalClosed)
	}
}

// Compare the scan fast path against unconditional per-record accounting.
// Each slot reuses the same socket address and tuple across many generations.
func TestRecoveryMatchesUnconditionalAccountingUnderChurn(t *testing.T) {
	core, reference := newFlowCore(256), newFlowCore(256)
	tracer := NewNetFlowTracer(nil)
	store := &fakeFlowStore{rows: map[flowKey]flowSnapshot{}}
	slots := make([]flowKey, 64)
	starts := make([]int, len(slots))
	for cycle := 0; cycle < 40; cycle++ {
		for slot := range slots {
			key := slots[slot]
			if _, present := store.rows[key]; !present {
				key, _ = testFlow(uint64(slot+1), uint64(cycle*64+slot+1), uint16(40000+slot), 80)
				if slot%4 == 0 {
					key.Conn.meta = ConnL4UDP
					key.Epoch = monotonicNS() / uint64(time.Minute)
				}
				slots[slot], starts[slot] = key, cycle
			}
			raw := store.rows[key]
			age := cycle - starts[slot]
			raw.Stats.sent_bytes += uint64(slot + 1)
			raw.Stats.recv_bytes += uint64(slot + 2)
			raw.Stats.sent_packets = uint64(uint32(uint64(0xfffffffc) + uint64(age)))
			raw.Stats.recv_packets++
			raw.Stats.timestamp++
			raw.Stats.direction = ConnDirectionOutgoing
			raw.TCP.rtt = uint32(100 + cycle)
			if slot%3 == 0 && age > 0 {
				raw.Stats.flags = natSocketProofFlag
				raw.Stats.nat_daddr, raw.Stats.nat_dport = [4]uint32{0, 0, 0, 0x0300170a}, 8080
			}
			if age >= 2+slot%9 {
				raw.Lifecycle = 3
			}
			store.rows[key] = raw
		}
		// This reference has no unchanged-record or finalized-candidate shortcuts.
		seen := make(map[flowKey]bool)
		for key, raw := range store.rows {
			seen[key] = true
			require.NoError(t, reference.observe(&reference.state, key, raw, tracer.flowInfo(key, raw), raw.Lifecycle&2 != 0))
		}
		for key, ledger := range reference.state.Flows {
			if !seen[key] && ledger.Final {
				foldFinalContribution(&reference.state, ledger)
				delete(reference.state.Flows, key)
			}
		}
		require.NoError(t, tracer.recoverFromStore(core, store), "cycle %d", cycle)
		require.Len(t, core.state.Flows, len(reference.state.Flows))
		for key, expected := range reference.state.Flows {
			actual := core.state.Flows[key]
			require.Equal(t, expected.Last, actual.Last)
			require.Equal(t, expected.Info, actual.Info)
			require.Equal(t, expected.Final, actual.Final)
		}
		refreshFrameMaxima(&core.state)
		refreshFrameMaxima(&reference.state)
		actualFrames, expectedFrames := make(map[frameKey]flowFrame), make(map[frameKey]flowFrame)
		normalize := func(frame flowFrame) flowFrame {
			frame.ID = 0
			// These internal scratch fields keep the last visited row; exported latency
			// comes from the commutative RTT sums and accounting does not use their order.
			frame.Stats.Stats.Timestamp, frame.Stats.Stats.Flags = 0, 0
			frame.Stats.TCPStats.Rtt, frame.Stats.TCPStats.RttVar = 0, 0
			return frame
		}
		for key, frame := range core.state.Frames {
			actualFrames[key] = normalize(frame)
		}
		for key, frame := range reference.state.Frames {
			expectedFrames[key] = normalize(frame)
		}
		require.Equal(t, expectedFrames, actualFrames, "cycle %d", cycle)
		if cycle%5 == 4 {
			core.state.Frames, reference.state.Frames = map[frameKey]flowFrame{}, map[frameKey]flowFrame{}
			core.state.Period++
			reference.state.Period++
			core.state.NextFrameID, reference.state.NextFrameID = 1, 1
		}
	}
}
