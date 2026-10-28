//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"bytes"
	"testing"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

func TestNetlogPushDoesNotBlockNormalRequests(t *testing.T) {
	h := NewH2Log()
	h.completionBudget = &l7CompletionBudget{}
	request := newTransactionH2Writer()
	var block, wire bytes.Buffer
	encoder := hpack.NewEncoder(&block)
	seq := map[int8]uint32{directionTX: 100, directionRX: 10000}
	send := func(dir int8, payload []byte) {
		h.Handle(dir, payload, int64(len(payload)), &PktTCPHdr{Seq: seq[dir], TS: 1}, nil, 0, 1)
		seq[dir] += uint32(len(payload))
	}
	send(directionTX, transactionH2Settings(t))
	send(directionTX, request.request(t, 1))
	for i := 0; i < defaultHTTP2StreamLimit-1; i++ {
		id := uint32(2*i + 2)
		block.Reset()
		wire.Reset()
		for _, f := range []hpack.HeaderField{{Name: ":method", Value: "GET"}, {Name: ":scheme", Value: "http"}, {Name: ":authority", Value: "review.test"}, {Name: ":path", Value: "/push"}} {
			if err := encoder.WriteField(f); err != nil {
				t.Fatal(err)
			}
		}
		if err := http2.NewFramer(&wire, nil).WritePushPromise(http2.PushPromiseParam{StreamID: 1, PromiseID: id, EndHeaders: true, BlockFragment: block.Bytes()}); err != nil {
			t.Fatal(err)
		}
		send(directionRX, wire.Bytes())
		block.Reset()
		wire.Reset()
		if err := encoder.WriteField(hpack.HeaderField{Name: ":status", Value: "200"}); err != nil {
			t.Fatal(err)
		}
		if err := http2.NewFramer(&wire, nil).WriteHeaders(http2.HeadersFrameParam{StreamID: id, EndHeaders: true, EndStream: true, BlockFragment: block.Bytes()}); err != nil {
			t.Fatal(err)
		}
		send(directionRX, wire.Bytes())
	}
	send(directionTX, request.request(t, 3))
	t.Logf("completed_pushes=%d retained=%d healthy_stream_created=%v", defaultHTTP2StreamLimit-1, len(h.active), h.findStream(3) != nil)
	if h.h2dec.failed {
		t.Fatal("invalid fixture")
	}
	if len(h.active) != 2 || h.findStream(3) == nil {
		t.Fatal("completed push responses occupy normal netlog stream capacity")
	}
}

func TestNetlogEarlyTerminalAndResponseOrder(t *testing.T) {
	for _, requestDir := range []int8{directionTX, directionRX} {
		h := NewH2Log()
		h.completionBudget = &l7CompletionBudget{}
		h.streamLimit = 2
		peer := directionRX
		if requestDir == directionRX {
			peer = directionTX
		}
		request, response := newTransactionH2Writer(), newTransactionH2Writer()
		seq := map[int8]uint32{directionTX: 100, directionRX: 10000}
		send := func(dir int8, payload []byte) {
			t.Helper()
			h.Handle(dir, payload, int64(len(payload)), &PktTCPHdr{Seq: seq[dir], TS: 1}, nil, 0, 1)
			seq[dir] += uint32(len(payload))
		}
		send(requestDir, transactionH2Settings(t))
		var reset bytes.Buffer
		if err := http2.NewFramer(&reset, nil).WriteRSTStream(3, http2.ErrCodeCancel); err != nil {
			t.Fatal(err)
		}
		send(peer, reset.Bytes())
		send(peer, response.response(t, 3))
		if len(h.elems) != 0 || h.pendingResets != 1 {
			t.Fatal("late response erased terminal")
		}
		send(requestDir, request.request(t, 1))
		send(peer, response.response(t, 1))
		send(requestDir, request.request(t, 3))
		if len(h.active) != 0 || h.pendingResets != 0 || h.h2dec.failed {
			t.Fatal("early reset interfered with lower request or retained capacity")
		}
		send(peer, response.response(t, 7))
		send(requestDir, request.request(t, 5))
		send(peer, response.response(t, 5))
		send(requestDir, request.request(t, 7))
		if len(h.active) != 0 || h.h2dec.failed {
			t.Fatal("response-first ordering lost requests")
		}
		for i := 0; i < defaultHTTP2StreamLimit; i++ {
			id := uint32(9 + 2*i)
			reset.Reset()
			if err := http2.NewFramer(&reset, nil).WriteRSTStream(id, http2.ErrCodeCancel); err != nil {
				t.Fatal(err)
			}
			send(peer, reset.Bytes())
			send(requestDir, request.request(t, id))
		}
		if len(h.active) != 0 || h.pendingResets != 0 || h.h2dec.failed {
			t.Fatal("early cancellations accumulated netlog state")
		}
	}
}

func (w *transactionH2Writer) response(t *testing.T, id uint32) []byte {
	t.Helper()
	w.headers.Reset()
	w.wire.Reset()
	if err := w.encoder.WriteField(hpack.HeaderField{Name: ":status", Value: "200"}); err != nil {
		t.Fatal(err)
	}
	if err := http2.NewFramer(&w.wire, nil).WriteHeaders(http2.HeadersFrameParam{StreamID: id, EndHeaders: true, EndStream: true, BlockFragment: w.headers.Bytes()}); err != nil {
		t.Fatal(err)
	}
	return append([]byte(nil), w.wire.Bytes()...)
}
