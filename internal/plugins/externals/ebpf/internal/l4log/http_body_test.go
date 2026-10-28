//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"bufio"
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestHTTPMessageBodyBoundaries(t *testing.T) {
	fake := "GET /fake HTTP/1.1\r\nHost: example.test\r\n\r\n"
	next := "GET /real HTTP/1.1\r\nHost: example.test\r\n\r\n"
	fixed := fmt.Sprintf("POST /upload HTTP/1.1\r\nHost: example.test\r\nContent-Length: %d\r\n\r\n%s", len(fake), fake)
	chunked := fmt.Sprintf("POST /upload HTTP/1.1\r\nHost: example.test\r\nTransfer-Encoding: chunked\r\n\r\n%x;extension=value\r\n%s\r\n0\r\nX-Trailer: value\r\n\r\n", len(fake), fake)
	for _, message := range []string{fixed, chunked} {
		wire := []byte(message + next)
		// Every two-way split exercises headers, chunk-size/CRLF boundaries,
		// trailers, and body/header coalescing without relying on packet size.
		for split := 0; split <= len(wire); split++ {
			var a httpHeaderAssembler
			events := a.Feed(streamDelivery{Seq: 100, TS: 1, Payload: wire[:split]})
			events = append(events, a.Feed(streamDelivery{Seq: 100 + uint32(split), TS: 2, Payload: wire[split:]})...)
			if len(events) != 2 || events[0].path != "/upload" || events[1].path != "/real" || events[1].seq != 100+uint32(len(message)) || a.failed {
				t.Fatalf("chunked=%v split=%d: %+v failed=%v", strings.Contains(message, "chunked"), split, events, a.failed)
			}
			if a.active || cap(a.pending) != 0 || a.body.mode != httpBodyHeader {
				t.Fatalf("completed messages retained framing: %+v", a)
			}
		}
		// Also split every byte, which two-piece tests do not exercise.
		var a httpHeaderAssembler
		var events []httpParsedEvent
		for i := range wire {
			events = append(events, a.Feed(streamDelivery{Seq: 100 + uint32(i), TS: 1, Payload: wire[i : i+1]})...)
		}
		if len(events) != 2 || events[1].path != "/real" || a.failed {
			t.Fatalf("bytewise framing: %+v failed=%v", events, a.failed)
		}
	}
}

func TestHTTPResponseBodyBoundaries(t *testing.T) {
	body := "HTTP/1.1 599 Fake\r\nContent-Length: 0\r\n\r\n"
	for _, tc := range []struct {
		name, method, response string
	}{
		{"head", "HEAD", "HTTP/1.1 200 OK\r\nContent-Length: 1234\r\n\r\n"},
		{"no-content", "GET", "HTTP/1.1 204 No Content\r\n\r\n"},
		{"not-modified", "GET", "HTTP/1.1 304 Not Modified\r\nContent-Length: 1234\r\n\r\n"},
		{"interim", "GET", "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"},
		{"fixed", "GET", fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)},
		{"chunked", "GET", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n4\r\nbody\r\n0\r\n\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var h HTTPLog
			requests := []byte(tc.method + " /first HTTP/1.1\r\nHost: example.test\r\n\r\nGET /second HTTP/1.1\r\nHost: example.test\r\n\r\n")
			h.feedEvents(directionTX, &PktTCPHdr{Seq: 100, TS: 1}, requests)
			responses := []byte(tc.response + "HTTP/1.1 201 Created\r\nContent-Length: 0\r\n\r\n")
			var events []httpParsedEvent
			for i := range responses {
				events = append(events, h.feedEvents(directionRX, &PktTCPHdr{Seq: 200 + uint32(i), TS: 2}, responses[i:i+1])...)
			}
			want := 2
			if tc.name == "interim" {
				want = 3
			}
			if len(events) != want || events[len(events)-1].status != 201 || h.disabled || len(h.requests) != 0 {
				t.Fatalf("events=%+v disabled=%v methods=%v", events, h.disabled, h.requests)
			}
		})
	}
}

func TestHTTPCloseDelimitedBodyAndUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name, method, response string
		upgrade                bool
	}{
		{"close-body", "GET", "HTTP/1.1 200 OK\r\n\r\n", false},
		{"switching", "GET", "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", true},
		{"connect", "CONNECT", "HTTP/1.1 200 Connection Established\r\n\r\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var h HTTPLog
			target := "/first"
			if tc.method == "CONNECT" {
				target = "example.test:443"
			}
			h.feedEvents(directionTX, &PktTCPHdr{Seq: 100, TS: 1}, []byte(tc.method+" "+target+" HTTP/1.1\r\nHost: example.test\r\n\r\n"))
			wire := []byte(tc.response + "HTTP/1.1 599 Body\r\nContent-Length: 0\r\n\r\n")
			events := h.feedEvents(directionRX, &PktTCPHdr{Seq: 200, TS: 2}, wire)
			if len(events) != 1 || h.disabled != tc.upgrade {
				t.Fatalf("events=%+v disabled=%v", events, h.disabled)
			}
		})
	}
}

func TestHTTPInvalidFramingDoesNotResyncInsideBody(t *testing.T) {
	for _, first := range []string{
		"POST /bad HTTP/1.1\r\nHost: example.test\r\nContent-Length: 1\r\nContent-Length: 2\r\n\r\n",
		"POST /bad HTTP/1.1\r\nHost: example.test\r\nTransfer-Encoding: invalid\r\n\r\n",
		"POST /bad HTTP/1.1\r\nHost: example.test\r\nTransfer-Encoding: chunked\r\n\r\ninvalid\r\n",
	} {
		var a httpHeaderAssembler
		a.Feed(streamDelivery{Seq: 100, Payload: []byte(first)})
		if !a.failed {
			t.Fatal("malformed message did not invalidate framing")
		}
		events := a.Feed(streamDelivery{Seq: 100 + uint32(len(first)), Payload: []byte("GET /fake HTTP/1.1\r\nHost: example.test\r\n\r\n")})
		if len(events) != 0 {
			t.Fatal("failed framing guessed a new message boundary")
		}
	}
}

func TestHTTPLargeBodyDoesNotRetainPayload(t *testing.T) {
	var a httpHeaderAssembler
	header := []byte("POST /upload HTTP/1.1\r\nHost: example.test\r\nContent-Length: 1048576\r\n\r\n")
	if len(a.Feed(streamDelivery{Seq: 100, Payload: header})) != 1 {
		t.Fatal("request not parsed")
	}
	chunk := bytes.Repeat([]byte("x"), 4096)
	seq := uint32(100 + len(header))
	for i := 0; i < 256; i++ {
		if got := a.Feed(streamDelivery{Seq: seq, Payload: chunk}); len(got) != 0 || cap(a.pending) != 0 {
			t.Fatal("body retained or parsed as headers")
		}
		seq += uint32(len(chunk))
	}
	if a.body.mode != httpBodyHeader {
		t.Fatal("body did not finish at Content-Length")
	}
}

func TestHTTPGapCrossingBodyDoesNotCreateRequest(t *testing.T) {
	var h HTTPLog
	header := []byte("POST /upload HTTP/1.1\r\nHost: example.test\r\nContent-Length: 1000\r\n\r\n")
	h.feedEvents(directionTX, &PktTCPHdr{Seq: 100, TS: 1}, header)
	events := h.feedEvents(directionTX, &PktTCPHdr{Seq: 100 + uint32(len(header)) + 65537, TS: 2}, []byte("GET /fake HTTP/1.1\r\nHost: example.test\r\n\r\n"))
	if len(events) != 0 || !h.disabled || h.flow != nil || len(h.requests) != 0 {
		t.Fatal("known TCP gap reused HTTP framing state")
	}
}

