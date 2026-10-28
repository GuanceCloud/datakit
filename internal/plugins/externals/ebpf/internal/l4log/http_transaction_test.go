//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

func TestTransactionHTTPPipelinePairsResponses(t *testing.T) {
	var h HTTPLog
	seq := map[int8]uint32{directionTX: 100, directionRX: 1000}
	push := func(dir int8, text string, ts int64) {
		t.Helper()
		if err := h.Handle(nil, dir, []byte(text), int64(len(text)), &PktTCPHdr{Seq: seq[dir], TS: ts}, nil, 0, 1); err != nil {
			t.Fatal(err)
		}
		seq[dir] += uint32(len(text))
	}
	push(directionTX, "GET /first HTTP/1.1\r\nHost: example.test\r\n\r\n", 100)
	push(directionTX, "GET /second HTTP/1.1\r\nHost: example.test\r\n\r\n", 200)
	push(directionRX, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", 300)
	push(directionRX, "HTTP/1.1 201 Created\r\nContent-Length: 0\r\n\r\n", 400)
	got := map[string]int{}
	for _, elem := range h.elems {
		got[elem.Path] = elem.StatusCode
		t.Logf("path=%s status=%d request_bytes=%d response_bytes=%d", elem.Path, elem.StatusCode, elem.txBytes, elem.rxBytes)
	}
	if got["/first"] != 200 || got["/second"] != 201 {
		t.Fatalf("FIFO responses misattributed: %v", got)
	}
}

func TestTransactionHTTPKeepaliveSplitRequestOwnership(t *testing.T) {
	var h HTTPLog
	seq := map[int8]uint32{directionTX: 100, directionRX: 1000}
	push := func(dir int8, text string, ts int64) {
		t.Helper()
		if err := h.Handle(nil, dir, []byte(text), int64(len(text)), &PktTCPHdr{Seq: seq[dir], TS: ts}, nil, 0, 1); err != nil {
			t.Fatal(err)
		}
		seq[dir] += uint32(len(text))
	}
	first := "GET /first HTTP/1.1\r\nHost: example.test\r\n\r\n"
	second := "GET /second HTTP/1.1\r\nHost: example.test\r\n\r\n"
	push(directionTX, first, 100)
	push(directionRX, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", 200)
	push(directionTX, second[:7], 300)
	push(directionTX, second[7:], 400)
	if len(h.elems) != 2 {
		t.Fatalf("expected two requests, got %d", len(h.elems))
	}
	a, b := h.elems[0], h.elems[1]
	t.Logf("first_bytes=%d expected=%d second_bytes=%d expected=%d second_start=%d expected=300", a.txBytes, len(first), b.txBytes, len(second), b.txFirstByteTS)
	if a.txBytes != int64(len(first)) || b.txBytes != int64(len(second)) || b.txFirstByteTS != 300 {
		t.Fatal("split keepalive request bytes/time charged to previous transaction")
	}
}

type transactionH2Writer struct {
	headers bytes.Buffer
	encoder *hpack.Encoder
	wire    bytes.Buffer
}

func newTransactionH2Writer() *transactionH2Writer {
	w := &transactionH2Writer{}
	w.encoder = hpack.NewEncoder(&w.headers)
	return w
}
func (w *transactionH2Writer) request(t *testing.T, stream uint32) []byte {
	t.Helper()
	w.headers.Reset()
	for _, field := range []hpack.HeaderField{{Name: ":method", Value: "GET"}, {Name: ":scheme", Value: "http"}, {Name: ":authority", Value: "example.test"}, {Name: ":path", Value: "/request"}} {
		if err := w.encoder.WriteField(field); err != nil {
			t.Fatal(err)
		}
	}
	w.wire.Reset()
	if err := http2.NewFramer(&w.wire, nil).WriteHeaders(http2.HeadersFrameParam{StreamID: stream, EndHeaders: true, EndStream: true, BlockFragment: w.headers.Bytes()}); err != nil {
		t.Fatal(err)
	}
	return append([]byte(nil), w.wire.Bytes()...)
}
func transactionH2Settings(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := http2.NewFramer(&b, nil).WriteSettings(); err != nil {
		t.Fatal(err)
	}
	return append([]byte(http2.ClientPreface), b.Bytes()...)
}

func TestTransactionHTTP2ResetReleasesStreamCapacity(t *testing.T) {
	w := newTransactionH2Writer()
	h := NewH2Log()
	seq := uint32(100)
	send := func(payload []byte) {
		h.Handle(directionTX, payload, int64(len(payload)), &PktTCPHdr{Seq: seq, TS: 100}, nil, 0, 1)
		seq += uint32(len(payload))
	}
	send(transactionH2Settings(t))
	for i := 0; i < defaultHTTP2StreamLimit; i++ {
		stream := uint32(2*i + 1)
		send(w.request(t, stream))
		var b bytes.Buffer
		if err := http2.NewFramer(&b, nil).WriteRSTStream(stream, http2.ErrCodeCancel); err != nil {
			t.Fatal(err)
		}
		send(b.Bytes())
	}
	closed := 0
	for _, elem := range h.elems {
		if elem.hFinished {
			closed++
		}
	}
	stream := uint32(defaultHTTP2StreamLimit*2 + 1)
	send(w.request(t, stream))
	found := false
	for _, elem := range h.elems {
		if elem.StreamID == stream {
			found = true
		}
	}
	t.Logf("canceled=%d retained=%d marked_finished=%d next_request_captured=%v decoder_failed=%v", defaultHTTP2StreamLimit, len(h.elems), closed, found, h.h2dec.failed)
	if !found {
		t.Fatal("closed RST streams exhausted capacity and blocked healthy later request")
	}
}

func TestTransactionHTTP2TCPSequenceTracksHeaderStart(t *testing.T) {
	for _, split := range []int{0, 5} {
		t.Run(fmt.Sprint(split), func(t *testing.T) {
			w := newTransactionH2Writer()
			h := NewH2Log()
			prefix := transactionH2Settings(t)
			frame := w.request(t, 1)
			expected := uint32(100 + len(prefix))
			if split == 0 {
				all := append(prefix, frame...)
				h.Handle(directionTX, all, int64(len(all)), &PktTCPHdr{Seq: 100, TS: 100}, nil, 0, 1)
			} else {
				first := append(prefix, frame[:split]...)
				h.Handle(directionTX, first, int64(len(first)), &PktTCPHdr{Seq: 100, TS: 100}, nil, 0, 1)
				h.Handle(directionTX, frame[split:], int64(len(frame)-split), &PktTCPHdr{Seq: expected + uint32(split), TS: 200}, nil, 0, 1)
			}
			if len(h.elems) != 1 {
				t.Fatalf("request missing: %d", len(h.elems))
			}
			t.Logf("split=%d req_seq=%d expected=%d", split, h.elems[0].reqSeq, expected)
			if h.elems[0].reqSeq != expected {
				t.Fatal("exported req_seq/l7_traceid depend on packet split/preface")
			}
		})
	}
}

func TestTransactionHTTP2CompletedStreamsReuseCapacity(t *testing.T) {
	w := newTransactionH2Writer()
	h := NewH2Log()
	h.streamLimit = 2
	tx, rx := uint32(100), uint32(1000)
	send := func(dir int8, payload []byte) {
		seq := &tx
		if dir == directionRX {
			seq = &rx
		}
		h.Handle(dir, payload, int64(len(payload)), &PktTCPHdr{Seq: *seq, TS: 100}, nil, 0, 1)
		*seq += uint32(len(payload))
	}
	send(directionTX, transactionH2Settings(t))
	var settings bytes.Buffer
	if err := http2.NewFramer(&settings, nil).WriteSettings(); err != nil {
		t.Fatal(err)
	}
	send(directionRX, settings.Bytes())
	for _, stream := range []uint32{1, 3} {
		send(directionTX, w.request(t, stream))
		var response bytes.Buffer
		// HPACK static index 8 is :status=200.
		if err := http2.NewFramer(&response, nil).WriteHeaders(http2.HeadersFrameParam{StreamID: stream, EndHeaders: true, EndStream: true, BlockFragment: []byte{0x88}}); err != nil {
			t.Fatal(err)
		}
		send(directionRX, response.Bytes())
	}
	send(directionTX, w.request(t, 5))
	found := false
	for _, elem := range h.elems {
		if elem.StreamID == 5 {
			found = true
		}
	}
	if !found || h.h2dec.failed {
		t.Fatal("completed-stream control did not reuse capacity")
	}
	t.Logf("completed-stream control: next_request_captured=%v retained=%d", found, len(h.elems))
}

func TestTransactionHTTP2PriorityDoesNotConsumeRequestCapacity(t *testing.T) {
	w := newTransactionH2Writer()
	h := NewH2Log()
	seq := uint32(100)
	send := func(payload []byte) {
		h.Handle(directionTX, payload, int64(len(payload)), &PktTCPHdr{Seq: seq, TS: 100}, nil, 0, 1)
		seq += uint32(len(payload))
	}
	send(transactionH2Settings(t))
	for i := 0; i < defaultHTTP2StreamLimit; i++ {
		var priority bytes.Buffer
		if err := http2.NewFramer(&priority, nil).WritePriority(uint32(i*2+1), http2.PriorityParam{Weight: 16}); err != nil {
			t.Fatal(err)
		}
		send(priority.Bytes())
	}
	stream := uint32(defaultHTTP2StreamLimit*2 + 1)
	send(w.request(t, stream))
	found := false
	for _, elem := range h.elems {
		if elem.StreamID == stream {
			found = true
		}
	}
	t.Logf("idle_priority_frames=%d retained=%d actual_request_captured=%v", defaultHTTP2StreamLimit, len(h.elems), found)
	if !found {
		t.Fatal("idle PRIORITY frames filled request capacity without opening a request")
	}
}

// Each captured byte is credited by the framing boundary, even when two
// messages share a packet or the next header starts in a prior transaction's
// last packet. Cover every two-part boundary in both transport directions.
func TestHTTPTransactionAccountingAcrossAllSplits(t *testing.T) {
	requests := []string{
		"POST /first HTTP/1.1\r\nHost: example.test\r\nContent-Length: 4\r\n\r\ndata",
		"HEAD /second HTTP/1.1\r\nHost: example.test\r\n\r\n",
	}
	responses := []string{
		"HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n4\r\nbody\r\n0\r\nX-End: yes\r\n\r\n",
		"HTTP/1.1 201 Created\r\nContent-Length: 500\r\n\r\n",
	}
	tx, rx := requests[0]+requests[1], responses[0]+responses[1]
	for _, requestDirection := range []int8{directionTX, directionRX} {
		for split := 0; split <= max(len(tx), len(rx)); split++ {
			var h HTTPLog
			sendSplit := func(direction int8, wire string, base uint32) {
				at := min(split, len(wire))
				for i, part := range []string{wire[:at], wire[at:]} {
					if len(part) == 0 {
						continue
					}
					offset := 0
					if i == 1 {
						offset = at
					}
					if err := h.Handle(nil, direction, []byte(part), int64(len(part)), &PktTCPHdr{Seq: base + uint32(offset), TS: int64(i + 1)}, nil, 0, int64(i+1)); err != nil {
						t.Fatal(err)
					}
				}
			}
			sendSplit(requestDirection, tx, 100)
			responseDirection := directionRX
			if requestDirection == directionRX {
				responseDirection = directionTX
			}
			sendSplit(responseDirection, rx, 1000)
			if h.disabled || len(h.elems) != 2 || len(h.requests) != 0 {
				t.Fatalf("direction=%d split=%d disabled=%v elems=%d pending=%d", requestDirection, split, h.disabled, len(h.elems), len(h.requests))
			}
			for i, elem := range h.elems {
				requestBytes, responseBytes := elem.txBytes, elem.rxBytes
				if requestDirection == directionRX {
					requestBytes, responseBytes = responseBytes, requestBytes
				}
				requestPackets, responsePackets := elem.txPkts, elem.rxPkts
				if requestDirection == directionRX {
					requestPackets, responsePackets = responsePackets, requestPackets
				}
				requestStart, responseStart := 0, 0
				if i == 1 {
					requestStart, responseStart = len(requests[0]), len(responses[0])
				}
				wantRequestPackets, wantResponsePackets := int64(1), int64(1)
				if split > requestStart && split < requestStart+len(requests[i]) {
					wantRequestPackets++
				}
				if split > responseStart && split < responseStart+len(responses[i]) {
					wantResponsePackets++
				}
				if requestPackets != wantRequestPackets || responsePackets != wantResponsePackets {
					t.Fatalf("split=%d transaction=%d request_packets=%d/%d response_packets=%d/%d", split, i, requestPackets, wantRequestPackets, responsePackets, wantResponsePackets)
				}
				if requestBytes != int64(len(requests[i])) || responseBytes != int64(len(responses[i])) || !elem.hFinished || elem.StatusCode != 200+i {
					t.Fatalf("direction=%d split=%d transaction=%d request=%d response=%d state=%+v", requestDirection, split, i, requestBytes, responseBytes, elem)
				}
			}
			if h.elems[1].reqSeq != 100+uint32(len(requests[0])) || h.elems[1].respSeq != 1000+uint32(len(responses[0])) {
				t.Fatal("coalesced transactions lost their true starting sequences")
			}
		}
	}
}

func TestHTTPSnapshotRetainsEveryOwnedTransaction(t *testing.T) {
	old := enableNetlog
	enableNetlog = true
	defer func() { enableNetlog = old }()
	key, v, conns := transactionSnapshotContext()
	req := []byte("GET /first HTTP/1.1\r\nHost: example.test\r\n\r\nGET /second HTTP/1.1\r\nHost: example.test\r\n\r\n")
	if err := v.httpInfo.Handle(nil, directionTX, req, int64(len(req)), &PktTCPHdr{Seq: 100, TS: 1}, nil, 0, 1); err != nil {
		t.Fatal(err)
	}
	first, second := v.httpInfo.elems[0], v.httpInfo.elems[1]
	snapshot := conns.detachNetworkLog(key, v, false, 100, nil)
	if len(snapshot.http) != 0 || len(v.httpInfo.elems) != 2 {
		t.Fatal("snapshot detached a transaction still owned by the parser")
	}
	resp := []byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	if err := v.httpInfo.Handle(nil, directionRX, resp, int64(len(resp)), &PktTCPHdr{Seq: 1000, TS: 2}, nil, 0, 2); err != nil {
		t.Fatal(err)
	}
	snapshot = conns.detachNetworkLog(key, v, false, 100, nil)
	if len(snapshot.http) != 1 || snapshot.http[0] != first || len(v.httpInfo.elems) != 1 || v.httpInfo.elems[0] != second {
		t.Fatal("snapshot did not partition completed and active transactions")
	}
	before := *first
	if err := v.httpInfo.Handle(nil, directionRX, resp, int64(len(resp)), &PktTCPHdr{Seq: 1000 + uint32(len(resp)), TS: 3}, nil, 0, 3); err != nil {
		t.Fatal(err)
	}
	if first.rxBytes != before.rxBytes || first.StatusCode != before.StatusCode || first.rxLastByteTS != before.rxLastByteTS {
		t.Fatal("decoder mutated a detached record")
	}
	snapshot = conns.detachNetworkLog(key, v, false, 100, nil)
	if len(snapshot.http) != 1 || snapshot.http[0] != second || len(v.httpInfo.elems) != 0 || len(v.httpInfo.requests) != 0 {
		t.Fatal("second transaction was omitted or retained after completion")
	}
	if len(conns.detachNetworkLog(key, v, false, 100, nil).http) != 0 {
		t.Fatal("transaction exported twice")
	}
}

func TestHTTPEarlyResponseRetainsUploadingOwner(t *testing.T) {
	old := enableNetlog
	enableNetlog = true
	defer func() { enableNetlog = old }()
	key, v, conns := transactionSnapshotContext()
	request := []byte("POST /upload HTTP/1.1\r\nHost: example.test\r\nContent-Length: 8\r\n\r\n")
	if err := v.httpInfo.Handle(nil, directionTX, request, int64(len(request)), &PktTCPHdr{Seq: 100, TS: 1}, nil, 0, 1); err != nil {
		t.Fatal(err)
	}
	elem := v.httpInfo.elems[0]
	response := []byte("HTTP/1.1 413 Too Large\r\nContent-Length: 0\r\n\r\n")
	if err := v.httpInfo.Handle(nil, directionRX, response, int64(len(response)), &PktTCPHdr{Seq: 1000, TS: 2}, nil, 0, 2); err != nil {
		t.Fatal(err)
	}
	if elem.hFinished || len(conns.detachNetworkLog(key, v, false, 100, nil).http) != 0 {
		t.Fatal("response detached a still-uploading transaction")
	}
	if err := v.httpInfo.Handle(nil, directionTX, []byte("12345678"), 8, &PktTCPHdr{Seq: 100 + uint32(len(request)), TS: 3}, nil, 0, 3); err != nil {
		t.Fatal(err)
	}
	if !elem.hFinished || elem.txBytes != int64(len(request)+8) || elem.txPkts != 2 {
		t.Fatal("late request body lost transaction ownership")
	}
	if len(conns.detachNetworkLog(key, v, false, 100, nil).http) != 1 {
		t.Fatal("completed upload not released")
	}
}

func TestHTTPCloseDelimitedFINWaitsForPrecedingBytes(t *testing.T) {
	var h HTTPLog
	h.feedEvents(directionTX, &PktTCPHdr{Seq: 100, TS: 1}, []byte("GET / HTTP/1.1\r\nHost: example.test\r\n\r\n"))
	response := []byte("HTTP/1.1 200 OK\r\n\r\nbody")
	h.feedEvents(directionRX, &PktTCPHdr{Seq: 1000, TS: 2}, response[:len(response)-4])
	h.feedEvents(directionRX, &PktTCPHdr{Seq: 1000 + uint32(len(response)), TS: 3, Flags: TCPFIN}, nil)
	if h.elems[0].hFinished {
		t.Fatal("out-of-order FIN ended an incomplete body")
	}
	h.feedEvents(directionRX, &PktTCPHdr{Seq: 1000 + uint32(len(response)-4), TS: 4}, response[len(response)-4:])
	if !h.elems[0].hFinished || h.elems[0].rxBytes != int64(len(response)) || len(h.requests) != 0 {
		t.Fatal("ordered closure did not release the body owner")
	}
}

func TestHTTP2HalfClosedStreamRetainsUpload(t *testing.T) {
	h := NewH2Log()
	w := newTransactionH2Writer()
	tx := transactionH2Settings(t)
	request := w.request(t, 1)
	request[4] &^= byte(http2.FlagHeadersEndStream)
	tx = append(tx, request...)
	h.Handle(directionTX, tx, int64(len(tx)), &PktTCPHdr{Seq: 100, TS: 1}, nil, 0, 1)
	var response bytes.Buffer
	if err := http2.NewFramer(&response, nil).WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndHeaders: true, EndStream: true, BlockFragment: []byte{0x88}}); err != nil {
		t.Fatal(err)
	}
	h.Handle(directionRX, response.Bytes(), int64(response.Len()), &PktTCPHdr{Seq: 1000, TS: 2}, nil, 0, 2)
	if len(h.active) != 1 || h.elems[0].hFinished {
		t.Fatal("half-closed response retired the uploading stream")
	}
	var data bytes.Buffer
	if err := http2.NewFramer(&data, nil).WriteData(1, true, []byte("upload")); err != nil {
		t.Fatal(err)
	}
	h.Handle(directionTX, data.Bytes(), int64(data.Len()), &PktTCPHdr{Seq: 100 + uint32(len(tx)), TS: 3}, nil, 0, 3)
	if len(h.active) != 0 || !h.elems[0].hFinished || h.elems[0].txBytes != int64(len(request)+data.Len()) {
		t.Fatal("upload END_STREAM did not finish accounting")
	}
}

