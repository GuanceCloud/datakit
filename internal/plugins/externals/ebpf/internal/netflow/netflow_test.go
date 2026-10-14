//go:build linux
// +build linux

package netflow

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/assert"
)

func TestClosedEventHandlerDropsShortRecord(t *testing.T) {
	tracer := NewNetFlowTracer(nil)

	done := make(chan struct{})
	go func() {
		tracer.ClosedEventHandler(0, nil, nil, nil)
		tracer.ClosedEventHandler(0, make([]byte, int(unsafe.Sizeof(flowKey{}))-1), nil, nil)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ClosedEventHandler blocked on short record")
	}

	select {
	case <-tracer.wakeup:
		t.Fatal("unexpected closed event queued for short record")
	default:
	}
}

func TestNetFlowTracerRunRejectsNilInputs(t *testing.T) {
	var tracer *NetFlowTracer
	if err := tracer.Run(context.Background(), nil, nil, time.Minute); err == nil {
		t.Fatal("expected nil tracer error")
	}

	tracer = NewNetFlowTracer(nil)
	if err := tracer.Run(context.Background(), nil, nil, time.Minute); err == nil {
		t.Fatal("expected nil runtime error")
	}
}

type caseConnT struct {
	connStats ConnFullStats
	conn      ConnectionInfo
	result    bool
}

func TestConnFilter(t *testing.T) {
	cases := []caseConnT{
		{
			conn: ConnectionInfo{
				Saddr: [4]uint32{0, 0, 0, 0x0100007F},
				Daddr: [4]uint32{0, 0, 0, 0x0100007F},
				Sport: 1, Dport: 1,
				Meta: ConnL3IPv4,
			},
			connStats: ConnFullStats{
				Stats: ConnectionStats{
					RecvBytes: 1,
					SentBytes: 1,
				},
			},
			result: false,
		},
		{
			conn: ConnectionInfo{
				Saddr: [4]uint32{0, 0, 0, 0x0101007F},
				Sport: 1, Dport: 1,
				Daddr: [4]uint32{0, 0, 0, 0x0100007F},
				Meta:  ConnL3IPv4,
			},
			connStats: ConnFullStats{
				Stats: ConnectionStats{
					RecvBytes: 0,
					SentBytes: 0,
				},
			},
			result: false,
		},
		{
			conn: ConnectionInfo{
				Saddr: [4]uint32{0, 0, 0, 0x01010080},
				Daddr: [4]uint32{0, 0, 0, 0x0100007F},
				Sport: 1, Dport: 1,
				Meta: ConnL3IPv4,
			},
			connStats: ConnFullStats{
				Stats: ConnectionStats{
					RecvBytes: 1,
					SentBytes: 0,
				},
			},
			result: true,
		},
		{
			conn: ConnectionInfo{
				Saddr: [4]uint32{0, 0, 0xffff0000, 0x0100007F},
				Daddr: [4]uint32{0, 0, 0xffff0000, 0x0100007F},
				Sport: 1, Dport: 1,
				Meta: ConnL3IPv6,
			},
			connStats: ConnFullStats{
				Stats: ConnectionStats{
					RecvBytes: 1,
					SentBytes: 1,
				},
			},
			result: false,
		},
		{
			conn: ConnectionInfo{
				Saddr: [4]uint32{0, 0, 0xffff0000, 0x0101008F},
				Daddr: [4]uint32{0, 0, 0xffff0000, 0x0100007F},
				Sport: 1, Dport: 1,
				Meta: ConnL3IPv6,
			},
			connStats: ConnFullStats{
				Stats: ConnectionStats{
					RecvBytes: 0,
					SentBytes: 0,
				},
			},
			result: false,
		},
		{
			conn: ConnectionInfo{
				Saddr: [4]uint32{0, 0, 0xffff0000, 0x0101008F},
				Daddr: [4]uint32{0, 0, 0xffff0000, 0x0100007F},
				Sport: 1, Dport: 1,
				Meta: ConnL3IPv6,
			},
			connStats: ConnFullStats{
				Stats: ConnectionStats{
					RecvBytes: 1,
					SentBytes: 0,
				},
			},
			result: true,
		},
		{
			conn: ConnectionInfo{
				Saddr: [4]uint32{0, 0, 0, 0},
				Daddr: [4]uint32{0, 0, 0xffff0000, 0x0100007F},
				Meta:  ConnL3IPv6,
			},
			connStats: ConnFullStats{
				Stats: ConnectionStats{
					RecvBytes: 1,
					SentBytes: 0,
				},
			},
			result: false,
		},
	}

	for k := 0; k < len(cases); k++ {
		if cases[k].result != ConnNotNeedToFilter(&cases[k].conn, &cases[k].connStats) {
			t.Errorf("test case %d", k)
		}
	}
}

