//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"
)

func TestConnectOutcomesRequireTerminalEvidence(t *testing.T) {
	base := flowLedger{Birth: 100, Last: ConnFullStats{Stats: ConnectionStats{Direction: ConnDirectionOutgoing}}, Diagnostics: flowTCPDiagnostics{State: TCP_SYN_SENT}}
	for _, tc := range []struct {
		name   string
		change func(*flowLedger)
		want   uint8
	}{
		{"pending", func(f *flowLedger) {}, 0},
		{"normal EAGAIN", func(f *flowLedger) { f.LastError = -11 }, 0},
		{"explicit errno", func(f *flowLedger) { f.Faults.SocketError, f.Faults.SocketErrorAt = -111, 120 }, 2},
		{"app cancellation", func(f *flowLedger) {
			f.AppClose = 120
			f.Diagnostics.StateChanged = 130
			f.Diagnostics.State = TCP_CLOSE
		}, 3},
		{"error induced after cancellation", func(f *flowLedger) {
			f.AppClose = 120
			f.Diagnostics.StateChanged = 130
			f.Diagnostics.State = TCP_CLOSE
			f.Faults.SocketError, f.Faults.SocketErrorAt = -104, 130
		}, 3},
		{"network error before app close", func(f *flowLedger) {
			f.AppClose = 150
			f.Diagnostics.StateChanged = 130
			f.Diagnostics.State = TCP_CLOSE
			f.Faults.SocketError, f.Faults.SocketErrorAt = -111, 155
		}, 2},
		{"unknown final result", func(f *flowLedger) { f.Final = true }, 4},
		{"established then reset", func(f *flowLedger) { f.Diagnostics.Established = 120; f.Faults.SocketError = -104; f.Final = true }, 1},
		{"accepted connection", func(f *flowLedger) { f.Last.Stats.Direction = ConnDirectionIncoming; f.Diagnostics.Established = 120 }, 0},
		{"unknown role", func(f *flowLedger) { f.Last.Stats.Direction = ConnDirectionUnknown; f.Final = true }, 0},
		{"UDP", func(f *flowLedger) { f.Info.Meta = ConnL4UDP; f.Final = true }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) { f := base; tc.change(&f); require.Equal(t, tc.want, connectOutcome(f)) })
	}
}

func TestNewSummaryDuplicateOutOfOrderAndGeneration(t *testing.T) {
	c := newFlowCore(16)
	k, info := testFlow(10, 100, 40000, 80)
	raw := flowSnapshot{Stats: ConnectionStatsC{timestamp: 200, direction: ConnDirectionOutgoing}, Diagnostics: flowTCPDiagnostics{Established: 200, RTOFires: 2}, Faults: flowFaults{Errors: [8]uint64{1}, SendErrors: 1, LastError: -111, LastErrorAt: 200, SampledAt: 200, Flags: 4}, TCP: ConnectionTCPStatsC{rtt: 500}}
	for i := 0; i < 3; i++ {
		require.NoError(t, c.observe(&c.state, k, raw, info, false))
	}
	older := raw
	older.Faults, older.Diagnostics, older.Stats.timestamp = flowFaults{}, flowTCPDiagnostics{}, 150
	require.NoError(t, c.observe(&c.state, k, older, info, false))
	for _, f := range c.state.Frames {
		require.Equal(t, uint64(1), f.Extra.Outcomes[0])
		require.Equal(t, uint64(1), f.Extra.Errors[0])
		require.Equal(t, uint64(2), f.Extra.RTOFires)
		require.Equal(t, uint64(1), f.Extra.SRTTSamples)
	}
	k.Birth = 101
	require.NoError(t, c.observe(&c.state, k, raw, info, false))
	for _, f := range c.state.Frames {
		require.Equal(t, uint64(2), f.Extra.Outcomes[0])
		require.Equal(t, uint64(2), f.Extra.Errors[0])
	}
	// A fresh unavailable queue observation must supersede an older valid one.
	old := flowFaults{SampledAt: 100, Flags: 1, UnackedBytes: 20}
	newer := mergeFaults(old, flowFaults{SampledAt: 200})
	require.Zero(t, newer.Flags&1)
	require.Equal(t, newer, mergeFaults(newer, old))
}

