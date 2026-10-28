//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l7flow

import (
	"errors"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func TestRegressionUnrelatedAdmissionLossMustNotRejectHealthySocket(t *testing.T) {
	trace := &NetTrace{}
	healthy := CUniID{id: 1, ktime: 100}
	lost := CUniID{ktime: 200}
	for lost.id = 2; connMapShardIndex(lost) != connMapShardIndex(healthy); lost.id++ {
	}
	trace.socketLifetimes.Store(&socketLifetimeReader{lookup: func(uint64) (CUniID, error) { return healthy, nil }})
	trace.quarantine(1, lost, &comm.NetwrkData{})
	trace.sweepExpiredConnMaps(int64(2 * time.Minute))
	pipe := trace.getOrCreatePipe(int64(2*time.Minute)+1, healthy, &comm.NetwrkData{Fn: comm.FnSysWrite, SockPtr: 123})
	t.Logf("lost birth=%d healthy birth=%d retired_markers=%d admitted=%t", lost.ktime, healthy.ktime, len(trace.shardFor(healthy).retired), pipe != nil)
	if pipe == nil {
		t.Fatal("loss on another connection rejected a healthy live generation")
	}
}

func TestAdmissionLossMarkersFollowExactKernelGeneration(t *testing.T) {
	for _, scenario := range []string{"live", "closed", "reused", "read_error"} {
		t.Run(scenario, func(t *testing.T) {
			trace := &NetTrace{}
			id := CUniID{id: 1, ktime: 100}
			trace.socketLifetimes.Store(&socketLifetimeReader{maxEntries: 8, lookup: func(uint64) (CUniID, error) {
				switch scenario {
				case "closed":
					return CUniID{}, nil
				case "reused":
					return CUniID{id: 2, ktime: 200}, nil
				case "read_error":
					return CUniID{}, errors.New("read failed")
				default:
					return id, nil
				}
			}})
			if !trace.quarantine(1, id, &comm.NetwrkData{SockPtr: 123}) {
				t.Fatal("loss marker not retained")
			}
			trace.sweepExpiredConnMaps(int64(2 * time.Minute))
			_, retained := trace.shardFor(id).retired[id]
			if retained != (scenario == "live" || scenario == "read_error") {
				t.Fatalf("scenario %s retained=%v", scenario, retained)
			}
		})
	}
}

func TestBackgroundLossMarkerReclaimsClosedGenerationAtCapacity(t *testing.T) {
	trace := &NetTrace{connShardLimit: 1}
	ids := []CUniID{{id: 1, ktime: 100}}
	for n := uint32(2); len(ids) < 3; n++ {
		id := CUniID{id: n, ktime: uint64(n) * 100}
		if connMapShardIndex(id) == connMapShardIndex(ids[0]) {
			ids = append(ids, id)
		}
	}
	live := map[uint64]CUniID{1: ids[0], 2: ids[1]}
	trace.socketLifetimes.Store(&socketLifetimeReader{maxEntries: 2, lookup: func(socket uint64) (CUniID, error) { return live[socket], nil }})
	now := int64(10 * time.Second)
	if !trace.quarantine(now, ids[0], &comm.NetwrkData{SockPtr: 1}) || !trace.quarantine(now, ids[1], &comm.NetwrkData{SockPtr: 2}) {
		t.Fatal("initial loss marker rejected")
	}
	delete(live, 1)
	live[3] = ids[2]
	trace.sweepRetired(now + 1)
	if !trace.quarantine(now+1, ids[2], &comm.NetwrkData{SockPtr: 3}) {
		t.Fatal("closed marker caused avoidable global loss fallback")
	}
	shard := trace.shardFor(ids[0])
	if len(shard.retired) != 2 {
		t.Fatalf("markers=%d", len(shard.retired))
	}
	if _, exists := shard.retired[ids[0]]; exists {
		t.Fatal("closed generation retained at capacity")
	}
}

func TestLiveLossMarkerDoesNotLookupEveryReportingTick(t *testing.T) {
	trace := &NetTrace{}
	id := CUniID{id: 1, ktime: 100}
	calls := 0
	trace.socketLifetimes.Store(&socketLifetimeReader{maxEntries: 8, lookup: func(uint64) (CUniID, error) { calls++; return id, nil }})
	trace.quarantine(1, id, &comm.NetwrkData{SockPtr: 123})
	for second := int64(61); second < 120; second++ {
		trace.sweepExpiredConnMaps(second * int64(time.Second))
	}
	if calls != 1 {
		t.Fatalf("live marker made %d lookups in one lease", calls)
	}
}

func TestAdmissionPressureNeverReadsKernelMap(t *testing.T) {
	trace := &NetTrace{connShardLimit: 1}
	ids := []CUniID{{id: 1, ktime: 100}}
	for n := uint32(2); len(ids) < 3; n++ {
		id := CUniID{id: n, ktime: uint64(n) * 100}
		if connMapShardIndex(id) == connMapShardIndex(ids[0]) {
			ids = append(ids, id)
		}
	}
	calls := 0
	trace.socketLifetimes.Store(&socketLifetimeReader{maxEntries: 2, lookup: func(uint64) (CUniID, error) { calls++; return CUniID{}, nil }})
	for i, id := range ids {
		admitted := trace.quarantine(int64(i+10)*int64(time.Second), id, &comm.NetwrkData{SockPtr: uint64(i + 1)})
		if admitted != (i < 2) {
			t.Fatal("capacity contract changed")
		}
	}
	if calls != 0 {
		t.Fatalf("perf admission made %d kernel reads", calls)
	}
	trace.sweepRetired(int64(20 * time.Second))
	if calls != 2 || len(trace.shardFor(ids[0]).retired) != 0 {
		t.Fatal("background did not reclaim closed identities")
	}
}

func TestBackgroundLossLookupDoesNotHoldAdmissionLock(t *testing.T) {
	trace := &NetTrace{connShardLimit: 1}
	id := CUniID{id: 1, ktime: 100}
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	trace.socketLifetimes.Store(&socketLifetimeReader{maxEntries: 8, lookup: func(uint64) (CUniID, error) { close(entered); <-release; return CUniID{}, nil }})
	trace.quarantine(1, id, &comm.NetwrkData{SockPtr: 123})
	go func() { trace.sweepRetired(int64(10 * time.Second)); close(done) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		close(release)
		<-done
		t.Fatal("background lookup did not start")
	}
	admitted := make(chan bool, 1)
	go func() { admitted <- trace.quarantine(2, id, &comm.NetwrkData{SockPtr: 123}) }()
	completed := false
	select {
	case completed = <-admitted:
	case <-time.After(time.Second):
	}
	close(release)
	<-done
	if !completed {
		<-admitted
		t.Fatal("perf admission waited for kernel lookup")
	}
	entry, exists := trace.shardFor(id).retired[id]
	if !exists || entry.at != 2 {
		t.Fatal("background removed a concurrently refreshed loss marker")
	}
}
