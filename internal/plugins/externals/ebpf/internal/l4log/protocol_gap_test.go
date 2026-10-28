//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"bytes"
	"fmt"
	"testing"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

func TestHTTPBodyDoesNotCreateRequest(t *testing.T) {
	var h HTTPLog
	body := []byte("GET /fake HTTP/1.1\r\nHost: example.test\r\n\r\n")
	head := []byte(fmt.Sprintf("POST /upload HTTP/1.1\r\nHost: example.test\r\nContent-Length: %d\r\n\r\n", len(body)))
	if err := h.Handle(nil, directionTX, head, int64(len(head)), &PktTCPHdr{Seq: 100, TS: 100}, nil, 0, 1); err != nil {
		t.Fatal(err)
	}
	if err := h.Handle(nil, directionTX, body, int64(len(body)), &PktTCPHdr{Seq: 100 + uint32(len(head)), TS: 200}, nil, 0, 1); err != nil {
		t.Fatal(err)
	}
	if len(h.elems) != 1 {
		t.Fatalf("expected only the POST, got %d requests", len(h.elems))
	}
	for _, e := range h.elems {
		t.Logf("method=%s path=%s state=%d finished=%t", e.Method, e.Path, e.hState, e.hFinished)
		if e.Path == "/fake" {
			t.Error("HTTP message body became a separate request")
		}
	}
}
func TestHTTP2GapDoesNotReuseHPACK(t *testing.T) {
	var compressed, wire bytes.Buffer
	enc := hpack.NewEncoder(&compressed)
	frame := func(stream uint32, path string) []byte {
		compressed.Reset()
		wire.Reset()
		for _, f := range []hpack.HeaderField{{Name: ":method", Value: "GET"}, {Name: ":scheme", Value: "http"}, {Name: ":authority", Value: "example.test", Sensitive: true}, {Name: ":path", Value: path}} {
			if err := enc.WriteField(f); err != nil {
				t.Fatal(err)
			}
		}
		fr := http2.NewFramer(&wire, nil)
		if err := fr.WriteHeaders(http2.HeadersFrameParam{StreamID: stream, EndHeaders: true, EndStream: true, BlockFragment: compressed.Bytes()}); err != nil {
			t.Fatal(err)
		}
		return append([]byte(nil), wire.Bytes()...)
	}
	h := NewH2Log()
	first := append([]byte(http2.ClientPreface), frame(1, "/old")...)
	base := uint32(100)
	h.Handle(directionTX, first, int64(len(first)), &PktTCPHdr{Seq: base, TS: 100}, nil, 0, 1)
	_ = frame(3, "/new") // This missing header changes the peer's dynamic table.
	next := frame(5, "/new")
	base += uint32(len(first)) + 65537
	h.Handle(directionTX, next, int64(len(next)), &PktTCPHdr{Seq: base, TS: 200}, nil, 0, 1)
	if !h.h2dec.failed || h.h2dec.BufferedBytes() != 0 || h.h2dec.hpackTxDec != nil || h.flow != nil {
		t.Fatal("TCP gap did not invalidate and release compression state")
	}
	if len(h.elems) != 1 {
		t.Fatalf("expected only pre-gap stream, got %d", len(h.elems))
	}
	h.Handle(directionTX, next, int64(len(next)), &PktTCPHdr{Seq: base + uint32(len(next)), TS: 300}, nil, 0, 1)
	for _, e := range h.elems {
		t.Logf("stream=%d path=%q", e.StreamID, e.Path)
		if e.StreamID == 5 && e.Path != "/new" {
			t.Errorf("known TCP gap reused stale HPACK: expected /new, got %q", e.Path)
		}
	}
}
