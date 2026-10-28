//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l7flow

import (
	"sync"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func TestRetiredMarkersShareGlobalCapacityAndReleaseStorage(t *testing.T) {
	trace := &NetTrace{connShardLimit: 1}
	const capacity = 8
	trace.socketLifetimes.Store(&socketLifetimeReader{maxEntries: capacity, lookup: func(uint64) (CUniID, error) { return CUniID{}, nil }})
	var workers sync.WaitGroup
	for n := uint32(1); n <= 256; n++ {
		workers.Add(1)
		go func(n uint32) {
			defer workers.Done()
			trace.quarantine(1, CUniID{id: n, ktime: 1}, &comm.NetwrkData{SockPtr: uint64(n)})
		}(n)
	}
	workers.Wait()
	total := 0
	for i := range trace.connShards {
		total += len(trace.connShards[i].retired)
	}
	if total != capacity || trace.retiredCount.Load() != capacity || trace.stateBytes.Load() != capacity*retiredEntryBytes {
		t.Fatalf("entries=%d count=%d bytes=%d", total, trace.retiredCount.Load(), trace.stateBytes.Load())
	}
	trace.sweepRetired(int64(2 * time.Minute))
	if trace.retiredCount.Load() != 0 || trace.stateBytes.Load() != 0 {
		t.Fatal("dead identities retained budget")
	}
	for i := range trace.connShards {
		if trace.connShards[i].retired != nil || trace.connShards[i].retiredCapacity != 0 {
			t.Fatal("empty map retained high-water storage")
		}
	}
}

func TestRetiredMarkersUseExistingDecoderBudget(t *testing.T) {
	trace := &NetTrace{}
	initial := flowPipeMemoryLimit - retiredEntryBytes
	trace.stateBytes.Store(initial)
	first := CUniID{id: 1, ktime: 1}
	if !trace.quarantine(1, first, &comm.NetwrkData{}) {
		t.Fatal("last available slot rejected")
	}
	if !trace.quarantine(2, first, &comm.NetwrkData{}) {
		t.Fatal("refresh charged twice")
	}
	if trace.quarantine(2, CUniID{id: 2, ktime: 2}, &comm.NetwrkData{}) {
		t.Fatal("marker bypassed decoder budget")
	}
	if trace.stateBytes.Load() != flowPipeMemoryLimit || trace.retiredCount.Load() != 1 {
		t.Fatal("failed reservation leaked budget")
	}
}

func TestRetiredMapCompactsAfterChurnWithoutEvictingLiveLoss(t *testing.T) {
	trace := &NetTrace{connShardLimit: 128}
	ids := make([]CUniID, 0, 100)
	shard := trace.shardFor(CUniID{id: 1, ktime: 1})
	for n := uint32(1); len(ids) < 100; n++ {
		id := CUniID{id: n, ktime: 1}
		if trace.shardFor(id) == shard {
			ids = append(ids, id)
			if !trace.quarantine(1, id, &comm.NetwrkData{SockPtr: uint64(n)}) {
				t.Fatal("marker rejected")
			}
		}
	}
	live := make(map[uint64]CUniID)
	for _, id := range ids[90:] {
		live[uint64(id.id)] = id
	}
	trace.socketLifetimes.Store(&socketLifetimeReader{maxEntries: 1024, lookup: func(socket uint64) (CUniID, error) { return live[socket], nil }})
	trace.sweepRetired(int64(2 * time.Minute))
	if len(shard.retired) != 10 || shard.retiredCapacity != 10 || trace.retiredCount.Load() != 10 || trace.stateBytes.Load() != 10*retiredEntryBytes {
		t.Fatalf("entries=%d capacity=%d count=%d bytes=%d", len(shard.retired), shard.retiredCapacity, trace.retiredCount.Load(), trace.stateBytes.Load())
	}
	for _, id := range ids[90:] {
		if trace.getOrCreatePipe(int64(2*time.Minute)+1, id, &comm.NetwrkData{Fn: comm.FnSysWrite, SockPtr: uint64(id.id)}) != nil {
			t.Fatal("live incomplete stream revived")
		}
	}
}
