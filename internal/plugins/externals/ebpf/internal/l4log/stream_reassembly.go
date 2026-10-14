//go:build linux
// +build linux

package l4log

// TCP sequence comparisons are valid within a window smaller than 2^31.
func seqBefore(a, b uint32) bool { return int32(a-b) < 0 }
func seqAfter(a, b uint32) bool  { return seqBefore(b, a) }

type streamDelivery struct {
	Seq     uint32
	Flags   TCPFlag
	TS      int64
	Payload []byte
}

type streamPushResult struct {
	NewBytes   int
	Deliveries []streamDelivery
	Buffered   bool
	Retransmit bool
	Gap        bool
}

type streamSegment struct {
	seq     uint32
	dataSeq uint32
	endSeq  uint32
	dataEnd uint32
	flags   TCPFlag
	ts      int64
	payload []byte
}

type streamReassembler struct {
	maxBufferedSegments int
	maxReorderWindow    uint32
	capturePayload      bool

	initialized bool
	nextSeq     uint32
	buffered    []streamSegment
}

func newStreamReassembler(maxBuffered int, maxWindow uint32, capturePayload bool) *streamReassembler {
	if maxBuffered <= 0 {
		maxBuffered = 8
	}
	if maxWindow == 0 || maxWindow >= 1<<31 {
		maxWindow = 64 * 1024
	}

	return &streamReassembler{
		maxBufferedSegments: maxBuffered,
		maxReorderWindow:    maxWindow,
		capturePayload:      capturePayload,
	}
}

func (sr *streamReassembler) resetTo(seg streamSegment) streamPushResult {
	sr.initialized = true
	sr.nextSeq = seg.endSeq
	sr.clearBuffered()

	res := streamPushResult{Gap: true, NewBytes: len(seg.payload)}
	if sr.capturePayload && len(seg.payload) > 0 {
		res.Deliveries = append(res.Deliveries, streamDelivery{
			Seq:     seg.dataSeq,
			Flags:   seg.flags,
			TS:      seg.ts,
			Payload: seg.payload,
		})
	}

	return res
}

func (sr *streamReassembler) Push(seq uint32, flags TCPFlag, payload []byte, ts int64) streamPushResult {
	seg := newStreamSegment(seq, flags, payload, ts)
	if seg.endSeq == seg.seq && len(seg.payload) == 0 {
		return streamPushResult{}
	}

	if !sr.initialized {
		sr.initialized = true
		sr.nextSeq = seg.endSeq

		res := streamPushResult{NewBytes: len(seg.payload)}
		if sr.capturePayload && len(seg.payload) > 0 {
			res.Deliveries = append(res.Deliveries, streamDelivery{
				Seq:     seg.dataSeq,
				Flags:   seg.flags,
				TS:      seg.ts,
				Payload: seg.payload,
			})
		}
		return res
	}

	if seqAfter(seg.seq, sr.nextSeq) {
		if seg.seq-sr.nextSeq > sr.maxReorderWindow || len(sr.buffered) >= sr.maxBufferedSegments {
			return sr.resetTo(seg)
		}
		if inserted := sr.insertBuffered(bufferedStreamSegment(seq, flags, payload, ts, sr.capturePayload)); !inserted {
			return streamPushResult{Retransmit: true}
		}
		return streamPushResult{Buffered: true, NewBytes: 0}
	}

	return sr.consume(seg)
}

func (sr *streamReassembler) consume(seg streamSegment) streamPushResult {
	var res streamPushResult

	if !seqAfter(seg.endSeq, sr.nextSeq) {
		res.Retransmit = true
		return res
	}

	if end := seg.dataEnd; seqAfter(end, sr.nextSeq) {
		start := seg.dataSeq
		if seqBefore(start, sr.nextSeq) {
			start = sr.nextSeq
		}
		res.NewBytes += int(end - start)
	}
	if seqBefore(seg.dataSeq, sr.nextSeq) {
		res.Retransmit = true
	}
	if sr.capturePayload && len(seg.payload) > 0 {
		if tail, ok := trimPayloadToNextSeq(seg, sr.nextSeq); ok {
			res.Deliveries = append(res.Deliveries, streamDelivery{
				Seq:     sr.nextSeq,
				Flags:   seg.flags,
				TS:      seg.ts,
				Payload: tail,
			})
		}
	}

	sr.nextSeq = seg.endSeq
	sr.drain(&res)
	return res
}

