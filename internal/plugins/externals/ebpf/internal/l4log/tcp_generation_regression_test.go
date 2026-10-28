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

type generationPacket struct {
	dir      int8
	seq, ack uint32
	flags    TCPFlag
	data     string
}

func sendGenerationPacket(c *TCPConns, k PMeta, p generationPacket, ts int64) {
	if p.dir == directionRX {
		k.SrcIP, k.DstIP = k.DstIP, k.SrcIP
		k.SrcPort, k.DstPort = k.DstPort, k.SrcPort
	}
	c.update(p.dir, &k, &PktTCPHdr{Seq: p.seq, AckSeq: p.ack, Flags: p.flags, TS: ts}, 0, int64(len(p.data)), []byte(p.data), 0, false)
}
func newGenerationFixture() (*TCPConns, PMeta, int64) {
	c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
	c.trustLocal = true
	return c, PMeta{SrcIP: "10.23.0.1", DstIP: "10.23.0.2", SrcPort: 12345, DstPort: 45000}, time.Now().UnixNano()
}
func sendGenerationHandshake(c *TCPConns, k PMeta, client, server uint32, ts int64) {
	for i, p := range []generationPacket{{directionTX, client, 0, TCPSYN, ""}, {directionRX, server, client + 1, TCPSYN | TCPACK, ""}, {directionTX, client + 1, server + 1, TCPACK, ""}} {
		sendGenerationPacket(c, k, p, ts+int64(i))
	}
}
func TestRegressionMissingReuseSYNMustNotMergeGenerations(t *testing.T) {
	c, k, ts := newGenerationFixture()
	sendGenerationHandshake(c, k, 100, 500, ts)
	sendGenerationPacket(c, k, generationPacket{directionTX, 101, 501, TCPACK, "old"}, ts+3)
	_, old, _ := c.conns.pool.getMapAndV(k)
	// New SYN and previous close are absent from capture. The new SYN-ACK has both new ISNs.
	for i, p := range []generationPacket{{directionRX, 800, 102, TCPSYN | TCPACK, ""}, {directionTX, 102, 801, TCPACK, ""}, {directionTX, 102, 801, TCPACK, "new"}} {
		sendGenerationPacket(c, k, p, ts+4+int64(i))
	}
	_, active, _ := c.conns.pool.getMapAndV(k)
	c._ForceGather([]string{k.SrcIP})
	var total, established int64
	for _, v := range c.agg.data {
		total += v.bytesWritten
		established += v.tcpEstablished
	}
	t.Logf("same_generation=%t captured_bytes=6 exported_bytes=%d establishments=%d", old == active, total, established)
	if old == active || total != 6 || established != 2 {
		t.Fatal("new SYN-ACK reused old byte and lifecycle state")
	}
}
func TestRegressionForgottenByteHistoryMustNotRewindHandshake(t *testing.T) {
	c, k, ts := newGenerationFixture()
	sendGenerationHandshake(c, k, 100, 500, ts)
	// Nine disjoint observed ranges evict the original SYN byte from bounded accounting history.
	for i := 0; i < 9; i++ {
		sendGenerationPacket(c, k, generationPacket{directionTX, uint32(110 + i*10), 501, TCPACK, "a"}, ts+3+int64(i))
	}
	_, v, _ := c.conns.pool.getMapAndV(k)
	if v.tcpInfo.tcpState != TCPEstablished {
		t.Fatal("fixture not established")
	}
	floor := v.tcpInfo.flowTracker.tx.floor
	sendGenerationPacket(c, k, generationPacket{directionTX, 100, 0, TCPSYN, ""}, ts+20)
	t.Logf("remembered_syn=100 accounting_floor=%d state_after_delayed_syn=%d expected_state=%d", floor, v.tcpInfo.tcpState, TCPEstablished)
	if v.tcpInfo.tcpState != TCPEstablished {
		t.Fatal("byte-history eviction rewound a known established generation")
	}
}
func TestRegressionNewSYNAfterFailedHandshakeMustCreateGeneration(t *testing.T) {
	c, k, ts := newGenerationFixture()
	for i := 0; i < 4; i++ {
		sendGenerationPacket(c, k, generationPacket{directionTX, 100, 0, TCPSYN, ""}, ts+int64(i))
	}
	_, old, found := c.conns.twoMSLPool.getMapAndV(k)
	if !found || old.tcpInfo.RetransmitsSYN < 3 {
		t.Fatal("fixture did not retire failed handshake")
	}
	sendGenerationPacket(c, k, generationPacket{directionTX, 1000, 0, TCPSYN, ""}, ts+10)
	_, active, found := c.conns.pool.getMapAndV(k)
	t.Logf("new_active=%t reused_failed=%t retained_old_syn=%d current_old_syn=%d", found, old == active, 100, old.tcpInfo.synSeq)
	if !found || old == active || old.tcpInfo.synSeq != 100 {
		t.Fatal("failed handshake was mutated by a different connection's SYN")
	}
}
func TestRegressionDelayedThirdGenerationSYNMustNotReplaceLive(t *testing.T) {
	c, k, ts := newGenerationFixture()
	sendGenerationHandshake(c, k, 100, 500, ts)
	sendGenerationHandshake(c, k, 1000, 1500, ts+10)
	sendGenerationHandshake(c, k, 2000, 2500, ts+20)
	_, current, _ := c.conns.pool.getMapAndV(k)
	sendGenerationPacket(c, k, generationPacket{directionTX, 100, 0, TCPSYN, ""}, ts+30)
	_, after, _ := c.conns.pool.getMapAndV(k)
	t.Logf("current_isn=2000 after_delayed_old_syn=%d same_generation=%t retained=%d", after.tcpInfo.synSeq, after == current, c.conns.twoMSLPool.entries())
	if after != current {
		t.Fatal("delayed aliased generation replaced the live generation")
	}
}