func BenchmarkHTTPFramingWithBody(b *testing.B) {
	body := []byte("GET /fake HTTP/1.1\r\nHost: example.test\r\n\r\n")
	header := []byte(fmt.Sprintf("POST /upload HTTP/1.1\r\nHost: example.test\r\nContent-Length: %d\r\n\r\n", len(body)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		var a httpHeaderAssembler
		a.Feed(streamDelivery{Seq: 100, Payload: header})
		a.Feed(streamDelivery{Seq: 100 + uint32(len(header)), Payload: body})
	}
}

func TestHTTPFramingMatchesNetHTTP(t *testing.T) {
	for _, request := range []bool{false, true} {
		for _, method := range []string{"GET", "HEAD", "CONNECT"} {
			for _, cl := range []string{"", "0", "123", "\t123\t", "01", "+1", "-1", "1t", "1\\", "9223372036854775808", "1\r\nContent-Length: 2", "1\r\nContent-Length: 1"} {
				for _, te := range []string{"", "chunked", "\tchunked\t", "Chunked", "chunkedt", "gzip", "chunked\r\nTransfer-Encoding: chunked"} {
					for _, version := range []string{"HTTP/1.0", "HTTP/1.1"} {
						line := version + " 200 OK\r\n"
						if request {
							line = "POST /upload " + version + "\r\n"
						}
						header := line + "Host: example.test\r\n"
						if cl != "" {
							header += "Content-Length: " + cl + "\r\n"
						}
						if te != "" {
							header += "Transfer-Encoding: " + te + "\r\n"
						}
						checkHTTPFramingOracle(t, []byte(header+"\r\n"), request, method)
					}
				}
			}
		}
	}
}

func FuzzHTTPFramingMatchesNetHTTP(f *testing.F) {
	for _, seed := range []string{"Content-Length: 12\r\n", "Transfer-Encoding: chunked\r\n", "Content-Length: 1t\r\n", "Content-Length:\t12\t\r\n", "X-Value: a\r\n folded\r\n"} {
		f.Add(seed, true)
		f.Add(seed, false)
	}
	f.Fuzz(func(t *testing.T, fields string, request bool) {
		if len(fields) > 16<<10 {
			return
		}
		line := "HTTP/1.1 200 OK\r\n"
		if request {
			line = "POST /upload HTTP/1.1\r\n"
		}
		checkHTTPFramingOracle(t, []byte(line+"Host: example.test\r\n"+fields+"\r\n"), request, "GET")
	})
}

func checkHTTPFramingOracle(t *testing.T, header []byte, request bool, method string) {
	t.Helper()
	// The assembler calls framing only on a complete header block.
	if !bytes.HasSuffix(header, []byte("\r\n\r\n")) {
		return
	}
	// Bytes after an earlier terminator are not part of that header block.
	if at := bytes.Index(header, []byte("\r\n\r\n")); at >= 0 {
		header = header[:at+4]
	}
	got, upgraded, ok := parseHTTPBodyFraming(header, request, method)
	reader := bufio.NewReader(bytes.NewReader(header))
	var length int64
	var chunked bool
	var expectedUpgrade bool
	var err error
	if request {
		var req *http.Request
		req, err = http.ReadRequest(reader)
		if err == nil {
			length, chunked = req.ContentLength, len(req.TransferEncoding) > 0
		}
	} else {
		var resp *http.Response
		resp, err = http.ReadResponse(reader, &http.Request{Method: method})
		if err == nil {
			length, chunked = resp.ContentLength, len(resp.TransferEncoding) > 0
			expectedUpgrade = resp.StatusCode == 101 || (method == "CONNECT" && resp.StatusCode >= 200 && resp.StatusCode < 300)
			if expectedUpgrade || method == "HEAD" || resp.StatusCode < 200 || resp.StatusCode == 204 || resp.StatusCode == 304 {
				length, chunked = 0, false
			}
		}
	}
	if ok != (err == nil) {
		t.Fatalf("framing accepted=%v oracle err=%v header=%q", ok, err, header)
	}
	if !ok {
		return
	}
	mode, remaining := uint8(httpBodyHeader), int64(0)
	switch {
	case chunked:
		mode = httpBodyChunkLine
	case length > 0:
		mode, remaining = httpBodyFixed, length
	case !request && length < 0:
		mode = httpBodyClose
	}
	if got.mode != mode || got.remaining != remaining || upgraded != expectedUpgrade {
		t.Fatalf("header=%q method=%s got=%+v upgrade=%v expected mode=%d remaining=%d upgrade=%v",
			header, method, got, upgraded, mode, remaining, expectedUpgrade)
	}
}

func BenchmarkHTTPFixedBodySkip(b *testing.B) {
	payload := bytes.Repeat([]byte("x"), 4096)
	body := httpBodyFraming{mode: httpBodyFixed, remaining: int64(b.N) * int64(len(payload))}
	var pending []byte
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		body.consume(payload, &pending)
	}
}