func TestHTTP2RetiredStreamCannotReappearAfterSnapshot(t *testing.T) {
	old := enableNetlog
	enableNetlog = true
	defer func() { enableNetlog = old }()
	key, v, conns := transactionSnapshotContext()
	v.http2Info = NewH2Log()
	h := v.http2Info
	h.streamLimit = 64
	w := newTransactionH2Writer()
	seq := uint32(100)
	send := func(payload []byte) {
		h.Handle(directionTX, payload, int64(len(payload)), &PktTCPHdr{Seq: seq, TS: int64(seq)}, nil, 0, 1)
		seq += uint32(len(payload))
	}
	send(transactionH2Settings(t))
	var emitted int
	var expectedBytes, observedBytes int64
	const transactions = 4096
	for i := 0; i < transactions; i++ {
		id := uint32(2*i + 1)
		request := w.request(t, id)
		var reset bytes.Buffer
		if err := http2.NewFramer(&reset, nil).WriteRSTStream(id, http2.ErrCodeCancel); err != nil {
			t.Fatal(err)
		}
		send(request)
		send(reset.Bytes())
		expectedBytes += int64(len(request) + reset.Len())
		if (i+1)%32 == 0 {
			snapshot := conns.detachNetworkLog(key, v, false, 100, nil)
			emitted += len(snapshot.http2)
			for _, elem := range snapshot.http2 {
				observedBytes += elem.txBytes
			}
			if points := snapshot.points(nil, conns.nsUID); len(points) != len(snapshot.http2) {
				t.Fatalf("snapshot encoded %d/%d records", len(points), len(snapshot.http2))
			}
			// Late control, DATA and even HEADERS cannot reacquire a closed ID.
			send(reset.Bytes())
			var data bytes.Buffer
			if err := http2.NewFramer(&data, nil).WriteData(id, true, nil); err != nil {
				t.Fatal(err)
			}
			send(data.Bytes())
			send(w.request(t, id))
			if len(h.active) != 0 || len(h.elems) != 0 {
				t.Fatal("late frame resurrected a detached stream")
			}
		}
	}
	if emitted != transactions || observedBytes != expectedBytes || h.h2dec.failed {
		t.Fatalf("transactions=%d/%d bytes=%d/%d failed=%v", emitted, transactions, observedBytes, expectedBytes, h.h2dec.failed)
	}
	t.Logf("canceled_and_encoded=%d wire_bytes=%d active=%d retained=%d", emitted, observedBytes, len(h.active), len(h.elems))
}

