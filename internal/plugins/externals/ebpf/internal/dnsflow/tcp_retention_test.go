//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dnsflow

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/gopacket/layers"
)

func TestDNSIdleConnectionStillReassembles(t *testing.T) {
	for _, idle := range []time.Duration{29 * time.Second, time.Minute} {
		for _, split := range []bool{false, true} {
			t.Run(fmt.Sprintf("idle=%s/split=%v", idle, split), func(t *testing.T) {
				r := newDNSPacketReader()
				tr := NewDNSFlowTracer()
				losses := 0
				r.onLoss = func() { losses++; tr.lossEpoch.Add(1) }
				start := time.Now().Add(-2 * time.Minute)
				msg := transactionDNSMessage(t)
				reply := append([]byte(nil), msg...)
				reply[4] |= 0x80
				r.Decode(transactionDNSTCPPacket(t, 100, 0, true, false, false, nil), start)
				r.Decode(transactionDNSTCPPacket(t, 500, 101, true, false, true, nil), start)
				clientSeq, serverSeq := uint32(101), uint32(501)
				for iteration := 0; iteration < 3; iteration++ {
					queryAt := start.Add(time.Duration(iteration+1) * idle)
					responseAt := queryAt.Add(10 * time.Millisecond)
					if idle == 29*time.Second {
						responseAt = queryAt.Add(2 * time.Second)
					}
					queries, responses := 0, 0
					feed := func(server bool, seq, ack uint32, payload []byte, at time.Time) {
						for _, info := range r.Decode(transactionDNSTCPPacket(t, seq, ack, false, false, server, payload), at) {
							info.LossEpoch = tr.lossEpoch.Load()
							if !info.QR {
								queries++
							}
							if tr.updateDNSStats(info, nil) != nil {
								responses++
							}
						}
					}
					if split {
						feed(false, clientSeq, serverSeq, msg[:7], queryAt)
						feed(false, clientSeq+7, serverSeq, msg[7:], queryAt.Add(time.Millisecond))
					} else {
						feed(false, clientSeq, serverSeq, msg, queryAt)
					}
					clientSeq += uint32(len(msg))
					if split {
						feed(true, serverSeq, clientSeq, reply[:7], responseAt)
						feed(true, serverSeq+7, clientSeq, reply[7:], responseAt.Add(time.Millisecond))
					} else {
						feed(true, serverSeq, clientSeq, reply, responseAt)
					}
					serverSeq += uint32(len(reply))
					timeouts := len(tr.checkTimeoutDNSQuery())
					if queries != 1 || responses != 1 || timeouts != 0 || losses != 0 || r.generation != 1 || r.bytes != 0 {
						t.Fatalf("iteration=%d query=%d response=%d timeout=%d loss=%d generations=%d bytes=%d", iteration, queries, responses, timeouts, losses, r.generation, r.bytes)
					}
				}
			})
		}
	}
}

func TestDNSOldFINCannotPoisonNewStream(t *testing.T) {
	for _, base := range []uint32{100, 0xfffffff0} {
		for _, stale := range []string{"none", "sequence", "ack", "both"} {
			t.Run(fmt.Sprintf("base=%x/stale=%s", base, stale), func(t *testing.T) {
				r := newDNSPacketReader()
				tr := NewDNSFlowTracer()
				losses := 0
				r.onLoss = func() { losses++; tr.lossEpoch.Add(1) }
				at := time.Now().Add(-10 * time.Second)
				msg := transactionDNSMessage(t)
				reply := append([]byte(nil), msg...)
				reply[4] |= 0x80
				serverBase := base + 400
				r.Decode(transactionDNSTCPPacket(t, 10000, 0, true, false, false, nil), at)
				r.Decode(transactionDNSTCPPacket(t, 1000000, 10001, true, false, true, nil), at)
				r.Decode(transactionDNSTCPPacket(t, base, 0, true, false, false, nil), at)
				r.Decode(transactionDNSTCPPacket(t, serverBase, base+1, true, false, true, nil), at)
				for _, p := range r.Decode(transactionDNSTCPPacket(t, base+1, serverBase+1, false, false, false, msg), at) {
					tr.updateDNSStats(p, nil)
				}
				if stale != "none" {
					seq, ack := serverBase+1, base+1+uint32(len(msg))
					if stale == "sequence" || stale == "both" {
						seq += 1_000_000
					}
					if stale == "ack" || stale == "both" {
						ack += 1_000_000
					}
					r.Decode(transactionDNSTCPPacket(t, seq, ack, false, true, true, nil), at.Add(time.Millisecond))
				}
				responses := 0
				for _, p := range r.Decode(transactionDNSTCPPacket(t, serverBase+1, base+1+uint32(len(msg)), false, true, true, reply), at.Add(10*time.Millisecond)) {
					p.LossEpoch = tr.lossEpoch.Load()
					if tr.updateDNSStats(p, nil) != nil {
						responses++
					}
				}
				timeouts := len(tr.checkTimeoutDNSQuery())
				if responses != 1 || timeouts != 0 || losses != 0 {
					t.Fatalf("responses=%d timeouts=%d losses=%d", responses, timeouts, losses)
				}
			})
		}
	}
}

