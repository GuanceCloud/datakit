//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"math"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netrole"
)

func TestExistingConnectionListenerProjectionAndCorrection(t *testing.T) {
	netrole.TCP.Retain(nil)
	t.Cleanup(func() { netrole.TCP.Retain(nil) })
	core, tracer := newFlowCore(1), NewNetFlowTracer(nil)
	key := projectionFlow(11, 45000, 12000)
	key.Conn.meta |= ConnL3IPv4
	key.Conn.saddr = [4]uint32{0, 0, 0, 0x0100000a}
	key.Conn.daddr = [4]uint32{0, 0, 0, 0x0200000a}
	key.Conn.netns = 9
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, recv_bytes: 50, timestamp: 20, direction: ConnDirectionUnknown}}
	store := &orderedFlowStore{rows: []flowObservation{{Key: key, Raw: raw}}}
	check := func(direction uint8, sent uint64) {
		t.Helper()
		require.NoError(t, tracer.recoverFromStore(core, store))
		require.Len(t, core.state.Frames, 1)
		require.Equal(t, sent, projectionSentBytes(core))
		for _, frame := range core.state.Frames {
			require.Equal(t, direction, frame.Stats.Stats.Direction)
			require.Zero(t, frame.Stats.TotalEstablished, "discovery cannot manufacture a handshake")
			require.Zero(t, frame.Extra.ConnectDurationCount)
			require.Equal(t, uint64(50), frame.Stats.Stats.RecvBytes)
			if direction == ConnDirectionIncoming {
				require.Equal(t, uint32(45000), frame.Info.Sport)
				require.Equal(t, uint32(math.MaxUint32), frame.Info.Dport)
			}
		}
	}
	check(ConnDirectionUnknown, 100)
	// Same counters, new evidence: migrate the entire current-period contribution.
	netrole.TCP.Update(9, []*netrole.TCPListener{{IP: "0.0.0.0", Port: 45000}}, time.Now())
	check(ConnDirectionIncoming, 100)
	ledger := core.state.Flows[key]
	require.Equal(t, uint8(ConnDirectionUnknown), ledger.Last.Stats.Direction, "listener must not become observed socket evidence")
	require.Equal(t, "listener", networkEntity(ledger).RoleSource)
	require.Equal(t, [3]uint64{0, 0, 1}, ledger.Contribution.Extra.Roles, "observed-role accounting retains its meaning")
	// Expired evidence withdraws the projection without erasing or duplicating bytes.
	netrole.TCP.Update(9, []*netrole.TCPListener{{IP: "0.0.0.0", Port: 45000}}, time.Now().Add(-time.Minute))
	check(ConnDirectionUnknown, 100)
	// A new complete listener snapshot restores the inference, then direct evidence
	// of an unusual low-port client overrides it in the same reporting window.
	netrole.TCP.Update(9, []*netrole.TCPListener{{IP: "0.0.0.0", Port: 45000}}, time.Now())
	check(ConnDirectionIncoming, 100)
	store.rows[0].Raw.Stats.direction = ConnDirectionOutgoing
	store.rows[0].Raw.Stats.sent_bytes = 130
	check(ConnDirectionOutgoing, 130)
	netrole.TCP.Retain(nil)
	check(ConnDirectionOutgoing, 130)
	// An allocation reusing the same ports has no inherited role.
	next := key
	next.Socket++
	next.Birth++
	other := newFlowCore(1)
	require.NoError(t, tracer.recoverFromStore(other, &orderedFlowStore{rows: []flowObservation{{Key: next, Raw: raw}}}))
	for _, f := range other.state.Frames {
		require.Equal(t, uint8(ConnDirectionUnknown), f.Stats.Stats.Direction)
	}
}

func TestConnectionInfoFlagsFitExistingPadding(t *testing.T) {
	type previousInfo struct {
		Saddr, Daddr                   [4]uint32
		Sport, Dport, Pid, Netns, Meta uint32
		NATDaddr                       [4]uint32
		NATDport                       uint32
		natConflict                    bool
		ProcessName, ServiceName       string
		dnsDomain                      string
	}
	require.Equal(t, unsafe.Sizeof(previousInfo{}), unsafe.Sizeof(ConnectionInfo{}))
}

func TestSocketJoinDisclosesListenerInferenceAndExpires(t *testing.T) {
	netrole.TCP.Retain(nil)
	t.Cleanup(func() { netrole.TCP.Retain(nil) })
	diagnosticCache.Lock()
	old := diagnosticCache.State
	diagnosticCache.Unlock()
	t.Cleanup(func() { diagnosticCache.Lock(); diagnosticCache.State = old; diagnosticCache.Unlock() })
	info, err := newConn(ConnL3IPv4, "10.23.0.1", "10.23.0.2", 45000, 12000, 42)
	require.NoError(t, err)
	info.Netns, info.listenerRole = 9, true
	flow := flowLedger{Info: *info, Birth: 100, Destroy: 200, Last: ConnFullStats{Stats: ConnectionStats{Direction: ConnDirectionUnknown}}}
	key, id := tupleForFlow(flow), flowKey{Socket: 1}
	diagnosticCache.Lock()
	diagnosticCache.State = diagnosticState{Rows: map[flowKey]diagnosticEntry{id: {Flow: newDiagnosticFlow(flow)}}, Index: map[diagnosticTuple][]flowKey{key: {id}}}
	diagnosticCache.Unlock()
	rows := []*netrole.TCPListener{{IP: "0.0.0.0", Port: 45000}}
	netrole.TCP.Update(9, rows, time.Now())
	role, source := ResolvePacketRole("10.23.0.1", "10.23.0.2", 45000, 12000, "9", 110, 150)
	require.Equal(t, DirectionIncoming, role)
	require.Equal(t, netrole.Listener, source)
	_, observed := ResolveSocketDirection("10.23.0.1", "10.23.0.2", 45000, 12000, "9", 150)
	require.False(t, observed)
	_, source = ResolvePacketRole("10.23.0.1", "10.23.0.2", 45000, 12000, "10", 110, 150)
	require.Equal(t, netrole.Unknown, source)
	_, source = ResolvePacketRole("10.23.0.1", "10.23.0.2", 45000, 12000, "9", 110, 201)
	require.Equal(t, netrole.Unknown, source)
	netrole.TCP.Update(9, rows, time.Now().Add(-time.Minute))
	_, source = ResolvePacketRole("10.23.0.1", "10.23.0.2", 45000, 12000, "9", 110, 150)
	require.Equal(t, netrole.Unknown, source)
}