func TestHTTP2ContinuationAndPrefaceProvenance(t *testing.T) {
	w := newTransactionH2Writer()
	request := w.request(t, 1)
	block := request[9:]
	var frames bytes.Buffer
	f := http2.NewFramer(&frames, nil)
	at := len(block) / 2
	if err := f.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndStream: true, BlockFragment: block[:at]}); err != nil {
		t.Fatal(err)
	}
	if err := f.WriteContinuation(1, true, block[at:]); err != nil {
		t.Fatal(err)
	}
	prefix := transactionH2Settings(t)
	wire := append(prefix, frames.Bytes()...)
	for split := 1; split < len(wire); split++ {
		h := NewH2Log()
		h.Handle(directionTX, wire[:split], int64(split), &PktTCPHdr{Seq: 100, TS: 10}, nil, 0, 1)
		h.Handle(directionTX, wire[split:], int64(len(wire)-split), &PktTCPHdr{Seq: 100 + uint32(split), TS: 20}, nil, 0, 2)
		if h.h2dec.failed || len(h.elems) != 1 {
			t.Fatalf("split=%d decode failed", split)
		}
		elem := h.elems[0]
		wantTS := int64(10)
		if split <= len(prefix) {
			wantTS = 20
		}
		if elem.reqSeq != 100+uint32(len(prefix)) || elem.txFirstByteTS != wantTS || elem.txBytes != int64(frames.Len()) {
			t.Fatalf("split=%d seq=%d ts=%d bytes=%d", split, elem.reqSeq, elem.txFirstByteTS, elem.txBytes)
		}
	}
}

