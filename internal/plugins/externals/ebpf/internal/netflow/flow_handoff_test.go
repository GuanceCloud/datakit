//go:build linux

package netflow

import (
	"context"
	"errors"
	"testing"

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
