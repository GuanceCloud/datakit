//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"testing"

	dkct "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/conntrack"
)

func TestFlowSnapshotRetainsSocketNATAfterTupleReclamation(t *testing.T) {
	dkct.SetTupleMap(nil)
	key := flowKey{Socket: 100, Birth: 10, Conn: ConnectionInfoC{sport: 50000, dport: 40015, netns: 9}}
	raw := flowSnapshot{Stats: ConnectionStatsC{nat_daddr: [4]uint32{0, 0, 0, 1}, nat_dport: 40014, timestamp: 30, flags: natSocketProofFlag}}
	tracer := NewNetFlowTracer(nil)
	got := tracer.flowInfo(key, raw)
	if got.NATDaddr != raw.Stats.nat_daddr || got.NATDport != 40014 {
		t.Fatal("socket-owned packet proof was erased after tuple reclamation", got)
	}
	// Nonzero cached fields alone do not bypass authoritative tuple guards.
	unproved := raw
	for _, flags := range []uint32{0, natSocketClaimFlag, 1 << 15, 4*natSocketClaimFlag | 1<<15} {
		unproved.Stats.flags = flags
		if untrusted := tracer.flowInfo(key, unproved); untrusted.NATDport != 0 {
			t.Fatal("incomplete or contested proof bypassed tuple guard", flags, untrusted)
		}
	}
	// UDP peers/backends may change within one socket; keep observation-scoped lookup.
	key.Conn.meta = ConnL4UDP
	got = tracer.flowInfo(key, raw)
	if got.NATDport != 0 {
		t.Fatal("UDP inherited a TCP allocation's NAT binding", got)
	}
}

func TestConflictingSocketNATStaysUnknownAcrossDelayedSnapshots(t *testing.T) {
	dkct.SetTupleMap(nil)
	tracer := NewNetFlowTracer(nil)
	key := flowKey{Socket: 100, Birth: 10, Conn: ConnectionInfoC{sport: 50000, dport: 40015, netns: 9}}
	raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, recv_bytes: 100, nat_daddr: [4]uint32{0, 0, 0, 1}, nat_dport: 40014, timestamp: 30, flags: natSocketProofFlag, direction: ConnDirectionOutgoing}}
	core := newFlowCore(10)
	if err := core.observe(&core.state, key, raw, tracer.flowInfo(key, raw), false); err != nil {
		t.Fatal(err)
	}
	raw.Stats.sent_bytes, raw.Stats.recv_bytes, raw.Stats.timestamp, raw.Stats.flags = 200, 200, 40, natConflictFlag|natSocketProofFlag
	if err := core.observe(&core.state, key, raw, tracer.flowInfo(key, raw), false); err != nil {
		t.Fatal(err)
	}
	// An older successful observation must not undo a conflict already observed.
	raw.Stats.sent_bytes, raw.Stats.recv_bytes, raw.Stats.timestamp, raw.Stats.flags = 150, 150, 35, natSocketProofFlag
	if err := core.observe(&core.state, key, raw, tracer.flowInfo(key, raw), false); err != nil {
		t.Fatal(err)
	}
	got := core.state.Flows[key]
	if !got.Info.natConflict || got.Info.NATDport != 0 || got.Last.Stats.SentBytes != 200 || got.Last.Stats.RecvBytes != 200 {
		t.Fatal("delayed snapshot revived conflicted attribution or rewound bytes", got)
	}
	if len(core.state.Frames) != 1 {
		t.Fatal("NAT conflict duplicated reporting contributions", len(core.state.Frames))
	}
	for _, f := range core.state.Frames {
		if f.Info.NATDport != 0 || f.Stats.Stats.SentBytes != 200 || f.Stats.Stats.RecvBytes != 200 {
			t.Fatal("conflicted reporting frame is inconsistent", f)
		}
	}
}

func TestNativeEstablishmentDoesNotInvalidateSocketNAT(t *testing.T) {
	dkct.SetTupleMap(nil)
	for _, tc := range []struct {
		name  string
		flags uint32
		port  uint32
	}{
		{"proven destination", natSocketProofFlag, 40014},
		{"conflicting destination", natSocketProofFlag | natConflictFlag, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, _ := testFlow(11, 100, 40000, 40015)
			source := &tcpTraceSource{history: map[flowKey]tcpTraceEvidence{
				key: {Birth: key.Birth, Events: []tcpTraceEvent{{Socket: key.Socket, Time: 110, State: TCP_ESTABLISHED}}},
			}}
			raw := flowSnapshot{Stats: ConnectionStatsC{
				nat_daddr: [4]uint32{0, 0, 0, 1}, nat_dport: 40014,
				sent_bytes: 64, recv_bytes: 32, timestamp: 120,
				flags: tc.flags, direction: ConnDirectionOutgoing,
			}}
			// Exercise the production order: lifecycle merge precedes NAT
			// attribution. Testing each stage alone missed the overlapping bit.
			raw = source.merge(key, raw)
			tracer := NewNetFlowTracer(nil)
			info := tracer.flowInfo(key, raw)
			if info.NATDport != tc.port {
				t.Fatalf("native ESTABLISHED invalidated NAT: flags=%#x port=%d want=%d", raw.Stats.flags, info.NATDport, tc.port)
			}
			core := newFlowCore(8)
			if err := core.observe(&core.state, key, raw, info, false); err != nil {
				t.Fatal(err)
			}
			// Replayed snapshots must retain both NAT and exact accounting.
			if err := core.observe(&core.state, key, raw, info, false); err != nil {
				t.Fatal(err)
			}
			for _, frame := range core.state.Frames {
				if frame.Info.NATDport != tc.port || frame.Stats.TotalEstablished != 1 || frame.Stats.Stats.SentBytes != 64 || frame.Stats.Stats.RecvBytes != 32 {
					t.Fatalf("native lifecycle/NAT accounting changed: %+v", frame)
				}
			}
		})
	}
}