func TestReorderedDeliveryPreservesPacketOriginAndFIN(t *testing.T) {
	flow := newTCPFlowTracker(8, 65536)
	flow.Push(directionTX, 100, TCPSYN, nil, 1, 1)
	late := flow.Push(directionTX, 104, TCPFIN, []byte("def"), 2, 2)
	if !late.Buffered || late.Closed {
		t.Fatal("FIN consumed across a gap")
	}
	got := flow.Push(directionTX, 101, 0, []byte("abc"), 3, 3)
	gotDeliveries := slices.Collect(got.deliveries)
	if !got.Closed || len(gotDeliveries) != 2 {
		t.Fatal("buffered FIN not consumed in order")
	}
	last := gotDeliveries[1]
	if last.Seq != 104 || last.PacketSeq != 104 || last.TS != 2 || last.ChunkID != 2 || string(last.Payload) != "def" {
		t.Fatalf("origin replaced by gap-filling packet: %+v", last)
	}
}

func TestHTTPOrphanInformationalResponseDoesNotAllocateTransaction(t *testing.T) {
	var h HTTPLog
	h.feedEvents(directionRX, &PktTCPHdr{Seq: 1000, TS: 1}, []byte("HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"))
	if len(h.elems) != 1 || !h.elems[0].hFinished || h.elems[0].StatusCode != 200 || h.elems[0].rxBytes != 38 {
		t.Fatalf("informational response created a permanently active orphan: %+v", h.elems)
	}
}

