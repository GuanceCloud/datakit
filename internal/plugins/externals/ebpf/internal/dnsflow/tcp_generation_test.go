//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dnsflow

import (
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
)

func transactionDNSTCPPacket(t *testing.T, seq, ack uint32, syn, fin, server bool, payload []byte) []byte {
	t.Helper()
	raw := dnsTCPPacket(t, seq, syn, payload)
	p := gopacket.NewPacket(raw, layers.LayerTypeEthernet, gopacket.Default)
	eth := p.Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
	ip := p.Layer(layers.LayerTypeIPv4).(*layers.IPv4)
	tcp := p.Layer(layers.LayerTypeTCP).(*layers.TCP)
	if server {
		eth.SrcMAC, eth.DstMAC = eth.DstMAC, eth.SrcMAC
		ip.SrcIP, ip.DstIP = ip.DstIP, ip.SrcIP
		tcp.SrcPort, tcp.DstPort = tcp.DstPort, tcp.SrcPort
	}
	tcp.Ack, tcp.ACK, tcp.FIN = ack, ack != 0, fin
	if err := tcp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatal(err)
	}
	b := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(b, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, eth, ip, tcp, gopacket.Payload(payload)); err != nil {
		t.Fatal(err)
	}
	return append([]byte(nil), b.Bytes()...)
}

func TestTransactionDNSRetransmitAfterFINDoesNotBecomeTimeout(t *testing.T) {
	for _, fin := range []bool{false, true} {
		t.Run(fmt.Sprintf("fin=%v", fin), func(t *testing.T) {
			r := newDNSPacketReader()
			tracer := NewDNSFlowTracer()
			now := time.Now().Add(-7 * time.Second)
			// The server-side observer sees the response leave before a delayed
			// retransmitted query arrives. The peer need not have received the
			// response/ACK yet; TCP must discard the duplicate application bytes.
			r.Decode(transactionDNSTCPPacket(t, 100, 0, true, false, false, nil), now)
			r.Decode(transactionDNSTCPPacket(t, 499, 101, true, false, true, nil), now)
			r.Decode(transactionDNSTCPPacket(t, 101, 500, false, false, false, nil), now)
			msg := dnsQuestion(t, 46, "completed.test")
			data := make([]byte, 2+len(msg))
			binary.BigEndian.PutUint16(data, uint16(len(msg)))
			copy(data[2:], msg)
			request := transactionDNSTCPPacket(t, 101, 500, false, fin, false, data)
			replyData := append([]byte(nil), data...)
			replyData[4] |= 0x80
			ack := uint32(101 + len(data))
			if fin {
				ack++
			}
			reply := transactionDNSTCPPacket(t, 500, ack, false, false, true, replyData)
			feed := func(packet []byte, ts time.Time) (decoded, responded int) {
				t.Helper()
				for _, info := range r.Decode(packet, ts) {
					decoded++
					if tracer.updateDNSStats(info, nil) != nil {
						responded++
					}
				}
				return
			}
			q, _ := feed(request, now)
			_, responses := feed(reply, now.Add(time.Millisecond))
			if q != 1 || responses != 1 {
				t.Fatalf("control exchange incomplete: query=%d responses=%d", q, responses)
			}
			duplicate, _ := feed(request, now.Add(250*time.Millisecond))
			pending := tracer.statsMap.Len()
			timeouts := len(tracer.checkTimeoutDNSQuery())
			t.Logf("completed_exchanges=%d retransmit_decoded=%d new_pending=%d invented_timeouts=%d", responses, duplicate, pending, timeouts)
			if duplicate != 0 || pending != 0 || timeouts != 0 {
				t.Fatal("TCP retransmission after FIN became another DNS query/timeout")
			}
		})
	}
}

func transactionDNSMessage(t *testing.T) []byte {
	t.Helper()
	msg := dnsQuestion(t, 47, "generation.test")
	data := make([]byte, 2+len(msg))
	binary.BigEndian.PutUint16(data, uint16(len(msg)))
	copy(data[2:], msg)
	return data
}

func TestDNSClosedIdentitiesReleasePayloadAndYieldToLiveStreams(t *testing.T) {
	r := newDNSPacketReader()
	now := time.Now()
	for i := 0; i < dnsStreamCountLimit; i++ {
		k := dnsTCPKey{sport: uint16(i), dport: 53}
		r.tcp[k] = &dnsTCPStream{last: now, buf: make([]byte, 16), pending: []dnsSegment{{payload: make([]byte, 32)}}}
		r.bytes += 48
		r.closeTCP(k)
	}
	if r.bytes != 0 || len(r.tcp) != dnsStreamCountLimit || len(r.closed) != dnsStreamCountLimit {
		t.Fatal("closed identities retained payload or exceeded capacity")
	}
	for _, stream := range r.tcp {
		if stream.buf != nil || stream.pending != nil || !stream.closed {
			t.Fatal("closed payload reference retained")
		}
	}
	r.Decode(dnsTCPPacket(t, 100, true, nil), now)
	if activeDNSTCPStreams(r) != 1 || len(r.tcp) != dnsStreamCountLimit {
		t.Fatal("closed identities prevented live admission")
	}
	if got := r.Decode(dnsTCPPacket(t, 101, false, transactionDNSMessage(t)), now); len(got) != 1 || got[0].unverifiedTCP {
		t.Fatal("admitted live stream did not decode as verified")
	}
}

