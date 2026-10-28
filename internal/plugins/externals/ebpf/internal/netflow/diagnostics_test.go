//go:build linux

package netflow

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

func TestDiagnosticJoinRequiresUniqueLifetimeAndNamespace(t *testing.T) {
	diagnosticCache.Lock()
	old := diagnosticCache.State
	info, err := newConn(ConnL3IPv4, "10.23.0.1", "10.23.0.2", 20000, 40000, 42)
	require.NoError(t, err)
	info.Netns = 9
	flow := flowLedger{Info: *info, Birth: 100, Destroy: 200, Last: ConnFullStats{Stats: ConnectionStats{Direction: ConnDirectionOutgoing}}}
	key := tupleForFlow(flow)
	id := flowKey{Socket: 1}
	diagnosticCache.State = diagnosticState{Rows: map[flowKey]diagnosticEntry{id: {Flow: newDiagnosticFlow(flow)}}, Index: map[diagnosticTuple][]flowKey{key: {id}}}
	diagnosticCache.Unlock()
	defer func() { diagnosticCache.Lock(); diagnosticCache.State = old; diagnosticCache.Unlock() }()
	direction, ok := ResolveSocketDirection("10.23.0.1", "10.23.0.2", key.Sport, key.Dport, "9", 150)
	require.True(t, ok)
	require.Equal(t, DirectionOutgoing, direction)
	for _, ts := range []int64{0, 99, 201} {
		_, ok = ResolveSocketDirection("10.23.0.1", "10.23.0.2", key.Sport, key.Dport, "9", ts)
		require.False(t, ok)
	}
	_, ok = ResolveSocketDirection("10.23.0.1", "10.23.0.2", key.Sport, key.Dport, "10", 150)
	require.False(t, ok)
	diagnosticCache.Lock()
	diagnosticCache.State.Index[key] = append(diagnosticCache.State.Index[key], id)
	diagnosticCache.Unlock()
	_, ok = ResolveSocketDirection("10.23.0.1", "10.23.0.2", key.Sport, key.Dport, "9", 150)
	require.False(t, ok)
}

func TestDiagnosticJoinDoesNotPromoteUnknownDirection(t *testing.T) {
	diagnosticCache.Lock()
	old := diagnosticCache.State
	diagnosticCache.Unlock()
	t.Cleanup(func() { diagnosticCache.Lock(); diagnosticCache.State = old; diagnosticCache.Unlock() })
	info, err := newConn(ConnL3IPv4, "10.23.0.1", "10.23.0.2", 20000, 40000, 42)
	require.NoError(t, err)
	info.Netns = 9
	for _, raw := range []uint8{ConnDirectionAuto, ConnDirectionUnknown, 255, ConnDirectionIncoming, ConnDirectionOutgoing} {
		flow := flowLedger{Info: *info, Birth: 100, Destroy: 200, Last: ConnFullStats{Stats: ConnectionStats{Direction: raw}}}
		key, id := tupleForFlow(flow), flowKey{Socket: 1}
		diagnosticCache.Lock()
		diagnosticCache.State = diagnosticState{Rows: map[flowKey]diagnosticEntry{id: {Flow: newDiagnosticFlow(flow)}}, Index: map[diagnosticTuple][]flowKey{key: {id}}}
		diagnosticCache.Unlock()
		direction, ok := ResolveSocketDirection("10.23.0.1", "10.23.0.2", key.Sport, key.Dport, "9", 150)
		switch raw {
		case ConnDirectionIncoming:
			require.True(t, ok)
			require.Equal(t, DirectionIncoming, direction)
		case ConnDirectionOutgoing:
			require.True(t, ok)
			require.Equal(t, DirectionOutgoing, direction)
		default:
			require.False(t, ok, "unknown raw direction %d suppressed packet fallback: %s", raw, direction)
		}
	}
}
func TestDiagnosticsExposeRawPortsAndRoleWithoutKernelAddress(t *testing.T) {
	c := &flowCore{state: newCoreState(), maxFlows: 16}
	k, info := testFlow(0xffffabcd, monotonicNS(), 20000, 40000)
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 64, direction: ConnDirectionOutgoing, timestamp: k.Birth}, LastActor: 99, LastError: -32, SendErrors: 1, Lifecycle: 3, AppClose: k.Birth + uint64(time.Millisecond), Destroy: k.Birth + uint64(2*time.Millisecond)}
	require.NoError(t, c.observe(&c.state, k, raw, info, true))
	publishDiagnostics(c.state, nil)
	w := httptest.NewRecorder()
	ServeDiagnostics(w, httptest.NewRequest("GET", "/debug/netflow?pid=42&netns=9&port=40000&limit=1", nil))
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"role_source":"connect"`)
	require.Contains(t, w.Body.String(), `"last_actor_pid":99`)
	require.Contains(t, w.Body.String(), `"last_errno":-32`)
	require.Contains(t, w.Body.String(), `"last_error":"broken pipe"`)
	require.Contains(t, w.Body.String(), `"protocol":"tcp"`)
	require.Contains(t, w.Body.String(), `"Sport":20000`)
	require.NotContains(t, w.Body.String(), "ffffabcd")
	require.NotContains(t, w.Body.String(), `"Payload"`)
	w = httptest.NewRecorder()
	ServeDiagnostics(w, httptest.NewRequest("POST", "/debug/netflow", nil))
	require.Equal(t, 405, w.Code)
}

func TestDiagnosticsExposeQueueLimitsAndDropReasons(t *testing.T) {
	c := newFlowCore(16)
	c.state.OutboxBytes = 123
	c.state.Outbox = []encodedOutput{{ID: 1, Points: 2}}
	c.state.Dropped = outputDropCounts{QueueFullBatches: 3, QueueFullPoints: 64, ShutdownPoints: 2, ShutdownFrames: 1}
	publishDiagnostics(c.state, nil)
	w := httptest.NewRecorder()
	ServeDiagnostics(w, httptest.NewRequest("GET", "/debug/netflow", nil))
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"pending_bytes":123`)
	require.Contains(t, w.Body.String(), `"pending_limit_bytes":16777216`)
	require.Contains(t, w.Body.String(), `"pending_limit_batches":1024`)
	require.Contains(t, w.Body.String(), `"queue_full_points":64`)
	require.Contains(t, w.Body.String(), `"shutdown_points":2`)
	require.Contains(t, w.Body.String(), `"shutdown_frames":1`)
}