func TestHTTP2TCPResetWithoutPayloadReleasesAllOwners(t *testing.T) {
	h := NewH2Log()
	w := newTransactionH2Writer()
	wire := transactionH2Settings(t)
	wire = append(wire, w.request(t, 1)...)
	h.Handle(directionTX, wire, int64(len(wire)), &PktTCPHdr{Seq: 100, TS: 1}, nil, 0, 1)
	h.Handle(directionRX, nil, 0, &PktTCPHdr{Seq: 1000, TS: 2, Flags: TCPRST}, nil, 0, 2)
	if len(h.active) != 0 || !h.elems[0].hFinished || !h.h2dec.failed || h.flow != nil || h.h2dec.BufferedBytes() != 0 {
		t.Fatal("empty TCP reset retained decoder ownership or buffers")
	}
}

func transactionSnapshotContext() (*PMeta, *PValue, *TCPConns) {
	key := &PMeta{SrcIP: "10.0.0.1", DstIP: "10.0.0.2", SrcPort: 43210, DstPort: 8080}
	value := &PValue{httpInfo: &HTTPLog{}, http2Info: NewH2Log(), sMACEQ: true, tcpInfo: TCPLog{direction: directionOutgoing, l7proto: L7ProtoHTTP}}
	conns := &TCPConns{ifaceNameMAC: [2]string{"eth0", "aa:bb:cc:dd:ee:ff"}, nsUID: "42", hostNetwork: true}
	return key, value, conns
}

