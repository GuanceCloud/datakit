//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package protodec

import (
	"bytes"
	"fmt"
	"testing"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

type h2PipeWriter struct {
	block, wire bytes.Buffer
	encoder     *hpack.Encoder
}

func newH2PipeWriter() *h2PipeWriter {
	w := &h2PipeWriter{}
	w.encoder = hpack.NewEncoder(&w.block)
	return w
}
func (w *h2PipeWriter) headers(t *testing.T, id uint32, request bool) []byte {
	t.Helper()
	fields := []hpack.HeaderField{{Name: ":status", Value: "200"}}
	if request {
		fields = []hpack.HeaderField{{Name: ":method", Value: "GET"}, {Name: ":scheme", Value: "http"}, {Name: ":authority", Value: "review.test"}, {Name: ":path", Value: "/review"}}
	}
	return w.frame(t, id, true, fields...)
}
func (w *h2PipeWriter) frame(t *testing.T, id uint32, end bool, fields ...hpack.HeaderField) []byte {
	t.Helper()
	w.block.Reset()
	w.wire.Reset()
	for _, f := range fields {
		if err := w.encoder.WriteField(f); err != nil {
			t.Fatal(err)
		}
	}
	if err := http2.NewFramer(&w.wire, nil).WriteHeaders(http2.HeadersFrameParam{StreamID: id, EndStream: end, EndHeaders: true, BlockFragment: w.block.Bytes()}); err != nil {
		t.Fatal(err)
	}
	return append([]byte(nil), w.wire.Bytes()...)
}
func TestH2CancelReleasesProtocolState(t *testing.T) {
	dec := newH2DecPipe(ProtoHTTP2).(*h2DecPipe)
	w := newH2PipeWriter()
	seq := uint32(100)
	send := func(dir comm.NICDirection, payload []byte) {
		dec.Decode(dir, &comm.NetwrkData{Payload: payload, TCPSeq: seq, TS: 1, TSTail: 2}, 3, nil)
		seq += uint32(len(payload))
	}
	send(comm.NICDEgress, []byte(http2.ClientPreface))
	for i := 0; i < defaultH2StreamLimit; i++ {
		id := uint32(2*i + 1)
		send(comm.NICDEgress, w.headers(t, id, true))
		var b bytes.Buffer
		if err := http2.NewFramer(&b, nil).WriteRSTStream(id, http2.ErrCodeCancel); err != nil {
			t.Fatal(err)
		}
		send(comm.NICDEgress, b.Bytes())
		dec.Export(false)
	}
	retained := len(dec.elems)
	id := uint32(2*defaultH2StreamLimit + 1)
	send(comm.NICDEgress, w.headers(t, id, true))
	response := newH2PipeWriter().headers(t, id, false)
	send(comm.NICDIngress, response)
	got := dec.Export(false)
	t.Logf("canceled=%d retained=%d healthy_transactions=%d", defaultH2StreamLimit, retained, len(got))
	if retained != 0 || len(got) != 1 {
		t.Error("canceled HTTP2 streams retain all capacity and suppress later healthy RPC")
	}
}
func TestH2FrameSequenceSurvivesSplit(t *testing.T) {
	for _, split := range []int{0, 5} {
		dec := newH2DecPipe(ProtoHTTP2).(*h2DecPipe)
		w := newH2PipeWriter()
		var prefix bytes.Buffer
		prefix.WriteString(http2.ClientPreface)
		if err := http2.NewFramer(&prefix, nil).WriteSettings(); err != nil {
			t.Fatal(err)
		}
		frame := w.headers(t, 1, true)
		expect := uint32(100 + prefix.Len())
		if split == 0 {
			payload := append(append([]byte(nil), prefix.Bytes()...), frame...)
			dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: payload, TCPSeq: 100, TS: 1, TSTail: 2}, 3, nil)
		} else {
			first := append(append([]byte(nil), prefix.Bytes()...), frame[:split]...)
			dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: first, TCPSeq: 100, TS: 1, TSTail: 2}, 3, nil)
			dec.Decode(comm.NICDEgress, &comm.NetwrkData{Payload: frame[split:], TCPSeq: expect + uint32(split), TS: 4, TSTail: 5}, 6, nil)
		}
		if len(dec.elems) != 1 {
			t.Fatalf("split=%d transactions=%d", split, len(dec.elems))
		}
		actual := dec.elems[0].meta.ReqTCPSeq
		t.Logf("split=%d actual_seq=%d expected_seq=%d", split, actual, expect)
		if actual != expect {
			t.Errorf("split=%d L7 correlation starts at wrong TCP byte", split)
		}
	}
}

