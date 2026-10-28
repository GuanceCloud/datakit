//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dnsflow

import (
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
)

func TestDNSTCPFastOpenResponse(t *testing.T) {
	reader := newDNSPacketReader()
	tracer := NewDNSFlowTracer()
	at := time.Now().Add(-10 * time.Second)
	msg := transactionDNSMessage(t)
	reply := append([]byte(nil), msg...)
	reply[4] |= 0x80
	request := transactionDNSTCPPacket(t, 100, 0, true, false, false, msg)
	decoded := gopacket.NewPacket(request, layers.LayerTypeEthernet, gopacket.Default)
	eth := decoded.Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
	ip := decoded.Layer(layers.LayerTypeIPv4).(*layers.IPv4)
	tcp := decoded.Layer(layers.LayerTypeTCP).(*layers.TCP)
	tcp.Options = append(tcp.Options, layers.TCPOption{OptionType: 34, OptionLength: 10, OptionData: []byte{1, 2, 3, 4, 5, 6, 7, 8}})
	if err := tcp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatal(err)
	}
	serialized := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(serialized, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, eth, ip, tcp, gopacket.Payload(msg)); err != nil {
		t.Fatal(err)
	}
	queryCount, responseCount := 0, 0
	for _, info := range reader.Decode(serialized.Bytes(), at) {
		queryCount++
		tracer.updateDNSStats(info, nil)
	}
	for _, info := range reader.Decode(transactionDNSTCPPacket(t, 500, 101+uint32(len(msg)), true, false, true, reply), at.Add(10*time.Millisecond)) {
		if tracer.updateDNSStats(info, nil) != nil {
			responseCount++
		}
	}
	pending := tracer.statsMap.Len()
	timeouts := len(tracer.checkTimeoutDNSQuery())
	t.Logf("TFO query=%d response=%d pending=%d invented_timeouts=%d", queryCount, responseCount, pending, timeouts)
	if queryCount != 1 || responseCount != 1 || pending != 0 || timeouts != 0 {
		t.Fatal("valid TFO SYN-ACK response rejected")
	}
}
func TestDNSTCPStaleResetDoesNotCloseNewGeneration(t *testing.T) {
	reader := newDNSPacketReader()
	tracer := NewDNSFlowTracer()
	at := time.Now().Add(-10 * time.Second)
	msg := transactionDNSMessage(t)
	reply := append([]byte(nil), msg...)
	reply[4] |= 0x80
	reader.Decode(transactionDNSTCPPacket(t, 100, 0, true, false, false, nil), at)
	reader.Decode(transactionDNSTCPPacket(t, 500, 101, true, false, true, nil), at)
	reader.Decode(transactionDNSTCPPacket(t, 1000, 0, true, false, false, nil), at)
	reader.Decode(transactionDNSTCPPacket(t, 2000, 1001, true, false, true, nil), at)
	for _, info := range reader.Decode(transactionDNSTCPPacket(t, 1001, 2001, false, false, false, msg), at) {
		tracer.updateDNSStats(info, nil)
	}
	old := gopacket.NewPacket(transactionDNSTCPPacket(t, 501, 101, false, false, true, nil), layers.LayerTypeEthernet, gopacket.Default)
	eth := old.Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
	ip := old.Layer(layers.LayerTypeIPv4).(*layers.IPv4)
	tcp := old.Layer(layers.LayerTypeTCP).(*layers.TCP)
	tcp.RST = true
	if err := tcp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatal(err)
	}
	raw := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(raw, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, eth, ip, tcp); err != nil {
		t.Fatal(err)
	}
	reader.Decode(raw.Bytes(), at.Add(time.Millisecond))
	responses := 0
	for _, info := range reader.Decode(transactionDNSTCPPacket(t, 2001, 1001+uint32(len(msg)), false, false, true, reply), at.Add(10*time.Millisecond)) {
		if tracer.updateDNSStats(info, nil) != nil {
			responses++
		}
	}
	timeouts := len(tracer.checkTimeoutDNSQuery())
	t.Logf("new_generation_responses=%d invented_timeouts=%d", responses, timeouts)
	if responses != 1 || timeouts != 0 {
		t.Fatal("out-of-window reset from old generation killed current DNS stream")
	}
}

