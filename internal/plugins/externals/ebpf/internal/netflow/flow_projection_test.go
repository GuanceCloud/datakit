//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"testing"

	"github.com/stretchr/testify/require"
)

type orderedFlowStore struct {
	rows    []flowObservation
	removed []flowKey
}

func (s *orderedFlowStore) capacity() uint32 { return 16 }
func (s *orderedFlowStore) remove(key flowKey) error {
	s.removed = append(s.removed, key)
	return nil
}
func (s *orderedFlowStore) scan(visit func(flowKey, flowSnapshot) error) (uint32, error) {
	for i, row := range s.rows {
		if err := visit(row.Key, row.Raw); err != nil {
			return uint32(i + 1), err
		}
	}
	return uint32(len(s.rows)), nil
}

func projectionFlow(socket uint64, sport, dport uint16) flowKey {
	key, _ := testFlow(socket, socket, sport, dport)
	key.Conn.meta = ConnL4TCP
	return key
}

func projectionNAT(raw flowSnapshot) flowSnapshot {
	raw.Stats.nat_daddr = [4]uint32{0, 0, 0, 0x0300170a}
	raw.Stats.nat_dport, raw.Stats.flags = 8080, natSocketProofFlag
	return raw
}

// A retired ledger releases connection admission, but its aggregate remains
// until this reporting period is encoded.
func retainProjectionFrame(t *testing.T, core *flowCore, key flowKey, raw flowSnapshot) {
	t.Helper()
	info := NewNetFlowTracer(nil).flowInfo(key, raw)
	require.NoError(t, core.observe(&core.state, key, raw, info, true))
	require.NoError(t, NewNetFlowTracer(nil).recoverFromStore(core, &orderedFlowStore{}))
	require.Empty(t, core.state.Flows)
	require.Len(t, core.state.Frames, 1)
}

func projectionSentBytes(core *flowCore) uint64 {
	var total uint64
	for _, frame := range core.state.Frames {
		total += frame.Stats.Stats.SentBytes
	}
	return total
}

func TestProjectionAdmissionCountsSameScanArrivals(t *testing.T) {
	for _, newFirst := range []bool{false, true} {
		name := "migration_first"
		if newFirst {
			name = "new_first"
		}
		t.Run(name, func(t *testing.T) {
			core := newFlowCore(2)
			tracer := NewNetFlowTracer(nil)
			raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 10, direction: ConnDirectionOutgoing}}
			retainProjectionFrame(t, core, projectionFlow(1, 40000, 81), raw)
			old := projectionFlow(2, 40000, 80)
			require.NoError(t, core.observe(&core.state, old, raw, tracer.flowInfo(old, raw), false))
			before := core.state.clone()
			next := projectionFlow(3, 40001, 80)
			final := raw
			final.Lifecycle = 3
			store := &orderedFlowStore{rows: []flowObservation{{Key: old, Raw: projectionNAT(raw)}, {Key: next, Raw: final}}}
			if newFirst {
				store.rows[0], store.rows[1] = store.rows[1], store.rows[0]
			}
			require.EqualError(t, tracer.recoverFromStore(core, store), "netflow projection budget full")
			require.Equal(t, before, core.state, "a rejected scan cannot change watermarks or contributions")
			require.Empty(t, store.removed, "final kernel evidence must remain available after rejection")

			// Retry identical cumulative samples with room for the actual three
			// aggregates. A rejected scan must neither lose nor double their bytes.
			core.maxFlows = 3
			require.NoError(t, tracer.recoverFromStore(core, store))
			require.Len(t, core.state.Frames, 3)
			require.Equal(t, uint64(30), projectionSentBytes(core))
			require.Equal(t, []flowKey{next}, store.removed)
			require.NoError(t, tracer.recoverFromStore(core, store))
			require.Equal(t, uint64(30), projectionSentBytes(core))
		})
	}
}

