//go:build linux
// +build linux

package l4log

import (
	"bytes"
	"strconv"
	"testing"
)

func TestHTTPLogNewElemHonorsLimit(t *testing.T) {
	h := &HTTPLog{elemLimit: 1}

	first := h.newElem()
	if first == nil {
		t.Fatal("first http elem was not created")
	}
	if second := h.newElem(); second != nil {
		t.Fatal("second http elem was created after limit was reached")
	}

	first.hFinished = true
	second := h.newElem()
	if second == nil {
		t.Fatal("second http elem was not created after finished elem cleanup")
	}
	if len(h.elems) != 1 || h.elems[0] != second {
		t.Fatalf("unexpected http elem state: %+v", h.elems)
	}
}

func TestHTTPElemLimitEnv(t *testing.T) {
	t.Setenv(httpElemLimitEnv, "bad")
	if got := httpElemLimit(); got != defaultHTTPElemLimit {
		t.Fatalf("invalid env limit = %d, want %d", got, defaultHTTPElemLimit)
	}

	t.Setenv(httpElemLimitEnv, strconv.Itoa(maxHTTPElemLimit+1))
	if got := httpElemLimit(); got != maxHTTPElemLimit {
		t.Fatalf("clamped env limit = %d, want %d", got, maxHTTPElemLimit)
	}
}

func TestHTTPBytewiseHeaderUsesConstantAccounting(t *testing.T) {
	header := []byte("GET /bytewise HTTP/1.1\r\nHost: example.test\r\nX-Header: a-header-longer-than-the-former-64-packet-limit\r\n\r\n")
	var h HTTPLog
	for i := range header {
		if err := h.Handle(nil, directionTX, header[i:i+1], 1, &PktTCPHdr{Seq: 100 + uint32(i), TS: int64(i + 1)}, nil, 0, 1); err != nil {
			t.Fatal(err)
		}
	}
	if h.disabled || len(h.elems) != 1 || h.elems[0].txBytes != int64(len(header)) || h.elems[0].txPkts != int64(len(header)) {
		t.Fatalf("bytewise header lost: disabled=%v elems=%+v", h.disabled, h.elems)
	}
	if h.txState.header.pending != nil || h.txState.message.pending.bytes != 0 {
		t.Fatal("completed header retained accounting or payload")
	}
}

func TestHTTPHeaderWithLargeBody(t *testing.T) {
	for _, split := range []int{0, 7, 43} {
		a := httpHeaderAssembler{maxPending: 16 << 10}
		header := []byte("POST /upload HTTP/1.1\r\nHost: example.com\r\nContent-Length: 60000\r\n\r\n")
		payload := append(append([]byte(nil), header...), bytes.Repeat([]byte("x"), 60000)...)
		if split != 0 {
			if events := a.Feed(streamDelivery{Payload: payload[:split], Seq: 10, TS: 1}); len(events) != 0 {
				t.Fatal("partial header produced an event")
			}
		}
		events := a.Feed(streamDelivery{Payload: payload[split:], Seq: 10 + uint32(split), TS: 1})
		if len(events) != 1 || events[0].path != "/upload" || events[0].seq != 10 {
			t.Fatalf("split %d: valid header was lost: %+v", split, events)
		}
		if cap(a.pending) != 0 || a.active {
			t.Fatalf("completed header retained storage: cap=%d", cap(a.pending))
		}
	}
}

func TestHTTPOversizedHeaderDoesNotRetainBody(t *testing.T) {
	a := httpHeaderAssembler{maxPending: 128}
	payload := append([]byte("GET / HTTP/1.1\r\nLong: "), bytes.Repeat([]byte("x"), 60000)...)
	if events := a.Feed(streamDelivery{Payload: payload}); len(events) != 0 || cap(a.pending) != 0 {
		t.Fatalf("oversized header retained storage: events=%d cap=%d", len(events), cap(a.pending))
	}
}
