//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dnsflow

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
)

func TestDNSTCPReconnectKeepsQueryGeneration(t *testing.T) {
	r := newDNSPacketReader()
	tracer := NewDNSFlowTracer()
	old := time.Now().Add(-5 * time.Second)
	newer := old.Add(3 * time.Second)
	msg := transactionDNSMessage(t)
	feed := func(packet []byte, ts time.Time) *DNSStats {
		var result *DNSStats
		for _, info := range r.Decode(packet, ts) {
			if v := tracer.updateDNSStats(info, nil); v != nil {
				result = v
			}
		}
		return result
	}
	feed(transactionDNSTCPPacket(t, 100, 0, true, false, false, nil), old)
	feed(transactionDNSTCPPacket(t, 500, 101, true, false, true, nil), old)
	feed(transactionDNSTCPPacket(t, 101, 501, false, false, false, msg), old)
	feed(transactionDNSTCPPacket(t, 101+uint32(len(msg)), 501, false, true, false, nil), old.Add(time.Millisecond))
	// A complete new handshake with different sequence numbers, same transport tuple.
	feed(transactionDNSTCPPacket(t, 1000, 0, true, false, false, nil), newer)
	feed(transactionDNSTCPPacket(t, 2000, 1001, true, false, true, nil), newer)
	feed(transactionDNSTCPPacket(t, 1001, 2001, false, false, false, msg), newer)
	reply := append([]byte(nil), msg...)
	reply[4] |= 0x80
	got := feed(transactionDNSTCPPacket(t, 2001, 1001+uint32(len(msg)), false, false, true, reply), newer.Add(10*time.Millisecond))
	if got == nil {
		t.Fatal("new connection response missing")
	}
	t.Logf("new connection response latency=%v expected=%v pending=%d", got.RespTime, 10*time.Millisecond, tracer.statsMap.Len())
	if got.RespTime != 10*time.Millisecond {
		t.Errorf("new response matched a query from the old TCP connection: %v", got.RespTime)
	}
}

func TestDNSTCPGenerationMatchesQuestionlessError(t *testing.T) {
	r := newDNSPacketReader()
	tracer := NewDNSFlowTracer()
	now := time.Now().Add(-5 * time.Second)
	msg := transactionDNSMessage(t)
	feed := func(packet []byte, stamp time.Time) *DNSStats {
		var result *DNSStats
		for _, info := range r.Decode(packet, stamp) {
			if stats := tracer.updateDNSStats(info, nil); stats != nil {
				result = stats
			}
		}
		return result
	}
	feed(transactionDNSTCPPacket(t, 100, 0, true, false, false, nil), now)
	feed(transactionDNSTCPPacket(t, 500, 101, true, false, true, nil), now)
	feed(transactionDNSTCPPacket(t, 101, 501, false, false, false, msg), now)
	newer := now.Add(3 * time.Second)
	feed(transactionDNSTCPPacket(t, 1000, 0, true, false, false, nil), newer)
	// An old SYN-ACK cannot destroy the new client's generation.
	feed(transactionDNSTCPPacket(t, 500, 101, true, false, true, nil), newer)
	feed(transactionDNSTCPPacket(t, 2000, 1001, true, false, true, nil), newer)
	feed(transactionDNSTCPPacket(t, 1001, 2001, false, false, false, msg), newer)
	if tracer.statsMap.Len() != 2 {
		t.Fatal("reconnect discarded or deduplicated a different generation")
	}
	var message layers.DNS
	message.ID = 47
	message.QR = true
	message.ResponseCode = layers.DNSResponseCodeServFail
	buf := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(buf, gopacket.SerializeOptions{FixLengths: true}, &message); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, len(buf.Bytes())+2)
	binary.BigEndian.PutUint16(response, uint16(len(buf.Bytes())))
	copy(response[2:], buf.Bytes())
	stats := feed(transactionDNSTCPPacket(t, 2001, 1001+uint32(len(msg)), false, false, true, response), newer.Add(10*time.Millisecond))
	if stats == nil || stats.RespTime != 10*time.Millisecond || stats.RCODE != int(layers.DNSResponseCodeServFail) || tracer.statsMap.Len() != 1 {
		t.Fatalf("questionless reply crossed generations: %+v", stats)
	}
	tracer.statsMap.Range(func(key DNSQAKey, stats DNSStats) {
		if stats.TS != now || key.TCPGeneration == 0 {
			t.Fatal("pending iteration lost the old generation")
		}
	})
}

func TestDNSTCPGenerationDoesNotSplitAggregation(t *testing.T) {
	var agg FlowAgg
	key := DNSQAKey{IsV4: true, ClientIP: [4]uint32{0, 0, 0, 0x0100000a}, ServerIP: [4]uint32{0, 0, 0, 0x0200000a}, ClientPort: 40000, ServerPort: 53}
	stats := DNSStats{TS: time.Now(), RCODE: 0, RespTime: 10 * time.Millisecond, Responded: true}
	for _, generation := range []uint64{1, 2} {
		key.TCPGeneration = generation
		if err := agg.Append(key, stats); err != nil {
			t.Fatal(err)
		}
	}
	// Local connection generations must not split the existing aggregate.
	points := agg.ToPoint(nil, nil)
	if len(points) != 1 {
		t.Fatalf("local generations changed external aggregation cardinality: %d", len(points))
	}
	for _, pt := range points {
		if value, ok := pt.Get("count").(int64); !ok || value != 2 {
			t.Fatalf("generation contributions were not combined: %v", pt.Get("count"))
		}
		if pt.Get("tcp_generation") != nil || pt.Get("TCPGeneration") != nil {
			t.Fatal("local generation leaked into exported schema")
		}
	}
}