func TestPersistentEvidenceIsBoundedAndStaleQueuesCannotTrigger(t *testing.T) {
	m := networkdiag.New(networkdiag.DefaultConfig(), nil)
	tracer := &NetFlowTracer{diagnostics: m}
	mono := uint64(2 * time.Minute)
	now := time.Now()
	observe := func(old, cur flowLedger) flowLedger {
		return tracer.observeNetworkFlowAt(func() string { return "generation" }, old, cur, mono, now)
	}
	_, info := testFlow(10, 100, 40000, 80)
	f := flowLedger{Info: info, Birth: mono - uint64(20*time.Second), Outcome: 1, Diagnostics: flowTCPDiagnostics{State: TCP_ESTABLISHED}, Last: ConnFullStats{Stats: ConnectionStats{Direction: ConnDirectionOutgoing}}, Faults: flowFaults{SampledAt: mono - uint64(time.Minute), ACKProgressAt: mono - uint64(20*time.Second), Flags: 1, UnackedBytes: 20}}
	f = observe(flowLedger{}, f)
	require.Zero(t, f.EvidenceMask&8, "stale snapshots cannot diagnose an ACK stall")
	f.Faults.SampledAt = mono - uint64(time.Millisecond)
	updated := observe(f, f)
	require.Zero(t, updated.EvidenceMask&8, "a repeated snapshot is not fresh evidence")
	newer := f
	newer.Faults.SampledAt++
	updated = observe(f, newer)
	require.NotZero(t, updated.EvidenceMask&8)
	again := observe(updated, updated)
	require.Equal(t, updated.EvidenceMask, again.EvidenceMask)
	terminal := updated
	terminal.Diagnostics.State = TCP_CLOSE
	terminal.Faults.SampledAt = mono
	terminal.Faults.UnreadBytes = 65536
	closed := observe(updated, terminal)
	require.Zero(t, closed.EvidenceMask&16, "a late queue sample cannot diagnose receive backlog on a closed socket")
}

func TestPendingEvidenceRequiresTenSeconds(t *testing.T) {
	tracer := &NetFlowTracer{diagnostics: networkdiag.New(networkdiag.DefaultConfig(), nil)}
	mono := monotonicNS()
	_, info := testFlow(10, 100, 40000, 80)
	f := flowLedger{Info: info, Birth: mono - uint64(9*time.Second),
		Diagnostics: flowTCPDiagnostics{State: TCP_SYN_SENT},
		Last:        ConnFullStats{Stats: ConnectionStats{Direction: ConnDirectionOutgoing}}}
	f = tracer.observeNetworkFlow("pending", flowLedger{}, f)
	require.Zero(t, f.EvidenceMask&1, "short handshakes must not produce pending evidence")
	later := f
	later.Birth = mono - uint64(11*time.Second)
	later = tracer.observeNetworkFlow("pending", f, later)
	require.NotZero(t, later.EvidenceMask&1)
}

func TestNamespaceAndInterfaceParsingPreservesScope(t *testing.T) {
	counts := parseNetworkCounters("TcpExt: ListenDrops ListenOverflows TCPOrigDataSent\nTcpExt: 9 4 100\nUdp: InErrors RcvbufErrors\nUdp: 3 2\n")
	require.Equal(t, uint64(9), counts["TcpExt.ListenDrops"])
	require.Equal(t, uint64(100), counts["TcpExt.TCPOrigDataSent"])
	require.Equal(t, "listener_overflow", networkCounterType("TcpExt.ListenOverflows"))
	require.Equal(t, map[string]uint64{"Udp6.RcvbufErrors": 2, "Ip6.OutDiscards": 4}, parseNetworkCounters6("Udp6RcvbufErrors 2\nIp6OutDiscards 4\nUnknown 20\n"))
	devices := parseInterfaceCounters("Inter-| Receive\n eth0: 10 1 2 3 0 0 0 0 20 2 4 5 0 0 0 0\n malformed: 1 2\n")
	require.Equal(t, map[string]uint64{"rx_errors": 2, "rx_dropped": 3, "tx_errors": 4, "tx_dropped": 5}, devices["eth0"])
	require.Len(t, devices, 1)
}

