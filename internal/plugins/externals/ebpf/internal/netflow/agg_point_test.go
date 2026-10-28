//go:build linux
// +build linux

package netflow

import (
	"strconv"
	"testing"
	"time"
)

func TestKV2PointAddsTCPHealthFields(t *testing.T) {
	key := &aggKey{
		sAddr:       [4]uint32{0, 0, 0, 0x0100007f},
		dAddr:       [4]uint32{0, 0, 0, 0x0200007f},
		sPort:       43210,
		dPort:       443,
		transport:   transportTCP,
		netns:       42,
		family:      "IPv4",
		direction:   DirectionOutgoing,
		processName: "curl",
		sType:       "loopback",
		dType:       "loopback",
	}
	value := &aggValue{
		bytesRead:      100,
		bytesWritten:   200,
		packetsRead:    3,
		packetsWrite:   5,
		retransmits:    2,
		rtt:            1200,
		rttVar:         300,
		tcpClosed:      1,
		tcpEstablished: 4,
		tcpConnects:    2,
		tcpFailures:    1,
		tcpCloseWait:   1,
		tcpLastAck:     1,
		tcpTimeWait:    1,
		count:          2,
	}

	pt, err := kv2point(key, value, time.Unix(1, 0), nil, nil)
	if err != nil {
		t.Fatalf("kv2point failed: %v", err)
	}

	if got := pt.Get("packets_read"); got != int64(3) {
		t.Fatalf("unexpected packets_read %v", got)
	}
	if got := pt.Get("packets_written"); got != int64(5) {
		t.Fatalf("unexpected packets_written %v", got)
	}
	if got := pt.Get("tcp_closed"); got != int64(1) {
		t.Fatalf("unexpected tcp_closed %v", got)
	}
	if got := pt.Get("tcp_established"); got != int64(4) {
		t.Fatalf("unexpected tcp_established %v", got)
	}
	if got := pt.Get("tcp_connect_attempts"); got != int64(2) {
		t.Fatalf("unexpected tcp_connect_attempts %v", got)
	}
	if got := pt.Get("tcp_connect_failures"); got != int64(1) {
		t.Fatalf("unexpected tcp_connect_failures %v", got)
	}
	if got := pt.Get("tcp_close_wait"); got != int64(1) {
		t.Fatalf("unexpected tcp_close_wait %v", got)
	}
	if got := pt.Get("tcp_last_ack"); got != int64(1) {
		t.Fatalf("unexpected tcp_last_ack %v", got)
	}
	if got := pt.Get("tcp_time_wait"); got != int64(1) {
		t.Fatalf("unexpected tcp_time_wait %v", got)
	}
}

func TestKV2PointAddsDstDomainFromSharedRecord(t *testing.T) {
	RecordPeerDomain("127.0.0.2", 443, transportTCP, "42", "api.example.com")

	key := &aggKey{
		sAddr:       [4]uint32{0, 0, 0, 0x0100007f},
		dAddr:       [4]uint32{0, 0, 0, 0x0200007f},
		sPort:       43210,
		dPort:       443,
		transport:   transportTCP,
		netns:       42,
		family:      "IPv4",
		direction:   DirectionOutgoing,
		processName: "curl",
		sType:       "loopback",
		dType:       "loopback",
	}
	value := &aggValue{
		bytesRead:    100,
		bytesWritten: 200,
		count:        1,
	}

	pt, err := kv2point(key, value, time.Unix(1, 0), nil, nil)
	if err != nil {
		t.Fatalf("kv2point failed: %v", err)
	}
	if got := pt.GetTag("dst_domain"); got != "api.example.com" {
		t.Fatalf("unexpected dst_domain %q", got)
	}
}

