// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package networkmetrics defines the network counter fields shared by the
// collector and its exported measurement documentation.
package networkmetrics

type Counter struct {
	Source      string
	Name        string
	Description string
}

// Counters returns the supported kernel sources and their public field names.
// Raw Linux names remain internal so kernel abbreviations do not define the
// platform schema.
func Counters() []Counter {
	return []Counter{
		{"TcpExt.ListenOverflows", "tcp_listen_overflows", "TCP listen queue overflows"},
		{"TcpExt.ListenDrops", "tcp_listen_drops", "Packets dropped by listening TCP sockets"},
		{"TcpExt.SyncookiesSent", "tcp_syn_cookies_sent", "TCP SYN cookies sent"},
		{"TcpExt.SyncookiesFailed", "tcp_syn_cookies_failed", "Invalid TCP SYN cookies received"},
		{"TcpExt.TCPReqQFullDoCookies", "tcp_syn_queue_full_cookies", "TCP SYN queue full events handled with SYN cookies"},
		{"TcpExt.TCPReqQFullDrop", "tcp_syn_queue_full_drops", "TCP SYN queue full events that dropped a request"},
		{"TcpExt.TCPBacklogDrop", "tcp_backlog_drops", "Packets dropped from the TCP socket backlog"},
		{"TcpExt.TCPRcvQDrop", "tcp_receive_queue_drops", "Packets dropped from the TCP receive queue"},
		{"TcpExt.TCPAbortOnMemory", "tcp_abort_memory", "TCP connections aborted under memory pressure"},
		{"TcpExt.TCPOrigDataSent", "tcp_original_data_segments_sent", "TCP segments sent with original data, excluding retransmissions"},
		{"TcpExt.TCPSynRetrans", "tcp_syn_retransmits", "TCP SYN or SYN-ACK retransmissions"},
		{"TcpExt.TCPRetransFail", "tcp_retransmit_failures", "Failed TCP retransmission attempts"},
		{"TcpExt.TCPSpuriousRtxHostQueues", "tcp_spurious_retransmits_host_queue", "Spurious TCP retransmissions caused by data retained in host queues"},
		{"TcpExt.TCPAbortOnClose", "tcp_abort_close", "TCP connections reset on close with unread data"},
		{"TcpExt.TCPAbortOnData", "tcp_abort_data", "TCP connections reset by an immediate abortive close"},
		{"TcpExt.TCPAbortOnTimeout", "tcp_abort_timeout", "TCP connections aborted on timeout"},
		{"Tcp.InSegs", "tcp_receive_segments", "TCP segments received; offload can affect segment counts"},
		{"Tcp.OutSegs", "tcp_send_segments", "TCP segments sent, excluding retransmitted segments"},
		{"Tcp.RetransSegs", "tcp_retransmit_segments", "TCP segments retransmitted"},
		{"Tcp.InErrors", "tcp_receive_errors", "TCP receive errors, including malformed headers or checksum errors"},
		{"Ip.InDiscards", "ipv4_receive_discards", "IPv4 packets discarded in the receive path"},
		{"Ip.OutDiscards", "ipv4_send_discards", "IPv4 packets discarded in the send path"},
		{"Ip6.InDiscards", "ipv6_receive_discards", "IPv6 packets discarded in the receive path"},
		{"Ip6.OutDiscards", "ipv6_send_discards", "IPv6 packets discarded in the send path"},
		{"Udp.InErrors", "udp_receive_errors", "IPv4 UDP receive errors; overlaps with buffer errors"},
		{"Udp.RcvbufErrors", "udp_receive_buffer_errors", "IPv4 UDP receive buffer errors"},
		{"Udp.SndbufErrors", "udp_send_buffer_errors", "IPv4 UDP send buffer errors"},
		{"Udp.NoPorts", "udp_no_port", "IPv4 UDP datagrams received for a port without a listener"},
		{"Udp6.InErrors", "udpv6_receive_errors", "IPv6 UDP receive errors; overlaps with buffer errors"},
		{"Udp6.RcvbufErrors", "udpv6_receive_buffer_errors", "IPv6 UDP receive buffer errors"},
		{"Udp6.SndbufErrors", "udpv6_send_buffer_errors", "IPv6 UDP send buffer errors"},
		{"Udp6.NoPorts", "udpv6_no_port", "IPv6 UDP datagrams received for a port without a listener"},
		{"UdpLite.InErrors", "udp_lite_receive_errors", "UDP-Lite receive errors"},
		{"UdpLite.RcvbufErrors", "udp_lite_receive_buffer_errors", "UDP-Lite receive buffer errors"},
		{"UdpLite.SndbufErrors", "udp_lite_send_buffer_errors", "UDP-Lite send buffer errors"},
		{"UdpLite.NoPorts", "udp_lite_no_port", "UDP-Lite datagrams received for a port without a listener"},
		{"Icmp.InErrors", "icmp_receive_errors", "ICMPv4 receive errors"},
		{"Icmp.InDestUnreachs", "icmp_receive_destination_unreachable", "ICMPv4 destination-unreachable messages received"},
		{"Icmp.OutDestUnreachs", "icmp_send_destination_unreachable", "ICMPv4 destination-unreachable messages sent"},
		{"Icmp.InTimeExcds", "icmp_receive_time_exceeded", "ICMPv4 time-exceeded messages received"},
		{"Icmp6.InDestUnreachs", "icmpv6_receive_destination_unreachable", "ICMPv6 destination-unreachable messages received"},
		{"Icmp6.OutDestUnreachs", "icmpv6_send_destination_unreachable", "ICMPv6 destination-unreachable messages sent"},
		{"Icmp6.InTimeExcds", "icmpv6_receive_time_exceeded", "ICMPv6 time-exceeded messages received"},
		{"Icmp6.InPktTooBigs", "icmpv6_receive_packet_too_big", "ICMPv6 packet-too-big messages received"},
		{"Icmp6.OutPktTooBigs", "icmpv6_send_packet_too_big", "ICMPv6 packet-too-big messages sent"},
		{"rx_errors", "interface_receive_errors", "Network interface receive errors"},
		{"rx_dropped", "interface_receive_drops", "Network interface receive drops"},
		{"tx_errors", "interface_send_errors", "Network interface transmit errors"},
		{"tx_dropped", "interface_send_drops", "Network interface transmit drops"},
	}
}

var counterNames = func() map[string]string {
	names := make(map[string]string)
	for _, counter := range Counters() {
		names[counter.Source] = counter.Name
	}
	return names
}()

// CounterName rejects unknown sources instead of creating undocumented fields.
func CounterName(source string) (string, bool) {
	name, ok := counterNames[source]
	return name, ok
}
