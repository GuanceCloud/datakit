//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package protodec

import (
	"bufio"
	"bytes"
	"sync"
)

type httpHeaderReader struct {
	source bytes.Reader
	reader bufio.Reader
}

var httpHeaderReaders = sync.Pool{New: func() any { return &httpHeaderReader{} }}

func borrowHTTPHeaderReader(header []byte) *httpHeaderReader {
	r := httpHeaderReaders.Get().(*httpHeaderReader)
	r.source.Reset(header)
	r.reader.Reset(&r.source)
	return r
}

func releaseHTTPHeaderReader(r *httpHeaderReader) {
	// Neither the pooled reader nor its source retains the caller's event bytes.
	r.source.Reset(nil)
	r.reader.Reset(&r.source)
	httpHeaderReaders.Put(r)
}

// Completed headers can borrow event bytes until beginMessage returns. Partial
// headers own their copy and search only the new bytes plus a three-byte boundary.
func collectHTTPHeader(s *httpStream, payload []byte) (consumed int, complete, oversized bool) {
	remaining := httpHeaderLimit - len(s.header)
	if remaining < 0 {
		return 0, false, true
	}
	probe := payload[:min(len(payload), remaining+1)]
	if len(s.header) > 0 {
		var boundary [6]byte
		previous := min(len(s.header), 3)
		fresh := min(len(probe), 3)
		copy(boundary[:], s.header[len(s.header)-previous:])
		copy(boundary[previous:], probe[:fresh])
		if at := bytes.Index(boundary[:previous+fresh], []byte("\r\n\r\n")); at >= 0 {
			consumed = at + 4 - previous
		}
	}
	if consumed == 0 {
		if at := bytes.Index(probe, []byte("\r\n\r\n")); at >= 0 {
			consumed = at + 4
		}
	}
	if consumed > 0 {
		if consumed > remaining {
			return 0, false, true
		}
		if len(s.header) == 0 {
			s.header = payload[:consumed:consumed]
		} else {
			s.header = append(s.header, payload[:consumed]...)
		}
		return consumed, true, false
	}
	if len(payload) > remaining {
		return 0, false, true
	}
	s.header = append(s.header, payload...)
	return len(payload), false, false
}