func TestAddrDomainRecordCleansExpiredPeerRecords(t *testing.T) {
	record := &addrDomainRecord{
		ipRecord:   map[string]addrDomainEntry{},
		peerRecord: map[peerDomainKey]addrDomainEntry{},
	}
	record.peerRecord[peerDomainKey{
		ip:        "10.1.2.3",
		port:      443,
		transport: transportTCP,
		netns:     "42",
	}] = addrDomainEntry{
		domain: "old.example.com",
		ts:     time.Now().Add(-addrDomainTTL - time.Second),
	}
	record.lastCleanup = time.Now().Add(-addrDomainCleanupInterval - time.Second)

	record.RecordPeerDomain("10.1.2.4", 443, transportTCP, "42", "new.example.com")

	if len(record.peerRecord) != 1 {
		t.Fatalf("peerRecord len = %d, want 1", len(record.peerRecord))
	}
	if got := record.LookupPeerDomain("10.1.2.4", 443, transportTCP, "42"); got != "new.example.com" {
		t.Fatalf("LookupPeerDomain = %q, want new.example.com", got)
	}
}

func TestAddrDomainRecordZeroValueIsUsable(t *testing.T) {
	var record addrDomainRecord

	record.RecordAddrDomain("10.1.2.3", "api.example.com")
	if got := record.LookupPeerDomain("10.1.2.3", 443, transportTCP, ""); got != "api.example.com" {
		t.Fatalf("LookupPeerDomain by IP = %q, want api.example.com", got)
	}

	record.RecordPeerDomain("10.1.2.4", 443, transportTCP, "42", "peer.example.com")
	if got := record.LookupPeerDomain("10.1.2.4", 443, transportTCP, "42"); got != "peer.example.com" {
		t.Fatalf("LookupPeerDomain by peer = %q, want peer.example.com", got)
	}
}

func TestAddrDomainRecordLimit(t *testing.T) {
	record := &addrDomainRecord{
		ipRecord:   map[string]addrDomainEntry{},
		peerRecord: map[peerDomainKey]addrDomainEntry{},
		limit:      2,
	}

	record.RecordAddrDomain("10.1.2.1", "one.example.com")
	record.RecordPeerDomain("10.1.2.2", 443, transportTCP, "42", "two.example.com")
	record.RecordPeerDomain("10.1.2.3", 443, transportTCP, "42", "three.example.com")

	if got := record.LookupPeerDomain("10.1.2.3", 443, transportTCP, "42"); got != "" {
		t.Fatalf("expected over-limit peer domain to be dropped, got %q", got)
	}

	record.RecordPeerDomain("10.1.2.2", 443, transportTCP, "42", "two-new.example.com")
	if got := record.LookupPeerDomain("10.1.2.2", 443, transportTCP, "42"); got != "" {
		t.Fatalf("expected ambiguous peer domain to remain unset, got %q", got)
	}
}

func TestSrcIPPortRecorderLimitAndTTL(t *testing.T) {
	now := time.Unix(1000, 0)
	rec := &srcIPPortRecorder{
		Record: map[[4]uint32]IPPortRecord{},
		limit:  2,
	}
	ip1 := [4]uint32{1}
	ip2 := [4]uint32{2}
	ip3 := [4]uint32{3}

	if !rec.insertAndUpdateAt(ip1, now) {
		t.Fatal("insert ip1 failed")
	}
	if !rec.insertAndUpdateAt(ip2, now) {
		t.Fatal("insert ip2 failed")
	}
	if rec.insertAndUpdateAt(ip3, now.Add(time.Second)) {
		t.Fatal("insert ip3 succeeded while recorder is full")
	}
	if len(rec.Record) != 2 {
		t.Fatalf("recorder len = %d, want 2", len(rec.Record))
	}
	if _, err := rec.queryAt(ip1, now.Add(cleanIPPortDur+time.Second)); err == nil {
		t.Fatal("expected stale ip1 query to miss")
	}
	if !rec.insertAndUpdateAt(ip3, now.Add(cleanIPPortDur+time.Second)) {
		t.Fatal("insert ip3 after TTL cleanup failed")
	}
	if len(rec.Record) != 1 {
		t.Fatalf("recorder len after cleanup = %d, want 1", len(rec.Record))
	}
}

