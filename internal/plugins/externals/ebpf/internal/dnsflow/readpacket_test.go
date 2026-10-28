//go:build linux

package dnsflow

import (
	"net"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/stretchr/testify/require"
)

func serializeDNSPacket(t *testing.T, message *layers.DNS) []byte {
	t.Helper()
	ip := &layers.IPv4{Version: 4, TTL: 64, SrcIP: net.IPv4(10, 0, 0, 10),
		DstIP: net.IPv4(8, 8, 8, 8), Protocol: layers.IPProtocolUDP}
	udp := &layers.UDP{SrcPort: 43210, DstPort: 53}
	require.NoError(t, udp.SetNetworkLayerForChecksum(ip))
	if message.QR {
		ip.SrcIP, ip.DstIP = ip.DstIP, ip.SrcIP
		udp.SrcPort, udp.DstPort = udp.DstPort, udp.SrcPort
	}
	buf := gopacket.NewSerializeBuffer()
	require.NoError(t, gopacket.SerializeLayers(buf,
		gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true},
		&layers.Ethernet{SrcMAC: net.HardwareAddr{0, 1, 2, 3, 4, 5},
			DstMAC: net.HardwareAddr{0, 1, 2, 3, 4, 6}, EthernetType: layers.EthernetTypeIPv4},
		ip, udp, message))
	return buf.Bytes()
}

func TestDNSPacketReaderQueryMeta(t *testing.T) {
	for _, tc := range []struct {
		name      string
		queryType layers.DNSType
		wantType  string
	}{
		{"a", layers.DNSTypeA, "A"}, {"ns", layers.DNSTypeNS, "NS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := newDNSPacketReader()
			reader.netns = "fixture"
			stamp := time.Now()
			message := &layers.DNS{ID: 123, Questions: []layers.DNSQuestion{
				{Name: []byte("Example.COM"), Type: tc.queryType, Class: layers.DNSClassIN},
			}}
			decoded := reader.Decode(serializeDNSPacket(t, message), stamp)
			require.Len(t, decoded, 1)
			info := decoded[0]
			require.Equal(t, "example.com", info.QueryDomain)
			require.Equal(t, tc.wantType, info.QueryType)
			require.Equal(t, uint16(43210), info.Key.ClientPort)
			require.Equal(t, uint16(53), info.Key.ServerPort)
			require.Equal(t, uint16(123), info.Key.TransactionID)
			require.Equal(t, uint16(layers.DNSClassIN), info.Key.QuestionClass)
			require.Equal(t, "fixture", info.Key.NetNS)
			require.Equal(t, stamp, info.TS)
			require.True(t, info.Key.IsUDP)
			require.True(t, info.Key.IsV4)
		})
	}
}

func TestDNSPacketReaderOwnsAnswers(t *testing.T) {
	reader := newDNSPacketReader()
	stamp := time.Now()
	message := &layers.DNS{ID: 123, QR: true, Answers: []layers.DNSResourceRecord{
		{Name: []byte("mysql.default.svc.cluster.local"), Type: layers.DNSTypeA,
			Class: layers.DNSClassIN, IP: net.IPv4(172, 16, 162, 15)},
	}}
	data := serializeDNSPacket(t, message)
	decoded := reader.Decode(data, stamp)
	require.Len(t, decoded, 1)
	info := decoded[0]
	require.Len(t, info.Answers, 1)
	require.True(t, info.QR)
	require.Equal(t, uint16(43210), info.Key.ClientPort)
	require.Equal(t, uint16(53), info.Key.ServerPort)
	require.Equal(t, conv2arr(net.IP{10, 0, 0, 10}), info.Key.ClientIP)

	// AF_PACKET reuses borrowed packet bytes after Decode returns.
	clear(data)
	reader.Decode(serializeDNSPacket(t, &layers.DNS{ID: 124, QR: true}), stamp)
	answer := info.Answers[0]
	require.Equal(t, layers.DNSTypeA, answer.recordType)
	require.Equal(t, "mysql.default.svc.cluster.local", answer.name)
	require.Equal(t, "172.16.162.15", answer.ip)
}
