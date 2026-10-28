//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/afpacket"
	"golang.org/x/sys/unix"
)

// Build complete frames before applying the capture limit, so declared TCP bytes
// come from the packet header, independently of the collector's decoder/tracker.
func accountingFrame(ipv6, receive bool, seq uint32, size int) []byte {
	ipSize := 20
	if ipv6 {
		ipSize = 40
	}
	b := make([]byte, 14+ipSize+20+size)
	src, dst, sport, dport := byte(1), byte(2), uint16(40000), uint16(4000)
	if receive {
		src, dst, sport, dport = dst, src, dport, sport
	}
	ip := b[14:]
	if ipv6 {
		binary.BigEndian.PutUint16(b[12:], 0x86dd)
		ip[0], ip[6], ip[7] = 0x60, 6, 64
		binary.BigEndian.PutUint16(ip[4:], uint16(20+size))
		ip[8], ip[24] = 0xfd, 0xfd
		ip[23], ip[39] = src, dst
	} else {
		binary.BigEndian.PutUint16(b[12:], 0x0800)
		ip[0], ip[8], ip[9] = 0x45, 64, 6
		binary.BigEndian.PutUint16(ip[2:], uint16(ipSize+20+size))
		copy(ip[12:16], []byte{10, 23, 0, src})
		copy(ip[16:20], []byte{10, 23, 0, dst})
	}
	tcp := ip[ipSize:]
	binary.BigEndian.PutUint16(tcp, sport)
	binary.BigEndian.PutUint16(tcp[2:], dport)
	binary.BigEndian.PutUint32(tcp[4:], seq)
	tcp[12], tcp[13] = 0x50, byte(TCPACK)
	return b
}

func TestCapturedTCPBytesUseFullSequenceRanges(t *testing.T) {
	for _, vxlan := range []bool{false, true} {
		for _, ipv6 := range []bool{false, true} {
			for _, receive := range []bool{false, true} {
				for _, base := range []uint32{100, 0xfffffff0} {
					t.Run(fmt.Sprintf("vxlan=%t/ipv6=%t/receive=%t/base=%x", vxlan, ipv6, receive, base), func(t *testing.T) {
						c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
						c.trustLocal = true
						decoder, cache := NewPktDecoder(), newPacketStringCache()
						seen := make(map[int]bool)
						var expected int64
						for index, packet := range []struct{ start, size, captured int }{
							{0, 64766, 192}, {64766, 1378, 0}, // 66,144 declared bytes; neither body is fully captured.
							{0, 64766, 1450},  // A differently truncated retransmission must add zero.
							{66044, 400, 128}, // Partial overlap adds only the unseen tail.
							{66444, 7, 0},     // Even a short truncated frame carries a declared payload length.
							{66451, 64, 64},   // Complete frame exercises the fast decoder too.
						} {
							frame := accountingFrame(ipv6, receive, base+uint32(packet.start), packet.size)
							if vxlan {
								frame = accountingVXLANFrame(ipv6, frame)
							}
							length := len(frame)
							frame = frame[:length-packet.size+packet.captured]
							pktType := unix.PACKET_OUTGOING
							if receive {
								pktType = unix.PACKET_HOST
							}
							ci := gopacket.CaptureInfo{
								Timestamp: time.Unix(1, int64(index)), Length: length, CaptureLength: len(frame),
								AncillaryData: []interface{}{afpacket.AncillaryPktType{Type: uint(pktType)}},
							}
							c.handleCapturedPacket(decoder, nil, cache, frame, ci)
							for offset := packet.start; offset < packet.start+packet.size; offset++ {
								if !seen[offset] {
									seen[offset] = true
									expected++
								}
							}
							var read, written int64
							for _, pool := range c.conns.pool.maps {
								for _, value := range pool.m {
									read += value.tcpInfo.metric.BytesRead
									written += value.tcpInfo.metric.BytesWritten
								}
							}
							got, other := written, read
							if receive {
								got, other = read, written
							}
							if got != expected || other != 0 {
								t.Fatalf("packet %d: unique TCP bytes=%d opposite=%d, want %d/0", index, got, other, expected)
							}
						}
					})
				}
			}
		}
	}
}

