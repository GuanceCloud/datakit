//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"bufio"
	"bytes"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/net/http/httpguts"
)

const (
	httpBodyHeader = iota
	httpBodyFixed
	httpBodyChunkLine
	httpBodyChunk
	httpBodyChunkCRLF
	httpBodyTrailers
	httpBodyClose
)

type httpBodyFraming struct {
	remaining int64
	trailers  uint16
	mode      uint8
}

type httpFramingReader struct {
	source bytes.Reader
	reader bufio.Reader
}

var httpFramingReaders = sync.Pool{New: func() any { return &httpFramingReader{} }}

// Parse only a complete bounded header. net/http supplies the same framing
// rules used by the trace decoder, including duplicate Content-Length checks.
// Bodies returned by ReadRequest/ReadResponse never own a socket here and are
// deliberately not read or closed (Close could try to drain a captured body).
func parseHTTPBodyFraming(header []byte, request bool, method string) (body httpBodyFraming, upgraded, ok bool) {
	if body, upgraded, complete := simpleHTTPBodyFraming(header, request, method); complete {
		return body, upgraded, true
	}
	parser := httpFramingReaders.Get().(*httpFramingReader)
	parser.source.Reset(header)
	parser.reader.Reset(&parser.source)
	defer func() {
		parser.source.Reset(nil)
		parser.reader.Reset(&parser.source)
		httpFramingReaders.Put(parser)
	}()

	var length int64
	var chunked bool
	if request {
		req, err := http.ReadRequest(&parser.reader)
		if err != nil {
			return body, false, false
		}
		length = req.ContentLength
		chunked = len(req.TransferEncoding) != 0
	} else {
		resp, err := http.ReadResponse(&parser.reader, &http.Request{Method: method})
		if err != nil {
			return body, false, false
		}
		length = resp.ContentLength
		chunked = len(resp.TransferEncoding) != 0
		upgraded = resp.StatusCode == http.StatusSwitchingProtocols ||
			(method == http.MethodConnect && resp.StatusCode >= 200 && resp.StatusCode < 300)
		if upgraded || method == http.MethodHead || resp.StatusCode < 200 ||
			resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified {
			length, chunked = 0, false
		}
	}
	return httpBodyMode(length, chunked, request), upgraded, true
}

// Common HTTP/1.1 headers need only framing fields. Any syntax outside this
// strict subset falls back to net/http rather than guessing a body boundary.
func simpleHTTPBodyFraming(header []byte, request bool, method string) (body httpBodyFraming, upgraded, complete bool) {
	line, next, ok := nextHTTPLine(header, 0)
	if !ok {
		return body, false, false
	}
	status := 0
	if request {
		if !bytes.HasSuffix(line, []byte(" HTTP/1.1")) {
			return body, false, false
		}
	} else {
		if !bytes.HasPrefix(line, []byte("HTTP/1.1 ")) || len(line) < 12 || (len(line) > 12 && line[12] != ' ') {
			return body, false, false
		}
		for _, ch := range line[9:12] {
			if ch < '0' || ch > '9' {
				return body, false, false
			}
			status = status*10 + int(ch-'0')
		}
	}

	length := int64(-1)
	var contentLength []byte
	chunked, hostSeen := false, false
	for next < len(header) {
		line, next, ok = nextHTTPLine(header, next)
		if !ok {
			return body, false, false
		}
		if len(line) == 0 {
			break
		}
		colon := bytes.IndexByte(line, ':')
		if colon <= 0 {
			return body, false, false
		}
		name, value := line[:colon], bytes.Trim(line[colon+1:], " \t")
		if !httpguts.ValidHeaderFieldName(string(name)) || !httpguts.ValidHeaderFieldValue(string(value)) {
			return body, false, false
		}
		switch {
		case bytes.EqualFold(name, []byte("content-length")):
			if len(value) == 0 || (contentLength != nil && !bytes.Equal(contentLength, value)) {
				return body, false, false
			}
			parsed, err := strconv.ParseUint(string(value), 10, 63)
			if err != nil {
				return body, false, false
			}
			length, contentLength = int64(parsed), value
		case bytes.EqualFold(name, []byte("transfer-encoding")):
			if chunked || !bytes.EqualFold(value, []byte("chunked")) {
				return body, false, false
			}
			chunked = true
		case request && bytes.EqualFold(name, []byte("host")):
			if hostSeen {
				return body, false, false
			}
			hostSeen = true
		}
	}
	if request && length < 0 {
		length = 0
	}
	if !request {
		upgraded = status == http.StatusSwitchingProtocols ||
			(method == http.MethodConnect && status >= 200 && status < 300)
		if upgraded || method == http.MethodHead || status < 200 ||
			status == http.StatusNoContent || status == http.StatusNotModified {
			length, chunked = 0, false
		}
	}
	return httpBodyMode(length, chunked, request), upgraded, true
}