func TestHTTPKnownBodyGapPreservesNextMessage(t *testing.T) {
	const bodySize, missing = 100000, 65537
	fake := "GET /fake HTTP/1.1\r\nHost: example.test\r\n\r\n"
	next := "GET /real HTTP/1.1\r\nHost: example.test\r\n\r\n"
	for _, chunked := range []bool{false, true} {
		var h HTTPLog
		header := fmt.Sprintf("POST /upload HTTP/1.1\r\nHost: example.test\r\nContent-Length: %d\r\n\r\n", bodySize)
		if chunked {
			header = fmt.Sprintf("POST /upload HTTP/1.1\r\nHost: example.test\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n", bodySize)
		}
		events := h.feedEvents(directionTX, &PktTCPHdr{Seq: 100, TS: 1}, []byte(header))
		if len(events) != 1 || events[0].path != "/upload" {
			t.Fatal("initial request not parsed")
		}
		seq := uint32(100 + len(header) + missing)
		// The first observed bytes after the gap look like a request but are
		// still inside a body whose boundary was established before the gap.
		if got := h.feedEvents(directionTX, &PktTCPHdr{Seq: seq, TS: 2}, []byte(fake)); len(got) != 0 || h.disabled {
			t.Fatalf("chunked=%v body gap did not recover safely: %+v", chunked, got)
		}
		seq += uint32(len(fake))
		tail := strings.Repeat("x", bodySize-missing-len(fake))
		if chunked {
			tail += "\r\n0\r\n\r\n"
		}
		got := h.feedEvents(directionTX, &PktTCPHdr{Seq: seq, TS: 3}, []byte(tail+next))
		if len(got) != 1 || got[0].path != "/real" || h.disabled {
			t.Fatalf("chunked=%v next message lost after known body gap: %+v", chunked, got)
		}
	}
}

func TestHTTPGapAtBodyEndPreservesBoundary(t *testing.T) {
	const missing = 65537
	for _, chunked := range []bool{false, true} {
		var h HTTPLog
		header := fmt.Sprintf("POST /upload HTTP/1.1\r\nHost: example.test\r\nContent-Length: %d\r\n\r\n", missing)
		tail := "GET /real HTTP/1.1\r\nHost: example.test\r\n\r\n"
		if chunked {
			header = fmt.Sprintf("POST /upload HTTP/1.1\r\nHost: example.test\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n", missing)
			tail = "\r\n0\r\n\r\n" + tail
		}
		h.feedEvents(directionTX, &PktTCPHdr{Seq: 100, TS: 1}, []byte(header))
		got := h.feedEvents(directionTX, &PktTCPHdr{Seq: 100 + uint32(len(header)) + missing, TS: 2}, []byte(tail))
		if len(got) != 1 || got[0].path != "/real" || h.disabled {
			t.Fatalf("chunked=%v body boundary lost: %+v", chunked, got)
		}
	}
}

func TestHTTPGapInChunkControlStopsParsing(t *testing.T) {
	for _, suffix := range []string{"", "4\r\ndata", "0\r\nX-Trailer: partial"} {
		var h HTTPLog
		first := "POST /upload HTTP/1.1\r\nHost: example.test\r\nTransfer-Encoding: chunked\r\n\r\n" + suffix
		h.feedEvents(directionTX, &PktTCPHdr{Seq: 100, TS: 1}, []byte(first))
		got := h.feedEvents(directionTX, &PktTCPHdr{Seq: 100 + uint32(len(first)) + 65537, TS: 2}, []byte("GET /fake HTTP/1.1\r\nHost: example.test\r\n\r\n"))
		if len(got) != 0 || !h.disabled {
			t.Fatalf("chunk control %q incorrectly recovered: %+v", suffix, got)
		}
	}
}