func TestDNSFINReorderingAndObservedACK(t *testing.T) {
	for _, base := range []uint32{100, 0xfffffff0} {
		t.Run(fmt.Sprintf("%x", base), func(t *testing.T) {
			r := newDNSPacketReader()
			now := time.Now()
			msg := transactionDNSMessage(t)
			r.Decode(transactionDNSTCPPacket(t, base, 0, true, false, false, nil), now)
			r.Decode(transactionDNSTCPPacket(t, base+400, base+1, true, false, true, nil), now)
			r.Decode(transactionDNSTCPPacket(t, base+1, base+401, false, false, false, msg), now)
			reply := append([]byte(nil), msg...)
			reply[4] |= 0x80
			seq, ack := base+401, base+1+uint32(len(msg))
			r.Decode(transactionDNSTCPPacket(t, seq+uint32(len(reply)), ack, false, true, true, nil), now)
			r.Decode(transactionDNSTCPPacket(t, seq+7, ack, false, false, true, reply[7:]), now)
			got := r.Decode(transactionDNSTCPPacket(t, seq, ack, false, false, true, reply[:7]), now)
			if len(got) != 1 || !got[0].QR || r.bytes != 0 {
				t.Fatalf("reordered FIN lost response: count=%d bytes=%d", len(got), r.bytes)
			}
			peer := &dnsTCPStream{next: base + 1, pending: []dnsSegment{{seq: base + 8, payload: msg[7:]}}}
			stream := &dnsTCPStream{next: base + 401}
			if !validDNSFIN(&layers.TCP{Seq: base + 401, ACK: true, Ack: ack}, stream, peer) {
				t.Fatal("ACK of observed out-of-order peer data rejected")
			}
			peer.pending = nil
			peer.finSeen, peer.finSeq = true, base+1
			if !validDNSFIN(&layers.TCP{Seq: base + 401, ACK: true, Ack: base + 2}, stream, peer) {
				t.Fatal("ACK of peer FIN rejected")
			}
		})
	}
}

func TestDNSIdleIdentitiesYieldToLiveAdmission(t *testing.T) {
	r := newDNSPacketReader()
	now := time.Now()
	losses := 0
	r.onLoss = func() { losses++ }
	for i := 0; i < dnsStreamCountLimit-2; i++ {
		k := dnsTCPKey{sport: uint16(i), dport: 53}
		r.tcp[k] = &dnsTCPStream{generation: uint64(i + 1), last: now}
	}
	r.Decode(transactionDNSTCPPacket(t, 100, 0, true, false, false, nil), now)
	r.Decode(transactionDNSTCPPacket(t, 500, 101, true, false, true, nil), now)
	// One active direction protects its peer's identity, without keeping all idle
	// identities when a new connection actually needs their slots.
	later := now.Add(time.Minute)
	r.Decode(transactionDNSTCPPacket(t, 101, 501, false, false, false, transactionDNSMessage(t)), later)
	if len(r.tcp) != dnsStreamCountLimit || r.bytes != 0 {
		t.Fatal("regular cleanup lost clean identities or retained payload")
	}
	if !r.admitTCP(later) || len(r.tcp) != 2 || losses != 0 {
		t.Fatalf("idle admission: size=%d losses=%d", len(r.tcp), losses)
	}
	for _, s := range r.tcp {
		if s.generation == 0 {
			t.Fatal("active peer identity lost")
		}
	}
	// No idle slot: rejection must not keep scanning a full table per packet.
	for len(r.tcp) < dnsStreamCountLimit {
		k := dnsTCPKey{sport: uint16(len(r.tcp)), dport: 54}
		r.tcp[k] = &dnsTCPStream{last: later}
	}
	scanAt := later.Add(time.Second)
	if r.admitTCP(scanAt) {
		t.Fatal("admitted beyond live entry capacity")
	}
	last := r.lastReclaim
	if r.admitTCP(scanAt.Add(time.Millisecond)) || r.lastReclaim != last {
		t.Fatal("full live table retried an idle scan per packet")
	}
}