func BenchmarkHealthyNetworkEvidence(b *testing.B) {
	tracer := &NetFlowTracer{diagnostics: networkdiag.New(networkdiag.DefaultConfig(), nil)}
	_, info := testFlow(10, 100, 40000, 80)
	f := flowLedger{Info: info, Outcome: 1, Diagnostics: flowTCPDiagnostics{State: TCP_ESTABLISHED}, Last: ConnFullStats{Stats: ConnectionStats{Direction: ConnDirectionOutgoing}}}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		f = tracer.observeNetworkFlow("generation", f, f)
	}
}

func TestEarlyConnectFailureHasNoLocalTuple(t *testing.T) {
	_, info := testFlow(10, 100, 40000, 80)
	require.False(t, includeConnectFailure(info, 100), "complete tuple is counted by ledger")
	info.Sport = 0
	require.True(t, includeConnectFailure(info, 0), "route failure before ephemeral port assignment")
	require.True(t, includeConnectFailure(info, 100), "incomplete tuple is not admitted to ledger")
	info.Dport = 0
	require.False(t, includeConnectFailure(info, 0))
}

func TestListenerIdleRetirementReleasesWatermarkAndReusedEndpoint(t *testing.T) {
	tracer := &NetFlowTracer{listenerWatermarks: map[ConnectionInfoC]uint64{}}
	key := ConnectionInfoC{sport: 80, netns: 1}
	first := listenerStats{LastSeen: uint64(time.Second), QueueFullSamples: 5}
	removed := 0
	remove := func() error { removed++; return nil }
	require.Equal(t, uint64(5), tracer.consumeListenerSnapshot(key, first, uint64(2*time.Second), remove))
	require.Zero(t, tracer.consumeListenerSnapshot(key, first, 0, remove), "clock regression must not retire active evidence")
	require.Zero(t, removed)
	require.Zero(t, tracer.consumeListenerSnapshot(key, first, uint64(31*time.Minute), remove))
	require.Equal(t, 1, removed)
	require.Empty(t, tracer.listenerWatermarks)
	require.Equal(t, uint64(1), tracer.listenerIdleEvictions)
	reused := listenerStats{LastSeen: uint64(32 * time.Minute), QueueFullSamples: 2}
	require.Equal(t, uint64(2), tracer.consumeListenerSnapshot(key, reused, uint64(32*time.Minute), remove), "new endpoint interval must not inherit the retired watermark")
	require.Zero(t, tracer.consumeListenerSnapshot(key, reused, uint64(time.Hour), func() error { return errors.New("temporary delete error") }))
	require.Equal(t, uint64(2), tracer.listenerWatermarks[key], "failed removal retains the consumed counter without duplicate events")
	require.Equal(t, uint64(1), tracer.listenerIdleEvictions)
}

func TestTerminalStateCannotPresentAnEarlierQueueAsCurrent(t *testing.T) {
	for _, state := range []uint32{TCP_CLOSE, TCP_TIME_WAIT, TCP_LISTEN, TCP_NEW_SYN_RECV, TCP_ESTABLISHED, TCP_CLOSE_WAIT} {
		f := flowLedger{Diagnostics: flowTCPDiagnostics{State: state}, Faults: flowFaults{Flags: 9, UnackedBytes: 12, UnsentBytes: 65485, UnreadBytes: 65536, SendWindow: 1024}}
		sample := networkSample("generation", f, 100, time.Now(), true)
		require.True(t, sample.FaultValuesAvailable, "terminal errors remain observable")
		if state == TCP_ESTABLISHED || state == TCP_CLOSE_WAIT {
			require.True(t, sample.QueueValuesAvailable)
			require.Equal(t, uint32(65485), sample.UnsentBytes)
		} else {
			require.False(t, sample.QueueValuesAvailable)
			require.Zero(t, sample.UnackedBytes)
			require.Zero(t, sample.UnsentBytes)
			require.Zero(t, sample.UnreadBytes)
			require.Zero(t, sample.SendWindow)
		}
	}
}