func TestSrcIPPortRecorderLimitEnv(t *testing.T) {
	t.Setenv(srcIPPortRecorderLimitEnv, "bad")
	if got := srcIPPortRecorderLimit(); got != defaultSrcIPPortRecorderLimit {
		t.Fatalf("invalid env limit = %d, want %d", got, defaultSrcIPPortRecorderLimit)
	}

	t.Setenv(srcIPPortRecorderLimitEnv, strconv.Itoa(maxSrcIPPortRecorderLimit+1))
	if got := srcIPPortRecorderLimit(); got != maxSrcIPPortRecorderLimit {
		t.Fatalf("clamped env limit = %d, want %d", got, maxSrcIPPortRecorderLimit)
	}
}

func TestAggregatePreservesZeroPrefixIPv6(t *testing.T) {
	info, err := newConn(ConnL3IPv6, "::2", "::3", 40000, 80, 42)
	if err != nil {
		t.Fatal(err)
	}
	agg := &FlowAgg{}
	if err := agg.Append(*info, ConnFullStats{Stats: ConnectionStats{Direction: ConnDirectionOutgoing, SentBytes: 123}}); err != nil {
		t.Fatal(err)
	}
	pts := agg.ToPoint(nil, nil)
	if len(pts) != 1 || pts[0].GetTag("family") != "IPv6" || pts[0].GetTag("src_ip") != "::2" || pts[0].GetTag("dst_ip") != "::3" {
		t.Fatalf("incorrect IPv6 projection: %+v", pts)
	}
}

func TestRTTProjectionUsesConnectionWeights(t *testing.T) {
	info, err := newConn(ConnL3IPv4, "10.0.0.1", "10.0.0.2", 40000, 80, 42)
	if err != nil {
		t.Fatal(err)
	}
	agg := &FlowAgg{}
	stats := ConnFullStats{Stats: ConnectionStats{Direction: ConnDirectionOutgoing}}
	if err := agg.appendWithRTT(*info, stats, 9, 900, 90); err != nil {
		t.Fatal(err)
	}
	if err := agg.appendWithRTT(*info, stats, 1, 1000, 100); err != nil {
		t.Fatal(err)
	}
	for _, value := range agg.data {
		if avgLatency(value.rtt, int(value.rttSamples)) != 190 {
			t.Fatal("RTT averaged group means instead of samples")
		}
	}
}

func TestNetflowAggregateExportsPIDIdentity(t *testing.T) {
	oldUDP := enableUDP
	enableUDP = true
	defer func() { enableUDP = oldUDP }()
	for _, protocol := range []uint32{ConnL4TCP, ConnL4UDP} {
		var agg FlowAgg
		for _, pid := range []uint32{42, 43} {
			for _, port := range []uint32{40000, 50000} {
				info := ConnectionInfo{
					Saddr: [4]uint32{0, 0, 0, 0x0100170a}, Daddr: [4]uint32{0, 0, 0, 0x0200170a},
					Sport: port, Dport: 4000, Pid: pid, Netns: 9, Meta: protocol | ConnL3IPv4, ProcessName: "worker",
				}
				stats := ConnFullStats{Stats: ConnectionStats{
					Direction: ConnDirectionOutgoing, SentBytes: uint64(pid), RecvBytes: 100,
				}}
				if err := agg.Append(info, stats); err != nil {
					t.Fatal(err)
				}
			}
		}
		points := agg.ToPoint(map[string]string{"pid": "must-not-override-owner"}, nil)
		if len(points) != 2 {
			t.Fatalf("protocol %d: got %d process aggregates, want 2", protocol, len(points))
		}
		seen := make(map[string]bool)
		for _, pt := range points {
			pid := pt.GetTag("pid")
			if pid != "42" && pid != "43" {
				t.Fatalf("aggregate lost its process identity: pid=%q", pid)
			}
			if seen[pid] {
				t.Fatalf("duplicate exported process identity %s", pid)
			}
			seen[pid] = true
			n, err := strconv.Atoi(pid)
			if err != nil {
				t.Fatal(err)
			}
			if pt.Get("bytes_written") != int64(2*n) || pt.Get("bytes_read") != int64(200) {
				t.Fatalf("pid %s: per-process bytes changed", pid)
			}
			if pt.GetTag("src_port") != "*" || pt.GetTag("dst_port") != "4000" {
				t.Fatalf("pid %s: ephemeral-port aggregation changed", pid)
			}
		}
	}
}