func TestTCPTimingDistinguishesConnectAcceptAndLateAttachment(t *testing.T) {
	flow := flowLedger{Birth: 100, Info: ConnectionInfo{}, Last: ConnFullStats{Stats: ConnectionStats{Direction: ConnDirectionOutgoing}}, Diagnostics: flowTCPDiagnostics{State: 8, StateChanged: 250, Established: 200, CloseWaitStart: 250}}
	wall := func(n uint64) int64 { return int64(n) }
	row := diagnosticTCP(flow, 300, wall)
	require.Equal(t, "CLOSE_WAIT", row.State)
	require.Equal(t, uint64(100), row.ConnectDuration)
	require.Equal(t, uint64(50), row.CloseWaitDuration)
	flow.Diagnostics.CloseWaitEnd = 280
	require.Equal(t, uint64(30), diagnosticTCP(flow, 300, wall).CloseWaitDuration)
	flow.Last.Stats.Direction = ConnDirectionIncoming
	require.Zero(t, diagnosticTCP(flow, 300, wall).ConnectDuration)
	flow.Last.Stats.Direction = ConnDirectionUnknown
	flow.Diagnostics = flowTCPDiagnostics{}
	require.Zero(t, diagnosticTCP(flow, 300, wall).ConnectDuration)
	require.Equal(t, "unknown", diagnosticTCP(flow, 300, wall).State)
	flow.Info.Meta = uint32(0x100)
	require.Nil(t, diagnosticTCP(flow, 300, wall))
}
func TestTCPEvidenceDoesNotRegressWithOlderSnapshots(t *testing.T) {
	previous := flowTCPDiagnostics{State: 7, StateChanged: 300, Established: 100, CloseWaitStart: 200, CloseWaitEnd: 250, RTOFires: 3, LastRTO: 150, Probe0Calls: 2, LastProbe0: 230, ActiveResetCalls: 1, ReceivedResets: 1, LastReset: 280}
	current := flowTCPDiagnostics{State: 1, StateChanged: 100, Established: 100}
	require.Equal(t, previous, mergeTCPDiagnostics(previous, current))
	current.State, current.StateChanged = 8, 400
	merged := mergeTCPDiagnostics(previous, current)
	require.Equal(t, uint32(8), merged.State)
	require.Equal(t, uint64(400), merged.StateChanged)
	require.Equal(t, previous.ReceivedResets, merged.ReceivedResets)
}
func TestTCPHookCapabilitiesReportUnavailableEvidence(t *testing.T) {
	diagnosticCache.Lock()
	old := diagnosticCache.State
	diagnosticCache.Unlock()
	defer func() { diagnosticCache.Lock(); diagnosticCache.State = old; diagnosticCache.Unlock() }()
	updateDiagnosticTCPHooks(&bpfutil.Runtime{Probes: []*bpfutil.ProbeSpec{{ID: bpfutil.ProbeID{Program: "kprobe__tcp_reset"}}}}, nil)
	diagnosticCache.RLock()
	hooks := diagnosticCache.State.Health.TCPHooks
	diagnosticCache.RUnlock()
	require.True(t, hooks["received_resets"])
	require.False(t, hooks["rto_timer_fires"])
	require.False(t, hooks["active_reset_calls"])
	require.False(t, hooks["probe0_calls"])
}

