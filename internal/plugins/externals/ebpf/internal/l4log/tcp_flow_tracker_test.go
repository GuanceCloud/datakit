//go:build linux
// +build linux

package l4log

import (
	"slices"
	"testing"
)

func TestTCPFlowTrackerSeparatesDirections(t *testing.T) {
	ft := newTCPFlowTracker(8, 1024)

	tx := ft.Push(directionTX, 100, 0, []byte("hello"), 1)
	txDeliveries := slices.Collect(tx.deliveries)
	rx := ft.Push(directionRX, 200, 0, []byte("world"), 2)
	rxDeliveries := slices.Collect(rx.deliveries)

	if len(txDeliveries) != 1 || string(txDeliveries[0].Payload) != "hello" {
		t.Fatalf("unexpected tx deliveries: %+v", txDeliveries)
	}
	if len(rxDeliveries) != 1 || string(rxDeliveries[0].Payload) != "world" {
		t.Fatalf("unexpected rx deliveries: %+v", rxDeliveries)
	}
}

func TestTCPFlowTrackerBuffersPerDirection(t *testing.T) {
	ft := newTCPFlowTracker(8, 1024)

	_ = ft.Push(directionTX, 100, 0, []byte("hello"), 1)
	res1 := ft.Push(directionTX, 110, 0, []byte("world"), 2)
	if !res1.Buffered {
		t.Fatalf("expected tx out-of-order buffering")
	}

	res2 := ft.Push(directionTX, 105, 0, []byte("_____"), 3)
	res2Deliveries := slices.Collect(res2.deliveries)
	if len(res2Deliveries) != 2 {
		t.Fatalf("deliveries = %d, want 2", len(res2Deliveries))
	}
	if got := string(res2Deliveries[0].Payload); got != "_____" {
		t.Fatalf("delivery[0] = %q, want %q", got, "_____")
	}
	if got := string(res2Deliveries[1].Payload); got != "world" {
		t.Fatalf("delivery[1] = %q, want %q", got, "world")
	}
}

func TestTCPFlowTrackerUninitializedAndUnknownDirection(t *testing.T) {
	var zero tcpFlowTracker
	for _, tracker := range []interface {
		Push(int8, uint32, TCPFlag, []byte, int64, ...int64) streamPushResult
	}{&zero, newTCPFlowTracker(0, 0)} {
		result := tracker.Push(-1, 100, TCPACK, []byte("ignored"), 1)
		if result.NewBytes != 0 || len(slices.Collect(result.deliveries)) != 0 {
			t.Fatalf("unknown direction consumed payload: %+v", result)
		}
	}
	if result := zero.Push(directionTX, 100, TCPACK, []byte("ignored"), 1); result.NewBytes != 0 {
		t.Fatalf("uninitialized tracker consumed payload: %+v", result)
	}
	for _, tracker := range []interface {
		Push(int8, uint32, TCPFlag, []byte, int64, ...int64) streamPushResult
	}{newTCPFlowTracker(0, 0)} {
		if result := tracker.Push(directionTX, 100, TCPACK, []byte("hello"), 1); result.NewBytes != 5 || result.Gap {
			t.Fatalf("default configuration rejected payload: %+v", result)
		}
	}
}

// Capturing an existing idle connection may start with ACKs whose sequence does
// not describe the first observed payload. They must not advance either stream.
func TestTCPACKBeforePayloadKeepsAccounting(t *testing.T) {
	previous := enableNetlog
	defer func() { enableNetlog = previous }()
	for _, netlog := range []bool{false, true} {
		enableNetlog = netlog
		var log TCPLog
		hdr := PktTCPHdr{Seq: 4000, AckSeq: 8000, TS: 1, Flags: TCPACK, Win: 65535}
		log.Handle(directionTX, nil, 0, &hdr, nil, 0)
		log.Handle(directionRX, nil, 0, &hdr, nil, 0)
		packets := []struct {
			direction int8
			seq       uint32
			payload   string
		}{
			{directionTX, 0xfffffff8, "abcd"},
			{directionTX, 2, "kl"},
			{directionTX, 0xfffffffc, "efghij"},
			{directionTX, 2, "kl"},
			{directionRX, 200, "reply"},
		}
		for _, packet := range packets {
			hdr.Seq = packet.seq
			hdr.TS++
			payload := []byte(packet.payload)
			log.Handle(packet.direction, payload, int64(len(payload)), &hdr, nil, 0)
		}
		if log.metric.BytesWritten != 12 || log.metric.BytesRead != 5 || log.metric.Retransmits != 1 {
			t.Fatalf("netlog=%v: incorrect wrap/reorder/retransmit accounting: %+v", netlog, log.metric)
		}
		hdr.TS++
		hdr.Seq, hdr.Flags = 4, TCPFIN|TCPACK
		log.Handle(directionTX, nil, 0, &hdr, nil, 0)
		if log.tcpState != TCPFINWait1 {
			t.Fatalf("netlog=%v: FIN state = %v", netlog, log.tcpState)
		}
		hdr.TS++
		hdr.Flags = TCPRST
		log.Handle(directionRX, nil, 0, &hdr, nil, 0)
		if !log.Closed() || log.chunk[0].RXPacket != 3 || log.chunk[0].TXPacket != 6 {
			t.Fatalf("netlog=%v: lost state transition or packet counts: %+v", netlog, log)
		}
		wantSeries := 0
		if netlog {
			wantSeries = 9
		}
		if got := len(log.chunk[0].TCPSreries); got != wantSeries {
			t.Fatalf("netlog=%v: packet series = %d, want %d", netlog, got, wantSeries)
		}
	}
}

func BenchmarkTCPFlowTrackerPush(b *testing.B) {
	for _, direction := range []int8{directionTX, directionRX} {
		name := "tx"
		if direction == directionRX {
			name = "rx"
		}
		b.Run(name, func(b *testing.B) {
			tracker := newTCPFlowTracker(8, 64*1024)
			payload := []byte("payload")
			seq := uint32(100)
			b.ReportAllocs()
			for b.Loop() {
				result := tracker.Push(direction, seq, TCPACK, payload, 1)
				if result.NewBytes != len(payload) || result.Retransmit || result.Gap {
					b.Fatalf("unexpected stream accounting: %+v", result)
				}
				seq += uint32(len(payload))
			}
		})
	}
}