func TestH2PipeTerminalOwnership(t *testing.T) {
	for _, inbound := range []bool{false, true} {
		t.Run(fmt.Sprint(inbound), func(t *testing.T) {
			dec := newH2DecPipe(ProtoHTTP2).(*h2DecPipe)
			requestDir, responseDir := comm.NICDEgress, comm.NICDIngress
			if inbound {
				requestDir, responseDir = responseDir, requestDir
			}
			request, response := newH2PipeWriter(), newH2PipeWriter()
			seq := map[comm.NICDirection]uint32{requestDir: 100, responseDir: 10000}
			send := func(dir comm.NICDirection, payload []byte) {
				t.Helper()
				dec.Decode(dir, &comm.NetwrkData{Payload: payload, TCPSeq: seq[dir], TS: 1, TSTail: uint64(seq[dir])}, int64(seq[dir]), nil)
				seq[dir] += uint32(len(payload))
			}
			control := func(dir comm.NICDirection, write func(*http2.Framer) error) {
				t.Helper()
				var wire bytes.Buffer
				if err := write(http2.NewFramer(&wire, nil)); err != nil {
					t.Fatal(err)
				}
				send(dir, wire.Bytes())
			}
			send(requestDir, []byte(http2.ClientPreface))
			control(responseDir, func(f *http2.Framer) error { return f.WriteRSTStream(99, http2.ErrCodeCancel) })
			if len(dec.elems) != 0 {
				t.Fatal("control frame invented a transaction")
			}
			// A response may finish while the peer is still uploading its request.
			send(requestDir, request.frame(t, 1, false, hpack.HeaderField{Name: ":method", Value: "POST"}, hpack.HeaderField{Name: ":path", Value: "/duplex"}))
			send(responseDir, response.headers(t, 1, false))
			if len(dec.Export(false)) != 0 {
				t.Fatal("half-closed stream exported early")
			}
			control(requestDir, func(f *http2.Framer) error { return f.WriteData(1, true, []byte("last")) })
			if got := dec.Export(false); len(got) != 1 || got[0].HTTP.Status != 200 {
				t.Fatal("duplex request did not complete exactly once")
			}
			// Cancel a response with status but an incomplete body.
			send(requestDir, request.headers(t, 3, true))
			send(responseDir, response.frame(t, 3, false, hpack.HeaderField{Name: ":status", Value: "200"}))
			control(responseDir, func(f *http2.Framer) error { return f.WriteRSTStream(3, http2.ErrCodeCancel) })
			control(responseDir, func(f *http2.Framer) error { return f.WriteData(3, true, []byte("late")) })
			send(responseDir, response.headers(t, 3, false))
			if len(dec.Export(false)) != 0 || len(dec.elems) != 0 {
				t.Fatal("canceled stream became a successful RPC or reappeared")
			}
			for _, id := range []uint32{5, 7, 9} {
				send(requestDir, request.headers(t, id, true))
			}
			control(responseDir, func(f *http2.Framer) error { return f.WriteGoAway(5, http2.ErrCodeNo, nil) })
			if len(dec.index) != 1 || dec.index[5] == nil {
				t.Fatal("GOAWAY did not preserve only accepted streams")
			}
			send(responseDir, response.headers(t, 5, false))
			if len(dec.Export(false)) != 1 || dec.memory.pending != 0 {
				t.Fatal("GOAWAY accounting or healthy RPC lost")
			}
			send(requestDir, request.headers(t, 11, true))
			if len(dec.elems) != 0 {
				t.Fatal("GOAWAY admitted a later rejected stream")
			}
			// Completion retention does not consume active-stream admission.
			dec = newH2DecPipe(ProtoHTTP2).(*h2DecPipe)
			request, response = newH2PipeWriter(), newH2PipeWriter()
			send(requestDir, []byte(http2.ClientPreface))
			dec.limit = 1
			for _, id := range []uint32{11, 13, 15} {
				send(requestDir, request.headers(t, id, true))
				send(responseDir, response.headers(t, id, false))
			}
			if len(dec.Export(false)) != 3 {
				t.Fatal("completed burst exhausted active capacity")
			}
			send(requestDir, request.headers(t, 17, true))
			dec.ConnClose()
			if len(dec.Export(true)) != 0 || dec.memory.pending != 0 || len(dec.index) != 0 {
				t.Fatal("final close retained or fabricated an incomplete transaction")
			}
		})
	}
}

