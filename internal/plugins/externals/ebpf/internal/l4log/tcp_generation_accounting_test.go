//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"testing"
	"time"
)

func TestRegressionRSTAfterSYNACKMustCloseWithoutEstablishment(t *testing.T) {
	var tcp TCPLog
	key := PMeta{SrcIP: "10.23.0.1", DstIP: "10.23.0.2", SrcPort: 12345, DstPort: 45000}
	for _, p := range []struct {
		dir      int8
		seq, ack uint32
		flags    TCPFlag
		ts       int64
	}{
		{directionTX, 100, 0, TCPSYN, 1}, {directionRX, 500, 101, TCPSYN | TCPACK, 2}, {directionTX, 101, 501, TCPRST | TCPACK, 3},
	} {
		tcp.Handle(p.dir, nil, 0, &PktTCPHdr{Seq: p.seq, AckSeq: p.ack, Flags: p.flags, TS: p.ts}, &key, 0)
	}
	t.Logf("state=%d established=%t closed=%t rst=%t", tcp.tcpState, tcp.metric.recEstab, tcp.Closed(), tcp.rstPkt)
	if !tcp.Closed() || tcp.metric.recEstab {
		t.Fatal("RST was treated as successful final handshake ACK")
	}
}
func TestRegressionObservedOutOfOrderBytesSurviveMissingGapAndRST(t *testing.T) {
	c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
	key := PMeta{SrcIP: "10.23.0.1", DstIP: "10.23.0.2", SrcPort: 12345, DstPort: 45000}
	now := time.Now().UnixNano()
	v := &PValue{lastGetTS: now, sMACEQ: true, tcpInfo: TCPLog{direction: directionOutgoing, tcpState: TCPEstablished}}
	for _, packet := range []struct {
		seq   uint32
		data  string
		flags TCPFlag
	}{{100, "aaaa", TCPACK}, {108, "cccc", TCPACK}, {112, "", TCPRST | TCPACK}} {
		v.tcpInfo.Handle(directionTX, []byte(packet.data), int64(len(packet.data)), &PktTCPHdr{Seq: packet.seq, Flags: packet.flags, TS: now}, &key, 0)
	}
	pool := newConnMap()
	pool.insert(key, v)
	pool.markDirty(key)
	c.snapshotNetworkLogEntry(pool, false, false, now, true, []string{key.SrcIP})
	var total int64
	for _, v := range c.agg.data {
		total += v.bytesWritten
	}
	t.Logf("observed_unique_payload_bytes=8 exported_bytes=%d", total)
	if total != 8 {
		t.Fatalf("captured out-of-order bytes disappeared behind a missing range: %d", total)
	}
}
func TestRegressionReusedTupleCaptureMustKeepBothPayloads(t *testing.T) {
	c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
	c.trustLocal = true
	local := PMeta{SrcIP: "10.23.0.1", DstIP: "10.23.0.2", SrcPort: 12345, DstPort: 45000}
	now := time.Now().UnixNano()
	for i, p := range []struct {
		dir      int8
		seq, ack uint32
		flags    TCPFlag
		data     string
	}{
		{directionTX, 100, 0, TCPSYN, ""}, {directionRX, 500, 101, TCPSYN | TCPACK, ""}, {directionTX, 101, 501, TCPACK, ""}, {directionTX, 101, 501, TCPACK, "old"},
		// The old close was not captured; the same tuple starts a new generation.
		{directionTX, 50, 0, TCPSYN, ""}, {directionRX, 800, 51, TCPSYN | TCPACK, ""}, {directionTX, 51, 801, TCPACK, ""}, {directionTX, 51, 801, TCPACK, "new"},
	} {
		k := local
		if p.dir == directionRX {
			k.SrcIP, k.DstIP = k.DstIP, k.SrcIP
			k.SrcPort, k.DstPort = k.DstPort, k.SrcPort
		}
		c.update(p.dir, &k, &PktTCPHdr{Seq: p.seq, AckSeq: p.ack, Flags: p.flags, TS: now + int64(i)}, 0, int64(len(p.data)), []byte(p.data), 0, false)
	}
	c._ForceGather([]string{local.SrcIP})
	var total, established int64
	for _, v := range c.agg.data {
		total += v.bytesWritten
		established += v.tcpEstablished
	}
	t.Logf("two_handshakes two_payloads expected_bytes=6 exported_bytes=%d establishments=%d", total, established)
	if total != 6 || established != 2 {
		t.Fatal("tuple reuse merged payload and lifecycle counters across TCP generations")
	}
}

