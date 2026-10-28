//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"

type tcpByteRange struct{ start, end uint32 }

// Accounting records observed ranges independently of protocol delivery.
// The common contiguous range lives inline; gaps retain no packet payloads.
type tcpByteCounter struct {
	ranges   []tcpByteRange
	inline   [1]tcpByteRange
	floor    uint32
	limit    uint16
	floorSet bool
}

type tcpByteTracker struct{ tx, rx tcpByteCounter }

func newTCPByteTracker(limit uint16) *tcpByteTracker {
	if limit == 0 {
		limit = 8
	}
	return &tcpByteTracker{tx: tcpByteCounter{limit: limit}, rx: tcpByteCounter{limit: limit}}
}

func (t *tcpByteTracker) Push(dir int8, seq uint32, flags TCPFlag, payloadSize int) streamPushResult {
	switch dir {
	case directionTX:
		return t.tx.push(seq, flags, payloadSize)
	case directionRX:
		return t.rx.push(seq, flags, payloadSize)
	default:
		return streamPushResult{}
	}
}

func (c *tcpByteCounter) push(seq uint32, flags TCPFlag, size int) streamPushResult {
	if c.limit == 0 {
		return streamPushResult{}
	}
	start, dataStart := seq, seq
	if flags.HasFlag(TCPSYN) {
		dataStart++
	}
	dataEnd := dataStart + uint32(size)
	end := dataEnd
	if flags.HasFlag(TCPFIN) {
		end++
	}
	if start == end {
		return streamPushResult{}
	}
	result := streamPushResult{Closed: flags.HasFlag(TCPFIN)}
	if c.floorSet && seqBefore(start, c.floor) {
		result.Gap = true
		if !seqAfter(end, c.floor) {
			return result
		}
		start = c.floor
		if seqBefore(dataStart, c.floor) {
			dataStart = c.floor
		}
	}
	if seqAfter(dataEnd, dataStart) {
		result.NewBytes = int(dataEnd - dataStart)
	}
	for _, seen := range c.ranges {
		if seqBefore(start, seen.end) && seqAfter(end, seen.start) {
			result.Retransmit = true
		}
		lo, hi := dataStart, dataEnd
		if seqAfter(seen.start, lo) {
			lo = seen.start
		}
		if seqBefore(seen.end, hi) {
			hi = seen.end
		}
		if seqAfter(hi, lo) {
			result.NewBytes -= int(hi - lo)
		}
	}
	i := 0
	for i < len(c.ranges) && seqBefore(c.ranges[i].end, start) {
		i++
	}
	j := i
	for j < len(c.ranges) && !seqAfter(c.ranges[j].start, end) {
		if seqBefore(c.ranges[j].start, start) {
			start = c.ranges[j].start
		}
		if seqAfter(c.ranges[j].end, end) {
			end = c.ranges[j].end
		}
		j++
	}
	if i == j && len(c.ranges) >= int(c.limit) {
		result.Gap = true
		exporter.IncBPFEventDrop("l4log", "tcp_accounting", "range_history")
		if i == 0 {
			// Never repeatedly count a range whose identity cannot be retained.
			result.NewBytes = 0
			return result
		}
		c.floor, c.floorSet = c.ranges[0].end, true
		copy(c.ranges, c.ranges[1:])
		c.ranges = c.ranges[:len(c.ranges)-1]
		i--
		j--
	}
	if c.ranges == nil {
		c.ranges = c.inline[:0]
	}
	merged := tcpByteRange{start, end}
	if i == j {
		c.ranges = append(c.ranges, tcpByteRange{})
		copy(c.ranges[i+1:], c.ranges[i:])
		c.ranges[i] = merged
	} else {
		c.ranges[i] = merged
		n := copy(c.ranges[i+1:], c.ranges[j:])
		c.ranges = c.ranges[:i+1+n]
	}
	// Keep comparisons inside half the sequence space on long-lived sockets.
	high := c.ranges[len(c.ranges)-1].end
	cutoff := high - 1<<30
	if seqAfter(cutoff, c.ranges[0].start) {
		c.floor, c.floorSet = cutoff, true
		n := 0
		for _, r := range c.ranges {
			if !seqAfter(r.end, cutoff) {
				continue
			}
			if seqBefore(r.start, cutoff) {
				r.start = cutoff
			}
			c.ranges[n] = r
			n++
		}
		c.ranges = c.ranges[:n]
	}
	return result
}