func TestConnectionEvidenceKeepsNewestActorErrorAndLifecycle(t *testing.T) {
	c := newFlowCore(16)
	key, info := testFlow(123, 100, 20000, 40000)
	current := flowSnapshot{Stats: ConnectionStatsC{timestamp: 500, sent_bytes: 64}, TCP: ConnectionTCPStatsC{rtt: 20}, LastActor: 99, LastError: -32, SendErrors: 2, RecvErrors: 3, AppClose: 450, Destroy: 490}
	require.NoError(t, c.observe(&c.state, key, current, info, true))
	older := flowSnapshot{Stats: ConnectionStatsC{timestamp: 400, sent_bytes: 32}, LastActor: 50}
	require.NoError(t, c.observe(&c.state, key, older, info, false))
	flow := c.state.Flows[key]
	require.Equal(t, uint64(500), flow.Last.Stats.Timestamp)
	require.Equal(t, uint32(20), flow.Last.TCPStats.Rtt)
	require.Equal(t, uint32(99), flow.LastActor)
	require.Equal(t, int32(-32), flow.LastError)
	require.Equal(t, uint32(2), flow.SendErrors)
	require.Equal(t, uint32(3), flow.RecvErrors)
	require.Equal(t, uint64(450), flow.AppClose)
	require.Equal(t, uint64(490), flow.Destroy)
	require.True(t, flow.Final)
}

func TestDiagnosticEndpointsUseSocketPerspectiveAndReadableAddresses(t *testing.T) {
	info, err := newConn(ConnL3IPv4, "10.23.0.1", "10.23.0.2", 20000, 19080, 42)
	require.NoError(t, err)
	natInfo, err := newConn(ConnL3IPv4, "10.23.0.1", "10.23.0.3", 20000, 18080, 42)
	require.NoError(t, err)
	info.NATDaddr, info.NATDport = natInfo.Daddr, natInfo.Dport
	protocol, local, remote, nat := diagnosticEndpoints(*info)
	require.Equal(t, "tcp", protocol)
	require.Equal(t, "10.23.0.1:20000", local)
	require.Equal(t, "10.23.0.2:19080", remote)
	require.Equal(t, "10.23.0.3:18080", nat)
	info, err = newConn(ConnL3IPv6|0x100, "2001:db8::1", "2001:db8::2", 20000, 19080, 42)
	require.NoError(t, err)
	protocol, local, remote, nat = diagnosticEndpoints(*info)
	require.Equal(t, "udp", protocol)
	require.Equal(t, "[2001:db8::1]:20000", local)
	require.Equal(t, "[2001:db8::2]:19080", remote)
	require.Empty(t, nat)
}

func TestNativeLifecycleCapabilitiesAreIndependentOfBPFProbes(t *testing.T) {
	diagnosticCache.Lock()
	old := diagnosticCache.State
	diagnosticCache.Unlock()
	defer func() { diagnosticCache.Lock(); diagnosticCache.State = old; diagnosticCache.Unlock() }()
	updateDiagnosticTCPHooks(&bpfutil.Runtime{}, &tcpTraceSource{stateTracepoint: "sock:inet_sock_set_state"})
	diagnosticCache.RLock()
	health := diagnosticCache.State.Health
	diagnosticCache.RUnlock()
	require.True(t, health.TCPHooks["state_changes"])
	require.True(t, health.TCPHooks["socket_destroy"])
	require.Contains(t, health.TCPLifecycleSource, "sock:inet_sock_set_state")
	require.False(t, health.TCPHooks["rto_timer_fires"])
}

