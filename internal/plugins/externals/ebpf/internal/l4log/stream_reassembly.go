//go:build linux
// +build linux

package l4log

// TCP sequence comparisons are valid within a window smaller than 2^31.
func seqBefore(a, b uint32) bool { return int32(a-b) < 0 }
func seqAfter(a, b uint32) bool  { return seqBefore(b, a) }

type streamDelivery struct {
	Payload   []byte
	TS        int64
	ChunkID   int64
	Seq       uint32
	PacketSeq uint32
	Flags     TCPFlag
}

type streamPushResult struct {
	NewBytes   int
	Buffered   bool
	Retransmit bool
	Gap        bool
	Closed     bool
	Missing    uint32

	// Payloads are nonempty. Inline the usual single delivery; only a drained
	// reorder backlog needs a slice.
	firstDelivery  streamDelivery
	moreDeliveries []streamDelivery
}

func (r *streamPushResult) addDelivery(d streamDelivery) {
	if len(r.firstDelivery.Payload) == 0 {
		r.firstDelivery = d
		return
	}
	r.moreDeliveries = append(r.moreDeliveries, d)
}

func (r *streamPushResult) deliveries(yield func(streamDelivery) bool) {
	if len(r.firstDelivery.Payload) == 0 || !yield(r.firstDelivery) {
		return
	}
	for _, delivery := range r.moreDeliveries {
		if !yield(delivery) {
			return
		}
	}
}

type streamSegment struct {
	chunkID int64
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
	missing := seg.seq - sr.nextSeq
	sr.initialized = true
	sr.nextSeq = seg.endSeq
	sr.clearBuffered()

	res := streamPushResult{Gap: true, Closed: seg.flags.HasFlag(TCPFIN), Missing: missing, NewBytes: len(seg.payload)}
	if sr.capturePayload && len(seg.payload) > 0 {
		res.addDelivery(streamDelivery{
			PacketSeq: seg.seq, ChunkID: seg.chunkID,
			Seq:     seg.dataSeq,
			Flags:   seg.flags,
			TS:      seg.ts,
			Payload: seg.payload,
		})
	}

	return res
}

func (sr *streamReassembler) Push(seq uint32, flags TCPFlag, payload []byte, ts int64, chunkID ...int64) streamPushResult {
	seg := newStreamSegment(seq, flags, payload, ts)
	if len(chunkID) > 0 {
		seg.chunkID = chunkID[0]
	}
	if seg.endSeq == seg.seq && len(seg.payload) == 0 {
		return streamPushResult{}
	}

	if !sr.initialized {
		sr.initialized = true
		sr.nextSeq = seg.endSeq

		res := streamPushResult{NewBytes: len(seg.payload), Closed: seg.flags.HasFlag(TCPFIN)}
		if sr.capturePayload && len(seg.payload) > 0 {
			res.addDelivery(streamDelivery{
				PacketSeq: seg.seq, ChunkID: seg.chunkID,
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
		buffered := bufferedStreamSegment(seq, flags, payload, ts, sr.capturePayload)
		buffered.chunkID = seg.chunkID
		if inserted := sr.insertBuffered(buffered); !inserted {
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
			res.addDelivery(streamDelivery{
				PacketSeq: seg.seq, ChunkID: seg.chunkID,
				Seq:     sr.nextSeq,
				Flags:   seg.flags,
				TS:      seg.ts,
				Payload: tail,
			})
		}
	}

	sr.nextSeq = seg.endSeq
	res.Closed = seg.flags.HasFlag(TCPFIN)
	sr.drain(&res)
	return res
}

func (sr *streamReassembler) drain(res *streamPushResult) {
	consumed := 0
	for consumed < len(sr.buffered) {
		seg := sr.buffered[consumed]
		if seqAfter(seg.seq, sr.nextSeq) {
			break
		}
		consumed++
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
				res.addDelivery(streamDelivery{
					PacketSeq: seg.seq, ChunkID: seg.chunkID,
					Seq:     sr.nextSeq,
					Flags:   seg.flags,
					TS:      seg.ts,
					Payload: tail,
				})
			}
		}

		sr.nextSeq = seg.endSeq
		res.Closed = res.Closed || seg.flags.HasFlag(TCPFIN)
	}
	if consumed > 0 {
		// Keep the allocation for later reorder bursts, without retaining payloads
		// already delivered. Compact at most once per drain.
		n := copy(sr.buffered, sr.buffered[consumed:])
		clear(sr.buffered[n:])
		sr.buffered = sr.buffered[:n]
	}
}

func (sr *streamReassembler) clearBuffered() {
	clear(sr.buffered)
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