func TestHTTP2ConcurrentStreamsFinishInAnyOrder(t *testing.T) {
	h := NewH2Log()
	w := newTransactionH2Writer()
	prefix := transactionH2Settings(t)
	h.Handle(directionTX, prefix, int64(len(prefix)), &PktTCPHdr{Seq: 100, TS: 1}, nil, 0, 1)
	tx, rx := uint32(100+len(prefix)), uint32(1000)
	const streams = 128
	for i := 0; i < streams; i++ {
		request := w.request(t, uint32(2*i+1))
		h.Handle(directionTX, request, int64(len(request)), &PktTCPHdr{Seq: tx, TS: int64(i + 2)}, nil, 0, 1)
		tx += uint32(len(request))
	}
	for i := streams - 1; i >= 0; i-- {
		var response bytes.Buffer
		if err := http2.NewFramer(&response, nil).WriteHeaders(http2.HeadersFrameParam{StreamID: uint32(2*i + 1), EndHeaders: true, EndStream: true, BlockFragment: []byte{0x88}}); err != nil {
			t.Fatal(err)
		}
		h.Handle(directionRX, response.Bytes(), int64(response.Len()), &PktTCPHdr{Seq: rx, TS: int64(2*streams - i)}, nil, 0, 2)
		rx += uint32(response.Len())
	}
	if h.h2dec.failed || len(h.elems) != streams || len(h.active) != 0 {
		t.Fatal("out-of-order responses lost or retained active streams")
	}
	for _, elem := range h.elems {
		if elem.StatusCode != 200 || elem.rxBytes != 10 || !elem.hFinished {
			t.Fatalf("stream=%d did not complete: %+v", elem.StreamID, elem)
		}
	}
}

