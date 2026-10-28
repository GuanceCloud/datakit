// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package l7flow

import (
	"sync"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/protodec"
)

func pendingTestPipe(t *testing.T, trace *NetTrace, id CUniID, now int64) *FlowPipe {
	t.Helper()
	data := &comm.NetwrkData{Timeline: true, WireSeq: true, Fn: comm.FnSysWrite,
		WireBase: [2]uint32{100, 100}, TCPSeq: 100, FnCallSize: 1, Payload: []byte("x"), SourceSeq: 1}
	pipe := trace.getOrCreatePipe(now, id, data)
	if pipe == nil {
		t.Fatal("fixture rejected")
	}
	trace.processPipe(now, pipe, data)
	if !pipe.hasQueued.Load() {
		t.Fatal("fixture escaped reorder window")
	}
	return pipe
}

func checkPendingPipes(t *testing.T, trace *NetTrace, want map[*FlowPipe]bool) {
	t.Helper()
	seen := make(map[*FlowPipe]bool)
	for i := range trace.connShards {
		shard := &trace.connShards[i]
		shard.mu.Lock()
		var prev *FlowPipe
		for pipe := shard.pending; pipe != nil; pipe = pipe.pendingNext {
			if seen[pipe] || !pipe.pending || pipe.pendingPrev != prev {
				shard.mu.Unlock()
				t.Fatal("pending list cycle or broken ownership")
			}
			if shard.open[pipe.identity] != pipe && shard.closed[pipe.identity] != pipe {
				shard.mu.Unlock()
				t.Fatal("retired pipe retained by pending list")
			}
			seen[pipe], prev = true, pipe
		}
		shard.mu.Unlock()
	}
	if len(seen) != len(want) {
		t.Fatalf("pending=%d want=%d", len(seen), len(want))
	}
	for pipe := range want {
		if !seen[pipe] {
			t.Fatal("queued pipe missing from pending list")
		}
	}
}

func TestPendingConnectionsDrainCloseAndExpire(t *testing.T) {
	trace := &NetTrace{protoSet: &protodec.ProtoSet{}}
	now := int64(4 * time.Minute)
	var ids []CUniID
	// Put all fixtures in one shard so head, middle and tail unlinking are covered.
	for i := uint32(1); len(ids) < 4; i++ {
		id := CUniID{id: i, ktime: 1}
		if connMapShardIndex(id) == 0 {
			ids = append(ids, id)
		}
	}
	a := pendingTestPipe(t, trace, ids[0], now)
	b := pendingTestPipe(t, trace, ids[1], now)
	c := pendingTestPipe(t, trace, ids[2], now)
	d := pendingTestPipe(t, trace, ids[3], now)
	checkPendingPipes(t, trace, map[*FlowPipe]bool{a: true, b: true, c: true, d: true})
	b.mu.Lock()
	b.sort.finishing = true
	b.mu.Unlock()
	trace.processPipe(now, b, nil)
	checkPendingPipes(t, trace, map[*FlowPipe]bool{a: true, c: true, d: true})
	// Moving to the closed map must keep the same queued connection scheduled.
	closeEvent := &comm.NetwrkData{Timeline: true, WireClose: true, Fn: comm.FnSysClose, SourceSeq: 2,
		WireBase: [2]uint32{100, 100}, CloseEnd: [2]uint32{100, 101}}
	trace.StreamHandle(now, ids[2], closeEvent)
	watcher := &ConnWatcher{trace: trace}
	c.mu.Lock()
	c.sort.finishing = true
	c.mu.Unlock()
	watcher.flushSequenceGaps(0, 1)
	if !c.retired || c.hasQueued.Load() {
		t.Fatal("queued close was not drained and finalized")
	}
	checkPendingPipes(t, trace, map[*FlowPipe]bool{a: true, d: true})
	a.lastTime.Store(1)
	trace.sweepExpiredConnMaps(now)
	if !a.retired {
		t.Fatal("expired pending connection was not released")
	}
	checkPendingPipes(t, trace, map[*FlowPipe]bool{d: true})
	trace.finalizePipeClose(ids[3], d)
	checkPendingPipes(t, trace, nil)
	trace.finalizePipeClose(ids[1], b)
	if trace.stateBytes.Load() != 3*retiredEntryBytes || trace.retiredCount.Load() != 3 {
		t.Fatal("released decoders must retain only charged retirement markers")
	}
	trace.sweepRetired(now + int64(2*time.Minute))
	if trace.stateBytes.Load() != 0 {
		t.Fatal("connection state budget retained after cleanup")
	}
}

func TestPendingConnectionUpdatesRaceWithRetirement(t *testing.T) {
	trace := &NetTrace{protoSet: &protodec.ProtoSet{}}
	id := CUniID{id: 1, ktime: 1}
	pipe := pendingTestPipe(t, trace, id, 1)
	watcher := &ConnWatcher{trace: trace}
	var work sync.WaitGroup
	work.Add(3)
	go func() {
		defer work.Done()
		for i := 0; i < 300; i++ {
			trace.processPipe(1, pipe, nil)
		}
	}()
	go func() {
		defer work.Done()
		for i := 0; i < 300; i++ {
			watcher.flushSequenceGaps(0, 1)
		}
	}()
	go func() { defer work.Done(); trace.sweepExpiredConnMaps(int64(4 * time.Minute)) }()
	work.Wait()
	checkPendingPipes(t, trace, nil)
	if !pipe.retired || pipe.pending || pipe.pendingPrev != nil || pipe.pendingNext != nil || trace.stateBytes.Load() != 0 {
		t.Fatal("retired pipe retained scheduling links or budget")
	}
}
