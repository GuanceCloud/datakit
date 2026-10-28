//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"

type httpPacketIdentity struct {
	ts  int64
	seq uint32
}

// A split header needs accounting, not copies of every observed packet. This
// constant-size summary is transferred to the transaction once framing is known.
type httpByteSummary struct {
	bytes, packets, firstTS, lastTS int64
	chunks                          [2]int64
	firstPacket, lastPacket         httpPacketIdentity
	end                             uint32
}

func (s *httpByteSummary) observe(delivery streamDelivery, offset, n int) {
	if n == 0 {
		return
	}
	id := httpPacketIdentity{ts: delivery.TS, seq: delivery.PacketSeq}
	if s.bytes == 0 {
		s.firstPacket, s.firstTS = id, delivery.TS
	}
	if s.bytes == 0 || id != s.lastPacket {
		s.packets++
	}
	s.bytes += int64(n)
	s.firstTS = min(s.firstTS, delivery.TS)
	s.lastTS = max(s.lastTS, delivery.TS)
	s.lastPacket, s.end = id, delivery.Seq+uint32(offset+n)
	if delivery.ChunkID != 0 && (s.chunks[0] == 0 || delivery.ChunkID < s.chunks[0]) {
		s.chunks[0] = delivery.ChunkID
	}
	s.chunks[1] = max(s.chunks[1], delivery.ChunkID)
}

func (s *httpByteSummary) transfer(elem *HTTPLogElem, direction int8) {
	if s.bytes == 0 {
		return
	}
	index := 0
	bytes, packets, first, last, end := &elem.txBytes, &elem.txPkts, &elem.txFirstByteTS, &elem.txLastByteTS, &elem.txNxtAckSeq
	if direction == directionRX {
		index = 1
		bytes, packets, first, last, end = &elem.rxBytes, &elem.rxPkts, &elem.rxFirstByteTS, &elem.rxLastByteTS, &elem.rxNxtAckSeq
	}
	n := s.packets
	if *bytes > 0 && elem.lastPacket[index] == s.firstPacket {
		n--
	}
	*bytes += s.bytes
	*packets += n
	if *first == 0 || s.firstTS < *first {
		*first = s.firstTS
	}
	*last = max(*last, s.lastTS)
	*end = s.end
	elem.lastPacket[index] = s.lastPacket
	if s.chunks[0] != 0 && (elem.ChunkRange[0] == 0 || s.chunks[0] < elem.ChunkRange[0]) {
		elem.ChunkRange[0] = s.chunks[0]
	}
	elem.ChunkRange[1] = max(elem.ChunkRange[1], s.chunks[1])
	elem.markMessageDirty()
	*s = httpByteSummary{}
}

type httpMessageState struct {
	pending           httpByteSummary
	owner             *HTTPLogElem
	response, interim bool
}

type httpMessageObserver struct {
	log       *HTTPLog
	stream    *httpHTTPStreamState
	direction int8
	collect   *[]httpParsedEvent
}

func (o *httpMessageObserver) state() *httpMessageState {
	if o.stream.message == nil {
		o.stream.message = &httpMessageState{}
	}
	return o.stream.message
}

func (o *httpMessageObserver) consume(delivery streamDelivery, offset, n int) {
	if n == 0 {
		return
	}
	message := o.state()
	message.pending.observe(delivery, offset, n)
	if message.owner != nil {
		message.pending.transfer(message.owner, o.direction)
	}
}

func (h *HTTPLog) responseHead(direction int8) *HTTPLogElem {
	if len(h.requests) == 0 {
		return nil
	}
	elem := h.requests[0]
	if (elem.Direction == DOutging && direction == directionRX) || (elem.Direction == DIncoming && direction == directionTX) {
		return elem
	}
	return nil
}

func (o *httpMessageObserver) method(evt httpParsedEvent) string {
	if evt.reqResp == 2 {
		if elem := o.log.responseHead(o.direction); elem != nil {
			return elem.Method
		}
	}
	return ""
}

func (o *httpMessageObserver) begin(evt httpParsedEvent) bool {
	h := o.log
	message := o.state()
	var elem *HTTPLogElem
	if evt.reqResp == 1 {
		elem = h.newElem()
		if elem == nil {
			return false
		}
		elem.Direction = DOutging
		if o.direction == directionRX {
			elem.Direction = DIncoming
		}
		elem.reqSeq, elem.hState = evt.seq, 1
		elem.Method, elem.Path, elem.Host = evt.method, evt.path, evt.host
		elem.TraceID, elem.ParentID, elem.TraceProvider = evt.traceID, evt.parentID, evt.provider
		elem.setReqHeaders(evt.headers)
		h.requests = append(h.requests, elem)
	} else {
		message.interim = evt.status >= 100 && evt.status < 200 && evt.status != 101
		elem = h.responseHead(o.direction)
		if elem == nil && message.interim {
			// An informational response has no standalone transaction identity.
			message.pending = httpByteSummary{}
			return true
		}
		if elem == nil {
			// Midstream responses are exported without inventing a request.
			elem = h.newElem()
			if elem == nil {
				return false
			}
			elem.reqDone = true
			elem.Direction = DIncoming
			if o.direction == directionRX {
				elem.Direction = DOutging
			}
		}
		if !message.interim {
			elem.respSeq, elem.hState, elem.StatusCode = evt.seq, 2, evt.status
			elem.setRespHeaders(evt.headers)
		}
	}
	message.owner, message.response = elem, evt.reqResp == 2
	message.pending.transfer(elem, o.direction)
	h.isHTTP = true
	return true
}