func TestHTTP2DecoderOwnsOnlyIncompleteBytes(t *testing.T) {
	w := newTransactionH2Writer()
	first := w.request(t, 1)
	second := w.request(t, 3)
	decoder := NewH2Dec()
	got, err := decoder.DecodePacket(true, streamDelivery{Payload: first, Seq: 100, TS: 1, ChunkID: 1})
	if err != nil || len(got.Fr) != 1 {
		t.Fatalf("first frame: %v", err)
	}
	header := got.Fr[0].(*H2HeaderFrame)
	clear(first)
	got, err = decoder.DecodePacket(true, streamDelivery{Payload: second[:5], Seq: 200, TS: 2, ChunkID: 2})
	if err != nil || len(got.Fr) != 0 {
		t.Fatalf("split frame: %v", err)
	}
	clear(second[:5]) // producer recycles the original packet after decoding
	got, err = decoder.DecodePacket(true, streamDelivery{Payload: second[5:], Seq: 205, TS: 3, ChunkID: 3})
	if err != nil || len(got.Fr) != 1 || got.Fr[0].Position().Seq != 200 {
		t.Fatalf("pending frame did not own its bytes: %v", err)
	}
	for _, field := range header.Headers {
		if field.Name == ":path" && field.Value != "/request" {
			t.Fatal("exported header aliases the caller's input or reused framer buffer")
		}
	}
	if decoder.pending[0] != nil || decoder.headerBlock[0] != nil {
		t.Fatal("complete frame retained packet data")
	}
}

