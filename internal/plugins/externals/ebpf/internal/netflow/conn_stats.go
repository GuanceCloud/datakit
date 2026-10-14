//go:build linux
// +build linux

package netflow

//go:generate go run ../c/genlayout -target netflow

import (
	"fmt"
	"unsafe"
)

type ConnectionInfo struct {
	Saddr [4]uint32
	Daddr [4]uint32
	Sport uint32
	Dport uint32
	Pid   uint32
	Netns uint32
	Meta  uint32

	NATDaddr [4]uint32
	NATDport uint32

	ProcessName string
	ServiceName string
}

func ReadConnInfo(conn *ConnectionInfoC, dnatAddr [4]uint32, dnatPort uint32) ConnectionInfo {
	return ConnectionInfo{
		Saddr:    (*(*[4]uint32)(unsafe.Pointer(&conn.saddr))), //nolint:gosec
		Daddr:    (*(*[4]uint32)(unsafe.Pointer(&conn.daddr))), //nolint:gosec
		Sport:    uint32(conn.sport),
		Dport:    uint32(conn.dport),
		Pid:      conn.pid,
		Netns:    conn.netns,
		Meta:     conn.meta,
		NATDaddr: dnatAddr, //nolint:gosec
		NATDport: dnatPort,
	}
}

func (conn ConnectionInfo) String() string {
	return fmt.Sprintf("%s:%d -> %s:%d, pid:%d, tcp:%t",
		U32BEToIP(conn.Saddr, true), conn.Sport,
		U32BEToIP(conn.Daddr, true), conn.Dport,
		conn.Pid, ConnProtocolIsTCP(conn.Meta))
}

type ConnectionStats struct {
	SentBytes   uint64
	RecvBytes   uint64
	SentPackets uint64
	RecvPackets uint64
	Timestamp   uint64
	Flags       uint32

	NATDaddr [4]uint32
	NATDport uint32

	Direction uint8
}

type ConnectionTCPStats struct {
	StateTransitions uint16
	Retransmits      int32
	Rtt              uint32
	RttVar           uint32
	ConnectAttempts  uint32
	ConnectFailures  uint32
	CloseWait        uint32
	LastAck          uint32
	TimeWait         uint32
}

type ConncetionClosedInfo struct {
	Info     ConnectionInfo
	Stats    ConnectionStats
	TCPStats ConnectionTCPStats
}

const (
	ConnL3Mask uint32 = 0xFF
	ConnL3IPv4 uint32 = 0x00 // 0x00
	ConnL3IPv6 uint32 = 0x01 // 0x01

	ConnL4Mask uint32 = 0xFF00
	ConnL4TCP  uint32 = 0x0000 // 0x00 << 8
	ConnL4UDP  uint32 = 0x0100 // 0x01 << 8
)

const (
	ConnDirectionAuto = iota
	ConnDirectionIncoming
	ConnDirectionOutgoing
	ConnDirectionUnknown
)

//nolint:stylecheck
const (
	TCP_ESTABLISHED = iota + 1
	TCP_SYN_SENT
	TCP_SYN_RECV
	TCP_FIN_WAIT1
	TCP_FIN_WAIT2
	TCP_TIME_WAIT
	TCP_CLOSE
	TCP_CLOSE_WAIT
	TCP_LAST_ACK
	TCP_LISTEN
	TCP_CLOSING
	TCP_NEW_SYN_RECV
	TCP_MAX_STATES
)

func ConnProtocolIsTCP(meta uint32) bool {
	return (meta & ConnL4Mask) == ConnL4TCP
}

func ConnAddrIsIPv4(meta uint32) bool {
	return (meta & ConnL3Mask) == ConnL3IPv4
}

func ConnDirection2Str(direction uint8) string {
	switch direction {
	case ConnDirectionIncoming:
		return DirectionIncoming
	case ConnDirectionOutgoing:
		return DirectionOutgoing
	default:
		// Preserve the existing external fallback. Local diagnostics retain
		// unknown roles until connect, accept or packet evidence resolves them.
		return DirectionOutgoing
	}
}

func ConnIPv4Type(addr uint32) string {
	ip := U32IP4(addr)

	if ip.IsPrivate() {
		return "private"
	}

	if ip.IsLoopback() {
		return "loopback"
	}

	if ip.IsMulticast() {
		return "multicast"
	}
	return "other"
}

func ConnIPv6Type(addr [4]uint32) string {
	ip := U32IP6(addr)

	if ip.IsPrivate() {
		return "private"
	}

	if ip.IsLoopback() {
		return "loopback"
	}

	if ip.IsMulticast() {
		return "multicast"
	}

	return "other"
}

