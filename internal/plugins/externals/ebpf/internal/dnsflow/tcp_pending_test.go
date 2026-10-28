//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dnsflow

import (
	"testing"
	"time"
)

func TestDNSDuplicatePendingSegmentAtCapacity(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		name := "normal"
		if duplicate {
			name = "duplicate_at_16"
		}
		t.Run(name, func(t *testing.T) {
			r := newDNSPacketReader()
			losses := 0
			r.onLoss = func() { losses++ }
			at := time.Now()
			msg := transactionDNSMessage(t)
			r.Decode(transactionDNSTCPPacket(t, 100, 0, true, false, false, nil), at)
			r.Decode(transactionDNSTCPPacket(t, 500, 101, true, false, true, nil), at)
			// Delay the first seven bytes; retain 16 one-byte segments out of order.
			for i := 7; i < 23; i++ {
				r.Decode(transactionDNSTCPPacket(t, 101+uint32(i), 501, false, false, false, msg[i:i+1]), at)
			}
			if duplicate {
				r.Decode(transactionDNSTCPPacket(t, 108, 501, false, false, false, msg[7:8]), at)
			}
			total := len(r.Decode(transactionDNSTCPPacket(t, 101, 501, false, false, false, msg[:7]), at))
			total += len(r.Decode(transactionDNSTCPPacket(t, 124, 501, false, false, false, msg[23:]), at))
			t.Logf("duplicate=%v decoded_queries=%d collector_losses=%d bytes=%d", duplicate, total, losses, r.bytes)
			if total != 1 || losses != 0 || r.bytes != 0 {
				t.Fatal("duplicate pending segment consumed capacity and invalidated a complete DNS stream")
			}
		})
	}
}

func TestDNSPendingRetransmitCanExtendObservedRange(t *testing.T) {
	r := newDNSPacketReader()
	at := time.Now()
	msg := transactionDNSMessage(t)
	r.Decode(transactionDNSTCPPacket(t, 100, 0, true, false, false, nil), at)
	r.Decode(transactionDNSTCPPacket(t, 500, 101, true, false, true, nil), at)
	r.Decode(transactionDNSTCPPacket(t, 108, 501, false, false, false, msg[7:8]), at)
	r.Decode(transactionDNSTCPPacket(t, 108, 501, false, false, false, msg[7:]), at)
	got := r.Decode(transactionDNSTCPPacket(t, 101, 501, false, false, false, msg[:7]), at)
	t.Logf("repacketized_retransmit decoded_queries=%d retained_bytes=%d", len(got), r.bytes)
	if len(got) != 1 || r.bytes != 0 {
		t.Fatal("same-start retransmission with more bytes was discarded as a duplicate")
	}
}

func TestDNSPendingAdmissionUsesByteCoverage(t *testing.T) {
	for _, base := range []uint32{100, 0xfffffff0} {
		r := newDNSPacketReader()
		s := &dnsTCPStream{next: base}
		if !r.queueTCPSegment(s, base+10, []byte("abcdef")) {
			t.Fatal("initial admission")
		}
		// Coverage includes packets starting inside the saved byte range.
		r.bytes = dnsStreamMemoryLimit
		if !r.queueTCPSegment(s, base+12, []byte("cd")) || len(s.pending) != 1 || r.bytes != dnsStreamMemoryLimit {
			t.Fatal("covered bytes rejected at memory capacity")
		}
		if r.queueTCPSegment(s, base+10, []byte("abcdefg")) {
			t.Fatal("new byte admitted over memory capacity")
		}
		if len(s.pending) != 1 || len(s.pending[0].payload) != 6 {
			t.Fatal("failed admission mutated queued bytes")
		}
		r.bytes = dnsStreamMemoryLimit - 1
		if !r.queueTCPSegment(s, base+10, []byte("abcdefg")) || r.bytes != dnsStreamMemoryLimit || len(s.pending) != 1 {
			t.Fatal("replacement did not charge only the new byte")
		}
		r.bytes = 7
		if !r.queueTCPSegment(s, base+8, []byte("00abcdefg11")) || len(s.pending) != 1 || s.pending[0].seq != base+8 || r.bytes != 11 {
			t.Fatal("covering retransmission did not replace its older range")
		}
		for i := 0; len(s.pending) < 16; i++ {
			if !r.queueTCPSegment(s, base+100+uint32(i)*2, []byte{1}) {
				t.Fatal("fill pending slots")
			}
		}
		before := r.bytes
		if r.queueTCPSegment(s, base+1000, []byte{2}) || len(s.pending) != 16 || r.bytes != before {
			t.Fatal("new slot admitted beyond queue capacity")
		}
	}
}