// Run with DK_EBPF_L4_CAPTURE_INTEGRATION=1 as root in an isolated network namespace.
func TestNativeTCPByteAccountingWithSnaplen(t *testing.T) {
	if os.Getenv("DK_EBPF_L4_CAPTURE_INTEGRATION") != "1" {
		t.Skip("requires isolated privileged network namespace")
	}
	if os.Geteuid() != 0 {
		t.Fatal("requires root")
	}
	oldLog, oldHTTP, oldHTTP2 := enableNetlog, enableL7HTTP, enableL7HTTP2
	enableNetlog, enableL7HTTP, enableL7HTTP2 = false, false, false
	t.Cleanup(func() { enableNetlog, enableL7HTTP, enableL7HTTP2 = oldLog, oldHTTP, oldHTTP2 })
	nic, err := net.InterfaceByName("lo")
	if err != nil {
		t.Fatal(err)
	}
	h, err := newRawsocket(newBPFFilter(), afpacket.OptInterface("lo"), afpacket.OptNumBlocks(8))
	if err != nil {
		t.Fatal(err)
	}
	c := NewTCPConns(nil, "", "42", [2]string{"lo", "00:00:00:00:00:00"}, nil, nil, nil)
	c.hostNetwork, c.trustLocal = true, true
	ctx, cancel := context.WithCancel(context.Background())
	shared := &hostPeerSharedCapture{ctx: ctx, cancel: cancel, h: h, ns: "42", routes: map[int]*TCPConns{nic.Index: c}, done: make(chan struct{})}
	go shared.run()
	t.Cleanup(func() { cancel(); shared.stop() })
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close() //nolint:errcheck
	const requestBytes, responseBytes = 1<<20 + 123, 1<<18 + 71
	serverDone := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer conn.Close() //nolint:errcheck
		if err = conn.SetDeadline(time.Now().Add(10 * time.Second)); err == nil {
			var n int64
			n, err = io.CopyN(io.Discard, conn, requestBytes)
			if err == nil && n == requestBytes {
				n, err = io.Copy(conn, strings.NewReader(strings.Repeat("r", responseBytes)))
				if err == nil && n != responseBytes {
					err = io.ErrShortWrite
				}
			}
		}
		serverDone <- err
	}()
	conn, err := net.Dial("tcp4", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() //nolint:errcheck
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, err := io.Copy(conn, strings.NewReader(strings.Repeat("q", requestBytes))); err != nil || n != requestBytes {
		t.Fatalf("application request: bytes=%d err=%v", n, err)
	}
	if n, err := io.CopyN(io.Discard, conn, responseBytes); err != nil || n != responseBytes {
		t.Fatalf("application response: bytes=%d err=%v", n, err)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
	const expected = int64(requestBytes + responseBytes)
	deadline := time.Now().Add(5 * time.Second)
	for {
		var read, written int64
		c.conns.Lock()
		for _, pool := range [][]*connMap{c.conns.pool.maps, c.conns.twoMSLPool.maps} {
			for _, m := range pool {
				for _, v := range m.m {
					read += v.tcpInfo.metric.BytesRead
					written += v.tcpInfo.metric.BytesWritten
				}
			}
		}
		c.conns.Unlock()
		if read == expected && written == expected {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("application request=%d response=%d, captured read=%d written=%d, want %d each", requestBytes, responseBytes, read, written, expected)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	shared.stop()
	c._ForceGather([]string{"127.0.0.1"})
	var read, written int64
	for _, pt := range c.agg.ToPoint(nil, nil) {
		read += pt.Get("bytes_read").(int64)
		written += pt.Get("bytes_written").(int64)
	}
	if read != expected || written != expected {
		t.Fatalf("export aggregation read=%d written=%d, want %d each", read, written, expected)
	}
	t.Logf("2KiB snaplen: request=%d response=%d, both endpoint totals read=%d written=%d", requestBytes, responseBytes, read, written)
}

func accountingVXLANFrame(ipv6 bool, inner []byte) []byte {
	frame := accountingFrame(ipv6, false, 0, 0)
	frame = frame[:len(frame)-20]
	ip := frame[14:]
	if ipv6 {
		ip[6] = 17
	} else {
		ip[9] = 17
	}
	udpSize := 8 + 8 + len(inner)
	if ipv6 {
		binary.BigEndian.PutUint16(ip[4:], uint16(udpSize))
	} else {
		binary.BigEndian.PutUint16(ip[2:], uint16(20+udpSize))
	}
	udp := make([]byte, udpSize)
	binary.BigEndian.PutUint16(udp, 40000)
	binary.BigEndian.PutUint16(udp[2:], 4789)
	binary.BigEndian.PutUint16(udp[4:], uint16(udpSize))
	udp[8], udp[14] = 8, 1 // VXLAN I flag and VNI.
	copy(udp[16:], inner)
	return append(frame, udp...)
}

func TestImpossibleIPLengthDoesNotPoisonTCPAccounting(t *testing.T) {
	for _, ipv6 := range []bool{false, true} {
		for _, encapsulated := range []bool{false, true} {
			t.Run(fmt.Sprintf("ipv6=%t/vxlan=%t", ipv6, encapsulated), func(t *testing.T) {
				c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
				c.trustLocal = true
				decoder, cache := NewPktDecoder(), newPacketStringCache()
				frame := accountingFrame(ipv6, false, 100, 0)
				offset := 14 + 2
				if ipv6 {
					offset = 14 + 4
				}
				binary.BigEndian.PutUint16(frame[offset:], 65535)
				if encapsulated {
					frame = accountingVXLANFrame(ipv6, frame)
				}
				push := func(frame []byte) {
					t.Helper()
					c.handleCapturedPacket(decoder, nil, cache, frame, gopacket.CaptureInfo{
						Timestamp: time.Unix(1, 0), Length: len(frame), CaptureLength: len(frame),
						AncillaryData: []interface{}{afpacket.AncillaryPktType{Type: unix.PACKET_OUTGOING}},
					})
				}
				push(frame)
				if c.connCacheEntries() != 0 {
					t.Fatal("impossible length created TCP state")
				}
				frame = accountingFrame(ipv6, false, 100, 16)
				if encapsulated {
					frame = accountingVXLANFrame(ipv6, frame)
				}
				push(frame)
				var total int64
				for _, m := range c.conns.pool.maps {
					for _, v := range m.m {
						total += v.tcpInfo.metric.BytesWritten
					}
				}
				if total != 16 {
					t.Fatalf("normal same-sequence payload: got %d bytes, want 16", total)
				}
			})
		}
	}
}

func TestVXLANInnerLengthCannotBorrowOuterPadding(t *testing.T) {
	for _, ipv6 := range []bool{false, true} {
		c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
		c.trustLocal = true
		frame := accountingVXLANFrame(ipv6, accountingFrame(ipv6, false, 100, 16))
		ipHeader := 20
		if ipv6 {
			ipHeader = 40
		}
		// The inner IP header advertises 16 bytes outside the outer IP/UDP
		// datagram, although those bytes fit in the original padded frame.
		ipLengthOffset := 14 + 2
		if ipv6 {
			ipLengthOffset = 14 + 4
		}
		length := binary.BigEndian.Uint16(frame[ipLengthOffset:])
		binary.BigEndian.PutUint16(frame[ipLengthOffset:], length-16)
		udpLengthOffset := 14 + ipHeader + 4
		length = binary.BigEndian.Uint16(frame[udpLengthOffset:])
		binary.BigEndian.PutUint16(frame[udpLengthOffset:], length-16)
		c.handleCapturedPacket(NewPktDecoder(), nil, newPacketStringCache(), frame, gopacket.CaptureInfo{
			Timestamp: time.Unix(1, 0), Length: len(frame), CaptureLength: len(frame),
			AncillaryData: []interface{}{afpacket.AncillaryPktType{Type: unix.PACKET_OUTGOING}},
		})
		if c.connCacheEntries() != 0 {
			t.Fatalf("ipv6=%t: impossible inner length consumed outer padding", ipv6)
		}
	}
}

func accountingIPv6HopByHopFrame(seq uint32, size, extensionSize int) []byte {
	plain := accountingFrame(true, false, seq, size)
	headerEnd := minEthernetHeader + minIPv6Header
	frame := make([]byte, len(plain)+extensionSize)
	copy(frame, plain[:headerEnd])
	copy(frame[headerEnd+extensionSize:], plain[headerEnd:])
	frame[minEthernetHeader+6] = 0 // Hop-by-Hop follows the fixed IPv6 header.
	binary.BigEndian.PutUint16(frame[minEthernetHeader+4:], uint16(20+size+extensionSize))
	frame[headerEnd], frame[headerEnd+1] = 6, byte(extensionSize/8-1)
	return frame
}

func TestVXLANIPv6HopByHopPayloadAccounting(t *testing.T) {
	for _, outerIPv6 := range []bool{false, true} {
		for _, extensionSize := range []int{8, 16} {
			for _, size := range []int{0, 16} {
				for _, captured := range []int{0, size / 2, size} {
					t.Run(fmt.Sprintf("outerIPv6=%t/ext=%d/body=%d/captured=%d", outerIPv6, extensionSize, size, captured), func(t *testing.T) {
						c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
						c.trustLocal = true
						decoder, cache := NewPktDecoder(), newPacketStringCache()
						push := func(seq uint32, bodySize, captureSize int) int64 {
							t.Helper()
							frame := accountingVXLANFrame(outerIPv6, accountingIPv6HopByHopFrame(seq, bodySize, extensionSize))
							length := len(frame)
							frame = frame[:length-bodySize+captureSize]
							c.handleCapturedPacket(decoder, nil, cache, frame, gopacket.CaptureInfo{
								Timestamp: time.Unix(1, 0), Length: length, CaptureLength: len(frame),
								AncillaryData: []interface{}{afpacket.AncillaryPktType{Type: unix.PACKET_OUTGOING}},
							})
							var bytes int64
							for _, m := range c.conns.pool.maps {
								for _, v := range m.m {
									bytes += v.tcpInfo.metric.BytesWritten
								}
							}
							return bytes
						}
						if got := push(100, size, captured); got != int64(size) {
							t.Fatalf("TCP payload=%d, counted=%d; extension bytes must be excluded", size, got)
						}
						if got := push(100, 16, 16); got != 16 {
							t.Fatalf("same-sequence payload counted %d, want 16", got)
						}
						if got := push(116, 16, 8); got != 32 {
							t.Fatalf("next payload counted %d, want 32", got)
						}
						if got := push(132, 0, 0); got != 32 {
							t.Fatalf("pure ACK counted %d, want 32", got)
						}
					})
				}
			}
		}
	}
}

func TestCaptureDecoderReuseKeepsHeaderAndPaddingOutOfBytes(t *testing.T) {
	c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
	c.trustLocal = true
	decoder, cache := NewPktDecoder(), newPacketStringCache()
	type packetCase struct {
		ipv6, hop, ipOptions, tcpOptions, vxlan, truncated bool
	}
	cases := []packetCase{
		{ipv6: true, hop: true, vxlan: true},
		{ipv6: true, truncated: true},
		{ipOptions: true, truncated: true},
		{ipv6: true, hop: true, tcpOptions: true, vxlan: true},
		{tcpOptions: true},
		{ipv6: true, tcpOptions: true, truncated: true},
		{ipv6: true, hop: true},
		{ipOptions: true, tcpOptions: true, vxlan: true},
	}
	for index, tc := range cases {
		seq := uint32(100 + index*100)
		frame := accountingFrame(tc.ipv6, false, seq, 16)
		if tc.hop {
			frame = accountingIPv6HopByHopFrame(seq, 16, 8)
		}
		ipSize := 20
		if tc.ipv6 {
			ipSize = 40
		}
		if tc.hop {
			ipSize += 8
		}
		insert := func(at, size int) {
			next := make([]byte, len(frame)+size)
			copy(next, frame[:at])
			for i := at; i < at+size; i++ {
				next[i] = 1 // NOP for both IPv4 and TCP options.
			}
			copy(next[at+size:], frame[at:])
			frame = next
		}
		if tc.ipOptions {
			insert(14+ipSize, 4)
			ipSize += 4
			frame[14] = 0x46
		}
		if tc.tcpOptions {
			insert(14+ipSize+20, 12)
			frame[14+ipSize+12] = 0x80
		}
		if tc.ipv6 {
			binary.BigEndian.PutUint16(frame[14+4:], uint16(len(frame)-14-40))
		} else {
			binary.BigEndian.PutUint16(frame[14+2:], uint16(len(frame)-14))
		}
		if tc.vxlan {
			frame = accountingVXLANFrame(!tc.ipv6, frame)
		}
		original := len(frame)
		if tc.truncated {
			frame = frame[:len(frame)-8]
		} else {
			frame = append(frame, make([]byte, 24)...) // Link padding is outside IP/UDP lengths.
			original = len(frame)
		}
		c.handleCapturedPacket(decoder, nil, cache, frame, gopacket.CaptureInfo{
			Timestamp: time.Unix(1, int64(index)), Length: original, CaptureLength: len(frame),
			AncillaryData: []interface{}{afpacket.AncillaryPktType{Type: unix.PACKET_OUTGOING}},
		})
		var bytes int64
		for _, m := range c.conns.pool.maps {
			for _, v := range m.m {
				bytes += v.tcpInfo.metric.BytesWritten
			}
		}
		if want := int64(index+1) * 16; bytes != want {
			t.Fatalf("packet %d (%+v): bytes=%d, want %d", index, tc, bytes, want)
		}
	}
}
