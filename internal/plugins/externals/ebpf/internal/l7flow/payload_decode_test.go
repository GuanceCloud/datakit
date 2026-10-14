//go:build linux

package l7flow

import (
	"net"
	"testing"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
)

func payloadTestPacket(tb testing.TB, v6, vlan bool) []byte {
	tb.Helper()
	eth := &layers.Ethernet{SrcMAC: net.HardwareAddr{0, 1, 2, 3, 4, 5}, DstMAC: net.HardwareAddr{6, 7, 8, 9, 10, 11}, EthernetType: layers.EthernetTypeIPv4}
	tcp := &layers.TCP{SrcPort: 1000, DstPort: 80, Seq: 100, SYN: true, Window: 1024, Options: []layers.TCPOption{{OptionType: layers.TCPOptionKindTimestamps, OptionLength: 10, OptionData: []byte{0, 0, 0, 1, 0, 0, 0, 0}}}}
	var ip gopacket.NetworkLayer
	if v6 {
		eth.EthernetType = layers.EthernetTypeIPv6
		ip = &layers.IPv6{Version: 6, NextHeader: layers.IPProtocolTCP, HopLimit: 64, SrcIP: net.ParseIP("fd00::1"), DstIP: net.ParseIP("fd00::2")}
	} else {
		ip = &layers.IPv4{Version: 4, IHL: 5, TTL: 64, Protocol: layers.IPProtocolTCP, SrcIP: net.IP{10, 0, 0, 1}, DstIP: net.IP{10, 0, 0, 2}}
	}
	if err := tcp.SetNetworkLayerForChecksum(ip); err != nil {
		tb.Fatal(err)
	}
	parts := []gopacket.SerializableLayer{eth}
	if vlan {
		parts = append(parts, &layers.Dot1Q{Type: eth.EthernetType, VLANIdentifier: 42})
		eth.EthernetType = layers.EthernetTypeDot1Q
	}
	parts = append(parts, ip.(gopacket.SerializableLayer), tcp, gopacket.Payload("abcdef"))
	buf := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(buf, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, parts...); err != nil {
		tb.Fatal(err)
	}
	return buf.Bytes()
}
func TestPayloadReusableDecoderBoundaries(t *testing.T) {
	d := payloadDecoders.Get().(*payloadPacketDecoder)
	defer func() { d.reset(); payloadDecoders.Put(d) }()
	for _, v6 := range []bool{false, true} {
		for _, vlan := range []bool{false, true} {
			data := payloadTestPacket(t, v6, vlan)
			for i := 0; i < len(data); i++ {
				if _, _, ok := d.decode(17, data[:i]); ok {
					t.Fatalf("truncated packet accepted at %d", i)
				}
				d.reset()
			}
			key, tcp, ok := d.decode(17, data)
			if !ok || key.Netns != 17 || key.Sport != 1000 || key.Dport != 80 || string(tcp.Payload) != "abcdef" {
				t.Fatalf("valid packet lost: %v %v", key, ok)
			}
			d.reset()
			if d.tcp.Payload != nil || d.ipv4.SrcIP != nil || d.ipv6.SrcIP != nil {
				t.Fatal("decoder retained borrowed packet")
			}
		}
	}
}
func TestPayloadReusableDecoderIPv6ExtensionsAndFragments(t *testing.T) {
	plain := payloadTestPacket(t, true, false)
	for _, next := range []byte{43, 60} {
		// One standard eight-byte extension before the TCP header.
		data := append([]byte{}, plain[:54]...)
		data[20] = next
		data[18], data[19] = 0, byte(len(plain)-54+8)
		data = append(data, 6, 0, 0, 0, 0, 0, 0, 0)
		data = append(data, plain[54:]...)
		d := payloadDecoders.Get().(*payloadPacketDecoder)
		_, _, ok := d.decode(1, data)
		d.reset()
		payloadDecoders.Put(d)
		if !ok {
			t.Fatalf("extension %d lost TCP payload", next)
		}
	}
	fragment := append([]byte{}, plain...)
	fragment[20] = 44
	d := payloadDecoders.Get().(*payloadPacketDecoder)
	_, _, ok := d.decode(1, fragment)
	d.reset()
	payloadDecoders.Put(d)
	if ok {
		t.Fatal("IPv6 fragment used without reassembly")
	}
}
func FuzzPayloadReusableDecoder(f *testing.F) {
	f.Add(payloadTestPacket(f, false, false))
	f.Add(payloadTestPacket(f, true, true))
	f.Add([]byte{1, 2, 3})
	f.Fuzz(func(t *testing.T, data []byte) {
		d := payloadDecoders.Get().(*payloadPacketDecoder)
		_, tcp, ok := d.decode(1, data)
		if ok && tcp == nil {
			t.Fatal("accepted packet has no TCP")
		}
		d.reset()
		payloadDecoders.Put(d)
	})
}
func BenchmarkPayloadPacketDedup(b *testing.B) {
	for _, v6 := range []bool{false, true} {
		name := "IPv4"
		if v6 {
			name = "IPv6"
		}
		b.Run(name, func(b *testing.B) {
			c := newPayloadCapture()
			defer c.close()
			data := payloadTestPacket(b, v6, false)
			c.consume(1, 10, data)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				c.consume(1, 10, data)
			}
		})
	}
}
