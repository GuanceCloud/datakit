//go:build linux

package l7flow

import (
	"slices"
	"sort"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

const (
	queueWindow  = 36
	queueGapWait = 250 * time.Millisecond
	// TCP reordering outlives transport recovery plus its poll and consumer tick.
	// Otherwise valid replay can arrive after the socket has already been quarantined.
	wireGapWait               = apiRecoveryGapWait + apiRecoveryPollInterval + queueGapWait
	queueSourceIndexThreshold = 256
)

func idxLess(l, r uint64) bool { return int64(l-r) < 0 }

type queueSource struct {
	cpu int
	seq uint64
}

type dataQueue struct {
	li                []*comm.NetwrkData
	ownedBytes        int64
	prvDataPos        uint64
	gapSince          time.Time
	lastTime          uint64
	nextSeq           [2]uint32
	streamCounts      [3]int
	completionRecords int
	sourceIndex       map[queueSource]int
	sourceIndexPeak   int
	sourceHighwater   uint64
	sourceLowwater    uint64

	// Pack the flags together to avoid padding in every retained connection.
	finishing     bool
	skipWireClose bool
	memoryReady   bool
	timeline      bool
	seqReady      [2]bool
	debugGaps     uint8
	timelineReady bool
}

func (q *dataQueue) bufferedBytes() int64 {
	if !q.memoryReady {
		for _, d := range q.li {
			q.ownedBytes += networkDataBytes(d)
		}
		q.memoryReady = true
	}
	return q.ownedBytes
}

func networkDataBytes(d *comm.NetwrkData) int64 {
	if d == nil {
		return 0
	}
	return ownedNetworkDataBytes + int64(cap(d.Payload))
}

func (q *dataQueue) Queue(data *comm.NetwrkData) (result []*comm.NetwrkData) {
	q.bufferedBytes()
	defer func() {
		for _, d := range result {
			q.ownedBytes -= networkDataBytes(d)
		}
	}()
	if q.timeline || (data != nil && data.Timeline) {
		return q.queueTimeline(data)
	}
	if data != nil {
		if data.Index == q.prvDataPos || idxLess(data.Index, q.prvDataPos) {
			exporter.IncBPFEventDrop("l7flow", "event_sequence", "duplicate_or_late")
			putNetwrkData(data)
		} else {
			at := len(q.li)
			for i, d := range q.li {
				if d.Index == data.Index {
					exporter.IncBPFEventDrop("l7flow", "event_sequence", "duplicate")
					putNetwrkData(data)
					data = nil
					break
				}
				if idxLess(data.Index, d.Index) {
					at = i
					break
				}
			}
			if data != nil {
				q.ownedBytes += networkDataBytes(data)
				q.li = append(q.li, nil)
				copy(q.li[at+1:], q.li[at:])
				q.li[at] = data
			}
		}
	}
	force := data != nil && data.Fn == comm.FnSysClose
	for len(q.li) > 0 {
		first := q.li[0]
		if first.Index != q.prvDataPos+1 {
			if q.gapSince.IsZero() {
				q.gapSince = time.Now()
			}
			if !q.finishing && !force && len(q.li) < queueWindow && time.Since(q.gapSince) < queueGapWait {
				break
			}
			first.Gap = true
			exporter.IncBPFEventDrop("l7flow", "event_sequence", "gap")
		}
		result = append(result, first)
		q.prvDataPos = first.Index
		q.li[0] = nil
		q.li = q.li[1:]
		q.gapSince = time.Time{}
	}
	return result
}

// Records wait for cross-CPU arrivals, then merge verified TCP byte streams.
// TLS and legacy records use completion time and explicit connection gaps.
func (q *dataQueue) queueTimeline(data *comm.NetwrkData) []*comm.NetwrkData {
	q.timeline = true
	q.prepareTimeline()
	if data != nil && !q.insertTimeline(data) {
		return nil
	}
	if len(q.li) == 0 {
		return nil
	}
	if q.gapSince.IsZero() {
		q.gapSince = time.Now()
	}
	// TCP positions can drain a verified burst; TLS completion-only events
	// retain the cross-CPU window. A missing range still waits below.
	verifiedBurst := len(q.li) >= queueWindow && q.completionRecords == 0
	if !q.finishing && !verifiedBurst && time.Since(q.gapSince) < queueGapWait {
		return nil
	}

	ends := [3]int{q.streamCounts[0], q.streamCounts[0] + q.streamCounts[1], len(q.li)}
	heads := [3]int{0, ends[0], ends[1]}
	var result []*comm.NetwrkData
	for {
		pick := -1
		for dir := range heads {
			if heads[dir] == ends[dir] {
				continue
			}
			d := q.li[heads[dir]]
			if d.Fn == comm.FnSysClose && (heads[0] < ends[0] || heads[1] < ends[1]) {
				continue
			}
			if pick < 0 || d.TSTail < q.li[heads[pick]].TSTail {
				pick = dir
			}
		}
		if pick < 0 {
			break
		}
		d := q.li[heads[pick]]
		if q.waitClose(d) {
			break
		}
		if d.WireSeq {
			dir := wireDirection(d)
			if !q.seqReady[dir] {
				q.nextSeq[dir], q.seqReady[dir] = d.WireBase[dir], true
			}
			end := d.TCPSeq + uint32(d.IOBytes())
			if int32(d.TCPSeq-q.nextSeq[dir]) < 0 && int32(end-q.nextSeq[dir]) <= 0 {
				q.logWireGap(d, q.nextSeq[dir], "duplicate_wire_range")
				exporter.IncBPFEventDrop("l7flow", "event_sequence", "duplicate_wire_range")
				q.ownedBytes -= networkDataBytes(d)
				q.forgetSource(d)
				q.li[heads[pick]] = nil
				heads[pick]++
				putNetwrkData(d)
				continue
			}
			if int32(d.TCPSeq-q.nextSeq[dir]) > 0 && !d.Gap {
				// A syscall can emit its return event later on another CPU.
				// Await that range within this record's original queue deadline.
				if !q.finishing && time.Since(d.QueuedAt) < wireGapWait {
					break
				}
			}
			if int32(d.TCPSeq-q.nextSeq[dir]) < 0 {
				// An overlapping range cannot be replayed as a fresh protocol frame.
				q.ownedBytes -= int64(cap(d.Payload))
				d.Payload = nil
				d.CaptureSize = 0
			}
			if d.TCPSeq != q.nextSeq[dir] {
				if int32(d.TCPSeq-q.nextSeq[dir]) > 0 {
					d.MissingBytes = d.TCPSeq - q.nextSeq[dir]
				}
				d.Gap = true
				q.logWireGap(d, q.nextSeq[dir], "wire_gap")
				exporter.IncBPFEventDrop("l7flow", "event_sequence", "wire_gap")
			}
			q.nextSeq[dir] = end
		}
		if !d.WireSeq && d.Fn != comm.FnSysClose && d.TSTail < q.lastTime {
			d.Gap = true
			exporter.IncBPFEventDrop("l7flow", "event_sequence", "late")
		}
		if d.TSTail > q.lastTime {
			q.lastTime = d.TSTail
		}
		if result == nil {
			result = make([]*comm.NetwrkData, 0, min(len(q.li), 64))
		}
		result = append(result, d)
		q.forgetSource(d)
		q.li[heads[pick]] = nil
		heads[pick]++
	}
	q.compactTimeline(heads, ends)
	if len(q.li) == 0 {
		q.gapSince = time.Time{}
	} else {
		q.gapSince = time.Now().Add(-queueGapWait)
	}
	return result
}

// Store the two TCP byte streams and the completion-only stream in three
// sorted ranges of one backing array. Waiting for a gap never repartitions,
// sorts or copies all records again, and consumed records cannot pin a prefix.
func (q *dataQueue) prepareTimeline() {
	if q.timelineReady {
		return
	}
	slices.SortStableFunc(q.li, func(a, b *comm.NetwrkData) int {
		sa, sb := timelineStream(a), timelineStream(b)
		if sa != sb {
			return sa - sb
		}
		return compareTimelineRecord(a, b, sa)
	})
	q.streamCounts = [3]int{}
	q.completionRecords = 0
	q.sourceHighwater, q.sourceLowwater = 0, 0
	for _, d := range q.li {
		q.sourceHighwater = max(q.sourceHighwater, d.SourceSeq)
		if d.SourceSeq != 0 && (q.sourceLowwater == 0 || d.SourceSeq < q.sourceLowwater) {
			q.sourceLowwater = d.SourceSeq
		}
		stampQueueArrival(d)
		q.streamCounts[timelineStream(d)]++
		if !d.WireSeq && d.Fn != comm.FnSysClose {
			q.completionRecords++
		}
	}
	q.timelineReady = true
}

func timelineStream(d *comm.NetwrkData) int {
	if d.WireSeq {
		return wireDirection(d)
	}
	return 2
}

func compareTimelineRecord(a, b *comm.NetwrkData, stream int) int {
	if stream != 2 && a.TCPSeq != b.TCPSeq {
		if int32(a.TCPSeq-b.TCPSeq) < 0 {
			return -1
		}
		return 1
	}
	switch {
	case a.TSTail < b.TSTail:
		return -1
	case a.TSTail > b.TSTail:
		return 1
	case a.SourceCPU < b.SourceCPU:
		return -1
	case a.SourceCPU > b.SourceCPU:
		return 1
	case a.SourceSeq < b.SourceSeq:
		return -1
	case a.SourceSeq > b.SourceSeq:
		return 1
	default:
		return 0
	}
}

// Ordering waits share the record's original arrival, so a missing syscall
// range cannot restart the deadline for each event behind it.
func stampQueueArrival(d *comm.NetwrkData) {
	if (d.WireSeq || d.WireClose) && d.QueuedAt.IsZero() {
		d.QueuedAt = time.Now()
	}
}

func (q *dataQueue) insertTimeline(data *comm.NetwrkData) bool {
	if data.SourceSeq != 0 && data.SourceSeq >= q.sourceLowwater && data.SourceSeq <= q.sourceHighwater {
		if q.sourceIndex == nil && len(q.li) >= queueSourceIndexThreshold {
			q.indexSources()
		}
		duplicate := false
		if q.sourceIndex != nil {
			duplicate = q.sourceIndex[queueSource{data.SourceCPU, data.SourceSeq}] != 0
		} else {
			for _, d := range q.li {
				if data.SourceSeq == d.SourceSeq && data.SourceCPU == d.SourceCPU {
					duplicate = true
					break
				}
			}
		}
		if duplicate {
			putNetwrkData(data)
			exporter.IncBPFEventDrop("l7flow", "event_sequence", "duplicate")
			return false
		}
	}
	// A sequence outside the observed bounds cannot be a pending duplicate,
	// regardless of CPU. Monotonic bursts need neither a scan nor an index.
	q.sourceHighwater = max(q.sourceHighwater, data.SourceSeq)
	if data.SourceSeq != 0 && (q.sourceLowwater == 0 || data.SourceSeq < q.sourceLowwater) {
		q.sourceLowwater = data.SourceSeq
	}
	stampQueueArrival(data)
	stream := timelineStream(data)
	start := 0
	for i := 0; i < stream; i++ {
		start += q.streamCounts[i]
	}
	count := q.streamCounts[stream]
	at := start + count
	if count > 0 && compareTimelineRecord(data, q.li[at-1], stream) < 0 {
		at = start + sort.Search(count, func(i int) bool { return compareTimelineRecord(data, q.li[start+i], stream) < 0 })
	}
	q.li = append(q.li, nil)
	copy(q.li[at+1:], q.li[at:])
	q.li[at] = data
	q.streamCounts[stream]++
	if !data.WireSeq && data.Fn != comm.FnSysClose {
		q.completionRecords++
	}
	if q.sourceIndex != nil && data.SourceSeq != 0 {
		q.sourceIndex[queueSource{data.SourceCPU, data.SourceSeq}]++
		q.sourceIndexPeak = max(q.sourceIndexPeak, len(q.sourceIndex))
	}
	q.ownedBytes += networkDataBytes(data)
	return true
}

// Small reorder windows need no index allocation. A large pending burst gets
// an identity index independent of TCP direction, sequence and completion time.
func (q *dataQueue) indexSources() {
	q.sourceIndex, q.sourceIndexPeak = nil, 0
	if len(q.li) < queueSourceIndexThreshold {
		return
	}
	q.sourceIndex = make(map[queueSource]int, len(q.li))
	for _, d := range q.li {
		if d.SourceSeq != 0 {
			q.sourceIndex[queueSource{d.SourceCPU, d.SourceSeq}]++
		}
	}
	q.sourceIndexPeak = len(q.li)
}

func (q *dataQueue) forgetSource(d *comm.NetwrkData) {
	if q.sourceIndex == nil || d.SourceSeq == 0 {
		return
	}
	key := queueSource{d.SourceCPU, d.SourceSeq}
	if count := q.sourceIndex[key]; count > 1 {
		q.sourceIndex[key] = count - 1
	} else {
		delete(q.sourceIndex, key)
	}
}

func (q *dataQueue) sourceIndexBytes() int64 {
	if q.sourceIndex == nil {
		return 0
	}
	// Charge retained high-water storage, including map slack and its header.
	// This is a budget estimate, like the surrounding decoder accounting.
	return 64 + int64(q.sourceIndexPeak)*64
}

func (q *dataQueue) compactTimeline(heads, ends [3]int) {
	if heads == [3]int{0, ends[0], ends[1]} {
		return
	}
	kept := 0
	for dir := range heads {
		n := ends[dir] - heads[dir]
		copy(q.li[kept:], q.li[heads[dir]:ends[dir]])
		kept += n
		q.streamCounts[dir] = n
	}
	clear(q.li[kept:])
	q.li = q.li[:kept]
	if q.sourceIndex != nil && (kept < queueSourceIndexThreshold || q.sourceIndexPeak > 4*max(queueSourceIndexThreshold, kept)) {
		q.indexSources()
	}
	q.completionRecords = 0
	for _, d := range q.li[q.streamCounts[0]+q.streamCounts[1]:] {
		if d.Fn != comm.FnSysClose {
			q.completionRecords++
		}
	}
	// Reuse small bursts, but release a past large backlog after it drains.
	if kept == 0 {
		q.sourceHighwater, q.sourceLowwater = 0, 0
	}
	if kept == 0 && cap(q.li) > 64 {
		q.li = nil
	}
	if kept > 0 && cap(q.li) > 4*max(64, kept) {
		q.li = slices.Clone(q.li)
	}
}

func (q *dataQueue) logWireGap(d *comm.NetwrkData, expected uint32, reason string) {
	if q.debugGaps >= 4 {
		return
	}
	q.debugGaps++
	log.Debugf("l7 byte continuity: reason=%s conn=%s socket=%#x fn=%s expected=%d start=%d bytes=%d capture=%d cpu=%d source=%d queued_ms=%d", reason, d.Conn.String(), d.SockPtr, d.Fn.String(), expected, d.TCPSeq, d.IOBytes(), d.CaptureSize, d.SourceCPU, d.SourceSeq, time.Since(d.QueuedAt).Milliseconds())
}

// TLS plaintext and TCP ciphertext use different byte positions and framing.
// Their independent streams must never share the wire continuity check.
func (q *dataQueue) beginTLS() {
	q.bufferedBytes()
	q.skipWireClose = true
	q.sourceIndex, q.sourceIndexPeak = nil, 0
	q.sourceHighwater, q.sourceLowwater = 0, 0
	kept := q.li[:0]
	for _, d := range q.li {
		if d.Fn == comm.FnSSLRead || d.Fn == comm.FnSSLWrite || d.Fn == comm.FnSysClose {
			kept = append(kept, d)
		} else {
			q.ownedBytes -= networkDataBytes(d)
			putNetwrkData(d)
		}
	}
	for i := len(kept); i < len(q.li); i++ {
		q.li[i] = nil
	}
	q.li = kept
	q.lastTime = 0
	q.gapSince = time.Time{}
	q.nextSeq, q.seqReady = [2]uint32{}, [2]bool{}
	q.timelineReady = false
}

func wireDirection(d *comm.NetwrkData) int {
	if comm.FnInOut(d.Fn) == comm.NICDEgress {
		return 1
	}
	return 0
}

func (q *dataQueue) waitClose(d *comm.NetwrkData) bool {
	if q.skipWireClose || !d.WireClose || d.Gap {
		return false
	}
	for dir := 0; dir < 2; dir++ {
		expected := d.WireBase[dir]
		if q.seqReady[dir] {
			expected = q.nextSeq[dir]
		}
		if expected == d.CloseEnd[dir] {
			continue
		}
		if d.QueuedAt.IsZero() {
			d.QueuedAt = time.Now()
		}
		if !q.finishing && time.Since(d.QueuedAt) < wireGapWait {
			return true
		}
		d.Gap = true
		exporter.IncBPFEventDrop("l7flow", "event_sequence", "close_wire_gap")
		break
	}
	return false
}