func TestIncrementalDiagnosticsUpdateRetireAndExpire(t *testing.T) {
	diagnosticCache.Lock()
	old := diagnosticCache.State
	diagnosticCache.State = diagnosticState{}
	diagnosticCache.Unlock()
	defer func() { diagnosticCache.Lock(); diagnosticCache.State = old; diagnosticCache.Unlock() }()
	key, info := testFlow(17, monotonicNS(), 20000, 80)
	state := newCoreState()
	state.Flows[key] = flowLedger{Info: info, Birth: key.Birth, Last: ConnFullStats{Stats: ConnectionStats{Timestamp: key.Birth, Direction: ConnDirectionOutgoing}}, Contribution: &flowContribution{}}
	publishDiagnosticChanges(state, []flowKey{key}, nil, nil)
	first := diagnosticCache.State.Rows[key]
	require.Nil(t, first.Flow.Last.Extra)
	publishDiagnosticChanges(state, nil, nil, nil)
	require.Equal(t, first, diagnosticCache.State.Rows[key])
	oldTuple := tupleForInfo(first.Flow.Info)
	flow := state.Flows[key]
	flow.Info.Dport = 81
	flow.LastActor = 123
	state.Flows[key] = flow
	publishDiagnosticChanges(state, []flowKey{key}, nil, nil)
	require.NotContains(t, diagnosticCache.State.Index, oldTuple)
	require.Equal(t, uint32(123), diagnosticCache.State.Rows[key].Flow.LastActor)
	require.Equal(t, []flowKey{key}, diagnosticCache.State.Index[tupleForFlow(flow)])
	delete(state.Flows, key)
	publishDiagnosticChanges(state, nil, []flowKey{key}, nil)
	require.True(t, diagnosticCache.State.Rows[key].Retired)
	require.Len(t, diagnosticCache.State.Retired, 1)
	// Reactivation of the same test identity cannot leave duplicate history.
	state.Flows[key] = flow
	publishDiagnosticChanges(state, []flowKey{key}, nil, nil)
	require.Empty(t, diagnosticCache.State.Retired)
	delete(state.Flows, key)
	publishDiagnosticChanges(state, nil, []flowKey{key}, nil)
	entry := diagnosticCache.State.Rows[key]
	entry.Offset = time.Now().UnixNano() - int64(entry.Flow.Last.Stats.Timestamp) - int64(3*time.Minute)
	diagnosticCache.State.Rows[key] = entry
	publishDiagnosticChanges(state, nil, nil, nil)
	require.Empty(t, diagnosticCache.State.Rows)
	require.Empty(t, diagnosticCache.State.Index)
	require.Nil(t, diagnosticCache.State.Retired)
}

func TestDiagnosticJoinUsesCurrentClockForActiveAndFrozenClockForHistory(t *testing.T) {
	diagnosticCache.Lock()
	old := diagnosticCache.State
	info, err := newConn(ConnL3IPv4, "10.23.0.1", "10.23.0.2", 20000, 80, 42)
	require.NoError(t, err)
	info.Netns = 9
	id := flowKey{Socket: 1}
	flow := flowLedger{Info: *info, Birth: 100, Destroy: 200, Last: ConnFullStats{Stats: ConnectionStats{Direction: ConnDirectionOutgoing}}}
	diagnosticCache.State = diagnosticState{ClockOffset: 1000, Rows: map[flowKey]diagnosticEntry{id: {Flow: newDiagnosticFlow(flow)}}, Index: map[diagnosticTuple][]flowKey{tupleForFlow(flow): {id}}}
	diagnosticCache.Unlock()
	defer func() { diagnosticCache.Lock(); diagnosticCache.State = old; diagnosticCache.Unlock() }()
	_, ok := ResolveSocketDirection("10.23.0.1", "10.23.0.2", 20000, 80, "9", 1150)
	require.True(t, ok)
	diagnosticCache.Lock()
	entry := diagnosticCache.State.Rows[id]
	entry.Retired, entry.Offset = true, 1000
	diagnosticCache.State.Rows[id] = entry
	diagnosticCache.State.ClockOffset = 2000
	diagnosticCache.Unlock()
	_, ok = ResolveSocketDirection("10.23.0.1", "10.23.0.2", 20000, 80, "9", 1150)
	require.True(t, ok)
	_, ok = ResolveSocketDirection("10.23.0.1", "10.23.0.2", 20000, 80, "9", 2150)
	require.False(t, ok)
}