func counterFixture(t *testing.T, root, process, namespace string) string {
	t.Helper()
	dir := filepath.Join(root, process)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "ns"), 0700))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "net"), 0700))
	require.NoError(t, os.Symlink("net:["+namespace+"]", filepath.Join(dir, "ns/net")))
	for name, raw := range map[string]string{
		"netstat": "TcpExt: ListenDrops\nTcpExt: 2\n",
		"snmp":    "Udp: InErrors\nUdp: 3\n",
		"snmp6":   "Udp6InErrors 4\n",
		"dev":     "Inter-| Receive\n eth0: 10 1 2 3 0 0 0 0 20 2 4 5 0 0 0 0\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "net", name), []byte(raw), 0600))
	}
	return dir
}

func TestNamespaceCounterReadBudgetsAndCoverage(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	dir := counterFixture(t, root, "self", "123")
	tracer := &NetFlowTracer{}
	var evidence NetworkEvidence
	tracer.sampleNamespaceCounters(coreState{}, &evidence)
	require.Equal(t, 1, evidence.NamespacesSampled)
	require.Equal(t, 4, evidence.CounterReadFiles)
	require.Zero(t, evidence.CounterReadErrors)
	require.True(t, evidence.UDP6CountersAvailable)
	require.Equal(t, uint64(2), evidence.NamespaceCounters["123"]["TcpExt.ListenDrops"])
	require.NoError(t, os.WriteFile(filepath.Join(dir, "net/netstat"), []byte("TcpExt: ListenDrops\nTcpExt: 999\n"+strings.Repeat(" ", 128<<10)), 0600))
	tracer.sampleNamespaceCounters(coreState{}, &evidence)
	require.Equal(t, 1, evidence.CounterReadBudgetExceeded)
	require.NotContains(t, evidence.NamespaceCounters["123"], "TcpExt.ListenDrops", "truncated counter data must not update an anomaly baseline")
	require.Equal(t, uint64(3), evidence.NamespaceCounters["123"]["Udp.InErrors"])
	require.LessOrEqual(t, evidence.CounterReadBytes, int64(8<<20))
}

func TestNamespaceCounterTotalBudgetRotatesInsteadOfUnboundedIO(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	state := newFlowCore(32).state
	for pid := 1; pid <= 12; pid++ {
		ns := uint32(100 + pid)
		dir := counterFixture(t, root, strconv.Itoa(pid), strconv.Itoa(int(ns)))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "net/dev"), []byte(strings.Repeat("\n", 1<<20)), 0600))
		key, info := testFlow(uint64(pid), uint64(pid), 40000, 80)
		info.Netns, info.Pid = ns, uint32(pid)
		state.Flows[key] = flowLedger{Info: info}
	}
	tracer := &NetFlowTracer{}
	var evidence NetworkEvidence
	tracer.sampleNamespaceCounters(state, &evidence)
	require.Equal(t, 12, evidence.NamespacesExpected)
	require.LessOrEqual(t, evidence.CounterReadBytes, int64(8<<20))
	require.Positive(t, evidence.CounterReadBudgetExceeded)
	require.Less(t, evidence.NamespacesSampled, evidence.NamespacesExpected)
	require.Equal(t, 8, tracer.namespaceCursor)
}

