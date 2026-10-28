//go:build linux
// +build linux

package l4log

import (
	"bytes"
	"reflect"
	"slices"
	"testing"
)

func TestStreamReassemblerInOrder(t *testing.T) {
	sr := newStreamReassembler(8, 1024, true)

	res := sr.Push(100, 0, []byte("hello"), 1)
	resDeliveries := slices.Collect(res.deliveries)
	if len(resDeliveries) != 1 {
		t.Fatalf("deliveries = %d, want 1", len(resDeliveries))
	}
	if got := string(resDeliveries[0].Payload); got != "hello" {
		t.Fatalf("payload = %q, want %q", got, "hello")
	}
	if sr.nextSeq != 105 {
		t.Fatalf("nextSeq = %d, want 105", sr.nextSeq)
	}
}

func TestStreamReassemblerOutOfOrderDrain(t *testing.T) {
	sr := newStreamReassembler(8, 1024, true)

	_ = sr.Push(100, 0, []byte("hello"), 1)

	first := sr.Push(110, 0, []byte("world"), 2)
	if !first.Buffered {
		t.Fatalf("first push should buffer out-of-order segment")
	}

	second := sr.Push(105, 0, []byte("_____"), 3)
	secondDeliveries := slices.Collect(second.deliveries)
	if len(secondDeliveries) != 2 {
		t.Fatalf("deliveries = %d, want 2", len(secondDeliveries))
	}
	if got := string(secondDeliveries[0].Payload); got != "_____" {
		t.Fatalf("delivery[0] = %q, want %q", got, "_____")
	}
	if got := string(secondDeliveries[1].Payload); got != "world" {
		t.Fatalf("delivery[1] = %q, want %q", got, "world")
	}
}

func TestStreamReassemblerRetransmit(t *testing.T) {
	sr := newStreamReassembler(8, 1024, true)

	_ = sr.Push(100, 0, []byte("hello"), 1)
	res := sr.Push(100, 0, []byte("hello"), 2)
	resDeliveries := slices.Collect(res.deliveries)
	if !res.Retransmit {
		t.Fatalf("expected retransmit classification")
	}
	if len(resDeliveries) != 0 {
		t.Fatalf("unexpected deliveries on retransmit: %d", len(resDeliveries))
	}
}

func TestStreamReassemblerOverlapTrim(t *testing.T) {
	sr := newStreamReassembler(8, 1024, true)

	_ = sr.Push(100, 0, []byte("hello"), 1)
	res := sr.Push(103, 0, []byte("lo!!!"), 2)
	resDeliveries := slices.Collect(res.deliveries)
	if len(resDeliveries) != 1 {
		t.Fatalf("deliveries = %d, want 1", len(resDeliveries))
	}
	if got := string(resDeliveries[0].Payload); got != "!!!" {
		t.Fatalf("payload = %q, want %q", got, "!!!")
	}
}

func TestStreamReassemblerGapResync(t *testing.T) {
	sr := newStreamReassembler(1, 8, true)

	_ = sr.Push(100, 0, []byte("hello"), 1)
	res := sr.Push(200, 0, []byte("world"), 2)
	resDeliveries := slices.Collect(res.deliveries)
	if !res.Gap {
		t.Fatalf("expected gap resync")
	}
	if len(resDeliveries) != 1 {
		t.Fatalf("deliveries = %d, want 1", len(resDeliveries))
	}
	if got := string(resDeliveries[0].Payload); got != "world" {
		t.Fatalf("payload = %q, want %q", got, "world")
	}
}

func TestBufferedSegmentCopiesPayload(t *testing.T) {
	orig := []byte("world")
	seg := bufferedStreamSegment(105, 0, orig, 2, true)
	orig[0] = 'X'

	if !bytes.Equal(seg.payload, []byte("world")) {
		t.Fatalf("buffered payload = %q, want original copy", seg.payload)
	}
}

func TestBufferedSegmentSkipsPayloadWhenDisabled(t *testing.T) {
	seg := bufferedStreamSegment(105, 0, []byte("world"), 2, false)
	if seg.payload != nil {
		t.Fatalf("payload = %q, want nil when payload capture is disabled", seg.payload)
	}
	if seg.endSeq != 110 {
		t.Fatalf("endSeq = %d, want 110", seg.endSeq)
	}
}

