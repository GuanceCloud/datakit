//go:build linux

package protodec

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/tracing"
)

const (
	httpHeaderLimit   = 32 << 10
	httpPipelineLimit = 128
	httpBodyFixed     = 1
	httpBodyChunkLine = 2
	httpBodyChunk     = 3
	httpBodyChunkCRLF = 4
	httpBodyTrailers  = 5
	httpBodyClose     = 6
)

// A split header only retains message-start metadata, independent of the
// pooled event's lifetime. Connection labels and recovery state are not needed.
type messageStart struct {
	TS, TSTail  uint64
	Thread      [2]uint64
	TCPSeq, PID uint32
}

type httpStream struct {
	header      []byte
	headerReady bool
	headerOwned bool
	first       messageStart
	firstWall   int64
	inf         *httpInfo
	response    bool
	interim     bool
	mode        int
	remaining   int64
}

func elapsed(end, start uint64) int64 {
	if end < start || start == 0 {
		return 0
	}
	return int64(end - start)
}

// Cross-direction syscall completion order is not request/response causality.
// Only displaced responses allocate; ordinary ordered traffic stays on the fast path.
type httpResponseFragment struct {
	data      comm.NetwrkData
	wall      int64
	charge    int
	direction comm.NICDirection
}

const httpDeferredResponseLimit = 128 << 10

func (dec *httpDecPipe) Decode(txRx comm.NICDirection, data *comm.NetwrkData, ts int64, thrTr threadTrace) {
	if data == nil || dec.upgraded {
		return
	}
	if data.Gap {
		dec.invalidate("event_gap")
	}
	if dec.desynced {
		return
	}
	responseSide := (dec.direction == comm.DOut && txRx == comm.NICDIngress) || (dec.direction == comm.DIn && txRx == comm.NICDEgress)
	if responseSide && len(dec.deferredResponses) > 0 {
		dec.deferResponse(txRx, data, ts, data.Payload, data.IOBytes())
	} else {
		payload, total, blocked := dec.decodeStream(txRx, data, ts, thrTr)
		if blocked {
			dec.deferResponse(txRx, data, ts, payload, total)
		}
	}
	dec.drainResponses(thrTr)
}
func (dec *httpDecPipe) deferResponse(direction comm.NICDirection, data *comm.NetwrkData, wall int64, payload []byte, total int) {
	charge := 512 + len(payload)
	if len(dec.deferredResponses)-dec.deferredHead >= httpPipelineLimit || dec.deferredBytes+charge > httpDeferredResponseLimit {
		dec.invalidate("response_reorder_budget")
		return
	}
	if dec.deferredHead > 0 && len(dec.deferredResponses) >= httpPipelineLimit {
		count := copy(dec.deferredResponses, dec.deferredResponses[dec.deferredHead:])
		clear(dec.deferredResponses[count:])
		dec.deferredResponses = dec.deferredResponses[:count]
		dec.deferredHead = 0
	}
	copyData := *data
	copyData.Payload = append([]byte(nil), payload...)
	copyData.TCPSeq += uint32(data.IOBytes() - total)
	copyData.FnCallSize = total
	copyData.CaptureSize = len(copyData.Payload)
	dec.deferredResponses = append(dec.deferredResponses, httpResponseFragment{data: copyData, wall: wall, charge: charge, direction: direction})
	dec.deferredBytes += charge
}
func (dec *httpDecPipe) drainResponses(thrTr threadTrace) {
	for dec.deferredHead < len(dec.deferredResponses) && !dec.desynced && !dec.upgraded {
		head := &dec.deferredResponses[dec.deferredHead]
		payload, total, blocked := dec.decodeStream(head.direction, &head.data, head.wall, thrTr)
		if dec.desynced {
			return
		}
		if dec.upgraded {
			dec.deferredResponses = nil
			dec.deferredBytes, dec.deferredHead = 0, 0
			return
		}
		if blocked {
			head.data.TCPSeq += uint32(head.data.IOBytes() - total)
			head.data.Payload, head.data.FnCallSize, head.data.CaptureSize = payload, total, len(payload)
			return
		}
		dec.deferredBytes -= head.charge
		dec.deferredResponses[dec.deferredHead] = httpResponseFragment{}
		dec.deferredHead++
		if dec.deferredHead == len(dec.deferredResponses) {
			dec.deferredResponses = nil
			dec.deferredHead = 0
		}
	}
}