func (sr *streamReassembler) drain(res *streamPushResult) {
	for len(sr.buffered) > 0 {
		seg := sr.buffered[0]
		if seqAfter(seg.seq, sr.nextSeq) {
			return
		}

		sr.buffered[0] = streamSegment{}
		sr.buffered = sr.buffered[1:]
		if !seqAfter(seg.endSeq, sr.nextSeq) {
			res.Retransmit = true
			continue
		}

		if end := seg.dataEnd; seqAfter(end, sr.nextSeq) {
			start := seg.dataSeq
			if seqBefore(start, sr.nextSeq) {
				start = sr.nextSeq
			}
			res.NewBytes += int(end - start)
		}
		if sr.capturePayload && len(seg.payload) > 0 {
			if tail, ok := trimPayloadToNextSeq(seg, sr.nextSeq); ok {
				res.Deliveries = append(res.Deliveries, streamDelivery{
					Seq:     sr.nextSeq,
					Flags:   seg.flags,
					TS:      seg.ts,
					Payload: tail,
				})
			}
		}

		sr.nextSeq = seg.endSeq
	}
}

func (sr *streamReassembler) clearBuffered() {
	for i := range sr.buffered {
		sr.buffered[i] = streamSegment{}
	}
	sr.buffered = sr.buffered[:0]
}

func (sr *streamReassembler) insertBuffered(seg streamSegment) bool {
	for i := range sr.buffered {
		cur := sr.buffered[i]
		if seg.seq == cur.seq && seg.endSeq == cur.endSeq && seg.dataSeq == cur.dataSeq {
			return false
		}
		if seqBefore(seg.seq, cur.seq) {
			sr.buffered = append(sr.buffered, streamSegment{})
			copy(sr.buffered[i+1:], sr.buffered[i:])
			sr.buffered[i] = seg
			return true
		}
	}

	sr.buffered = append(sr.buffered, seg)
	return true
}

func newStreamSegment(seq uint32, flags TCPFlag, payload []byte, ts int64) streamSegment {
	dataSeq := seq
	if flags.HasFlag(TCPSYN) {
		dataSeq++
	}

	dataEnd := dataSeq + uint32(len(payload))
	endSeq := dataEnd
	if flags.HasFlag(TCPFIN) {
		endSeq++
	}

	return streamSegment{
		seq:     seq,
		dataSeq: dataSeq,
		endSeq:  endSeq,
		dataEnd: dataEnd,
		flags:   flags,
		ts:      ts,
		payload: payload,
	}
}

func trimPayloadToNextSeq(seg streamSegment, nextSeq uint32) ([]byte, bool) {
	if len(seg.payload) == 0 {
		return nil, false
	}

	if !seqAfter(nextSeq, seg.dataSeq) {
		return seg.payload, true
	}
	if !seqBefore(nextSeq, seg.dataSeq+uint32(len(seg.payload))) {
		return nil, false
	}

	offset := int(nextSeq - seg.dataSeq)
	return seg.payload[offset:], true
}

func clonePayload(payload []byte) []byte {
	if len(payload) == 0 {
		return nil
	}

	buf := make([]byte, len(payload))
	copy(buf, payload)
	return buf
}

func bufferedStreamSegment(seq uint32, flags TCPFlag, payload []byte, ts int64, capturePayload bool) streamSegment {
	seg := newStreamSegment(seq, flags, payload, ts)
	if capturePayload {
		seg.payload = clonePayload(payload)
	} else {
		seg.payload = nil
	}
	return seg
}