type caseStatsOp struct {
	fullStats ConnFullStats
	connStats ConnectionStats
	tcpStats  ConnectionTCPStats
	resultMap map[string]ConnFullStats
}

func TestStatsOp(t *testing.T) {
	cases := caseStatsOp{
		fullStats: ConnFullStats{
			Stats: ConnectionStats{
				SentBytes:   1,
				RecvBytes:   1,
				SentPackets: 1,
				RecvPackets: 1,
				Direction:   ConnDirectionUnknown,
			},
			TCPStats: ConnectionTCPStats{
				Retransmits: 1,
				Rtt:         189000,
				RttVar:      20000,
			},
			TotalClosed:      1,
			TotalEstablished: 0,
		},
		connStats: ConnectionStats{
			SentBytes:   10,
			RecvBytes:   20,
			SentPackets: 10,
			RecvPackets: 20,
			Direction:   ConnDirectionIncoming,
		},
		tcpStats: ConnectionTCPStats{
			Retransmits: 2,
			Rtt:         180000,
			RttVar:      30000,
		},
		resultMap: map[string]ConnFullStats{
			"+": {
				Stats: ConnectionStats{
					SentBytes:   11,
					RecvBytes:   21,
					SentPackets: 11,
					RecvPackets: 21,
					Direction:   ConnDirectionIncoming,
				},
				TCPStats: ConnectionTCPStats{
					Retransmits: 3,
					Rtt:         180000,
					RttVar:      30000,
				},
			},
			"-": {
				Stats: ConnectionStats{
					SentBytes:   9,
					RecvBytes:   19,
					SentPackets: 9,
					RecvPackets: 19,
					Direction:   ConnDirectionIncoming,
				},
				TCPStats: ConnectionTCPStats{
					Retransmits: 1,
					Rtt:         180000,
					RttVar:      30000,
				},
			},
		},
	}

	for k, v := range cases.resultMap {
		r := StatsTCPOp(k, cases.fullStats, cases.connStats, cases.tcpStats)
		assert.Equal(t, v.Stats.Direction, r.Stats.Direction, "direction", k)
		assert.Equal(t, v.Stats.RecvBytes, r.Stats.RecvBytes, "recv_bytes", k)
		assert.Equal(t, v.Stats.SentBytes, r.Stats.SentBytes, "sent_bytes", k)
		assert.Equal(t, v.Stats.RecvPackets, r.Stats.RecvPackets, "recv_packets", k)
		assert.Equal(t, v.Stats.SentPackets, r.Stats.SentPackets, "sent_packets", k)

		assert.Equal(t, v.TCPStats.Retransmits, r.TCPStats.Retransmits, "retransmits", k)
		assert.Equal(t, v.TCPStats.Rtt, r.TCPStats.Rtt, "rtt", k)
		assert.Equal(t, v.TCPStats.RttVar, r.TCPStats.RttVar, "rtt_var", k)
	}
}

func TestConnMeta(t *testing.T) {
	var meta uint32
	meta = ConnL3IPv4 | ConnL4TCP
	assert.Equal(t, true, ConnAddrIsIPv4(meta))
	assert.Equal(t, true, ConnProtocolIsTCP(meta))

	meta = meta&(^ConnL3Mask) | ConnL3IPv6
	assert.Equal(t, false, ConnAddrIsIPv4(meta))
	meta = meta&(^ConnL4Mask) | ConnL4UDP
	assert.Equal(t, false, ConnProtocolIsTCP(meta))
}

func TestDirection(t *testing.T) {
	assert.Equal(t, "incoming", ConnDirection2Str(ConnDirectionIncoming))
	assert.Equal(t, "outgoing", ConnDirection2Str(ConnDirectionOutgoing))
	assert.Equal(t, "outgoing", ConnDirection2Str(ConnDirectionAuto))
	assert.Equal(t, "outgoing", ConnDirection2Str(ConnDirectionUnknown))
}

