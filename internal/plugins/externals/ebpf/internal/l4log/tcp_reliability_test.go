//go:build linux

package l4log

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

func TestAuditTCPSequenceWrap(t *testing.T) {
	sr := newStreamReassembler(8, 65536, true)
	_ = sr.Push(0xfffffffa, 0, []byte("abcd"), 1)
	got := sr.Push(0xfffffffe, 0, []byte("efgh"), 2)
	gotDeliveries := slices.Collect(got.deliveries)
	if got.Retransmit || len(gotDeliveries) != 1 {
		t.Fatalf("in-order segment across wrap: retransmit=%v deliveries=%d nextSeq=%d; expected delivery", got.Retransmit, len(gotDeliveries), sr.nextSeq)
	}
}
func TestAuditRTTAvoidsAmbiguousRetransmission(t *testing.T) {
	var r RTT
	r.cal(directionTX, 200, 1000000)
	r.cal(directionTX, 200, 9000000)
	r.cal(directionRX, 200, 10000000)
	if r.ack {
		t.Fatalf("ambiguous retransmitted segment accepted as RTT sample: %d ns", r.getRTT())
	}
}
func TestAuditPayloadRetransmitCountsOnce(t *testing.T) {
	var c TCPLog
	c.Handle(directionTX, []byte("abcd"), 4, &PktTCPHdr{Seq: 100, TS: 100}, nil, 0)
	c.Handle(directionTX, []byte("abcd"), 4, &PktTCPHdr{Seq: 100, TS: 200}, nil, 0)
	if c.metric.Retransmits != 1 {
		t.Fatalf("one retransmission: metric=%d chunk=%d", c.metric.Retransmits, c.chunk[0].RetransmitsTx)
	}
}

func TestAuditIdleEvictionDoesNotInventClose(t *testing.T) {
	old := enableNetlog
	enableNetlog = false
	defer func() { enableNetlog = old }()
	key := PMeta{SrcIP: "10.0.0.1", DstIP: "10.0.0.2", SrcPort: 20000, DstPort: 8080}
	val := &PValue{sMACEQ: true, lastGetTS: 1, tcpInfo: TCPLog{tcpState: TCPEstablished, direction: directionOutgoing}}
	pool := newConnMap()
	pool.insert(key, val)
	conns := &TCPConns{nsUID: "42"}
	conns.feedNetworkLog(pool, false, false, true, true, []string{"10.0.0.1"})
	var closes int64
	for _, v := range conns.agg.data {
		closes += v.tcpClosed
	}
	if closes != 0 {
		t.Fatalf("idle established connection without FIN/RST: closed=%d", closes)
	}
}

func TestRTTCumulativeACKAcrossWrap(t *testing.T) {
	var r RTT
	r.cal(directionTX, 0xfffffff0, 100)
	r.cal(directionRX, 4, 500)
	if !r.ack || r.getRTT() != 400 {
		t.Fatalf("cumulative ACK RTT: %+v", r)
	}
}
func TestSequenceWrapReorderAndOverlap(t *testing.T) {
	s := newStreamReassembler(8, 65536, true)
	s.Push(0xfffffff8, 0, []byte("abcd"), 1)
	s.Push(2, 0, []byte("kl"), 2)
	got := s.Push(0xfffffffc, 0, []byte("efghij"), 3)
	gotDeliveries := slices.Collect(got.deliveries)
	if s.nextSeq != 4 || len(gotDeliveries) != 2 {
		t.Fatalf("wrap drain: %+v next=%d", got, s.nextSeq)
	}
	got = s.Push(2, 0, []byte("klmn"), 4)
	gotDeliveries = slices.Collect(got.deliveries)
	if len(gotDeliveries) != 1 || string(gotDeliveries[0].Payload) != "mn" {
		t.Fatalf("wrap overlap: %+v", got)
	}
}

func TestMetricsOnlyReorderAndPartialOverlapKeepUniqueBytes(t *testing.T) {
	for _, payloads := range []bool{false, true} {
		s := newStreamReassembler(8, 65536, payloads)
		a := s.Push(100, 0, []byte("abcd"), 1)
		b := s.Push(108, 0, []byte("ijkl"), 2)
		c := s.Push(102, 0, []byte("cdefghij"), 3)
		if a.NewBytes != 4 || b.NewBytes != 0 || c.NewBytes != 8 || !c.Retransmit || s.nextSeq != 112 {
			t.Fatalf("retain=%v bytes=%d/%d/%d next=%d retrans=%v", payloads, a.NewBytes, b.NewBytes, c.NewBytes, s.nextSeq, c.Retransmit)
		}
	}
}