func TestHTTPResponseOnlyLogUsesObservedTime(t *testing.T) {
	for _, direction := range []int8{directionTX, directionRX} {
		key, v, conns := transactionSnapshotContext()
		response := []byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
		if err := v.httpInfo.Handle(nil, direction, response, int64(len(response)), &PktTCPHdr{Seq: 1000, TS: 200}, nil, 0, 1); err != nil {
			t.Fatal(err)
		}
		elem := v.httpInfo.elems[0]
		_, ts, ok, err := buildHTTPLog(key, v, elem, nil, nil, conns.nsUID, nil)
		if err != nil || !ok || ts != 200 || elem.reqSeq != 0 || elem.Method != "" {
			t.Fatal("response-only log invented request data or used timestamp zero")
		}
	}
	h := NewH2Log()
	preface := transactionH2Settings(t)
	h.Handle(directionTX, preface, int64(len(preface)), &PktTCPHdr{Seq: 100, TS: 1}, nil, 0, 1)
	var response bytes.Buffer
	if err := http2.NewFramer(&response, nil).WriteHeaders(http2.HeadersFrameParam{StreamID: 1, EndHeaders: true, EndStream: true, BlockFragment: []byte{0x88}}); err != nil {
		t.Fatal(err)
	}
	h.Handle(directionRX, response.Bytes(), int64(response.Len()), &PktTCPHdr{Seq: 1000, TS: 200}, nil, 0, 2)
	elem := h.elems[0]
	_, ts, ok, err := buildH2Log(nil, nil, elem, nil, nil, "", nil)
	if err != nil || !ok || ts != 200 || elem.reqSeq != 0 || elem.Method != "" {
		t.Fatal("HTTP/2 response-only log invented request data or used timestamp zero")
	}
}