func dnsIdentityResetPacket(t *testing.T, seq, ack uint32, server bool) []byte {
	t.Helper()
	packet := gopacket.NewPacket(transactionDNSTCPPacket(t, seq, ack, false, false, server, nil), layers.LayerTypeEthernet, gopacket.Default)
	eth := packet.Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
	ip := packet.Layer(layers.LayerTypeIPv4).(*layers.IPv4)
	tcp := packet.Layer(layers.LayerTypeTCP).(*layers.TCP)
	tcp.RST = true
	if err := tcp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatal(err)
	}
	raw := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(raw, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, eth, ip, tcp); err != nil {
		t.Fatal(err)
	}
	return append([]byte(nil), raw.Bytes()...)
}
func TestDNSTCPFastOpenHandshakeRangeAndSplitResponse(t *testing.T) {
	for _, base := range []uint32{100, 0xfffffff0} {
		msg := transactionDNSMessage(t)
		reply := append([]byte(nil), msg...)
		reply[4] |= 0x80
		for _, ackBytes := range []uint32{0, 7, uint32(len(msg)), uint32(len(msg) + 1)} {
			reader := newDNSPacketReader()
			tracer := NewDNSFlowTracer()
			now := time.Now()
			infos := reader.Decode(transactionDNSTCPPacket(t, base, 0, true, false, false, msg), now)
			if len(infos) != 1 {
				t.Fatal("TFO request missing")
			}
			tracer.updateDNSStats(infos[0], nil)
			reader.Decode(transactionDNSTCPPacket(t, 500, base+1+ackBytes, true, false, true, nil), now)
			verified := false
			for _, stream := range reader.tcp {
				if stream.start == 501 {
					verified = stream.verified
				}
			}
			if verified != (ackBytes <= uint32(len(msg))) {
				t.Fatalf("base=%x ackBytes=%d verified=%v", base, ackBytes, verified)
			}
			if ackBytes != uint32(len(msg)) {
				continue
			}
			if len(reader.Decode(transactionDNSTCPPacket(t, 501, base+1+ackBytes, false, false, true, reply[:7]), now)) != 0 {
				t.Fatal("partial DNS exported")
			}
			responses := reader.Decode(transactionDNSTCPPacket(t, 508, base+1+ackBytes, false, false, true, reply[7:]), now.Add(time.Millisecond))
			if len(responses) != 1 || tracer.updateDNSStats(responses[0], nil) == nil {
				t.Fatal("TFO response lost after valid ACK/split")
			}
		}
	}
}
func TestDNSTCPValidResetStillClosesCurrentStreams(t *testing.T) {
	for _, base := range []uint32{100, 0xfffffff0} {
		for _, phase := range []string{"refused", "fast_open_refused", "established", "half_closed"} {
			reader := newDNSPacketReader()
			now := time.Now()
			var payload []byte
			if phase == "fast_open_refused" {
				payload = transactionDNSMessage(t)
			}
			reader.Decode(transactionDNSTCPPacket(t, base, 0, true, false, false, payload), now)
			seq, ack := uint32(0), base+1+uint32(len(payload))
			server := true
			if phase == "established" || phase == "half_closed" {
				reader.Decode(transactionDNSTCPPacket(t, 500, base+1, true, false, true, nil), now)
				seq, ack = 501, base+1
				if phase == "half_closed" {
					reader.Decode(transactionDNSTCPPacket(t, base+1, 501, false, true, false, nil), now)
					seq, ack, server = base+2, 501, false
				}
			}
			reader.Decode(dnsIdentityResetPacket(t, seq, ack, server), now)
			for _, stream := range reader.tcp {
				if !stream.closed {
					t.Fatalf("base=%x phase=%s valid RST ignored", base, phase)
				}
			}
		}
	}
}
