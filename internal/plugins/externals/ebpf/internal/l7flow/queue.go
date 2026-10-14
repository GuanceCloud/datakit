//go:build linux

package l7flow

import (
	"sort"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

const (
	queueWindow  = 36
	queueGapWait = 250 * time.Millisecond
	wireGapWait  = 2 * time.Second
)

func idxLess(l, r uint64) bool { return int64(l-r) < 0 }

type dataQueue struct {
	finishing      bool
	recoverPayload func(*comm.NetwrkData) bool
	skipWireClose  bool
	li             []*comm.NetwrkData
	ownedBytes     int64
	memoryReady    bool
	prvDataPos     uint64
	gapSince       time.Time
	timeline       bool
	lastTime       uint64
	nextSeq        [2]uint32
	seqReady       [2]bool
	debugGaps      uint8
	wireGapSince   [2]time.Time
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
	if data != nil {
		at := len(q.li)
		for i, d := range q.li {
			if data.SourceSeq != 0 && data.SourceSeq == d.SourceSeq && data.SourceCPU == d.SourceCPU {
				putNetwrkData(data)
				exporter.IncBPFEventDrop("l7flow", "event_sequence", "duplicate")
				return nil
			}
			if data.TSTail < d.TSTail || (data.TSTail == d.TSTail && (data.SourceCPU < d.SourceCPU || (data.SourceCPU == d.SourceCPU && data.SourceSeq < d.SourceSeq))) {
				at = i
				break
			}
		}
		q.ownedBytes += networkDataBytes(data)
		q.li = append(q.li, nil)
		copy(q.li[at+1:], q.li[at:])
		q.li[at] = data
	}
	if len(q.li) == 0 {
		return nil
	}
	if q.gapSince.IsZero() {
		q.gapSince = time.Now()
	}
	// Verified byte positions can drain a bounded burst without retaining an
	// entire 250 ms of a busy socket. Unknown/TLS completion-only records keep
	// their reorder window; actual missing ranges still wait below.
	verifiedBurst := len(q.li) >= queueWindow
	if verifiedBurst {
		for _, pending := range q.li {
			if !pending.WireSeq && pending.Fn != comm.FnSysClose {
				verifiedBurst = false
				break
			}
		}
	}
	if !q.finishing && !verifiedBurst && time.Since(q.gapSince) < queueGapWait {
		return nil
	}
	result := orderWireRecords(q.li)
	q.li = nil
	q.gapSince = time.Time{}
	kept := result[:0]
	for index, d := range result {
		if q.waitPayload(d) || q.waitClose(d) {
			q.li = result[index:]
			q.gapSince = time.Now().Add(-queueGapWait)
			for i := len(kept); i < index; i++ {
				result[i] = nil
			}
			return kept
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
				putNetwrkData(d)
				continue
			}
			if int32(d.TCPSeq-q.nextSeq[dir]) > 0 && !d.Gap {
				// A syscall can be descheduled after placing bytes into TCP,
				// before emitting its event on another CPU. Do not skip a
				// verified missing range merely because the batch is old.
				if q.wireGapSince[dir].IsZero() {
					q.wireGapSince[dir] = time.Now()
				}
				if !q.finishing && time.Since(q.wireGapSince[dir]) < wireGapWait {
					q.li = result[index:]
					q.gapSince = time.Now().Add(-queueGapWait)
					for i := len(kept); i < index; i++ {
						result[i] = nil
					}
					return kept
				}
			} else {
				q.wireGapSince[dir] = time.Time{}
			}
			if int32(d.TCPSeq-q.nextSeq[dir]) < 0 {
				// An overlapping range cannot be replayed as a fresh protocol frame.
				q.ownedBytes -= int64(cap(d.Payload))
				d.Payload = nil
				d.CaptureSize = 0
			}
			if d.TCPSeq != q.nextSeq[dir] {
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
		kept = append(kept, d)
	}
	for i := len(kept); i < len(result); i++ {
		result[i] = nil
	}
	q.wireGapSince = [2]time.Time{}
	return kept
}

func (q *dataQueue) logWireGap(d *comm.NetwrkData, expected uint32, reason string) {
	if q.debugGaps >= 4 {
		return
	}
	q.debugGaps++
	log.Debugf("l7 byte continuity: reason=%s conn=%s socket=%#x fn=%s expected=%d start=%d bytes=%d capture=%d cpu=%d source=%d", reason, d.Conn.String(), d.SockPtr, d.Fn.String(), expected, d.TCPSeq, d.IOBytes(), d.CaptureSize, d.SourceCPU, d.SourceSeq)
}

// TLS plaintext and TCP ciphertext use different byte positions and framing.
// Their independent streams must never share the wire continuity check.
func (q *dataQueue) beginTLS() {
	q.bufferedBytes()
	q.skipWireClose = true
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
	q.gapSince, q.wireGapSince = time.Time{}, [2]time.Time{}
	q.nextSeq, q.seqReady = [2]uint32{}, [2]bool{}
}

func wireDirection(d *comm.NetwrkData) int {
	if comm.FnInOut(d.Fn) == comm.NICDEgress {
		return 1
	}
	return 0
}

// TCP positions order each byte stream; kernel completion time merges their
// heads. A comparator mixing both orders is not transitive, so merge explicitly.
func orderWireRecords(records []*comm.NetwrkData) []*comm.NetwrkData {
	var streams [3][]*comm.NetwrkData
	for _, d := range records {
		dir := 2
		if d.WireSeq {
			dir = wireDirection(d)
		}
		streams[dir] = append(streams[dir], d)
	}
	for dir := 0; dir < 2; dir++ {
		sort.SliceStable(streams[dir], func(i, j int) bool {
			return int32(streams[dir][i].TCPSeq-streams[dir][j].TCPSeq) < 0
		})
	}
	result := make([]*comm.NetwrkData, 0, len(records))
	for len(result) < len(records) {
		pick := -1
		for dir, stream := range streams {
			if len(stream) == 0 {
				continue
			}
			if stream[0].Fn == comm.FnSysClose && (len(streams[0]) != 0 || len(streams[1]) != 0) {
				continue
			}
			if pick < 0 || stream[0].TSTail < streams[pick][0].TSTail {
				pick = dir
			}
		}
		result = append(result, streams[pick][0])
		streams[pick] = streams[pick][1:]
	}
	return result
}

// Packet delivery and syscall-return delivery are independent. Waiting is
// bounded, and missing packet bytes never override a known kernel event gap.
func (q *dataQueue) waitPayload(d *comm.NetwrkData) bool {
	if q.recoverPayload == nil || d.PayloadResolved || !d.WireSeq || d.Gap || d.IOBytes() <= len(d.Payload) {
		return false
	}
	if d.IOBytes() > payloadStreamLimit {
		d.PayloadResolved = true
		exporter.AddL7PayloadRecovery("limit", 0)
		return false
	}
	before := cap(d.Payload)
	if q.recoverPayload(d) {
		q.ownedBytes += int64(cap(d.Payload) - before)
		d.PayloadResolved = true
		return false
	}
	if d.PayloadWait.IsZero() {
		d.PayloadWait = time.Now()
	}
	if !q.finishing && time.Since(d.PayloadWait) < wireGapWait {
		return true
	}
	d.PayloadResolved = true
	exporter.AddL7PayloadRecovery("unavailable", 0)
	return false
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
		if d.PayloadWait.IsZero() {
			d.PayloadWait = time.Now()
		}
		if !q.finishing && time.Since(d.PayloadWait) < wireGapWait {
			return true
		}
		d.Gap = true
		exporter.IncBPFEventDrop("l7flow", "event_sequence", "close_wire_gap")
		break
	}
	return false
}
