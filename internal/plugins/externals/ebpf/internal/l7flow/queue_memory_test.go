//go:build linux

package l7flow

import (
	"fmt"
	"math/rand"
	"slices"
	"sort"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

// Preserve the old merge as an oracle, independently of the new persistent
// queue representation. Completion ordering is distinct from TCP byte order.
func referenceOrderWireRecords(records []*comm.NetwrkData) []*comm.NetwrkData {
	var streams [3][]*comm.NetwrkData
	for _, d := range records {
		dir := 2
		if d.WireSeq {
			dir = wireDirection(d)
		}
		streams[dir] = append(streams[dir], d)
	}
	for dir := 0; dir < 2; dir++ {
		sort.SliceStable(streams[dir], func(i, j int) bool {
			return int32(streams[dir][i].TCPSeq-streams[dir][j].TCPSeq) < 0
		})
	}
	result := make([]*comm.NetwrkData, 0, len(records))
	for len(result) < len(records) {
		pick := -1
		for dir, stream := range streams {
			if len(stream) == 0 {
				continue
			}
			if stream[0].Fn == comm.FnSysClose && (len(streams[0]) != 0 || len(streams[1]) != 0) {
				continue
			}
			if pick < 0 || stream[0].TSTail < streams[pick][0].TSTail {
				pick = dir
			}
		}
		result = append(result, streams[pick][0])
		streams[pick] = streams[pick][1:]
	}
	return result
}

func TestTimelinePersistentStreamsMatchReference(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for run := 0; run < 256; run++ {
		var counts [2]uint32
		base := uint32(100)
		if run%2 == 0 {
			base = ^uint32(0) - 32
		}
		n := 16 + rng.Intn(16)
		records := make([]*comm.NetwrkData, 0, n+1)
		for i := 0; i < n; i++ {
			dir := rng.Intn(2)
			fn := comm.FnSysRead
			if dir == 1 {
				fn = comm.FnSysWrite
			}
			d := &comm.NetwrkData{Timeline: true, WireSeq: true, Fn: fn, WireBase: [2]uint32{base, base}, TCPSeq: base + counts[dir]*3, FnCallSize: 3, TSTail: uint64(rng.Intn(32)), SourceCPU: i % 4, SourceSeq: uint64(i + 1)}
			counts[dir]++
			records = append(records, d)
		}
		records = append(records, &comm.NetwrkData{Timeline: true, Fn: comm.FnSysClose, TSTail: 1, SourceSeq: 100})
		rng.Shuffle(len(records), func(i, j int) { records[i], records[j] = records[j], records[i] })
		chronological := slices.Clone(records)
		slices.SortStableFunc(chronological, func(a, b *comm.NetwrkData) int { return compareTimelineRecord(a, b, 2) })
		want := referenceOrderWireRecords(chronological)
		var q dataQueue
		for _, d := range records {
			if len(q.Queue(d)) != 0 {
				t.Fatal("fixture escaped reorder window")
			}
		}
		q.finishing = true
		got := q.Queue(nil)
		if !slices.Equal(got, want) {
			t.Fatalf("run %d: merge changed", run)
		}
		if q.bufferedBytes() != 0 || len(q.li) != 0 {
			t.Fatal("ownership retained after drain")
		}
		for _, d := range q.li[:cap(q.li)] {
			if d != nil {
				t.Fatal("consumed object retained by queue backing")
			}
		}
	}
}

func TestTimelineGapWaitAllocatesNothingAndRejoinsLateRange(t *testing.T) {
	q := dataQueue{}
	base := [2]uint32{100, 100}
	q.Queue(&comm.NetwrkData{Timeline: true, WireSeq: true, Fn: comm.FnSysWrite, WireBase: base, TCPSeq: 104, FnCallSize: 4, SourceSeq: 2, TSTail: 20})
	q.gapSince = time.Now().Add(-time.Second)
	got := testing.AllocsPerRun(100, func() {
		q.li[0].QueuedAt = time.Now()
		if len(q.Queue(nil)) != 0 {
			t.Fatal("gap was skipped")
		}
	})
	if got != 0 {
		t.Fatalf("gap retries allocated %f objects", got)
	}
	first := &comm.NetwrkData{Timeline: true, WireSeq: true, Fn: comm.FnSysWrite, WireBase: base, TCPSeq: 100, FnCallSize: 4, SourceSeq: 1, TSTail: 30}
	result := q.Queue(first)
	if len(result) != 2 || result[0] != first || result[0].Gap || result[1].Gap {
		t.Fatal("late range did not rejoin")
	}
}

func TestTimelineDuplicateCheckSurvivesDifferentDirectionOrdering(t *testing.T) {
	var q dataQueue
	for _, d := range []*comm.NetwrkData{
		{Timeline: true, WireSeq: true, Fn: comm.FnSysRead, SourceCPU: 2, SourceSeq: 7, TSTail: 100},
		{Timeline: true, WireSeq: true, Fn: comm.FnSysWrite, SourceCPU: 1, SourceSeq: 8, TSTail: 1},
		{Timeline: true, WireSeq: true, Fn: comm.FnSysRead, SourceCPU: 2, SourceSeq: 7, TSTail: 0},
	} {
		q.Queue(d)
	}
	if len(q.li) != 2 {
		t.Fatal("duplicate admitted behind another sorted range")
	}
}

func TestTimelineLargeBacklogReleasesBackingAfterDrain(t *testing.T) {
	q := dataQueue{timeline: true, li: make([]*comm.NetwrkData, 4096), finishing: true}
	for i := range q.li {
		q.li[i] = &comm.NetwrkData{Timeline: true, TSTail: uint64(i)}
	}
	if len(q.Queue(nil)) != 4096 || cap(q.li) != 0 {
		t.Fatal("large idle backing retained")
	}
}

var timelineMemorySink []*comm.NetwrkData

func BenchmarkTimelineWaitingBacklog(b *testing.B) {
	for _, n := range []int{36, 256, 4096} {
		records := make([]*comm.NetwrkData, n)
		for i := range records {
			records[i] = &comm.NetwrkData{Timeline: true, WireSeq: true, Fn: comm.FnSysWrite, WireBase: [2]uint32{100, 100}, TCPSeq: uint32(104 + i*4), FnCallSize: 4, SourceSeq: uint64(i + 1), TSTail: uint64(i + 1)}
		}
		b.Run(fmt.Sprintf("reference/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				timelineMemorySink = referenceOrderWireRecords(records)
			}
		})
		b.Run(fmt.Sprintf("persistent/%d", n), func(b *testing.B) {
			q := dataQueue{timeline: true, li: slices.Clone(records), gapSince: time.Now().Add(-time.Second)}
			q.prepareTimeline()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				q.li[0].QueuedAt = time.Now()
				timelineMemorySink = q.Queue(nil)
			}
		})
	}
}
