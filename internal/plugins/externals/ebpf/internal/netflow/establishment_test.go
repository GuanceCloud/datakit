//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import "testing"

func TestEstablishmentAfterPeerFINBeforeAccept(t *testing.T) {
	for _, state := range []uint16{TCP_ESTABLISHED, TCP_CLOSE_WAIT, TCP_LAST_ACK} {
		tcp := ConnectionTCPStats{StateTransitions: 1 << state, ConnectAttempts: 1}
		if got := establishmentDelta(ConnFullStats{}, ConnectionStats{}, tcp); got != 1 {
			t.Fatalf("state %d: establishment %d", state, got)
		}
		previous := ConnFullStats{TCPStats: tcp, TotalEstablished: 1}
		if got := establishmentDelta(previous, ConnectionStats{}, ConnectionTCPStats{StateTransitions: 1 << TCP_ESTABLISHED, ConnectAttempts: 1}); got != 0 {
			t.Fatalf("state %d: repeated establishment %d", state, got)
		}
	}
	for _, state := range []uint16{TCP_SYN_SENT, TCP_SYN_RECV, TCP_FIN_WAIT1, TCP_CLOSE} {
		if got := observedTCPEstablishment(ConnectionStats{SentBytes: 64, RecvBytes: 32}, ConnectionTCPStats{StateTransitions: 1 << state, ConnectAttempts: 1}); got != 0 {
			t.Fatalf("state %d: incomplete/Fast Open handshake counted as %d", state, got)
		}
	}
}

func TestPreexistingTCPStatesDoNotCreateEstablishments(t *testing.T) {
	for _, state := range []uint16{TCP_ESTABLISHED, TCP_CLOSE_WAIT, TCP_LAST_ACK} {
		core := newFlowCore(4)
		key, info := testFlow(101, 100, 45000, 12000)
		info.Meta = ConnL4TCP | ConnL3IPv4
		raw := flowSnapshot{Stats: ConnectionStatsC{direction: ConnDirectionUnknown, sent_bytes: 100, timestamp: 110}}
		if err := core.observe(&core.state, key, raw, info, false); err != nil {
			t.Fatal(err)
		}
		raw.TCP.state_transitions = 1 << state
		raw.Diagnostics.State = uint32(state)
		raw.Stats.timestamp = 120
		if err := core.observe(&core.state, key, raw, info, false); err != nil {
			t.Fatal(err)
		}
		for _, frame := range core.state.Frames {
			if frame.Stats.TotalEstablished != 0 {
				t.Fatalf("state %d manufactured an establishment: %+v", state, frame.Stats)
			}
		}
		if got := projectionSentBytes(core); got != 100 {
			t.Fatalf("state %d: bytes %d", state, got)
		}
	}
}

func TestNativeEstablishmentEvidenceSurvivesUnenrichedSnapshots(t *testing.T) {
	core := newFlowCore(4)
	key, info := testFlow(101, 100, 45000, 12000)
	raw := flowSnapshot{Stats: ConnectionStatsC{direction: ConnDirectionUnknown, sent_bytes: 100, timestamp: 110}}
	raw.TCP.state_transitions = 1 << TCP_ESTABLISHED
	source := &tcpTraceSource{history: map[flowKey]tcpTraceEvidence{
		key: {Events: []tcpTraceEvent{{State: TCP_ESTABLISHED, OldState: TCP_SYN_SENT, Time: 105}}},
	}}
	merged := source.merge(key, raw)
	if err := core.observe(&core.state, key, merged, info, false); err != nil {
		t.Fatal(err)
	}
	// A subsequent BPF snapshot has no native-only flag. Keep prior proof without
	// adding another establishment, including when a late native copy reappears.
	for _, snapshot := range []flowSnapshot{raw, merged, raw} {
		if err := core.observe(&core.state, key, snapshot, info, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, frame := range core.state.Frames {
		if frame.Stats.TotalEstablished != 1 {
			t.Fatalf("establishment counted %d times", frame.Stats.TotalEstablished)
		}
	}
}