func httpBodyMode(length int64, chunked, request bool) (body httpBodyFraming) {
	switch {
	case chunked:
		body.mode = httpBodyChunkLine
	case length > 0:
		body.mode, body.remaining = httpBodyFixed, length
	case !request && length < 0:
		body.mode = httpBodyClose
	}
	return body
}

// Skip body bytes in place. Only incomplete chunk delimiters and trailer lines
// use the header assembler\'s scratch buffer; body data never grows connection state.
func (b *httpBodyFraming) consume(payload []byte, pending *[]byte) (int, bool) {
	switch b.mode {
	case httpBodyClose:
		return len(payload), true
	case httpBodyFixed, httpBodyChunk:
		n := min(int64(len(payload)), b.remaining)
		b.remaining -= n
		if b.remaining == 0 {
			if b.mode == httpBodyChunk {
				b.mode = httpBodyChunkCRLF
			} else {
				b.mode = httpBodyHeader
			}
		}
		return int(n), true
	}

	for i, ch := range payload {
		*pending = append(*pending, ch)
		if len(*pending) > 16<<10 {
			return i + 1, false
		}
		if b.mode == httpBodyChunkCRLF {
			if len(*pending) == 2 {
				if !bytes.Equal(*pending, []byte("\r\n")) {
					return i + 1, false
				}
				*pending = nil
				b.mode = httpBodyChunkLine
				return i + 1, true
			}
			continue
		}
		if !bytes.HasSuffix(*pending, []byte("\r\n")) {
			continue
		}
		line := (*pending)[:len(*pending)-2]
		switch b.mode {
		case httpBodyChunkLine:
			size, _, _ := strings.Cut(string(line), ";")
			remaining, err := strconv.ParseUint(size, 16, 63)
			if err != nil {
				return i + 1, false
			}
			b.remaining = int64(remaining)
			if remaining == 0 {
				b.mode = httpBodyTrailers
			} else {
				b.mode = httpBodyChunk
			}
		case httpBodyTrailers:
			if int(b.trailers)+len(*pending) > 16<<10 {
				return i + 1, false
			}
			b.trailers += uint16(len(*pending))
			if len(line) == 0 {
				*pending = nil
				*b = httpBodyFraming{}
				return i + 1, true
			}
			if bytes.IndexByte(line, ':') <= 0 {
				return i + 1, false
			}
		default:
			return i + 1, false
		}
		*pending = nil
		return i + 1, true
	}
	return len(payload), true
}

// Only a previously framed body can absorb missing bytes. Crossing a header,
// chunk-size line, delimiter or trailer would lose the next message boundary.
func (b *httpBodyFraming) recoverGap(missing uint32) bool {
	if missing == 0 {
		return false
	}
	if b.mode == httpBodyClose {
		return true
	}
	if (b.mode != httpBodyFixed && b.mode != httpBodyChunk) || int64(missing) > b.remaining {
		return false
	}
	b.remaining -= int64(missing)
	if b.remaining == 0 {
		if b.mode == httpBodyChunk {
			b.mode = httpBodyChunkCRLF
		} else {
			b.mode = httpBodyHeader
		}
	}
	return true
}
