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
)

// Vary framing boundaries while keeping the actual wire and stream IDs fixed.
// Server SETTINGS may precede a complete client preface; request/response
// ordering within each TCP direction remains causal.
func FuzzHTTP2CaptureFragmentation(f *testing.F) {
	for _, reverse := range []bool{false, true} {
		for _, cuts := range [][]byte{{0}, {4, 0, 23, 8}, {63, 8, 1, 15}} {
			f.Add(cuts, reverse)
		}
	}
	f.Fuzz(func(t *testing.T, cuts []byte, reverse bool) {
		if len(cuts) == 0 || len(cuts) > 64 {
			return
		}
		w := newTransactionH2Writer()
		requests := transactionH2Settings(t)
		requests = append(requests, w.request(t, 1)...)
		var reset bytes.Buffer
		if err := http2.NewFramer(&reset, nil).WriteRSTStream(1, http2.ErrCodeCancel); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, reset.Bytes()...)
		requests = append(requests, w.request(t, 3)...)
		requests = append(requests, w.request(t, 5)...)
		var replies, settings bytes.Buffer
		framer := http2.NewFramer(&replies, nil)
		for _, id := range []uint32{3, 5} {
			block := byte(0x88) // static HPACK :status 200
			if err := framer.WriteHeaders(http2.HeadersFrameParam{StreamID: id, EndHeaders: true, EndStream: true, BlockFragment: []byte{block}}); err != nil {
				t.Fatal(err)
			}
		}
		if err := http2.NewFramer(&settings, nil).WriteSettings(); err != nil {
			t.Fatal(err)
		}
		requestDirection, responseDirection := directionTX, directionRX
		if reverse {
			requestDirection, responseDirection = responseDirection, requestDirection
		}
		run := func(fragmented bool) *HTTP2Log {
			h := NewH2Log()
			push := func(direction int8, wire []byte, seq uint32) {
				if h.ShouldHandle(direction, wire, 0) {
					h.Handle(direction, wire, int64(len(wire)), &PktTCPHdr{Seq: seq, TS: int64(seq)}, nil, 0, 1)
				}
			}
			feed := func(direction int8, wire []byte, base uint32, interleave bool) {
				for offset, index := 0, 0; offset < len(wire); index++ {
					n := len(wire) - offset
					if fragmented {
						n = min(n, int(cuts[index%len(cuts)]%64)+1)
					}
					push(direction, wire[offset:offset+n], base+uint32(offset))
					offset += n
					if interleave && index == 0 {
						push(responseDirection, settings.Bytes(), 1000)
					}
				}
			}
			feed(requestDirection, requests, 100, true)
			feed(responseDirection, replies.Bytes(), 1000+uint32(settings.Len()), false)
			return h
		}
		oracle, got := run(false), run(true)
		if oracle.h2dec.failed || got.h2dec.failed || len(got.elems) != 3 || len(oracle.elems) != 3 || len(got.active) != 0 {
			t.Fatalf("cuts=%v reverse=%v records=%d active=%d failed=%v", cuts, reverse, len(got.elems), len(got.active), got.h2dec.failed)
		}
		for i, elem := range got.elems {
			want := oracle.elems[i]
			if elem.StreamID != want.StreamID || elem.Direction != want.Direction || elem.reqSeq != want.reqSeq || elem.respSeq != want.respSeq || elem.txBytes != want.txBytes || elem.rxBytes != want.rxBytes || elem.StatusCode != want.StatusCode || !elem.hFinished {
				t.Fatalf("cuts=%v reverse=%v stream=%d got=%+v want=%+v", cuts, reverse, elem.StreamID, elem, want)
			}
		}
	})
}