func TestRepeatedAndLateSYNDoNotReplaceEstablishedGeneration(t *testing.T) {
	c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
	c.trustLocal = true
	key := PMeta{SrcIP: "10.23.0.1", DstIP: "10.23.0.2", SrcPort: 12345, DstPort: 45000}
	now := time.Now().UnixNano()
	for i, p := range []struct {
		dir      int8
		seq, ack uint32
		flags    TCPFlag
	}{
		{directionTX, 100, 0, TCPSYN}, {directionTX, 100, 0, TCPSYN},
		{directionRX, 500, 101, TCPSYN | TCPACK}, {directionTX, 101, 501, TCPACK},
		{directionTX, 100, 0, TCPSYN},
	} {
		k := key
		if p.dir == directionRX {
			k.SrcIP, k.DstIP = k.DstIP, k.SrcIP
			k.SrcPort, k.DstPort = k.DstPort, k.SrcPort
		}
		c.update(p.dir, &k, &PktTCPHdr{Seq: p.seq, AckSeq: p.ack, Flags: p.flags, TS: now + int64(i)}, 0, 0, nil, 0, false)
	}
	_, value, found := c.conns.pool.getMapAndV(key)
	if !found || c.connCacheEntries() != 1 || value.tcpInfo.tcpState != TCPEstablished {
		t.Fatal("retransmitted SYN rewound or replaced established state")
	}
	if value.tcpInfo.synfinTS[0] != now {
		t.Fatal("SYN retransmission changed handshake start")
	}
}

func TestLateInitialSYNAfterSYNACKKeepsHandshake(t *testing.T) {
	var tcp TCPLog
	tcp.Handle(directionRX, nil, 0, &PktTCPHdr{Seq: 500, AckSeq: 101, Flags: TCPSYN | TCPACK, TS: 2}, nil, 0)
	if tcp.startsNewGeneration(directionTX, &PktTCPHdr{Seq: 100, Flags: TCPSYN}) {
		t.Fatal("SYN-ACK failed to anchor the initial SYN sequence")
	}
	tcp.Handle(directionTX, nil, 0, &PktTCPHdr{Seq: 100, Flags: TCPSYN, TS: 1}, nil, 0)
	tcp.Handle(directionTX, nil, 0, &PktTCPHdr{Seq: 101, AckSeq: 501, Flags: TCPACK, TS: 3}, nil, 0)
	if tcp.tcpState != TCPEstablished || !tcp.metric.recEstab {
		t.Fatal("late initial SYN erased the observed SYN-ACK")
	}
}

func TestLateRetiredSYNDoesNotReplaceNewLiveGeneration(t *testing.T) {
	c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
	c.trustLocal = true
	key := PMeta{SrcIP: "10.23.0.1", DstIP: "10.23.0.2", SrcPort: 12345, DstPort: 45000}
	now := time.Now().UnixNano()
	send := func(seq uint32, ts int64) {
		k := key
		c.update(directionTX, &k, &PktTCPHdr{Seq: seq, Flags: TCPSYN, TS: ts}, 0, 0, nil, 0, false)
	}
	send(100, now)
	_, old, _ := c.conns.pool.getMapAndV(key)
	old.tcpInfo.tcpState = TCPClose
	c.markTCPTimeWait(&key)
	send(100, now+1)
	if c.conns.pool.entries() != 0 {
		t.Fatal("late retired SYN invented a new generation")
	}
	send(200, now+2)
	_, current, found := c.conns.pool.getMapAndV(key)
	if !found || current == old {
		t.Fatal("new SYN failed to create an independent generation")
	}
	send(100, now+3)
	_, after, _ := c.conns.pool.getMapAndV(key)
	if current != after || after.tcpInfo.synSeq != 200 {
		t.Fatal("old SYN replaced a newer live generation")
	}
}
