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

func TestHTTPLogDropsPendingPacketsAtLimit(t *testing.T) {
	h := &HTTPLog{}
	ln := &PktTCPHdr{Seq: 100, TS: 1}

	if err := h.Handle(nil, directionTX, []byte("GET /"), 5, ln, nil, 0, 1); err != nil {
		t.Fatalf("first handle failed: %v", err)
	}
	if got := len(h.txState.pendingPackets); got != 1 {
		t.Fatalf("pending packets = %d, want 1", got)
	}
	h.txState.maxPendingPackets = 1

	ln.Seq += 5
	if err := h.Handle(nil, directionTX, []byte("x"), 1, ln, nil, 0, 2); err != nil {
		t.Fatalf("second handle failed: %v", err)
	}
	if len(h.txState.pendingPackets) != 0 || h.txState.header.active {
		t.Fatalf("expected pending HTTP state to be dropped, got packets=%d active=%v",
			len(h.txState.pendingPackets), h.txState.header.active)
	}
}

func TestHTTPPendingPacketLimitEnv(t *testing.T) {
	t.Setenv(httpPendingPacketLimitEnv, "bad")
	if got := httpPendingPacketLimit(); got != defaultHTTPPendingPackets {
		t.Fatalf("invalid pending packet limit = %d, want %d", got, defaultHTTPPendingPackets)
	}

	t.Setenv(httpPendingPacketLimitEnv, strconv.Itoa(maxHTTPPendingPackets+1))
	if got := httpPendingPacketLimit(); got != maxHTTPPendingPackets {
		t.Fatalf("clamped pending packet limit = %d, want %d", got, maxHTTPPendingPackets)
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
