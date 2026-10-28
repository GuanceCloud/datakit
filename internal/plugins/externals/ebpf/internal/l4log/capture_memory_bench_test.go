//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"testing"
)

func BenchmarkTCPPacketSeries(b *testing.B) {
	previous := enableNetlog
	enableNetlog = true
	defer func() { enableNetlog = previous }()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		log := TCPLog{}
		hdr := PktTCPHdr{TXRX: "tx", SrcMAC: "aa:bb:cc:dd:ee:01", DstMAC: "aa:bb:cc:dd:ee:02", Flags: TCPACK, Win: 65535}
		for packet := 0; packet < 256; packet++ {
			hdr.TS = int64(packet + 1)
			log.Handle(directionTX, nil, 0, &hdr, nil, 0)
		}
	}
}

func BenchmarkConnectionDirtyCycles(b *testing.B) {
	cm := newConnMap()
	keys := make([]PMeta, 1024)
	for i := range keys {
		keys[i] = PMeta{SrcIP: "10.0.0.1", DstIP: "10.0.0.2", SrcPort: uint16(i + 1), DstPort: 80}
		cm.insert(keys[i], &PValue{})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, key := range keys {
			cm.markDirty(key)
		}
		cm.clearDirty()
	}
}

// Include short connections so the setup cost is visible alongside the packet
// handling cost. Each iteration owns a fresh connection and both directions.
func BenchmarkTCPConnectionHandle(b *testing.B) {
	previous := enableNetlog
	defer func() { enableNetlog = previous }()
	request, response := []byte("request"), []byte("response")
	for _, netlog := range []bool{false, true} {
		name := "metrics"
		if netlog {
			name = "netlog"
		}
		b.Run(name, func(b *testing.B) {
			enableNetlog = netlog
			for _, ackOnly := range []bool{false, true} {
				name := "short_connection"
				if ackOnly {
					name = "ack_only"
				}
				b.Run(name, func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						var log TCPLog
						hdr := PktTCPHdr{TS: 1, Seq: 100, AckSeq: 200, Flags: TCPACK, Win: 65535,
							SrcMAC: "aa:bb:cc:dd:ee:01", DstMAC: "aa:bb:cc:dd:ee:02"}
						if ackOnly {
							for range 8 {
								log.Handle(directionTX, nil, 0, &hdr, nil, 0)
								hdr.TS++
							}
							continue
						}
						hdr.Flags = TCPSYN
						log.Handle(directionTX, nil, 0, &hdr, nil, 0)
						hdr.TS, hdr.Seq, hdr.AckSeq, hdr.Flags = 2, 200, 101, TCPSYN|TCPACK
						log.Handle(directionRX, nil, 0, &hdr, nil, 0)
						hdr.TS, hdr.Seq, hdr.AckSeq, hdr.Flags = 3, 101, 201, TCPACK
						log.Handle(directionTX, nil, 0, &hdr, nil, 0)
						hdr.TS = 4
						log.Handle(directionTX, request, int64(len(request)), &hdr, nil, 0)
						hdr.TS, hdr.Seq, hdr.AckSeq = 5, 201, 101+uint32(len(request))
						log.Handle(directionRX, response, int64(len(response)), &hdr, nil, 0)
						hdr.TS, hdr.Seq, hdr.AckSeq, hdr.Flags = 6, 101+uint32(len(request)), 201+uint32(len(response)), TCPFIN|TCPACK
						log.Handle(directionTX, nil, 0, &hdr, nil, 0)
						hdr.TS, hdr.Seq, hdr.AckSeq = 7, 201+uint32(len(response)), 102+uint32(len(request))
						log.Handle(directionRX, nil, 0, &hdr, nil, 0)
						hdr.TS, hdr.Seq, hdr.AckSeq, hdr.Flags = 8, 102+uint32(len(request)), 202+uint32(len(response)), TCPACK
						log.Handle(directionTX, nil, 0, &hdr, nil, 0)
						if log.metric.BytesWritten != int64(len(request)) || log.metric.BytesRead != int64(len(response)) || log.metric.Retransmits != 0 {
							b.Fatalf("unexpected connection accounting: %+v", log.metric)
						}
					}
				})
			}
		})
	}
}
