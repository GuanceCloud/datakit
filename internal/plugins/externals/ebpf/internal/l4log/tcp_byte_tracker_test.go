//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"math/rand"
	"testing"
	"unsafe"
)

func TestByteAccountingMatchesUniqueRangesUnderReorderingAndWrap(t *testing.T) {
	for _, base := range []uint32{100, 0xfffffff0} {
		for seed := int64(0); seed < 100; seed++ {
			counter := newTCPByteTracker(8)
			random := rand.New(rand.NewSource(seed))
			seen := make(map[int]bool)
			total := 0
			for packet := 0; packet < 200; packet++ {
				start := random.Intn(32)
				size := 1 + random.Intn(12)
				expected := 0
				for i := start; i < start+size; i++ {
					if !seen[i] {
						seen[i] = true
						expected++
					}
				}
				result := counter.Push(directionTX, base+uint32(start), TCPACK, size)
				if result.NewBytes != expected {
					t.Fatalf("base=%d seed=%d packet=%d range=%d/%d got=%d want=%d", base, seed, packet, start, size, result.NewBytes, expected)
				}
				total += result.NewBytes
			}
			if total != len(seen) {
				t.Fatal("unique byte totals diverged")
			}
		}
	}
}

func TestByteAccountingCapacityAndSerialHistoryDoNotReplayBytes(t *testing.T) {
	tracker := newTCPByteTracker(2)
	for _, seq := range []uint32{100, 110, 120} {
		if r := tracker.Push(directionTX, seq, TCPACK, 2); r.NewBytes != 2 {
			t.Fatal("new disjoint payload lost")
		}
	}
	if len(tracker.tx.ranges) > 2 {
		t.Fatal("unbounded range history")
	}
	if r := tracker.Push(directionTX, 100, TCPACK, 2); r.NewBytes != 0 || !r.Gap {
		t.Fatal("evicted range replayed or omitted uncertainty")
	}
	tracker = newTCPByteTracker(2)
	for _, seq := range []uint32{100, 1 << 29, 1 << 30, 1<<30 + 100, 1 << 31} {
		if r := tracker.Push(directionTX, seq, TCPACK, 2); r.NewBytes != 2 {
			t.Fatalf("high-throughput serial progression %d: %+v", seq, r)
		}
	}
}

func TestByteTrackerDoesNotGrowContiguousConnections(t *testing.T) {
	tracker := newTCPByteTracker(8)
	tracker.Push(directionTX, 100, TCPACK, len("payload"))
	allocations := testing.AllocsPerRun(1000, func() {
		seq := tracker.tx.ranges[0].end
		tracker.Push(directionTX, seq, TCPACK, len("payload"))
	})
	if allocations != 0 {
		t.Fatalf("contiguous counter allocations: %f", allocations)
	}
	if unsafe.Sizeof(tcpByteTracker{}) > unsafe.Sizeof(tcpFlowTracker{}) {
		t.Fatalf("byte tracker grew from %d to %d", unsafe.Sizeof(tcpFlowTracker{}), unsafe.Sizeof(tcpByteTracker{}))
	}
}

func BenchmarkTCPByteAccounting(b *testing.B) {
	tracker := newTCPByteTracker(8)
	payload := []byte("payload")
	seq := uint32(100)
	b.ReportAllocs()
	for b.Loop() {
		r := tracker.Push(directionTX, seq, TCPACK, len(payload))
		if r.NewBytes != len(payload) || r.Retransmit {
			b.Fatal(r)
		}
		seq += uint32(len(payload))
	}
}

func TestTCPByteTrackerDefaultAndUnknownDirection(t *testing.T) {
	var zero tcpByteTracker
	if result := zero.Push(directionTX, 100, TCPACK, 5); result.NewBytes != 0 {
		t.Fatalf("uninitialized tracker consumed payload: %+v", result)
	}
	tracker := newTCPByteTracker(0)
	if result := tracker.Push(-1, 100, TCPACK, 5); result.NewBytes != 0 {
		t.Fatalf("unknown direction consumed payload: %+v", result)
	}
	if result := tracker.Push(directionTX, 100, TCPACK, 5); result.NewBytes != 5 || result.Gap {
		t.Fatalf("default configuration rejected payload: %+v", result)
	}
}