func TestIPv4Type(t *testing.T) {
	cases := map[uint32]string{
		// 172.16
		uint32(0x10AC): "private",
		// 172.31
		uint32(0x1FAC): "private",
		// 10.
		uint32(0x0A): "private",
		// 192.168
		uint32(0xA8C0): "private",
		// 224.
		uint32(0xE0): "multicast",
		// 239.
		uint32(0xEF): "multicast",
		// 127.
		uint32(0x7F): "loopback",
		// 101.2.3.4
		uint32(0x04030265): "other",
	}
	for k, v := range cases {
		assert.Equal(t, v, ConnIPv4Type(k))
	}
}

func TestU32BE2NETIp(t *testing.T) {
	cases := map[uint32]string{
		uint32(0x10AC):     "172.16.0.0",
		uint32(0x7F):       "127.0.0.0",
		uint32(0x04030265): "101.2.3.4",
	}
	for k, v := range cases {
		addr := [4]uint32{0, 0, 0, k}
		netip := U32BEToIP(addr, false)
		assert.Equal(t, netip.String(), v)
	}

	casesv6 := map[[4]uint32]string{
		{0x11aa00fe, 0, 0, 0}:      "fe00:aa11::",
		{0xef00, 0, 0, 0xaabbfeda}: "ef::dafe:bbaa",
	}

	for k, v := range casesv6 {
		netip := U32BEToIP(k, true)
		assert.Equal(t, netip.String(), v)
	}
}

func TestIPv6Type(t *testing.T) {
	cases := map[[4]uint32]string{
		// fc01::
		{0x000001fc, 0, 0, 0}: "private",
		// fd00::
		{0x000000fd, 0, 0, 0}: "private",
		// ff01::
		{0x000001ff, 0, 0, 0}: "multicast",
		// ::1
		{0, 0, 0, 0x01000000}: "loopback",
		// 2004:0400::
		{0x00040420, 0, 0, 0}: "other",
	}
	for k, v := range cases {
		assert.Equal(t, v, ConnIPv6Type(k))
	}
}

func TestIPPortFilterIn(t *testing.T) {
	cases := map[ConnectionInfo]bool{}
	c, _ := newConn(ConnL3IPv4, "127.1.0.1", "1.1.1.1", 1, 1, 1)
	cases[*c] = false
	c, _ = newConn(ConnL3IPv4, "12.1.0.1", "127.0.0.1", 1, 1, 1)
	cases[*c] = false
	c, _ = newConn(ConnL3IPv4, "12.1.0.1", "12.0.0.1", 0, 1, 1)
	cases[*c] = false
	c, _ = newConn(ConnL3IPv4, "12.1.0.1", "12.0.0.1", 1, 0, 1)
	cases[*c] = false
	c, _ = newConn(ConnL3IPv4, "12.1.0.1", "12.0.0.1", 1, 1, 1)
	cases[*c] = true
	c, _ = newConn(ConnL3IPv6, "2::1", "::1", 1, 1, 1)
	cases[*c] = false
	c, _ = newConn(ConnL3IPv6, "::1", "2::1", 1, 1, 1)
	cases[*c] = false
	c, _ = newConn(ConnL3IPv6, "2::1", "2::1", 1, 1, 1)
	cases[*c] = true
	for k, v := range cases {
		if IPPortFilterIn(&k) != v {
			t.Error(k)
		}
	}
}

func newConn(meta uint32, sip, dip string, sport, dport uint32, pid uint32) (*ConnectionInfo, error) {
	srcip := net.ParseIP(sip).To16() // 16 bytes
	dstip := net.ParseIP(dip).To16()
	if srcip == nil || dstip == nil {
		return nil, fmt.Errorf("parse ip failed")
	}

	conn := ConnectionInfo{
		Saddr: *(*[4]uint32)(unsafe.Pointer(&srcip[0])),
		Daddr: *(*[4]uint32)(unsafe.Pointer(&dstip[0])),
		Sport: sport,
		Dport: dport,
		Pid:   pid,
		Meta:  meta,
	}

	return &conn, nil
}