type ConnFullStats struct {
	Extra    *networkSummary `json:"-"`
	Stats    ConnectionStats
	TCPStats ConnectionTCPStats

	TotalClosed      int64
	TotalEstablished int64
	// RttCount         int64
	// RttAvgNs         float64
}

func observedTCPEstablishment(_ ConnectionStats, tcp ConnectionTCPStats) int64 {
	// Fast Open can return application bytes while still in SYN_SENT/SYN_RECV.
	// Live socket sampling supplies the state for connections predating attach.
	if tcp.StateTransitions&(1<<TCP_ESTABLISHED) != 0 {
		return 1
	}
	return 0
}

func establishmentDelta(previous ConnFullStats, stats ConnectionStats, tcp ConnectionTCPStats) int64 {
	if observedTCPEstablishment(previous.Stats, previous.TCPStats) == 0 {
		return observedTCPEstablishment(stats, tcp)
	}
	return 0
}

// StatsOp fullConn = connStats op("+", "-", ...) fullConn.
func StatsOp(op string, fullConn ConnFullStats, connStats ConnectionStats) ConnFullStats {
	switch op {
	case "+":
		fullConn.Stats.SentBytes += connStats.SentBytes
		fullConn.Stats.RecvBytes += connStats.RecvBytes
		fullConn.Stats.SentPackets += connStats.SentPackets
		fullConn.Stats.RecvPackets += connStats.RecvPackets
	case "-":
		fullConn.Stats.SentBytes = counterDelta(connStats.SentBytes, fullConn.Stats.SentBytes)
		fullConn.Stats.RecvBytes = counterDelta(connStats.RecvBytes, fullConn.Stats.RecvBytes)
		fullConn.Stats.SentPackets = counterDelta(connStats.SentPackets, fullConn.Stats.SentPackets)
		fullConn.Stats.RecvPackets = counterDelta(connStats.RecvPackets, fullConn.Stats.RecvPackets)
	}
	fullConn.Stats.Direction = connStats.Direction
	fullConn.Stats.Flags = connStats.Flags
	fullConn.Stats.Timestamp = connStats.Timestamp
	return fullConn
}

// StatsTCPOp op: operator; fullConn: a saved connection statistics; connStat: new connection statistics; tcpstats: TCP statistics.
func StatsTCPOp(op string, fullConn ConnFullStats, connStats ConnectionStats,
	tcpstats ConnectionTCPStats,
) ConnFullStats {
	fullConn = StatsOp(op, fullConn, connStats)
	diffCounter := func(cur, prev uint32) uint32 {
		if cur >= prev {
			return cur - prev
		}
		return 0
	}
	switch op {
	case "+":
		fullConn.TCPStats.Retransmits += tcpstats.Retransmits
		fullConn.TCPStats.ConnectAttempts += tcpstats.ConnectAttempts
		fullConn.TCPStats.ConnectFailures += tcpstats.ConnectFailures
		fullConn.TCPStats.CloseWait += tcpstats.CloseWait
		fullConn.TCPStats.LastAck += tcpstats.LastAck
		fullConn.TCPStats.TimeWait += tcpstats.TimeWait
	case "-":
		if tcpstats.Retransmits >= fullConn.TCPStats.Retransmits {
			fullConn.TCPStats.Retransmits = tcpstats.Retransmits - fullConn.TCPStats.Retransmits
		} else {
			fullConn.TCPStats.Retransmits = 0
		}
		fullConn.TCPStats.ConnectAttempts = diffCounter(tcpstats.ConnectAttempts, fullConn.TCPStats.ConnectAttempts)
		fullConn.TCPStats.ConnectFailures = diffCounter(tcpstats.ConnectFailures, fullConn.TCPStats.ConnectFailures)
		fullConn.TCPStats.CloseWait = diffCounter(tcpstats.CloseWait, fullConn.TCPStats.CloseWait)
		fullConn.TCPStats.LastAck = diffCounter(tcpstats.LastAck, fullConn.TCPStats.LastAck)
		fullConn.TCPStats.TimeWait = diffCounter(tcpstats.TimeWait, fullConn.TCPStats.TimeWait)
	}
	fullConn.TCPStats.Rtt = tcpstats.Rtt
	fullConn.TCPStats.RttVar = tcpstats.RttVar
	fullConn.TCPStats.StateTransitions = tcpstats.StateTransitions
	return fullConn
}
