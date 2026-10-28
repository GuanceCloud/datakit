//go:build linux
// +build linux

package dnsflow

import (
	"net"
	"os"
	"strings"
	"time"

	"github.com/google/gopacket/afpacket"
	"github.com/google/gopacket/layers"
)

const (
	dnsCaptureSocketBlocks = 8
	// Sparse DNS traffic retires a block before its bytes fill. Eight default
	// 64 ms blocks cover only ~512 ms of reader scheduling stalls. Keep the
	// same 4 MiB and full GRO snap length, but retain 1.6 s of partial blocks.
	dnsCaptureBlockTimeout = 200 * time.Millisecond
)

type dnsCaptureSocket interface {
	dnsDrainSocket
	SocketStats() (afpacket.SocketStats, afpacket.SocketStatsV3, error)
	Close()
}

func NewTPacketDNS() (*afpacket.TPacket, error) {
	h, err := afpacket.NewTPacket(
		afpacket.OptNumBlocks(dnsCaptureSocketBlocks),
		afpacket.OptBlockTimeout(dnsCaptureBlockTimeout),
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
	TS            time.Time
	RCODE         int
	RespTime      time.Duration
	Timeout       bool
	Responded     bool
	unverifiedTCP bool
	QueryDomain   string
	QueryType     string
}

type DNSQAKey struct {
	// Local TCP identity only; aggregation and exported labels do not include it.
	TCPGeneration uint64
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
	queuedBytes   int64
	LossEpoch     uint64
	Key           DNSQAKey
	QR            bool // query(false) response(true)
	RCODE         uint8
	unverifiedTCP bool
	TS            time.Time
	QueryDomain   string
	QueryType     string
	Answers       []dnsAnswer
}

type dnsAnswer struct {
	recordType layers.DNSType
	name       string
	ip         string
	ttl        uint32
	cname      string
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
