//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
)

type repeatedFlowStore struct{ *fakeFlowStore }

func (s repeatedFlowStore) scan(visit func(flowKey, flowSnapshot) error) (uint32, error) {
	return s.fakeFlowStore.scan(func(key flowKey, raw flowSnapshot) error {
		if err := visit(key, raw); err != nil {
			return err
		}
		return visit(key, raw)
	})
}

func TestRecoveryCountsUniqueNewIdentitiesIncludingDeferredLifecycle(t *testing.T) {
	for _, deferred := range []bool{false, true} {
		core := newFlowCore(1)
		key, _ := testFlow(9, 100, 40000, 80)
		store := repeatedFlowStore{&fakeFlowStore{rows: map[flowKey]flowSnapshot{key: {Stats: ConnectionStatsC{sent_bytes: 123, direction: ConnDirectionOutgoing}}}}}
		tracer := NewNetFlowTracer(nil)
		if deferred {
			tracer.lifecycle = &tcpTraceSource{maxEntries: 10, history: map[flowKey]tcpTraceEvidence{},
				pending: []tcpTraceEvent{{Socket: key.Socket, Time: 150, State: TCP_ESTABLISHED}}}
			tracer.lifecycle.beginDrain()
		}
		require.NoError(t, tracer.recoverFromStore(core, store))
		require.Len(t, core.state.Flows, 1)
		require.Len(t, core.state.Frames, 1)
		for _, frame := range core.state.Frames {
			require.Equal(t, uint64(123), frame.Stats.Stats.SentBytes)
			if deferred {
				require.Equal(t, int64(1), frame.Stats.TotalEstablished)
			}
		}
	}
}

func flowMetadataFixture(tb testing.TB) (*NetFlowTracer, flowKey, flowSnapshot, string) {
	tb.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	tb.Cleanup(cancel)
	catalog := procwatch.NewCatalog(ctx, procwatch.WithSelfPID(-1))
	_, process, err := catalog.Resolve(os.Getpid())
	require.NoError(tb, err)
	require.Eventually(tb, func() bool { _, ok := catalog.Lookup(os.Getpid()); return ok }, time.Second, time.Millisecond)
	tracer := NewNetFlowTracer(nil)
	tracer.catalog = catalog
	key, _ := testFlow(1, monotonicNS(), 40000, 80)
	key.Conn.pid = uint32(os.Getpid())
	raw := flowSnapshot{Stats: ConnectionStatsC{direction: ConnDirectionOutgoing}}
	copy(raw.Stats.cmd[:], "kernel-fallback")
	tracer.processLookup.Reset(catalog, time.Now())
	return tracer, key, raw, process.Name()
}

func TestFlowMetadataKeepsGenerationLookupAndKernelFallback(t *testing.T) {
	tracer, key, raw, name := flowMetadataFixture(t)
	require.Equal(t, name, tracer.flowInfo(key, raw).ProcessName)
	tracer.catalog = nil
	require.Equal(t, "kernel-fallback", tracer.flowInfo(key, raw).ProcessName)
	raw.Stats.cmd = [16]byte{}
	require.Empty(t, tracer.flowInfo(key, raw).ProcessName)
}

func BenchmarkFlowMetadata(b *testing.B) {
	tracer, key, raw, name := flowMetadataFixture(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if got := tracer.flowInfo(key, raw); got.ProcessName != name {
			b.Fatal("process identity changed")
		}
	}
}

func BenchmarkRecoveryLiveState(b *testing.B) {
	for _, entries := range []int{10000, 65536} {
		b.Run(fmt.Sprint(entries), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				diagnosticCache.Lock()
				diagnosticCache.State = diagnosticState{Rows: map[flowKey]diagnosticEntry{}, Index: map[diagnosticTuple][]flowKey{}}
				diagnosticCache.Unlock()
				runtime.GC()
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				b.StartTimer()
				core, store, tracer := benchmarkFlowCore(b, entries)
				b.StopTimer()
				runtime.GC()
				runtime.ReadMemStats(&after)
				b.ReportMetric(float64(int64(after.HeapAlloc)-int64(before.HeapAlloc)), "live-B")
				runtime.KeepAlive(core)
				runtime.KeepAlive(store)
				runtime.KeepAlive(tracer)
			}
		})
	}
}