func (dec *httpDecPipe) decodeStream(txRx comm.NICDirection, data *comm.NetwrkData, ts int64, thrTr threadTrace) ([]byte, int, bool) {
	if data == nil || dec.upgraded {
		return nil, 0, false
	}
	if data.Gap {
		dec.invalidate("event_gap")
	}
	if txRx != comm.NICDIngress && txRx != comm.NICDEgress {
		return nil, 0, false
	}
	i := 0
	if txRx == comm.NICDIngress {
		i = 1
	}
	stream := &dec.streams[i]
	// Lost framing can leave an old response outstanding. A new-looking request
	// cannot prove that its next response belongs to it on this same socket.
	if dec.desynced {
		return nil, 0, false
	}
	payload := data.Payload
	total := data.IOBytes()
	if total < len(payload) {
		payload = payload[:total]
	}
	for total > 0 || (stream.mode == 0 && stream.headerReady) {
		if dec.desynced {
			return nil, 0, false
		}
		if stream.mode == 0 {
			if !stream.headerReady {
				if len(payload) == 0 {
					dec.invalidate("truncated_header")
					return nil, 0, false
				}
				if len(stream.header) == 0 {
					stream.first = messageStart{TS: data.TS, TSTail: data.TSTail, Thread: data.Thread, TCPSeq: data.TCPSeq + uint32(data.IOBytes()-total), PID: data.Conn.Pid}
					stream.firstWall = ts
				}
				consumed, complete, oversized := collectHTTPHeader(stream, payload)
				if oversized {
					dec.invalidate("header_limit")
					return nil, 0, false
				}
				payload = payload[consumed:]
				total -= consumed
				if !complete {
					continue
				}
				stream.headerReady = true
			}
			if !RequestPrefixHTTP.Match(stream.header) && len(dec.requests) == 0 {
				if !ResponsePrefixHTTP.Match(stream.header) {
					dec.invalidate("invalid_header")
					return nil, 0, false
				}
				// Complete headers normally borrow the event's pooled prefix.
				// Waiting outlives Decode, so take ownership exactly once.
				if !stream.headerOwned {
					stream.header = append([]byte(nil), stream.header...)
					stream.headerOwned = true
				}
				// TCP byte positions order each direction, but a reader can
				// complete before the thread that wrote its request returns.
				// Preserve this response until the matching request arrives.
				if dec.direction == comm.DUnknown {
					if txRx == comm.NICDIngress {
						dec.direction = comm.DOut
					} else {
						dec.direction = comm.DIn
					}
				}
				return payload, total, true
			}
			if !dec.beginMessage(stream, txRx, data, thrTr) {
				dec.invalidate("invalid_header")
				return nil, 0, false
			}
			stream.header = nil
			stream.headerReady = false
			stream.headerOwned = false
			if stream.mode == httpBodyFixed && stream.remaining == 0 {
				dec.finishMessage(stream)
			}
			if dec.upgraded {
				return nil, 0, false
			}
			continue
		}
		switch stream.mode {
		case httpBodyFixed, httpBodyChunk, httpBodyClose:
			n := int64(total)
			if stream.mode != httpBodyClose && n > stream.remaining {
				n = stream.remaining
			}
			dec.credit(stream, int(n), data)
			captured := min(int(n), len(payload))
			payload = payload[captured:]
			total -= int(n)
			if stream.mode == httpBodyClose {
				continue
			}
			stream.remaining -= n
			if stream.remaining == 0 {
				if stream.mode == httpBodyChunk {
					stream.mode = httpBodyChunkCRLF
					stream.remaining = 2
				} else {
					dec.finishMessage(stream)
				}
			}
		case httpBodyChunkLine, httpBodyTrailers, httpBodyChunkCRLF:
			if len(payload) == 0 {
				dec.invalidate("truncated_framing")
				return nil, 0, false
			}
			b := payload[0]
			payload = payload[1:]
			total--
			stream.header = append(stream.header, b)
			dec.credit(stream, 1, data)
			if len(stream.header) > httpHeaderLimit {
				dec.invalidate("framing_limit")
				return nil, 0, false
			}
			if stream.mode == httpBodyChunkCRLF {
				stream.remaining--
				if stream.remaining == 0 {
					if !bytes.Equal(stream.header, []byte("\r\n")) {
						dec.invalidate("chunk_delimiter")
						return nil, 0, false
					}
					stream.header = nil
					stream.mode = httpBodyChunkLine
				}
			} else if bytes.HasSuffix(stream.header, []byte("\r\n")) {
				if stream.mode == httpBodyTrailers {
					if len(stream.header) == 2 {
						stream.header = nil
						dec.finishMessage(stream)
					} else {
						stream.header = nil
					}
				} else {
					line := strings.TrimSpace(string(stream.header))
					line, _, _ = strings.Cut(line, ";")
					size, err := strconv.ParseUint(strings.TrimSpace(line), 16, 63)
					if err != nil {
						dec.invalidate("chunk_size")
						return nil, 0, false
					}
					stream.header = nil
					stream.remaining = int64(size)
					if size == 0 {
						stream.mode = httpBodyTrailers
					} else {
						stream.mode = httpBodyChunk
					}
				}
			}
		}
	}
	return nil, 0, false
}

