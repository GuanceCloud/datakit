//go:build linux

package l7flow

import (
	"encoding/binary"
	"sync"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
)

type payloadExtensions struct{ layers.IPv6ExtensionSkipper }

func (*payloadExtensions) CanDecode() gopacket.LayerClass {
	return gopacket.NewLayerClass([]gopacket.LayerType{layers.LayerTypeIPv6Routing, layers.LayerTypeIPv6Destination})
}

type payloadPacketDecoder struct {
	parser    *gopacket.DecodingLayerParser
	decoded   []gopacket.LayerType
	eth       layers.Ethernet
	vlan      layers.Dot1Q
	ipv4      layers.IPv4
	ipv6      layers.IPv6
	extension payloadExtensions
	tcp       layers.TCP
}

var payloadDecoders = sync.Pool{New: func() any {
	d := &payloadPacketDecoder{decoded: make([]gopacket.LayerType, 0, 8)}
	d.parser = gopacket.NewDecodingLayerParser(layers.LayerTypeEthernet, &d.eth, &d.vlan, &d.ipv4, &d.ipv6, &d.extension, &d.tcp)
	d.parser.IgnoreUnsupported = true
	return d
}}

// The packet ring is borrowed only within consume. The cache owns any bytes
// that must survive the next read; decoder objects never keep the ring alive.
func (d *payloadPacketDecoder) reset() {
	d.eth = layers.Ethernet{}
	d.vlan = layers.Dot1Q{}
	d.ipv4 = layers.IPv4{}
	d.ipv6 = layers.IPv6{}
	d.extension = payloadExtensions{}
	d.tcp = layers.TCP{}
	d.decoded = d.decoded[:0]
}

func (d *payloadPacketDecoder) decode(ns uint32, data []byte) (payloadKey, *layers.TCP, bool) {
	key := payloadKey{Netns: ns}
	if err := d.parser.DecodeLayers(data, &d.decoded); err != nil || d.parser.Truncated {
		return key, nil, false
	}
	hasTCP, v4, v6 := false, false, false
	for _, layer := range d.decoded {
		switch layer {
		case layers.LayerTypeIPv4:
			v4 = true
		case layers.LayerTypeIPv6:
			v6 = true
		case layers.LayerTypeTCP:
			hasTCP = true
		}
	}
	if !hasTCP || len(d.tcp.Payload) == 0 && !d.tcp.SYN && !d.tcp.FIN && !d.tcp.RST {
		return key, nil, false
	}
	key.Sport, key.Dport = uint16(d.tcp.SrcPort), uint16(d.tcp.DstPort)
	switch {
	case v4:
		if d.ipv4.FragOffset != 0 || d.ipv4.Flags&layers.IPv4MoreFragments != 0 {
			return key, nil, false
		}
		key.Src[3], key.Dst[3] = binary.LittleEndian.Uint32(d.ipv4.SrcIP), binary.LittleEndian.Uint32(d.ipv4.DstIP)
	case v6:
		for i := 0; i < 4; i++ {
			key.Src[i] = binary.LittleEndian.Uint32(d.ipv6.SrcIP[i*4:])
			key.Dst[i] = binary.LittleEndian.Uint32(d.ipv6.DstIP[i*4:])
		}
	default:
		return key, nil, false
	}
	return key, &d.tcp, true
}
