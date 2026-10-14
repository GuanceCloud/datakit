//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"fmt"
	"testing"
)

func benchmarkFlowCore(b *testing.B, entries int) (*flowCore, *fakeFlowStore, *NetFlowTracer) {
	b.Helper()
	core := newFlowCore(entries + 1)
	store := &fakeFlowStore{rows: make(map[flowKey]flowSnapshot, entries)}
	tracer := NewNetFlowTracer(nil)
	for i := 0; i < entries; i++ {
		key, _ := testFlow(uint64(i+1), 100, uint16(20000+i%40000), 80)
		key.Conn.pid = uint32(i + 1)
		store.rows[key] = flowSnapshot{Stats: ConnectionStatsC{sent_bytes: 100, direction: ConnDirectionOutgoing, timestamp: 200}}
	}
	if err := tracer.recoverFromStore(core, store); err != nil {
		b.Fatal(err)
	}
	return core, store, tracer
}

func BenchmarkRecoveryUnchanged(b *testing.B) {
	for _, entries := range []int{1000, 10000, 65536} {
		b.Run(fmt.Sprint(entries), func(b *testing.B) {
			core, store, tracer := benchmarkFlowCore(b, entries)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := tracer.recoverFromStore(core, store); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkDiagnosticsSteady(b *testing.B) {
	for _, entries := range []int{10000, 65536} {
		b.Run(fmt.Sprint(entries), func(b *testing.B) {
			core, _, _ := benchmarkFlowCore(b, entries)
			publishDiagnostics(core.state, nil)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				publishDiagnostics(core.state, nil)
			}
		})
	}
}

func BenchmarkOutputAcknowledgementDiagnostics(b *testing.B) {
	core, _, _ := benchmarkFlowCore(b, 10000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		publishOutputDiagnostics(core.state)
	}
}

func BenchmarkDiagnosticsDeltaSteady(b *testing.B) {
	core, _, _ := benchmarkFlowCore(b, 65536)
	publishDiagnostics(core.state, nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		publishDiagnosticChanges(core.state, nil, nil, nil)
	}
}