func TestH2PipeFirstFragmentMetadata(t *testing.T) {
	for _, base := range []uint32{100, 0xfffffff0} {
		for _, step := range []int{1, 5, 9, 17, 128} {
			dec := newH2DecPipe(ProtoHTTP2).(*h2DecPipe)
			var request, response bytes.Buffer
			request.WriteString(http2.ClientPreface)
			rq := http2.NewFramer(&request, nil)
			if err := rq.WriteSettings(); err != nil {
				t.Fatal(err)
			}
			reqStart := request.Len()
			block := h2Headers(hpack.HeaderField{Name: ":method", Value: "GET"}, hpack.HeaderField{Name: ":path", Value: "/split"})
			cut := len(block) / 2
			if err := rq.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndStream: true, BlockFragment: block[:cut]}); err != nil {
				t.Fatal(err)
			}
			if err := rq.WriteContinuation(1, true, block[cut:]); err != nil {
				t.Fatal(err)
			}
			rs := http2.NewFramer(&response, nil)
			if err := rs.WriteSettings(); err != nil {
				t.Fatal(err)
			}
			respStart := response.Len()
			if err := rs.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndStream: true, EndHeaders: true, BlockFragment: h2Headers(hpack.HeaderField{Name: ":status", Value: "200"})}); err != nil {
				t.Fatal(err)
			}
			feed := func(direction comm.NICDirection, wire []byte, start uint32, stamp uint64) {
				for at := 0; at < len(wire); at += step {
					data := comm.NetwrkData{Payload: wire[at:min(at+step, len(wire))], TCPSeq: start + uint32(at),
						Thread: [2]uint64{stamp + uint64(at), 77}, TS: stamp + uint64(at) + 1, TSTail: stamp + uint64(at) + 2}
					dec.Decode(direction, &data, int64(stamp)+int64(at)+3, nil)
					data.Thread = [2]uint64{} // a pooled event may be cleared immediately
				}
			}
			feed(comm.NICDEgress, request.Bytes(), base, 1000)
			feed(comm.NICDIngress, response.Bytes(), base+10000, 10000)
			got := dec.Export(false)
			if len(got) != 1 {
				t.Fatalf("base=%x split=%d transactions=%d", base, step, len(got))
			}
			rqAt, rsAt := reqStart/step*step, respStart/step*step
			meta := got[0].Meta
			if meta.ReqTCPSeq != base+uint32(reqStart) || meta.RespTCPSeq != base+10000+uint32(respStart) ||
				meta.Threads[0] != [2]uint64{1000 + uint64(rqAt), 77} || meta.Threads[1] != [2]uint64{10000 + uint64(rsAt), 77} ||
				got[0].Time != 1000+int64(rqAt)+3 {
				t.Fatalf("base=%x split=%d origin metadata changed: %+v", base, step, got[0])
			}
		}
	}
}
