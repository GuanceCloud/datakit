//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"encoding/binary"
	"testing"

	"golang.org/x/net/http2"
)

// Exercise the production handlers, not just header parsing. Clearing detached
// records models a reader that keeps up; wire IDs and TCP sequence remain live.
func BenchmarkHTTPTransactionHandle(b *testing.B) {
	for _, split := range []bool{false, true} {
		name := "whole_header"
		if split {
			name = "split_header"
		}
		b.Run(name, func(b *testing.B) {
			var h HTTPLog
			request := []byte("GET /benchmark HTTP/1.1\r\nHost: example.test\r\n\r\n")
			response := []byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
			tx, rx := uint32(100), uint32(1000)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if split {
					if err := h.Handle(nil, directionTX, request[:7], 7, &PktTCPHdr{Seq: tx, TS: int64(i*3 + 1)}, nil, 0, 1); err != nil {
						b.Fatal(err)
					}
					if err := h.Handle(nil, directionTX, request[7:], int64(len(request)-7), &PktTCPHdr{Seq: tx + 7, TS: int64(i*3 + 2)}, nil, 0, 1); err != nil {
						b.Fatal(err)
					}
				} else {
					if err := h.Handle(nil, directionTX, request, int64(len(request)), &PktTCPHdr{Seq: tx, TS: int64(i*3 + 1)}, nil, 0, 1); err != nil {
						b.Fatal(err)
					}
				}
				if err := h.Handle(nil, directionRX, response, int64(len(response)), &PktTCPHdr{Seq: rx, TS: int64(i*3 + 3)}, nil, 0, 1); err != nil {
					b.Fatal(err)
				}
				tx += uint32(len(request))
				rx += uint32(len(response))
				clear(h.elems)
				h.elems = h.elems[:0]
			}
		})
	}
}

func BenchmarkHTTP2TransactionHandle(b *testing.B) {
	h := NewH2Log()
	prefix := []byte(http2.ClientPreface)
	h.Handle(directionTX, prefix, int64(len(prefix)), &PktTCPHdr{Seq: 100, TS: 1}, nil, 0, 1)
	// Static HPACK :method GET, :scheme http and :path /; :status 200.
	request := []byte{0, 0, 3, 1, 5, 0, 0, 0, 1, 0x82, 0x86, 0x84}
	response := []byte{0, 0, 1, 1, 5, 0, 0, 0, 1, 0x88}
	tx, rx := uint32(100+len(prefix)), uint32(1000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := uint32(i*2 + 1)
		binary.BigEndian.PutUint32(request[5:9], id)
		binary.BigEndian.PutUint32(response[5:9], id)
		h.Handle(directionTX, request, int64(len(request)), &PktTCPHdr{Seq: tx, TS: int64(i*2 + 1)}, nil, 0, 1)
		h.Handle(directionRX, response, int64(len(response)), &PktTCPHdr{Seq: rx, TS: int64(i*2 + 2)}, nil, 0, 1)
		tx += uint32(len(request))
		rx += uint32(len(response))
		clear(h.elems)
		h.elems = h.elems[:0]
	}
}