func TestHTTP2PushPreservesCompressionTable(t *testing.T) {
	dec := NewH2Dec()
	var compressed bytes.Buffer
	encoder := hpack.NewEncoder(&compressed)
	if err := encoder.WriteField(hpack.HeaderField{Name: "x-shared", Value: "a repeated value"}); err != nil {
		t.Fatal(err)
	}
	first := append([]byte(nil), compressed.Bytes()...)
	compressed.Reset()
	if err := encoder.WriteField(hpack.HeaderField{Name: "x-shared", Value: "a repeated value"}); err != nil {
		t.Fatal(err)
	}
	second := append([]byte(nil), compressed.Bytes()...)
	var wire bytes.Buffer
	fr := http2.NewFramer(&wire, nil)
	if err := fr.WritePushPromise(http2.PushPromiseParam{StreamID: 1, PromiseID: 2, EndHeaders: false, BlockFragment: first[:1]}); err != nil {
		t.Fatal(err)
	}
	if err := fr.WriteContinuation(1, true, first[1:]); err != nil {
		t.Fatal(err)
	}
	if err := fr.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndHeaders: true, BlockFragment: second}); err != nil {
		t.Fatal(err)
	}
	got, err := dec.Decode(false, wire.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Fr) != 1 || got.Fr[0].(*H2HeaderFrame).Headers[0].Value != "a repeated value" {
		t.Fatal("push damaged shared HPACK state")
	}
	if dec.Reader.Len() != 0 || dec.BufferedBytes() < 8192+dec.frameCapacity {
		t.Fatal("retained frame buffer unaccounted")
	}
}
func TestHTTP2HeaderAmplificationIsBounded(t *testing.T) {
	var block bytes.Buffer
	encoder := hpack.NewEncoder(&block)
	for i := 0; i < 3000; i++ {
		if err := encoder.WriteField(hpack.HeaderField{Name: "x", Value: "v"}); err != nil {
			t.Fatal(err)
		}
	}
	var wire bytes.Buffer
	fr := http2.NewFramer(&wire, nil)
	if err := fr.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndHeaders: true, BlockFragment: block.Bytes()}); err != nil {
		t.Fatal(err)
	}
	dec := NewH2Dec()
	if _, err := dec.Decode(true, wire.Bytes()); err == nil {
		t.Fatal("unbounded decompressed headers")
	}
	if _, err := dec.Decode(true, nil); err == nil {
		t.Fatal("decoder continued with failed compression state")
	}
}

func TestHTTP2EmptyTrailersKeepDecoderAndCompressionState(t *testing.T) {
	for _, continuation := range []bool{false, true} {
		for _, fragmented := range []bool{false, true} {
			t.Run(fmt.Sprintf("continuation=%v/fragmented=%v", continuation, fragmented), func(t *testing.T) {
				var compressed, wire bytes.Buffer
				encoder := hpack.NewEncoder(&compressed)
				fields := []hpack.HeaderField{{Name: ":status", Value: "200"}, {Name: "x-shared", Value: "retained value"}}
				for _, field := range fields {
					if err := encoder.WriteField(field); err != nil {
						t.Fatal(err)
					}
				}
				first := append([]byte(nil), compressed.Bytes()...)
				compressed.Reset()
				for _, field := range fields {
					if err := encoder.WriteField(field); err != nil {
						t.Fatal(err)
					}
				}
				next := append([]byte(nil), compressed.Bytes()...)
				fr := http2.NewFramer(&wire, nil)
				if err := fr.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndHeaders: true, BlockFragment: first}); err != nil {
					t.Fatal(err)
				}
				if err := fr.WriteData(1, false, []byte("ok")); err != nil {
					t.Fatal(err)
				}
				if err := fr.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndHeaders: !continuation, EndStream: true}); err != nil {
					t.Fatal(err)
				}
				if continuation {
					if err := fr.WriteContinuation(1, true, nil); err != nil {
						t.Fatal(err)
					}
				}
				if err := fr.WriteHeaders(http2.HeadersFrameParam{StreamID: 3, EndHeaders: true, EndStream: true, BlockFragment: next}); err != nil {
					t.Fatal(err)
				}
				dec := NewH2Dec()
				input := wire.Bytes()
				step := len(input)
				if fragmented {
					step = 5
				}
				var frames []Frame
				for start := 0; start < len(input); start += step {
					got, err := dec.Decode(false, input[start:min(start+step, len(input))])
					if err != nil {
						t.Fatal(err)
					}
					frames = append(frames, got.Fr...)
				}
				if len(frames) != 4 {
					t.Fatalf("expected response, data, empty trailers and next response; got %d", len(frames))
				}
				trailer, ok := frames[2].(*H2HeaderFrame)
				if !ok || trailer.StreamID != 1 || trailer.Flags&http2.FlagHeadersEndStream == 0 || len(trailer.Headers) != 0 {
					t.Fatalf("missing empty stream ending: %+v", frames[2])
				}
				header, ok := frames[3].(*H2HeaderFrame)
				if !ok || header.StreamID != 3 || len(header.Headers) != 2 || header.Headers[1].Value != "retained value" {
					t.Fatalf("next stream lost HPACK state: %+v", frames[3])
				}
				if dec.headerStart[1].StreamID != 0 || dec.failed {
					t.Fatal("completed empty block retained continuation state")
				}
			})
		}
	}
}
