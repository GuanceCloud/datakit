//go:build linux
// +build linux

package dnsflow

import (
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/afpacket"
	"github.com/google/gopacket/layers"
)

const dnsCaptureSocketBlocks = 8

type DNSParser struct {
	*gopacket.DecodingLayerParser
	layers     []gopacket.LayerType
	eth        *layers.Ethernet
	ipv4       *layers.IPv4
	ipv6       *layers.IPv6
	udp        *layers.UDP
	tcpSupport *tcpWithDNSSupport
	dns        *layers.DNS
	netns      string
}

func NewDNSParse() DNSParser {
	var eth layers.Ethernet
	var ipv4 layers.IPv4
	var ipv6 layers.IPv6
	var udp layers.UDP
	var tcpSupport tcpWithDNSSupport
	var dns layers.DNS

	l := []gopacket.DecodingLayer{
		&eth,
		&ipv4, &ipv6,
		&udp, &tcpSupport,
		&dns,
	}

	return DNSParser{
		gopacket.NewDecodingLayerParser(layers.LayerTypeEthernet, l...),
		[]gopacket.LayerType{},
		&eth,
		&ipv4, &ipv6,
		&udp, &tcpSupport,
		&dns,
		captureNetNS(),
	}
}

func NewTPacketDNS() (*afpacket.TPacket, error) {
	h, err := afpacket.NewTPacket(
		afpacket.OptNumBlocks(dnsCaptureSocketBlocks),
		afpacket.OptPollTimeout(time.Second),
	)
	if err != nil {
		return nil, err
	}
	dnsFilterRawInst, err := dnsSocketFilter()
	if err != nil {
		h.Close()
		return nil, err
	}
	err = h.SetBPF(dnsFilterRawInst)
	if err != nil {
		h.Close()
		return nil, err
	}
	return h, nil
}

type DNSStats struct {
	TS          time.Time
	RCODE       int
	RespTime    time.Duration
	Timeout     bool
	Responded   bool
	QueryDomain string
	QueryType   string
}

type DNSQAKey struct {
	NetNS         string
	Question      string
	QuestionType  string
	QuestionClass uint16
	TransactionID uint16 // DNS transaction ID
	IsUDP         bool   // UDP(true) TCP(false)
	IsV4          bool   // IPv4(true) IPv6(false)
	ClientPort    uint16 // Client Port
	ServerPort    uint16 // Server Port
	ClientIP      [4]uint32
	ServerIP      [4]uint32
}

type DNSPacketInfo struct {
	queuedBytes int64
	LossEpoch   uint64
	Key         DNSQAKey
	QR          bool // query(false) response(true)
	RCODE       uint8
	TS          time.Time
	QueryDomain string
	QueryType   string
	Answers     []dnsAnswer
}

type dnsAnswer struct {
	recordType layers.DNSType
	name       string
	ip         string
	ttl        uint32
	cname      string
}

func ReadPacketInfoFromDNSParser(ts time.Time, dnsParser *DNSParser) (*DNSPacketInfo, error) {
	pinfo := DNSPacketInfo{
		TS: ts,
	}
	if dnsParser == nil {
		return nil, fmt.Errorf("DnsParser: nil")
	}

	pinfo.Key.NetNS = dnsParser.netns
	haveDNSLayer := false
	for _, layer := range dnsParser.layers {
		switch layer {
		case layers.LayerTypeUDP:
			pinfo.Key.IsUDP = true
			pinfo.Key.ClientPort = uint16(dnsParser.udp.SrcPort)
			pinfo.Key.ServerPort = uint16(dnsParser.udp.DstPort)
		case layers.LayerTypeTCP:
			pinfo.Key.IsUDP = false
			pinfo.Key.ClientPort = uint16(dnsParser.tcpSupport.tcp.SrcPort)
			pinfo.Key.ServerPort = uint16(dnsParser.tcpSupport.tcp.DstPort)
		case layers.LayerTypeIPv4:
			pinfo.Key.IsV4 = true
			pinfo.Key.ClientIP = conv2arr(dnsParser.ipv4.SrcIP)
			pinfo.Key.ServerIP = conv2arr(dnsParser.ipv4.DstIP)
		case layers.LayerTypeIPv6:
			pinfo.Key.IsV4 = false
			pinfo.Key.ClientIP = conv2arr(dnsParser.ipv6.SrcIP)
			pinfo.Key.ServerIP = conv2arr(dnsParser.ipv6.DstIP)
		case layers.LayerTypeDNS:
			pinfo.Key.TransactionID = dnsParser.dns.ID
			pinfo.QR = dnsParser.dns.QR
			pinfo.RCODE = uint8(dnsParser.dns.ResponseCode)
			pinfo.Answers = snapshotDNSAnswers(dnsParser.dns.Answers)
			if len(dnsParser.dns.Questions) > 0 {
				question := dnsParser.dns.Questions[0]
				pinfo.QueryDomain = normalizeDNSDomain(string(question.Name))
				pinfo.QueryType = question.Type.String()
				pinfo.Key.QuestionClass = uint16(question.Class)
			}
			haveDNSLayer = true
		case gopacket.LayerTypeDecodeFailure, gopacket.LayerTypeFragment,
			gopacket.LayerTypePayload, gopacket.LayerTypeZero:
		default:
		}
	}

	if !haveDNSLayer {
		return nil, fmt.Errorf("no dns layer")
	}
	if pinfo.QR {
		pinfo.Key.ClientPort, pinfo.Key.ServerPort = pinfo.Key.ServerPort, pinfo.Key.ClientPort
		pinfo.Key.ClientIP, pinfo.Key.ServerIP = pinfo.Key.ServerIP, pinfo.Key.ClientIP
	}

	pinfo.Key.Question = pinfo.QueryDomain
	pinfo.Key.QuestionType = pinfo.QueryType
	return &pinfo, nil
}

// snapshotDNSAnswers detaches queued packet information from gopacket's
// reusable DNS decode buffer. Keep only the fields consumed by the address to
// domain cache so high-volume DNS traffic does not copy unrelated RDATA.
func snapshotDNSAnswers(answers []layers.DNSResourceRecord) []dnsAnswer {
	if len(answers) == 0 {
		return nil
	}

	snapshot := make([]dnsAnswer, 0, len(answers))
	for i := range answers {
		if answers[i].Class != layers.DNSClassIN {
			continue
		}
		switch answers[i].Type { //nolint:exhaustive
		case layers.DNSTypeA, layers.DNSTypeAAAA, layers.DNSTypeCNAME:
		default:
			continue
		}
		answer := dnsAnswer{
			recordType: answers[i].Type,
			name:       string(answers[i].Name),
			ttl:        answers[i].TTL,
			cname:      normalizeDNSDomain(string(answers[i].CNAME)),
		}
		if answers[i].IP != nil {
			answer.ip = answers[i].IP.String()
		}
		snapshot = append(snapshot, answer)
	}
	return snapshot
}

func conv2arr(ip net.IP) [4]uint32 {
	ipArr := [4]uint32{}
	switch len(ip) {
	case 4:
		ipArr[3] = uint32(ip[3])<<24 | uint32(ip[2])<<16 |
			uint32(ip[1])<<8 | uint32(ip[0])
	case 16:
		for i := 0; i < 4; i++ {
			ipArr[i] = uint32(ip[i*4+3])<<24 | uint32(ip[i*4+2])<<16 |
				uint32(ip[i*4+1])<<8 | uint32(ip[i*4])
		}
	}
	return ipArr
}

func captureNetNS() string {
	v, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(v, "net:["), "]")
}
