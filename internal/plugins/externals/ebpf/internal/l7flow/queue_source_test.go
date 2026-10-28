// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package l7flow

import (
	"math/rand"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func TestTimelineSourceAdmissionMatchesPendingRecords(t *testing.T) {
	rng := rand.New(rand.NewSource(41))
	q := dataQueue{timeline: true, memoryReady: true}
	// Seed before preparing, as a legacy-to-timeline transition does.
	for i := 0; i < 512; i++ {
		q.li = append(q.li, &comm.NetwrkData{Timeline: true, SourceCPU: i % 4, SourceSeq: uint64(i/4 + 1), TSTail: uint64(i)})
		q.ownedBytes += networkDataBytes(q.li[len(q.li)-1])
	}
	q.prepareTimeline()
	defer func() {
		for _, d := range q.li {
			putNetwrkData(d)
		}
	}()
	for i := 0; i < 2000; i++ {
		cpu, seq := rng.Intn(8), uint64(rng.Intn(800))
		if i%17 == 0 {
			seq = ^uint64(0) - uint64(i%3)
		}
		duplicate := false
		for _, pending := range q.li {
			if seq != 0 && pending.SourceCPU == cpu && pending.SourceSeq == seq {
				duplicate = true
				break
			}
		}
		data := &comm.NetwrkData{Timeline: true, SourceCPU: cpu, SourceSeq: seq, TSTail: uint64(rng.Intn(1000))}
		if i%2 == 0 {
			data.WireSeq = true
			data.Fn = comm.FnSysWrite
			data.TCPSeq = uint32(rng.Intn(1000))
		}
		before := len(q.li)
		accepted := q.insertTimeline(data)
		want := before
		if !duplicate {
			want++
		}
		if accepted == duplicate || len(q.li) != want {
			t.Fatalf("admission differs from pending-record oracle: cpu=%d seq=%d duplicate=%v accepted=%v", cpu, seq, duplicate, accepted)
		}
	}
	if q.sourceIndex == nil || q.sourceIndexBytes() == 0 {
		t.Fatal("large interleaved backlog did not use an accounted index")
	}
}

func indexedWireQueue(n, gapAt int) dataQueue {
	q := dataQueue{timeline: true, timelineReady: true, memoryReady: true}
	for i := 0; i < n; i++ {
		seq := uint32(100 + i)
		if i >= gapAt {
			seq++
		}
		q.insertTimeline(&comm.NetwrkData{Timeline: true, WireSeq: true, Fn: comm.FnSysWrite,
			WireBase: [2]uint32{100, 100}, TCPSeq: seq, FnCallSize: 1, Payload: []byte("x"),
			SourceCPU: i % 4, SourceSeq: uint64((n-i)/4 + 1), TSTail: uint64(i + 1)})
	}
	return q
}

func TestTimelineSourceIndexTracksPartialAndCompleteDrain(t *testing.T) {
	q := indexedWireQueue(512, 128)
	if q.sourceIndex == nil {
		t.Fatal("fixture has no source index")
	}
	q.gapSince = time.Now().Add(-time.Second)
	completed := q.Queue(nil)
	if len(completed) != 128 || len(q.li) != 384 || len(q.sourceIndex) != 384 {
		t.Fatalf("partial drain: completed=%d pending=%d indexed=%d", len(completed), len(q.li), len(q.sourceIndex))
	}
	for _, d := range completed {
		putNetwrkData(d)
	}
	// The identity of a consumed record is no longer pending and may be reused.
	if !q.insertTimeline(&comm.NetwrkData{Timeline: true, Fn: comm.FnSSLWrite, SourceSeq: 129}) {
		t.Fatal("consumed identity remained indexed")
	}
	// Different direction and timestamp do not change the remaining identity.
	if q.insertTimeline(&comm.NetwrkData{Timeline: true, WireSeq: true, Fn: comm.FnSysRead, SourceCPU: 3, SourceSeq: 1, TSTail: 9999}) {
		t.Fatal("pending duplicate escaped through a different ordering")
	}
	q.finishing = true
	completed = q.Queue(nil)
	if len(completed) != 385 || q.sourceIndex != nil || q.sourceIndexBytes() != 0 || q.sourceHighwater != 0 || q.sourceLowwater != 0 || q.bufferedBytes() != 0 {
		t.Fatal("drain retained source identities or owned bytes")
	}
	for _, d := range completed {
		putNetwrkData(d)
	}
}

func TestTimelineSourceIndexTLSAndBudgetRelease(t *testing.T) {
	for _, reason := range []string{"tls", "release", "memory_limit"} {
		t.Run(reason, func(t *testing.T) {
			var budget atomic.Int64
			budget.Store(flowPipeBaseBytes)
			pipe := &FlowPipe{sort: indexedWireQueue(512, 128), budget: &budget, memoryBytes: flowPipeBaseBytes}
			if !pipe.reconcileMemoryBudget() || pipe.memoryBytes < flowPipeBaseBytes+pipe.sort.bufferedBytes()+pipe.sort.sourceIndexBytes() {
				t.Fatal("source index was not charged to the existing state budget")
			}
			switch reason {
			case "tls":
				pipe.sort.insertTimeline(&comm.NetwrkData{Timeline: true, Fn: comm.FnSSLRead, SourceSeq: 1000})
				pipe.sort.beginTLS()
				if len(pipe.sort.li) != 1 || pipe.sort.sourceIndex != nil {
					t.Fatal("TLS transition retained wire index")
				}
				if len(pipe.sort.Queue(&comm.NetwrkData{Timeline: true, Fn: comm.FnSSLRead, SourceSeq: 1000, TSTail: 9999})) != 0 || len(pipe.sort.li) != 1 {
					t.Fatal("TLS transition admitted an existing plaintext identity")
				}
			case "memory_limit":
				budget.Store(flowPipeMemoryLimit)
				pipe.sort.insertTimeline(&comm.NetwrkData{Timeline: true, Fn: comm.FnSSLWrite, SourceSeq: 1001})
				if pipe.reconcileMemoryBudget() || !pipe.desynchronized {
					t.Fatal("fixture did not exercise budget release")
				}
			}
			pipe.releaseQueuedData("test")
			if pipe.sort.sourceIndex != nil || pipe.sort.sourceIndexBytes() != 0 || pipe.memoryBytes != 0 {
				t.Fatal("release retained source index")
			}
		})
	}
}

func TestTimelineSourceIndexShrinksAfterBacklog(t *testing.T) {
	q := indexedWireQueue(4096, 3500)
	before := q.sourceIndexBytes()
	q.gapSince = time.Now().Add(-time.Second)
	done := q.Queue(nil)
	if len(done) != 3500 || len(q.li) != 596 || len(q.sourceIndex) != 596 || q.sourceIndexBytes() >= before/4 {
		t.Fatal("partial drain retained a past large identity index")
	}
	for _, d := range done {
		putNetwrkData(d)
	}
	q.finishing = true
	for _, d := range q.Queue(nil) {
		putNetwrkData(d)
	}
	if q.sourceIndexBytes() != 0 {
		t.Fatal("drained backlog retained index charge")
	}
}