func TestStreamReassemblerClearsBufferedPayloadAfterDrain(t *testing.T) {
	sr := newStreamReassembler(8, 1024, true)

	_ = sr.Push(100, 0, []byte("hello"), 1)
	_ = sr.Push(110, 0, []byte("world"), 2)
	backing := sr.buffered

	res := sr.Push(105, 0, []byte("_____"), 3)
	resDeliveries := slices.Collect(res.deliveries)
	if len(resDeliveries) != 2 {
		t.Fatalf("deliveries = %d, want 2", len(resDeliveries))
	}
	if len(backing) == 0 || backing[0].payload != nil {
		t.Fatalf("buffered payload was not cleared after drain")
	}
}

func TestStreamReassemblerClearsBufferedPayloadAfterReset(t *testing.T) {
	sr := newStreamReassembler(8, 8, true)

	_ = sr.Push(100, 0, []byte("hello"), 1)
	_ = sr.Push(110, 0, []byte("world"), 2)
	backing := sr.buffered

	res := sr.Push(1000, 0, []byte("reset"), 3)
	if !res.Gap {
		t.Fatal("expected gap reset")
	}
	if len(backing) == 0 || backing[0].payload != nil {
		t.Fatalf("buffered payload was not cleared after reset")
	}
}

func BenchmarkStreamReassemblerPushInOrder(b *testing.B) {
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		sr := newStreamReassembler(8, 1024, true)
		seq := uint32(100)
		for j := 0; j < 32; j++ {
			payload := []byte("hello")
			_ = sr.Push(seq, 0, payload, int64(j))
			seq += uint32(len(payload))
		}
	}
}

func BenchmarkStreamReassemblerPushReorder(b *testing.B) {
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		sr := newStreamReassembler(8, 1024, true)
		_ = sr.Push(100, 0, []byte("hello"), 1)

		seq := uint32(110)
		for j := 0; j < 8; j++ {
			_ = sr.Push(seq, 0, []byte("world"), int64(j+2))
			seq += 5
		}

		seq = 105
		for j := 0; j < 8; j++ {
			_ = sr.Push(seq, 0, []byte("_____"), int64(j+10))
			seq += 10
		}
	}
}

func BenchmarkStreamReassemblerPushReorderNoPayload(b *testing.B) {
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		sr := newStreamReassembler(8, 1024, false)
		_ = sr.Push(100, 0, []byte("hello"), 1)

		seq := uint32(110)
		for j := 0; j < 8; j++ {
			_ = sr.Push(seq, 0, []byte("world"), int64(j+2))
			seq += 5
		}

		seq = 105
		for j := 0; j < 8; j++ {
			_ = sr.Push(seq, 0, []byte("_____"), int64(j+10))
			seq += 10
		}
	}
}

// Consume the returned metadata as well as payload, as the protocol handlers do.
func BenchmarkStreamReassemblerConsume(b *testing.B) {
	for _, capture := range []bool{false, true} {
		name := "metrics_only"
		if capture {
			name = "payload"
		}
		b.Run(name, func(b *testing.B) {
			sr := newStreamReassembler(8, 1024, capture)
			payload := []byte("hello")
			seq := uint32(100)
			var delivered, expected uint64
			b.ReportAllocs()
			for b.Loop() {
				result := sr.Push(seq, 0, payload, int64(seq), int64(seq))
				for delivery := range result.deliveries {
					delivered += uint64(len(delivery.Payload)) + uint64(delivery.Seq) + uint64(delivery.PacketSeq) + uint64(delivery.TS) + uint64(delivery.ChunkID)
				}
				if capture {
					expected += uint64(len(payload)) + 4*uint64(seq)
				}
				seq += uint32(len(payload))
			}
			if delivered != expected {
				b.Fatalf("delivered metadata checksum = %d, want %d", delivered, expected)
			}
		})
	}
}

// Repeated short gaps exercise buffer reuse on a long-lived connection.
func BenchmarkStreamReassemblerReorderBursts(b *testing.B) {
	for _, capture := range []bool{false, true} {
		name := "metrics_only"
		if capture {
			name = "payload"
		}
		b.Run(name, func(b *testing.B) {
			sr := newStreamReassembler(8, 1024, capture)
			payload := []byte("hello")
			seq := uint32(100)
			sr.Push(seq, 0, payload, 1)
			seq += uint32(len(payload))
			var delivered int
			b.ReportAllocs()
			for b.Loop() {
				sr.Push(seq+5, 0, payload, 2)
				result := sr.Push(seq, 0, payload, 3)
				for delivery := range result.deliveries {
					delivered += len(delivery.Payload)
				}
				seq += 10
			}
			if capture && delivered != b.N*10 || !capture && delivered != 0 {
				b.Fatalf("delivered %d bytes, capture=%v", delivered, capture)
			}
		})
	}
}