func TestProjectionAdmissionUsesCompleteMigrationSet(t *testing.T) {
	for _, moving := range []int{1, 2} {
		name := "partial"
		if moving == 2 {
			name = "all"
		}
		t.Run(name, func(t *testing.T) {
			core := newFlowCore(2)
			tracer := NewNetFlowTracer(nil)
			raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 10, direction: ConnDirectionOutgoing}}
			retainProjectionFrame(t, core, projectionFlow(1, 40000, 81), raw)
			store := &orderedFlowStore{}
			for i := 0; i < 2; i++ {
				key := projectionFlow(uint64(i+2), uint16(40000+i), 80)
				require.NoError(t, core.observe(&core.state, key, raw, tracer.flowInfo(key, raw), false))
				next := raw
				if i < moving {
					next = projectionNAT(raw)
				}
				store.rows = append(store.rows, flowObservation{Key: key, Raw: next})
			}
			before := core.state.clone()
			err := tracer.recoverFromStore(core, store)
			if moving == 1 {
				require.EqualError(t, err, "netflow projection budget full")
				require.Equal(t, before, core.state)
			} else {
				require.NoError(t, err, "all contributors leave the old bucket in this scan")
				require.Len(t, core.state.Frames, 2)
				require.Equal(t, uint64(30), projectionSentBytes(core))
				for _, ledger := range core.state.Flows {
					require.Equal(t, uint32(8080), ledger.Info.NATDport)
				}
			}
		})
	}
}

func TestProjectionAdmissionIsIndependentOfTraversalOrder(t *testing.T) {
	for _, newFirst := range []bool{false, true} {
		name := "migration_first"
		if newFirst {
			name = "new_first"
		}
		t.Run(name, func(t *testing.T) {
			core := newFlowCore(2)
			tracer := NewNetFlowTracer(nil)
			raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 10, direction: ConnDirectionOutgoing}}
			// The final connection has already populated the eventual NAT bucket.
			retainProjectionFrame(t, core, projectionFlow(1, 40000, 80), projectionNAT(raw))
			old := projectionFlow(2, 40000, 80)
			require.NoError(t, core.observe(&core.state, old, raw, tracer.flowInfo(old, raw), false))
			next := projectionFlow(3, 40001, 81)
			store := &orderedFlowStore{rows: []flowObservation{{Key: old, Raw: projectionNAT(raw)}, {Key: next, Raw: raw}}}
			if newFirst {
				store.rows[0], store.rows[1] = store.rows[1], store.rows[0]
			}
			require.NoError(t, tracer.recoverFromStore(core, store), "the complete scan frees a slot for the new bucket")
			require.Len(t, core.state.Frames, 2)
			require.Len(t, core.state.Flows, 2)
			require.Equal(t, uint64(30), projectionSentBytes(core))
		})
	}
}

func TestProjectionAdmissionIncludesRetiredNATRefinements(t *testing.T) {
	for _, arrival := range []bool{false, true} {
		name := "migration_only"
		if arrival {
			name = "old_bucket_refilled"
		}
		t.Run(name, func(t *testing.T) {
			core := newFlowCore(2)
			tracer := NewNetFlowTracer(nil)
			raw := flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 10, direction: ConnDirectionOutgoing}}
			retainProjectionFrame(t, core, projectionFlow(1, 40000, 81), raw)
			old := projectionFlow(2, 40000, 80)
			require.NoError(t, core.observe(&core.state, old, raw, tracer.flowInfo(old, raw), true))
			before := core.state.clone()
			core.scanSeen = make(map[flowKey]bool)
			core.scanFrameDelta = make(map[frameKey]int64)
			core.diagnosticRetired = core.diagnosticRetired[:0]
			if arrival {
				next := projectionFlow(3, 40001, 80)
				core.scanSeen[next] = false
				core.scanRows = append(core.scanRows, flowObservation{Key: next, Raw: raw, Info: tracer.flowInfo(next, raw)})
			}
			core.stageRetiredNAT(func(info *ConnectionInfo, _, _ uint64) {
				nat := projectionNAT(raw)
				info.NATDaddr, info.NATDport = nat.Stats.nat_daddr, uint32(nat.Stats.nat_dport)
			})
			require.Equal(t, []flowKey{old}, core.diagnosticRetired)
			require.Equal(t, old, core.scanRows[len(core.scanRows)-1].Key)
			err := core.validateProjection()
			if arrival {
				require.EqualError(t, err, "netflow projection budget full")
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, before, core.state, "validation must not mutate a final contribution")
		})
	}
}
