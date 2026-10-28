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
	"github.com/stretchr/testify/require"
)

func TestDNSTCPBufferCapacityAndIncompleteTail(t *testing.T) {
	r := newDNSPacketReader()
	now := time.Now()
	r.Decode(dnsTCPPacket(t, 100, true, nil), now)
	var data []byte
	for _, name := range []string{"first.test", "next.test"} {
		message := dnsQuestion(t, 42, name)
		data = binary.BigEndian.AppendUint16(data, uint16(len(message)))
		data = append(data, message...)
	}
	cut := len(data) - 5
	got := r.Decode(dnsTCPPacket(t, 101, false, data[:cut]), now)
	require.Len(t, got, 1)
	require.Equal(t, "first.test", got[0].QueryDomain)
	retained := 0
	for _, stream := range r.tcp {
		retained += cap(stream.buf)
	}
	require.Equal(t, retained, r.bytes)
	require.Greater(t, r.bytes, 0)
	got = r.Decode(dnsTCPPacket(t, 101+uint32(cut), false, data[cut:]), now)
	require.Len(t, got, 1)
	require.Equal(t, "next.test", got[0].QueryDomain)
	require.Zero(t, r.bytes)
}

func dnsBenchPacket(b *testing.B, seq uint32, syn bool, data []byte) []byte {
	b.Helper()
	eth := &layers.Ethernet{SrcMAC: []byte{1, 2, 3, 4, 5, 6}, DstMAC: []byte{6, 5, 4, 3, 2, 1}, EthernetType: layers.EthernetTypeIPv4}
	ip := &layers.IPv4{Version: 4, IHL: 5, TTL: 64, Protocol: layers.IPProtocolTCP, SrcIP: []byte{10, 0, 0, 1}, DstIP: []byte{10, 0, 0, 2}}
	tcp := &layers.TCP{SrcPort: 40000, DstPort: 53, Seq: seq, SYN: syn, ACK: !syn}
	require.NoError(b, tcp.SetNetworkLayerForChecksum(ip))
	wire := gopacket.NewSerializeBuffer()
	require.NoError(b, gopacket.SerializeLayers(wire, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, eth, ip, tcp, gopacket.Payload(data)))
	return wire.Bytes()
}

func BenchmarkDNSTCPFragmentedMessage(b *testing.B) {
	dns := &layers.DNS{ID: 43, Questions: []layers.DNSQuestion{{Name: []byte("padding.test"), Type: layers.DNSTypeA, Class: layers.DNSClassIN}},
		Additionals: []layers.DNSResourceRecord{{Type: layers.DNSTypeOPT, Class: 4096, OPT: []layers.DNSOPT{{Code: 12, Data: make([]byte, 32768)}}}}}
	wire := gopacket.NewSerializeBuffer()
	require.NoError(b, gopacket.SerializeLayers(wire, gopacket.SerializeOptions{FixLengths: true}, dns))
	data := binary.BigEndian.AppendUint16(nil, uint16(len(wire.Bytes())))
	data = append(data, wire.Bytes()...)
	packets := [][]byte{dnsBenchPacket(b, 100, true, nil)}
	for offset := 0; offset < len(data); offset += 256 {
		packets = append(packets, dnsBenchPacket(b, 101+uint32(offset), false, data[offset:min(offset+256, len(data))]))
	}
	now := time.Now()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reader := newDNSPacketReader()
		count := 0
		for _, packet := range packets {
			count += len(reader.Decode(packet, now))
		}
		if count != 1 || reader.bytes != 0 {
			b.Fatal("DNS reassembly mismatch")
		}
	}
}

func BenchmarkDNSAggregationRepeatedEndpoint(b *testing.B) {
	agg := FlowAgg{}
	key := DNSQAKey{IsV4: true, IsUDP: true, ClientIP: [4]uint32{0, 0, 0, 0x0100000a}, ServerIP: [4]uint32{0, 0, 0, 0x0200000a}, ClientPort: 40000, ServerPort: 53}
	stats := DNSStats{QueryDomain: "bench.test", QueryType: "A", RespTime: time.Millisecond}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := agg.Append(key, stats); err != nil {
			b.Fatal(err)
		}
	}
}

func TestDNSTCPBufferGrowthUsesAvailableBudget(t *testing.T) {
	reader := newDNSPacketReader()
	stream := &dnsTCPStream{buf: make([]byte, 4, 4), next: 4}
	reader.bytes = dnsStreamMemoryLimit - 3
	require.True(t, reader.appendTCPSegment(stream, 4, []byte{1, 2, 3}))
	require.Equal(t, 7, cap(stream.buf)) // Growth slack must fit the same budget.
	require.Equal(t, dnsStreamMemoryLimit, reader.bytes)
	require.False(t, reader.appendTCPSegment(stream, 7, []byte{4}))
	require.Equal(t, uint32(7), stream.next)
	require.Len(t, stream.buf, 7)
	stream.buf = stream.buf[:2]
	require.True(t, reader.appendTCPSegment(stream, 7, []byte{4}))
	require.Equal(t, dnsStreamMemoryLimit, reader.bytes) // Existing capacity is already charged.
}