func (dec *httpDecPipe) beginMessage(s *httpStream, txRx comm.NICDirection, last *comm.NetwrkData, thrTr threadTrace) bool {
	parser := borrowHTTPHeaderReader(s.header)
	defer releaseHTTPHeaderReader(parser)
	reader := &parser.reader
	request := RequestPrefixHTTP.Match(s.header)
	var contentLength int64
	var chunked bool
	if request {
		if len(dec.requests) >= httpPipelineLimit {
			return false
		}
		req, err := http.ReadRequest(reader)
		if err != nil {
			return false
		}
		inf := &httpInfo{method: ownedHTTPMethod(req.Method), path: FindHTTPURI(s.header), host: normalizeHTTPHost(req.Host), ts: s.firstWall}
		inf.meta.Threads[0] = s.first.Thread
		inf.meta.ReqTCPSeq = s.first.TCPSeq
		inf.ktime[0], inf.ktime[1] = s.first.TSTail, last.TSTail
		inf.dur[0] = s.first.TS
		inf.meta.SampledSpan, inf.meta.SpanHexEnc, inf.meta.TraceID, inf.meta.ParentSpanID = tracing.GetHTTPTraceInfo(req.Header)
		if dec.direction == comm.DUnknown {
			if txRx == comm.NICDIngress {
				dec.direction = comm.DIn
			} else {
				dec.direction = comm.DOut
			}
		}
		if dec.direction == comm.DIn {
			// net/http can peek the next request from a background goroutine.
			// The reader completing its headers owns the handler, while the
			// first byte still supplies the request's time and TCP position.
			if last.Thread != [2]uint64{} {
				inf.meta.Threads[0] = last.Thread
			}
			if thrTr != nil {
				inf.meta.InnerID = thrTr.Insert(dec.direction, int32(s.first.PID), inf.meta.Threads[0], last.TSTail)
			}
		}
		s.inf = inf
		dec.inf = inf
		dec.requests = append(dec.requests, inf)
		dec.memory.pending += httpInfoBytes(inf)
		contentLength = req.ContentLength
		chunked = len(req.TransferEncoding) > 0
	} else {
		if len(dec.requests) == 0 {
			return false
		}
		inf := dec.requests[0]
		// A request that started after these response bytes were observed
		// cannot own them, even if an older request was never captured.
		if s.first.TSTail != 0 && inf.dur[0] != 0 && inf.dur[0] > s.first.TSTail {
			return false
		}
		resp, err := http.ReadResponse(reader, &http.Request{Method: inf.method})
		if err != nil {
			return false
		}
		s.inf = inf
		s.response = true
		s.interim = resp.StatusCode >= 100 && resp.StatusCode < 200 && resp.StatusCode != 101
		if !s.interim {
			inf.statusCode = resp.StatusCode
			before := httpInfoBytes(inf)
			inf.httpVersion = strconv.Itoa(resp.ProtoMajor) + "." + strconv.Itoa(resp.ProtoMinor)
			dec.memory.pending += httpInfoBytes(inf) - before
			inf.meta.Threads[1] = s.first.Thread
			inf.meta.RespTCPSeq = s.first.TCPSeq
			inf.ktime[2] = s.first.TSTail
		}
		contentLength = resp.ContentLength
		chunked = len(resp.TransferEncoding) > 0
		if inf.method == "HEAD" || s.interim || resp.StatusCode == 101 || resp.StatusCode == 204 || resp.StatusCode == 304 || (inf.method == "CONNECT" && resp.StatusCode >= 200 && resp.StatusCode < 300) {
			contentLength = 0
			chunked = false
		}
	}
	dec.credit(s, len(s.header), last)
	s.mode = httpBodyFixed
	s.remaining = max(contentLength, 0)
	if chunked {
		s.mode = httpBodyChunkLine
	} else if contentLength < 0 && s.response {
		s.mode = httpBodyClose
	}
	return true
}