func TestTerminalSampleRetainsObservedRetransmitsAndSocketTimeout(t *testing.T) {
	now := time.Now()
	mono := uint64(time.Minute)
	f := flowLedger{Final: true, Outcome: 1, Diagnostics: flowTCPDiagnostics{State: TCP_CLOSE, RTOFires: 7},
		Last:   ConnFullStats{TCPStats: ConnectionTCPStats{Retransmits: 7}},
		Faults: flowFaults{Flags: 9, SampledAt: mono, SocketError: -110, SocketErrorAt: mono - uint64(time.Millisecond), UnackedBytes: 20}}
	sample := networkSample("generation", f, mono, now, true)
	require.True(t, sample.RetransmitCounterAvailable)
	require.Equal(t, uint64(7), sample.RetransmitsSinceObserved)
	require.Equal(t, int32(-110), sample.SocketErrno)
	require.Equal(t, now.Add(-time.Millisecond).UnixNano(), sample.SocketErrorAtNS)
	require.Equal(t, uint32(7), sample.RTOFires)
	require.False(t, sample.QueueValuesAvailable, "closed sockets cannot expose an old queue as current")
	require.Zero(t, sample.UnackedBytes)
	unavailable := networkSample("generation", f, mono, now, false)
	require.Equal(t, sample.ID, unavailable.ID)
	require.False(t, unavailable.RetransmitCounterAvailable)
	require.Zero(t, unavailable.RetransmitsSinceObserved, "an unavailable counter cannot look authoritative")
}

func TestSevereConnectionTrackingUsesExistingFlagsAndKeepsOrdinaryTrafficAggregated(t *testing.T) {
	tracer := &NetFlowTracer{diagnostics: networkdiag.New(networkdiag.DefaultConfig(), nil)}
	mono := uint64(2 * time.Minute)
	now := time.Now()
	_, info := testFlow(10, 100, 40000, 4000)
	f := flowLedger{Info: info, Outcome: 1, Last: ConnFullStats{Stats: ConnectionStats{Direction: ConnDirectionOutgoing}}, Diagnostics: flowTCPDiagnostics{State: TCP_ESTABLISHED}, Faults: flowFaults{SampledAt: mono, Flags: 9, ACKProgressAt: mono - uint64(20*time.Second), UnackedBytes: 20}}
	// A single retransmit with no sustained outstanding data stays aggregated.
	ordinary := f
	ordinary.Faults.UnackedBytes = 0
	ordinary.Last.TCPStats.Retransmits = 1
	ordinary = tracer.observeNetworkFlowAt(func() string { return "ordinary" }, flowLedger{}, ordinary, mono, now)
	require.Zero(t, ordinary.EvidenceMask&connectionIssueActive)
	f = tracer.observeNetworkFlowAt(func() string { return "stalled" }, flowLedger{}, f, mono, now)
	require.NotZero(t, f.EvidenceMask&connectionIssueActive)
	later := f
	later.EvidencePeriod++
	later.Faults.SampledAt += uint64(time.Minute)
	later.Diagnostics.RTOFires = 3
	later = tracer.observeNetworkFlowAt(func() string { return "stalled" }, f, later, mono+uint64(time.Minute), now.Add(time.Minute))
	require.NotZero(t, later.EvidenceMask&connectionIssueActive, "a reporting minute cannot forget an active issue")
	// Even a normal close must finish a previously severe connection, without
	// requiring another errno or retransmission to enter the observation path.
	closed := later
	closed.Final = true
	closed.Diagnostics.State = TCP_CLOSE
	closed = tracer.observeNetworkFlowAt(func() string { return "stalled" }, later, closed, mono+uint64(2*time.Minute), now.Add(2*time.Minute))
	require.Zero(t, closed.EvidenceMask&connectionIssueActive)
	require.NotZero(t, closed.EvidenceMask&connectionIssueClosed)
	repeated := tracer.observeNetworkFlowAt(func() string { t.Fatal("duplicate final evidence"); return "" }, closed, closed, mono+uint64(3*time.Minute), now.Add(3*time.Minute))
	require.NotZero(t, repeated.EvidenceMask&connectionIssueClosed)
}
