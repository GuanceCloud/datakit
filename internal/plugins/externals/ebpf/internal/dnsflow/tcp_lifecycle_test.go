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

func TestDNSTCPFINBeforeFinalData(t *testing.T) {
	for _, early := range []bool{false, true} {
		r := newDNSPacketReader()
		now := time.Now()
		base := uint32(100)
		r.Decode(dnsTCPPacket(t, base, true, nil), now)
		base++
		msg := dnsQuestion(t, 42, "fin.test")
		data := make([]byte, 2+len(msg))
		binary.BigEndian.PutUint16(data, uint16(len(msg)))
		copy(data[2:], msg)
		r.Decode(dnsTCPPacket(t, base, false, data[:7]), now)
		fin := dnsTCPPacketWithFIN(t, base+uint32(len(data)), false, nil, 40000, true)
		if early {
			r.Decode(fin, now)
		}
		got := r.Decode(dnsTCPPacket(t, base+7, false, data[7:]), now)
		if !early {
			r.Decode(fin, now)
		}
		t.Logf("FIN_before_tail=%t decoded=%d", early, len(got))
		if len(got) != 1 {
			t.Errorf("all DNS bytes were captured but early FIN erased reassembly")
		}
	}
}

func TestDNSCompletedReorderReleasesPayload(t *testing.T) {
	r := newDNSPacketReader()
	now := time.Now()
	dns := &layers.DNS{ID: 43, Questions: []layers.DNSQuestion{{Name: []byte("padding.test"), Type: layers.DNSTypeA, Class: layers.DNSClassIN}}, Additionals: []layers.DNSResourceRecord{{Type: layers.DNSTypeOPT, Class: layers.DNSClass(4096), OPT: []layers.DNSOPT{{Code: layers.DNSOptionCode(12), Data: make([]byte, 32768)}}}}}
	buf := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(buf, gopacket.SerializeOptions{FixLengths: true}, dns); err != nil {
		t.Fatal(err)
	}
	msg := buf.Bytes()
	data := make([]byte, 2+len(msg))
	binary.BigEndian.PutUint16(data, uint16(len(msg)))
	copy(data[2:], msg)
	for i := 0; i < 1024; i++ {
		packet := func(seq uint32, syn bool, payload []byte) []byte {
			return dnsTCPPacketWithFIN(t, seq, syn, payload, uint16(40000+i), false)
		}
		r.Decode(packet(100, true, nil), now)
		r.Decode(packet(108, false, data[7:]), now)
		if got := r.Decode(packet(101, false, data[:7]), now); len(got) != 1 {
			t.Fatalf("valid padded DNS packet did not reassemble: %d", len(got))
		}
	}
	retained := 0
	for _, s := range r.tcp {
		if len(s.pending) != 0 {
			t.Fatal("stream not drained")
		}
		for _, v := range s.pending[:cap(s.pending)] {
			retained += len(v.payload)
		}
	}
	t.Logf("streams=%d logical_bytes=%d retained_completed_payload_bytes=%d limit=%d", len(r.tcp), r.bytes, retained, dnsStreamMemoryLimit)
	if r.bytes != 0 {
		t.Fatalf("completed messages retained logical bytes: %d", r.bytes)
	}
	if retained > 0 {
		t.Error("completed reorder backing retains payload outside the reassembly budget")
	}
}

func dnsTCPPacketWithFIN(t *testing.T, seq uint32, syn bool, payload []byte, port uint16, fin bool) []byte {
	t.Helper()
	raw := dnsTCPPacket(t, seq, syn, payload)
	p := gopacket.NewPacket(raw, layers.LayerTypeEthernet, gopacket.Default)
	eth := p.Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
	ip := p.Layer(layers.LayerTypeIPv4).(*layers.IPv4)
	tcp := p.Layer(layers.LayerTypeTCP).(*layers.TCP)
	tcp.SrcPort = layers.TCPPort(port)
	tcp.FIN = fin
	if err := tcp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatal(err)
	}
	b := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(b, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, eth, ip, tcp, gopacket.Payload(payload)); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestDNSTCPFINWithReorderedPayload(t *testing.T) {
	for _, base := range []uint32{100, 0xfffffff0} {
		for _, duplicateFIN := range []bool{false, true} {
			r := newDNSPacketReader()
			now := time.Now()
			r.Decode(dnsTCPPacket(t, base, true, nil), now)
			base++
			msg := dnsQuestion(t, 44, "fin-data.test")
			data := make([]byte, 2+len(msg))
			binary.BigEndian.PutUint16(data, uint16(len(msg)))
			copy(data[2:], msg)
			tail := dnsTCPPacketWithFIN(t, base+7, false, data[7:], 40000, true)
			if got := r.Decode(tail, now); len(got) != 0 {
				t.Fatal("FIN payload crossed a gap")
			}
			if duplicateFIN {
				r.Decode(tail, now)
			}
			got := r.Decode(dnsTCPPacket(t, base, false, data[:7]), now)
			if len(got) != 1 || got[0].QueryDomain != "fin-data.test" || r.bytes != 0 || activeDNSTCPStreams(r) != 0 {
				t.Fatalf("base=%x duplicate=%v decoded=%d streams=%d bytes=%d",
					base, duplicateFIN, len(got), len(r.tcp), r.bytes)
			}
		}
	}
}

func TestDNSTCPFINWithRetransmittedPayloadReleasesStream(t *testing.T) {
	r := newDNSPacketReader()
	now := time.Now()
	r.Decode(dnsTCPPacket(t, 100, true, nil), now)
	msg := dnsQuestion(t, 45, "fin-retransmit.test")
	data := make([]byte, 2+len(msg))
	binary.BigEndian.PutUint16(data, uint16(len(msg)))
	copy(data[2:], msg)
	if got := r.Decode(dnsTCPPacket(t, 101, false, data), now); len(got) != 1 {
		t.Fatal("initial message not decoded")
	}
	if got := r.Decode(dnsTCPPacketWithFIN(t, 101, false, data, 40000, true), now); len(got) != 0 || activeDNSTCPStreams(r) != 0 || r.bytes != 0 {
		t.Fatal("retransmitted payload with FIN duplicated data or retained stream")
	}
}

func activeDNSTCPStreams(r *dnsPacketReader) int {
	n := 0
	for _, s := range r.tcp {
		if !s.closed {
			n++
		}
	}
	return n
}