func TestDNSNewSYNReplacesClosedGeneration(t *testing.T) {
	r := newDNSPacketReader()
	now := time.Now()
	data := transactionDNSMessage(t)
	r.Decode(dnsTCPPacket(t, 100, true, nil), now)
	r.Decode(dnsTCPPacketWithFIN(t, 101, false, data, 40000, true), now)
	if got := r.Decode(dnsTCPPacket(t, 101, false, data), now); len(got) != 0 {
		t.Fatal("closed generation accepted duplicate payload")
	}
	r.Decode(dnsTCPPacket(t, 1000, true, nil), now)
	r.Decode(dnsTCPPacket(t, 1000, true, nil), now) // duplicate SYN preserves this generation
	if got := r.Decode(dnsTCPPacket(t, 1001, false, data), now); len(got) != 1 || got[0].unverifiedTCP {
		t.Fatal("new connection could not reuse the tuple")
	}
	r.cleanup(now.Add(31 * time.Second))
	if len(r.tcp) != 1 || len(r.closed) != 0 || r.bytes != 0 {
		t.Fatal("idle cleanup lost a reusable identity or retained payload")
	}
	for k := range r.tcp {
		r.closeTCP(k)
	}
	r.cleanup(now.Add(62 * time.Second))
	if len(r.tcp) != 0 || len(r.closed) != 0 || r.bytes != 0 {
		t.Fatal("expired closed identity references retained")
	}
}

func TestDNSUnverifiedTCPDoesNotInventTimeoutAfterIdentityExpiry(t *testing.T) {
	for _, handshake := range []bool{false, true} {
		r := newDNSPacketReader()
		tracer := NewDNSFlowTracer()
		now := time.Now().Add(-7 * time.Second)
		if handshake {
			r.Decode(dnsTCPPacket(t, 100, true, nil), now)
		}
		data := transactionDNSMessage(t)
		got := r.Decode(dnsTCPPacket(t, 101, false, data), now)
		if len(got) != 1 {
			t.Fatal("complete midstream DNS message was not decoded")
		}
		tracer.updateDNSStats(got[0], nil)
		timeouts := tracer.checkTimeoutDNSQuery()
		want := 0
		if handshake {
			want = 1
		}
		if len(timeouts) != want || tracer.statsMap.Len() != 0 {
			t.Fatalf("handshake=%v timeouts=%d pending=%d", handshake, len(timeouts), tracer.statsMap.Len())
		}
		// Matched requests still provide response data for late attachment.
		tracer.updateDNSStats(got[0], nil)
		replyData := append([]byte(nil), data...)
		replyData[4] |= 0x80
		reply := r.Decode(transactionDNSTCPPacket(t, 500, 101+uint32(len(data)), false, false, true, replyData), now.Add(time.Millisecond))
		if len(reply) != 1 || tracer.updateDNSStats(reply[0], nil) == nil {
			t.Fatal("late attachment discarded a matched response")
		}
	}
}

func TestDNSRSTClosesBothObservedDirections(t *testing.T) {
	r := newDNSPacketReader()
	now := time.Now()
	r.Decode(transactionDNSTCPPacket(t, 100, 0, true, false, false, nil), now)
	r.Decode(transactionDNSTCPPacket(t, 500, 101, true, false, true, nil), now)
	raw := transactionDNSTCPPacket(t, 101, 501, false, false, false, nil)
	p := gopacket.NewPacket(raw, layers.LayerTypeEthernet, gopacket.Default)
	eth := p.Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
	ip := p.Layer(layers.LayerTypeIPv4).(*layers.IPv4)
	tcp := p.Layer(layers.LayerTypeTCP).(*layers.TCP)
	tcp.RST = true
	if err := tcp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatal(err)
	}
	b := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(b, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, eth, ip, tcp); err != nil {
		t.Fatal(err)
	}
	r.Decode(b.Bytes(), now)
	if activeDNSTCPStreams(r) != 0 || len(r.closed) != 2 || r.bytes != 0 {
		t.Fatal("RST retained an active half of the connection")
	}
}

func TestDNSRepeatedSYNPreservesGenerationAndAcceptsUnseenPayload(t *testing.T) {
	r := newDNSPacketReader()
	now := time.Now()
	r.Decode(dnsTCPPacket(t, 100, true, nil), now)
	data := transactionDNSMessage(t)
	if got := r.Decode(dnsTCPPacket(t, 100, true, data), now); len(got) != 1 || got[0].unverifiedTCP {
		t.Fatal("Fast Open retry lost newly observed DNS bytes")
	}
	if got := r.Decode(dnsTCPPacket(t, 100, true, data), now); len(got) != 0 {
		t.Fatal("repeated SYN reset sequence tracking and decoded duplicate DNS")
	}
}