func TestSYNACKWithOnlyServerISNChangedSplitsGeneration(t *testing.T) {
	for _, passive := range []bool{false, true} {
		c, k, ts := newGenerationFixture()
		send := func(p generationPacket, offset int64) {
			if passive {
				if p.dir == directionTX {
					p.dir = directionRX
				} else {
					p.dir = directionTX
				}
			}
			sendGenerationPacket(c, k, p, ts+offset)
		}
		for i, p := range []generationPacket{
			{directionTX, 100, 0, TCPSYN, ""}, {directionRX, 500, 101, TCPSYN | TCPACK, ""}, {directionTX, 101, 501, TCPACK, ""},
			{directionRX, 800, 101, TCPSYN | TCPACK, ""}, {directionTX, 101, 801, TCPACK, ""},
		} {
			send(p, int64(i))
		}
		_, current, ok := c.conns.pool.getMapAndV(k)
		wantRole := directionOutgoing
		if passive {
			wantRole = directionIncoming
		}
		if !ok || current.tcpInfo.synAckSeq != 800 || current.tcpInfo.direction != wantRole {
			t.Fatal("new SYN-ACK identity or role not preserved")
		}
		// Both retained and live generations have the same client ISN; the server
		// ISN must route a delayed SYN-ACK to the old one without replacing the live one.
		send(generationPacket{directionRX, 500, 101, TCPSYN | TCPACK, ""}, 10)
		_, after, _ := c.conns.pool.getMapAndV(k)
		if after != current || after.tcpInfo.tcpState != TCPEstablished {
			t.Fatal("old SYN-ACK corrupted live state")
		}
	}
}

func TestRetiredGenerationIndexReleasedWithConnections(t *testing.T) {
	c, k, ts := newGenerationFixture()
	for n := uint32(1); n <= 5; n++ {
		sendGenerationHandshake(c, k, n*100, n*100+50, ts+int64(n)*10)
	}
	if _, _, _, found := c.conns.twoMSLPool.getHandshake(k, directionTX, &PktTCPHdr{Seq: 100, Flags: TCPSYN}); !found {
		t.Fatal("first aliased generation missing")
	}
	c._ForceGather([]string{k.SrcIP})
	for _, pool := range []*connsMaps{&c.conns.pool, &c.conns.twoMSLPool} {
		for _, m := range pool.maps {
			if len(m.aliases) != 0 || len(m.m) != 0 {
				t.Fatal("retired generation index retained after drain")
			}
		}
	}
}
