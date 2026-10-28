//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"math"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netrole"
)

func TestTCPWindowUsesLatestRoleWithoutSplittingCounters(t *testing.T) {
	for _, roles := range [][2]conndirection{
		{directionUnknown, directionOutgoing},
		{directionUnknown, directionIncoming},
		{directionIncoming, directionUnknown},
		{directionIncoming, directionOutgoing},
	} {
		c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
		key := PMeta{SrcIP: "10.23.0.1", DstIP: "10.23.0.2", SrcPort: 12000, DstPort: 45000}
		now := time.Now().UnixNano()
		value := &PValue{firstSeenTS: now, lastGetTS: now, sMACEQ: true, tcpInfo: TCPLog{
			direction: roles[0], roleSource: netrole.Protocol, tcpState: TCPEstablished,
			metric: TCPMetrics{BytesWritten: 100, BytesRead: 20, Retransmits: 1, recEstab: true},
		}}
		pool := newConnMap()
		pool.insert(key, value)
		nics := []string{key.SrcIP}
		pool.markDirty(key)
		c.snapshotNetworkLogEntry(pool, false, false, now, false, nics)
		if c.agg.Len() != 0 || value.tcpInfo.metric.BytesWritten != 100 {
			t.Fatal("detail gather prematurely committed live TCP counters")
		}
		value.tcpInfo.direction = roles[1]
		value.tcpInfo.metric.BytesWritten += 100
		value.tcpInfo.metric.BytesRead += 30
		value.tcpInfo.metric.Retransmits++
		pool.markDirty(key)
		c.snapshotNetworkLogEntry(pool, false, false, now, false, nics)
		// The reporting boundary must visit even a connection with no new packets
		// since its last detail gather.
		pool.markDirty(key)
		c.snapshotNetworkLogEntry(pool, false, false, now, true, nics)
		if c.agg.Len() != 1 {
			t.Fatalf("roles %v: got %d buckets", roles, c.agg.Len())
		}
		for k, v := range c.agg.data {
			if k.direction != roles[1].String() || v.bytesWritten != 200 || v.bytesRead != 50 || v.retransmits != 2 || v.tcpEstablished != 1 {
				t.Fatalf("roles %v: incorrect final accounting: %+v %+v", roles, k, v)
			}
			clientPort, serverPort := k.SPort, k.DPort
			if roles[1] == directionIncoming {
				clientPort, serverPort = k.DPort, k.SPort
			}
			if clientPort != math.MaxUint32 || (roles[1] == directionUnknown && serverPort != math.MaxUint32) {
				t.Fatalf("ephemeral port entered aggregate key: %+v", k)
			}
		}
		// After export, a later role change only affects the next window.
		c.agg.Clean()
		value.tcpInfo.direction = directionOutgoing
		value.tcpInfo.metric.BytesWritten = 7
		pool.markDirty(key)
		c.snapshotNetworkLogEntry(pool, false, false, now, true, nics)
		for _, v := range c.agg.data {
			if v.bytesWritten != 7 || v.bytesRead != 0 || v.retransmits != 0 || v.tcpEstablished != 0 {
				t.Fatalf("previous window replayed: %+v", v)
			}
		}
	}
}

func TestRemovedTCPSettlesUnreportedWindowOnce(t *testing.T) {
	for _, force := range []bool{false, true} {
		c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
		key := PMeta{SrcIP: "10.23.0.1", DstIP: "10.23.0.2", SrcPort: 12000, DstPort: 45000}
		now := time.Now().UnixNano()
		value := &PValue{lastGetTS: now, sMACEQ: true, tcpInfo: TCPLog{
			direction: directionOutgoing, roleSource: netrole.Observed, tcpState: TCPEstablished,
			metric: TCPMetrics{BytesWritten: 3 << 30, recEstab: true},
		}}
		pool := newConnMap()
		pool.insert(key, value)
		pool.markDirty(key)
		nics := []string{key.SrcIP}
		c.snapshotNetworkLogEntry(pool, false, false, now, false, nics)
		if !force {
			value.tcpInfo.tcpState = TCPClose
		}
		pool.markDirty(key)
		c.snapshotNetworkLogEntry(pool, false, force, now, false, nics)
		pool.markDirty(key)
		c.snapshotNetworkLogEntry(pool, false, force, now, true, nics)
		if c.agg.Len() != 1 {
			t.Fatalf("final bucket count: %d", c.agg.Len())
		}
		for _, v := range c.agg.data {
			wantClosed := int64(1)
			if force {
				wantClosed = 0
			}
			if v.bytesWritten != 3<<30 || v.tcpEstablished != 1 || v.tcpClosed != wantClosed {
				t.Fatalf("removed connection lost or repeated counters: %+v", v)
			}
		}
	}
}

func TestTCPAggregateBoundaryVisitsPreviouslyGatheredConnections(t *testing.T) {
	c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
	key := PMeta{SrcIP: "10.23.0.1", DstIP: "10.23.0.2", SrcPort: 12000, DstPort: 45000}
	now := time.Now().UnixNano()
	value := &PValue{lastGetTS: now, sMACEQ: true, tcpInfo: TCPLog{tcpState: TCPEstablished, metric: TCPMetrics{BytesWritten: 100}}}
	pool := newConnMap()
	pool.insert(key, value)
	pool.markDirty(key)
	c.conns.pool.maps = []*connMap{pool}
	nics := []string{key.SrcIP}
	c._Gather(nics)
	if c.agg.Len() != 0 {
		t.Fatal("detail gather committed TCP counters")
	}
	value.tcpInfo.observeRole(directionOutgoing, netrole.Protocol)
	c.gatherMu.Lock()
	c.gatherPools(nics, false, true)
	c.gatherMu.Unlock()
	if c.agg.Len() != 1 {
		t.Fatalf("reporting boundary omitted idle connection: %d", c.agg.Len())
	}
	for k, v := range c.agg.data {
		if k.direction != directionOutgoing.String() || k.DPort != 45000 || v.bytesWritten != 100 {
			t.Fatalf("reporting boundary retained stale role: %+v %+v", k, v)
		}
	}
}

func TestTCPWindowRetainsRetransmitsWithoutNewBytes(t *testing.T) {
	c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
	key := PMeta{SrcIP: "10.23.0.1", DstIP: "10.23.0.2", SrcPort: 12000, DstPort: 45000}
	now := time.Now().UnixNano()
	value := &PValue{lastGetTS: now, sMACEQ: true, tcpInfo: TCPLog{
		direction: directionOutgoing, roleSource: netrole.Observed, tcpState: TCPEstablished,
		metric: TCPMetrics{BytesWritten: 100},
	}}
	pool := newConnMap()
	pool.insert(key, value)
	pool.markDirty(key)
	nics := []string{key.SrcIP}
	c.snapshotNetworkLogEntry(pool, false, false, now, true, nics)
	c.agg.Clean()
	// A retransmission adds no new TCP byte range. The next window still needs
	// its retransmission count even when application bytes are zero.
	value.tcpInfo.metric.Retransmits = 3
	pool.markDirty(key)
	c.snapshotNetworkLogEntry(pool, false, false, now, true, nics)
	if c.agg.Len() != 1 {
		t.Fatal("retransmission-only window disappeared")
	}
	for _, value := range c.agg.data {
		if value.bytesWritten != 0 || value.bytesRead != 0 || value.retransmits != 3 {
			t.Fatalf("incorrect retransmission-only window: %+v", value)
		}
	}
	if value.tcpInfo.metric.Retransmits != 0 {
		t.Fatal("retransmission counter was not settled")
	}
}
