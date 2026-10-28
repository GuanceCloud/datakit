//go:build linux
// +build linux

package netflow

//go:generate go run ../c/genlayout -target netflow

import (
	"fmt"
	"unsafe"
)

const (
	natBindingCountMask uint32 = 0xffff0000
	natSocketClaimFlag  uint32 = 1 << 16
	natSocketProofFlag  uint32 = natSocketClaimFlag | 1<<15
	natConflictFlag     uint32 = 2 << 16
)

type ConnectionInfo struct {
	Saddr [4]uint32
	Daddr [4]uint32
	Sport uint32
	Dport uint32
	Pid   uint32
	Netns uint32
	Meta  uint32

	NATDaddr     [4]uint32
	NATDport     uint32
	natConflict  bool
	listenerRole bool
	dnsBound     bool

	ProcessName string
	ServiceName string

	dnsDomain string
}

// Packet evidence belongs to one allocation, even after its CT tuple is gone.
// Conflicting proof stays unknown across delayed snapshots and later scans.
func retainSocketNAT(info *ConnectionInfo, previous ConnectionInfo) {
	if info.natConflict || previous.natConflict {
		info.NATDaddr, info.NATDport = [4]uint32{}, 0
		info.natConflict = true
	} else if ConnProtocolIsTCP(info.Meta) && info.NATDport == 0 && previous.NATDport != 0 {
		info.NATDaddr, info.NATDport = previous.NATDaddr, previous.NATDport
	}
}

// A DNS candidate belongs to this socket generation, not to a later report's
// cache contents. Retaining an empty binding avoids guessing from future DNS.
func retainSocketDNS(info *ConnectionInfo, previous ConnectionInfo) {
	if ConnProtocolIsTCP(info.Meta) && previous.dnsBound {
		info.dnsDomain, info.dnsBound = previous.dnsDomain, true
	}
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
	Rtt              uint32
	RttVar           uint32
	ConnectAttempts  uint32
	ConnectFailures  uint32
	CloseWait        uint32
	LastAck          uint32
	TimeWait         uint32
	Retransmits      int64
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
		return DirectionUnknown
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

// Userspace-only evidence from the generation-validated native state stream.
// Bits 15..31 belong to NAT proof/publication; keep this marker independent.
// Sampling an already established socket in BPF does not set this flag.
const connFlagEstablishedEvent uint32 = 1 << 14

func observedTCPEstablishment(stats ConnectionStats, tcp ConnectionTCPStats) int64 {
	// Connect/accept or a native ESTABLISHED transition proves a new connection.
	// I/O can adopt an existing socket; sampling its state or its later FIN must
	// not manufacture an establishment in this collection window.
	if tcp.ConnectAttempts == 0 && stats.Flags&connFlagEstablishedEvent == 0 {
		return 0
	}
	// Accept can first observe CLOSE_WAIT after the peer's FIN, or LAST_ACK.
	// Fast Open data and FIN_WAIT1 still do not prove a completed handshake.
	const proven = 1<<TCP_ESTABLISHED | 1<<TCP_CLOSE_WAIT | 1<<TCP_LAST_ACK
	if tcp.StateTransitions&proven != 0 {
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