func TestDNSExpiredPartialFrameInvalidatesBothDirections(t *testing.T) {
	r := newDNSPacketReader()
	tr := NewDNSFlowTracer()
	losses := 0
	r.onLoss = func() { losses++; tr.lossEpoch.Add(1) }
	now := time.Now().Add(-time.Minute)
	msg := transactionDNSMessage(t)
	r.Decode(transactionDNSTCPPacket(t, 100, 0, true, false, false, nil), now)
	r.Decode(transactionDNSTCPPacket(t, 500, 101, true, false, true, nil), now)
	got := r.Decode(transactionDNSTCPPacket(t, 101, 501, false, false, false, msg), now)
	if len(got) != 1 {
		t.Fatal("query missing")
	}
	tr.updateDNSStats(got[0], nil)
	r.Decode(transactionDNSTCPPacket(t, 501, 101+uint32(len(msg)), false, false, true, msg[:7]), now)
	r.cleanup(now.Add(31 * time.Second))
	if losses != 1 || len(r.tcp) != 0 || r.bytes != 0 || len(tr.checkTimeoutDNSQuery()) != 0 || tr.statsMap.Len() != 0 {
		t.Fatalf("partial expiry became a network timeout or retained state: losses=%d streams=%d bytes=%d", losses, len(r.tcp), r.bytes)
	}
}

func TestDNSAdmissionKeepsCurrentPeerGeneration(t *testing.T) {
	for _, halfClosed := range []bool{false, true} {
		t.Run(fmt.Sprint(halfClosed), func(t *testing.T) {
			r := newDNSPacketReader()
			tr := NewDNSFlowTracer()
			now := time.Now()
			msg := transactionDNSMessage(t)
			r.Decode(transactionDNSTCPPacket(t, 100, 0, true, false, false, nil), now)
			if halfClosed {
				// The peer's SYN-ACK was not observed, but the client query and its FIN were.
				got := r.Decode(transactionDNSTCPPacket(t, 101, 501, false, true, false, msg), now)
				if len(got) != 1 {
					t.Fatal("query missing")
				}
				tr.updateDNSStats(got[0], nil)
			}
			for i := 0; len(r.tcp) < dnsStreamCountLimit; i++ {
				r.tcp[dnsTCPKey{sport: uint16(i), dport: 54}] = &dnsTCPStream{last: now}
			}
			at := now.Add(time.Second)
			if !halfClosed {
				at = now.Add(time.Minute)
				r.Decode(transactionDNSTCPPacket(t, 500, 101, true, false, true, nil), at)
				r.Decode(transactionDNSTCPPacket(t, 101, 501, false, false, false, msg[:7]), at)
				got := r.Decode(transactionDNSTCPPacket(t, 108, 501, false, false, false, msg[7:]), at)
				if len(got) != 1 {
					t.Fatal("admission reclaimed the current handshake peer")
				}
				tr.updateDNSStats(got[0], nil)
			}
			reply := append([]byte(nil), msg...)
			reply[4] |= 0x80
			ack := 101 + uint32(len(msg))
			if halfClosed {
				ack++ // the client's FIN also consumes sequence space
			}
			got := r.Decode(transactionDNSTCPPacket(t, 501, ack, false, false, true, reply), at)
			if len(got) != 1 || tr.updateDNSStats(got[0], nil) == nil || r.generation != 1 || tr.statsMap.Len() != 0 {
				t.Fatalf("capacity handoff changed generation: half_closed=%v responses=%d generation=%d pending=%d", halfClosed, len(got), r.generation, tr.statsMap.Len())
			}
		})
	}
}