func TestStreamReassemblerDeliveryLifetimeAcrossWrap(t *testing.T) {
	sr := newStreamReassembler(8, 1024, true)
	first := sr.Push(0xfffffffd, TCPSYN, []byte("ab"), 10, 101)
	queued := sr.Push(3, TCPPSH, []byte("fgh"), 20, 102)
	drained := sr.Push(0, 0, []byte("cde"), 30, 103)
	saved := drained
	final := sr.Push(6, TCPFIN, []byte("ijk"), 40, 104)
	if !queued.Buffered || drained.NewBytes != 6 || drained.Closed || !final.Closed || sr.nextSeq != 10 {
		t.Fatalf("incorrect wrap/FIN accounting: queued=%+v drained=%+v final=%+v next=%d", queued, drained, final, sr.nextSeq)
	}
	// Read earlier results after later Push calls, including a value copy.
	for _, tc := range []struct {
		name   string
		result streamPushResult
		want   []streamDelivery
	}{
		{"syn", first, []streamDelivery{{Payload: []byte("ab"), TS: 10, ChunkID: 101, Seq: 0xfffffffe, PacketSeq: 0xfffffffd, Flags: TCPSYN}}},
		{"buffered", queued, nil},
		{"drained", drained, []streamDelivery{
			{Payload: []byte("cde"), TS: 30, ChunkID: 103, Seq: 0, PacketSeq: 0},
			{Payload: []byte("fgh"), TS: 20, ChunkID: 102, Seq: 3, PacketSeq: 3, Flags: TCPPSH},
		}},
		{"copied", saved, []streamDelivery{
			{Payload: []byte("cde"), TS: 30, ChunkID: 103, Seq: 0, PacketSeq: 0},
			{Payload: []byte("fgh"), TS: 20, ChunkID: 102, Seq: 3, PacketSeq: 3, Flags: TCPPSH},
		}},
		{"fin", final, []streamDelivery{{Payload: []byte("ijk"), TS: 40, ChunkID: 104, Seq: 6, PacketSeq: 6, Flags: TCPFIN}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := slices.Collect(tc.result.deliveries)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("deliveries = %+v, want %+v", got, tc.want)
			}
			// A consumer may stop on the first invalid header; iteration must stop too.
			visited := 0
			for range tc.result.deliveries {
				visited++
				break
			}
			if visited != min(1, len(tc.want)) {
				t.Fatalf("early-stop visited %d deliveries, want %d", visited, min(1, len(tc.want)))
			}
			if again := slices.Collect(tc.result.deliveries); !reflect.DeepEqual(again, tc.want) {
				t.Fatal("iteration consumed or changed the result")
			}
		})
	}
}

func TestStreamReassemblerPartialDrainKeepsPendingMetadata(t *testing.T) {
	sr := newStreamReassembler(8, 1024, true)
	sr.Push(100, 0, []byte("ab"), 1, 10)
	sr.Push(104, 0, []byte("ef"), 2, 11)
	sr.Push(108, TCPFIN, []byte("ij"), 3, 12)
	backing := sr.buffered
	partial := sr.Push(102, 0, []byte("cd"), 4, 13)
	if partial.NewBytes != 4 || partial.Closed || sr.nextSeq != 106 || len(sr.buffered) != 1 {
		t.Fatalf("incorrect partial drain: result=%+v next=%d buffered=%+v", partial, sr.nextSeq, sr.buffered)
	}
	pending := sr.buffered[0]
	if pending.seq != 108 || pending.ts != 3 || pending.chunkID != 12 || pending.flags != TCPFIN || string(pending.payload) != "ij" {
		t.Fatalf("pending segment changed: %+v", pending)
	}
	for _, slot := range sr.buffered[len(sr.buffered):cap(sr.buffered)] {
		if slot.payload != nil {
			t.Fatal("partial drain retained delivered payload outside pending range")
		}
	}
	final := sr.Push(106, 0, []byte("gh"), 5, 14)
	got := slices.Collect(final.deliveries)
	if final.NewBytes != 4 || !final.Closed || sr.nextSeq != 111 || len(got) != 2 || got[1].ChunkID != 12 || got[1].TS != 3 || got[1].Flags != TCPFIN || string(got[1].Payload) != "ij" {
		t.Fatalf("incorrect final drain: result=%+v deliveries=%+v next=%d", final, got, sr.nextSeq)
	}
	for _, slot := range backing {
		if slot.payload != nil {
			t.Fatal("complete drain retained a payload in its backing array")
		}
	}
	prior := slices.Collect(partial.deliveries)
	if len(prior) != 2 || string(prior[0].Payload) != "cd" || string(prior[1].Payload) != "ef" {
		t.Fatalf("later drain changed prior deliveries: %+v", prior)
	}
}