func (o *httpMessageObserver) done() {
	message := o.state()
	elem := message.owner
	if elem == nil {
		return
	}
	if message.response {
		if !message.interim {
			elem.respDone = true
			h := o.log
			if len(h.requests) > 0 && h.requests[0] == elem {
				h.requests[0] = nil
				if len(h.requests) == 1 {
					h.requests = h.requests[:0]
				} else {
					h.requests = h.requests[1:]
				}
			}
		}
	} else {
		elem.reqDone = true
	}
	if elem.reqDone && elem.respDone {
		o.log.finishElem(elem)
	}
	message.owner = nil
	message.response, message.interim = false, false
}

func (h *HTTPLog) disable(reason string) {
	if reason != "" {
		exporter.IncBPFEventDrop("l4log", "http_stream", reason)
	}
	h.disabled = true
	h.requests = nil
	h.flow = nil
	h.txState = httpHTTPStreamState{}
	h.rxState = httpHTTPStreamState{}
	// These records are now immutable, even when their transaction is partial.
	// Walk backward: budget pressure may compact earlier active elements while
	// finishing this one, and every remaining owner must still be finalized.
	for i := len(h.elems) - 1; i >= 0; i-- {
		if i < len(h.elems) {
			h.finishElem(h.elems[i])
		}
	}
}

func (h *HTTPLog) recordRetransmit(direction int8, seq uint32, size int) {
	if size <= 0 {
		return
	}
	for _, elem := range h.elems {
		if direction == directionTX && elem.txBytes == 0 || direction == directionRX && elem.rxBytes == 0 {
			continue
		}
		start, end := elem.reqSeq, elem.txNxtAckSeq
		if direction == directionRX {
			start, end = elem.respSeq, elem.rxNxtAckSeq
		}
		if elem.Direction == DIncoming {
			start = elem.respSeq
			if direction == directionRX {
				start = elem.reqSeq
			}
		}
		if seqBefore(seq, end) && seqAfter(seq+uint32(size), start) {
			if direction == directionTX {
				elem.txRetransmits++
			} else {
				elem.rxRetransmits++
			}
			elem.markMessageDirty()
		}
	}
}

func (h *HTTPLog) process(direction int8, payload []byte, ln *PktTCPHdr, pktState int8, chunkID int64, collect *[]httpParsedEvent) {
	if h.disabled {
		return
	}
	stream := h.ensureStreamState(direction)
	if stream == nil {
		return
	}
	observer := httpMessageObserver{log: h, stream: stream, direction: direction, collect: collect}
	result := h.flow.Push(direction, ln.Seq, ln.Flags, payload, ln.TS, chunkID)
	if result.Retransmit || pktState == 1 {
		h.recordRetransmit(direction, ln.Seq, len(payload))
	}
	if result.Gap {
		if !stream.header.body.recoverGap(result.Missing) {
			h.disable("tcp_gap")
			return
		}
		exporter.IncBPFEventDrop("l4log", "http_stream", "body_gap")
		if stream.header.body.mode == httpBodyHeader {
			observer.done()
		}
	}
	for delivery := range result.deliveries {
		events := stream.header.feed(delivery, &observer)
		if collect != nil {
			*collect = append(*collect, events...)
		}
		if stream.header.failed || stream.header.upgraded {
			h.disable("")
			return
		}
	}
	if result.Closed {
		if stream.header.active || stream.header.body.mode != httpBodyHeader && stream.header.body.mode != httpBodyClose {
			exporter.IncBPFEventDrop("l4log", "http_stream", "incomplete_close")
		}
		observer.done()
		stream.header = httpHeaderAssembler{failed: true}
	}
	if ln.Flags.HasFlag(TCPRST) {
		h.disable("tcp_reset")
	}
}

func (h *HTTPLog) Handle(_ any, direction int8, payload []byte, _ int64, ln *PktTCPHdr, _ *PMeta, pktState int8, chunkID int64) error {
	h.process(direction, payload, ln, pktState, chunkID, nil)
	return nil
}

// Tests can inspect parsed headers while exercising the same transaction path.
func (h *HTTPLog) feedEvents(direction int8, ln *PktTCPHdr, payload []byte) []httpParsedEvent {
	var events []httpParsedEvent
	h.process(direction, payload, ln, 0, 0, &events)
	return events
}