func (dec *httpDecPipe) credit(s *httpStream, n int, data *comm.NetwrkData) {
	if s.inf == nil {
		return
	}
	if s.response {
		s.inf.respBytes += int64(n)
		s.inf.ktime[3] = data.TSTail
	} else {
		s.inf.reqBytes += int64(n)
		s.inf.ktime[1] = data.TSTail
	}
}

func (dec *httpDecPipe) finishMessage(s *httpStream) {
	inf := s.inf
	if !s.response {
		inf.reqDone = true
		if inf.respDone {
			dec.complete(inf)
		}
	} else if !s.interim {
		inf.respDone = true
		if inf.reqDone {
			dec.complete(inf)
		}
		copy(dec.requests, dec.requests[1:])
		dec.requests[len(dec.requests)-1] = nil
		dec.requests = dec.requests[:len(dec.requests)-1]
		if inf.statusCode == 101 || (inf.method == "CONNECT" && inf.statusCode >= 200 && inf.statusCode < 300) {
			dec.upgraded = true
		}
	}
	*s = httpStream{}
}

func (dec *httpDecPipe) invalidate(reason string) {
	exporter.IncBPFEventDrop("l7flow", "http_stream", reason)
	dec.streams = [2]httpStream{}
	dec.requests = nil
	dec.inf = nil
	dec.memory.pending = 0
	dec.deferredResponses = nil
	dec.deferredBytes = 0
	dec.deferredHead = 0
	dec.desynced = true
}

func (dec *httpDecPipe) finishClose() {
	if len(dec.deferredResponses) > 0 {
		exporter.IncBPFEventDrop("l7flow", "http_stream", "response_request_missing_on_close")
		dec.deferredResponses = nil
		dec.deferredBytes = 0
		dec.deferredHead = 0
	}
	for i := range dec.streams {
		s := &dec.streams[i]
		if s.mode == httpBodyClose && s.response && s.inf != nil {
			dec.finishMessage(s)
		}
	}
	for i := range dec.streams {
		s := &dec.streams[i]
		if !s.response && s.inf != nil && s.inf.respDone && !s.inf.reqDone {
			dec.complete(s.inf)
			exporter.IncBPFEventDrop("l7flow", "http_stream", "early_response_body_stopped")
		}
	}
	if len(dec.requests) > 0 {
		exporter.IncBPFEventDrop("l7flow", "http_stream", "incomplete_on_close")
	}
	dec.requests = nil
	dec.inf = nil
	dec.memory.pending = 0
	dec.streams = [2]httpStream{}
}

// net/http's Method can refer to the whole request line. Known methods use
// immutable constants instead of retaining a large URL allocation.
func ownedHTTPMethod(method string) string {
	switch method {
	case http.MethodGet:
		return http.MethodGet
	case http.MethodHead:
		return http.MethodHead
	case http.MethodPost:
		return http.MethodPost
	case http.MethodPut:
		return http.MethodPut
	case http.MethodDelete:
		return http.MethodDelete
	case http.MethodConnect:
		return http.MethodConnect
	case http.MethodOptions:
		return http.MethodOptions
	case http.MethodTrace:
		return http.MethodTrace
	case http.MethodPatch:
		return http.MethodPatch
	default:
		return strings.Clone(method)
	}
}

// RecoverGap never scans for header-looking bytes. Only a known body range can
// be skipped without losing the FIFO request/response pairing.
func (dec *httpDecPipe) RecoverGap(direction comm.NICDirection, missing uint32) bool {
	if dec.desynced || dec.upgraded || missing == 0 || len(dec.deferredResponses) > 0 {
		return false
	}
	index := 0
	if direction == comm.NICDIngress {
		index = 1
	} else if direction != comm.NICDEgress {
		return false
	}
	stream := &dec.streams[index]
	if stream.inf == nil || stream.interim || (stream.mode != httpBodyFixed && stream.mode != httpBodyChunk) || int64(missing) > stream.remaining {
		return false
	}
	stream.inf.incomplete = true
	stream.remaining -= int64(missing)
	if stream.remaining == 0 {
		if stream.mode == httpBodyChunk {
			stream.mode = httpBodyChunkCRLF
			stream.remaining = 2
		} else {
			dec.finishMessage(stream)
		}
	}
	return true
}
