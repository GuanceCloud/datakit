//go:build linux

package l7flow

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
	"time"

	"golang.org/x/net/bpf"

	"net"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/protodec"
)

func payloadTestRecord(seq uint32, size int) *comm.NetwrkData {
	return &comm.NetwrkData{Fn: comm.FnSysSendfile, FnCallSize: size, WireSeq: true, TCPSeq: seq,
		WireBase: [2]uint32{0, seq}, Conn: comm.ConnectionInfo{Netns: 1, Saddr: [4]uint32{0, 0, 0, 1},
			Daddr: [4]uint32{0, 0, 0, 2}, Sport: 1000, Dport: 80}}
}

func TestPayloadRecoveryReassemblesOnlyCompletedRange(t *testing.T) {
	c := newPayloadCache()
	d := payloadTestRecord(100, 7)
	key := payloadKeys(d)[0]
	c.record(key, 99, true, 1, nil)
	c.record(key, 103, false, 3, []byte("defg-more"))
	c.record(key, 100, false, 2, []byte("abcdef"))
	c.record(key, 100, false, 2, []byte("abcdef")) // loopback/retransmission duplicate
	d.Payload = []byte("ab")
	if !c.recover(d) || string(d.Payload) != "abcdefg" || d.IOBytes() != 7 {
		t.Fatal("packet fallback changed accounting or failed overlap/reordering")
	}
}

func TestPayloadRecoveryRejectsHoleLifetimeAndConflict(t *testing.T) {
	c := newPayloadCache()
	d := payloadTestRecord(100, 7)
	key := payloadKeys(d)[0]
	c.record(key, 99, true, 1, nil)
	c.record(key, 100, false, 2, []byte("abc"))
	c.record(key, 104, false, 3, []byte("efg"))
	if c.recover(d) {
		t.Fatal("missing byte was fabricated")
	}
	c.record(key, 103, false, 4, []byte("d"))
	other := *d
	other.WireBase[1] = 200
	if c.recover(&other) {
		t.Fatal("old socket generation supplied new payload")
	}
	c.record(key, 101, false, 5, []byte("WRONG"))
	if c.recover(d) {
		t.Fatal("conflicting retransmission was accepted")
	}
	c.record(key, 299, true, 6, nil)
	c.record(key, 300, false, 7, []byte("newdata"))
	fresh := payloadTestRecord(300, 7)
	if !c.recover(fresh) {
		t.Fatal("fresh TCP lifetime did not recover")
	}
}

func TestPayloadRecoveryWrapNamespaceAndSyscallPrefix(t *testing.T) {
	seq := ^uint32(0) - 2
	c := newPayloadCache()
	d := payloadTestRecord(seq, 6)
	key := payloadKeys(d)[0]
	c.record(key, seq-1, true, 1, nil)
	c.record(key, 0, false, 3, []byte("def"))
	c.record(key, seq, false, 2, []byte("abc"))
	d.Payload = []byte("a")
	other := *d
	other.Conn.Netns = 2
	if c.recover(&other) {
		t.Fatal("namespace crossed")
	}
	if !c.recover(d) || string(d.Payload) != "abcdef" {
		t.Fatal("sequence wrap failed")
	}
	d.Payload = []byte("WRONG")
	if c.recover(d) {
		t.Fatal("packet/user-buffer mismatch was ignored")
	}
}

func TestPayloadCacheBudgetExpirationAndLoss(t *testing.T) {
	c := newPayloadCache()
	c.limit = payloadStreamCharge + payloadSpanCharge + 6
	d := payloadTestRecord(100, 7)
	key := payloadKeys(d)[0]
	c.record(key, 99, true, 1, nil)
	c.record(key, 100, false, 2, []byte("1234567"))
	if c.bytes > c.limit || c.recover(d) || c.streams[key].invalid || len(c.streams[key].spans) != 0 {
		t.Fatal("cache overflow recovered incomplete data")
	}
	c.resetNamespace(1, "test_loss")
	c.record(key, 100, false, 1, []byte("123456"))
	short := payloadTestRecord(100, 6)
	if c.size != 0 || c.recover(short) || len(c.streams) != 0 {
		t.Fatal("packet without observed SYN occupied cache or revived socket")
	}
	c.record(key, 99, true, 2, nil)
	c.record(key, 100, false, 3, []byte("123456"))
	if c.size != 6 || !c.recover(short) {
		t.Fatal("fresh handshake did not admit bounded payload")
	}
	c.closeStream(key, 106, false)
	c.expire(time.Now().Add(payloadLifetime + time.Second))
	if c.size != 0 || c.bytes != 0 || len(c.streams) != 0 {
		t.Fatal("cache did not reclaim memory")
	}
}

func TestPayloadQueueWaitsAndExpiresWithoutFabricatingBytes(t *testing.T) {
	var q dataQueue
	ready := false
	q.recoverPayload = func(d *comm.NetwrkData) bool {
		if ready {
			d.Payload = bytes.Repeat([]byte("x"), d.IOBytes())
			d.CaptureSize = len(d.Payload)
		}
		return ready
	}
	d := payloadTestRecord(100, 5)
	d.Timeline = true
	q.Queue(d)
	q.gapSince = time.Now().Add(-time.Second)
	if got := q.Queue(nil); len(got) != 0 {
		t.Fatal("missing packet range did not wait")
	}
	ready = true
	got := q.Queue(nil)
	if len(got) != 1 || len(got[0].Payload) != 5 || got[0].Gap {
		t.Fatal("delayed packet bytes did not resume queue")
	}
	putNetwrkData(got[0])
	ready = false
	d = payloadTestRecord(105, 5)
	d.Timeline = true
	q.Queue(d)
	q.gapSince = time.Now().Add(-time.Second)
	q.Queue(nil)
	d.PayloadWait = time.Now().Add(-wireGapWait - time.Second)
	got = q.Queue(nil)
	if len(got) != 1 || len(got[0].Payload) != 0 {
		t.Fatal("expired capture fabricated payload or leaked queue")
	}
	putNetwrkData(got[0])
}

func TestPayloadPacketBackendIPv4IPv6(t *testing.T) {
	for _, v6 := range []bool{false, true} {
		c := newPayloadCapture()
		eth := &layers.Ethernet{SrcMAC: net.HardwareAddr{0, 1, 2, 3, 4, 5}, DstMAC: net.HardwareAddr{6, 7, 8, 9, 10, 11}, EthernetType: layers.EthernetTypeIPv4}
		tcp := &layers.TCP{SrcPort: 1000, DstPort: 80, Seq: 100, SYN: true, Window: 1024}
		var ip gopacket.SerializableLayer
		if v6 {
			eth.EthernetType = layers.EthernetTypeIPv6
			l := &layers.IPv6{Version: 6, NextHeader: layers.IPProtocolTCP, HopLimit: 64, SrcIP: net.ParseIP("fd00::1"), DstIP: net.ParseIP("fd00::2")}
			ip = l
			if err := tcp.SetNetworkLayerForChecksum(l); err != nil {
				t.Fatal(err)
			}
		} else {
			l := &layers.IPv4{Version: 4, IHL: 5, TTL: 64, Protocol: layers.IPProtocolTCP, SrcIP: net.IP{10, 0, 0, 1}, DstIP: net.IP{10, 0, 0, 2}}
			ip = l
			if err := tcp.SetNetworkLayerForChecksum(l); err != nil {
				t.Fatal(err)
			}
		}
		buf := gopacket.NewSerializeBuffer()
		if err := gopacket.SerializeLayers(buf, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, eth, ip, tcp, gopacket.Payload("abcdef")); err != nil {
			t.Fatal(err)
		}
		c.consume(1, 10, buf.Bytes())
		c.consume(1, 10, buf.Bytes())
		if len(c.cache.streams) != 1 || c.cache.size != 6 {
			t.Fatal("packet parser or retransmission deduplication failed")
		}
		c.close()
	}
}

func TestPayloadNewSYNWithSameSequenceCannotReuseOldData(t *testing.T) {
	c := newPayloadCache()
	d := payloadTestRecord(100, 3)
	key := payloadKeys(d)[0]
	c.record(key, 99, true, 1, nil)
	c.record(key, 100, false, 2, []byte("old"))
	c.record(key, 99, true, 10, nil)
	if c.recover(d) {
		t.Fatal("new SYN retained previous socket payload")
	}
	c.record(key, 100, false, 11, []byte("new"))
	if !c.recover(d) || string(d.Payload) != "new" {
		t.Fatal("new lifetime payload not recovered")
	}
}

func TestVerifiedCloseWaitsForFinalByteRanges(t *testing.T) {
	var q dataQueue
	closeEvent := &comm.NetwrkData{Fn: comm.FnSysClose, Timeline: true, WireClose: true,
		WireBase: [2]uint32{10, 100}, CloseEnd: [2]uint32{10, 105}, TSTail: 20}
	q.Queue(closeEvent)
	q.gapSince = time.Now().Add(-time.Second)
	if len(q.Queue(nil)) != 0 {
		t.Fatal("close skipped delayed final byte range")
	}
	d := &comm.NetwrkData{Fn: comm.FnSysWrite, FnCallSize: 5, Timeline: true, WireSeq: true,
		WireBase: closeEvent.WireBase, TCPSeq: 100, TSTail: 10}
	got := q.Queue(d)
	if len(got) != 2 || got[0] != d || got[1] != closeEvent || closeEvent.Gap {
		t.Fatal("close did not follow all final bytes")
	}
	for _, d := range got {
		putNetwrkData(d)
	}
}

func TestRetiredSocketCannotReopenFromLateRecords(t *testing.T) {
	trace := &NetTrace{connShardLimit: 2}
	id := CUniID{id: 1, ktime: 100}
	data := &comm.NetwrkData{Fn: comm.FnSysWrite, Index: 1}
	pipe, _ := trace.getOrCreatePipe(10, id, data)
	trace.finalizePipeClose(id, pipe, false)
	if pipe, _ := trace.getOrCreatePipe(11, id, data); pipe != nil {
		t.Fatal("closed lifetime reopened")
	}
	shard := trace.shardFor(id)
	shard.mu.Lock()
	shard.rememberRetired(CUniID{id: 2, ktime: 200}, 12, 2)
	shard.rememberRetired(CUniID{id: 3, ktime: 300}, 13, 2)
	if len(shard.retired) > 2 || shard.retiredBefore < 200 {
		t.Fatal("bounded retirement forgot old lifetimes")
	}
	shard.mu.Unlock()
	if pipe, _ := trace.getOrCreatePipe(14, id, data); pipe != nil {
		t.Fatal("evicted closed lifetime reopened")
	}
}

func TestPayloadFilterRetainsDataWithoutPSHAndRejectsACK(t *testing.T) {
	raw, err := payloadSocketFilter(nil)
	if err != nil {
		t.Fatal(err)
	}
	instructions, _ := bpf.Disassemble(raw)
	vm, err := bpf.NewVM(instructions)
	if err != nil {
		t.Fatal(err)
	}
	for _, v6 := range []bool{false, true} {
		for _, size := range []int{0, 3} {
			packet := make([]byte, 14+40+20+size)
			if v6 {
				binary.BigEndian.PutUint16(packet[12:], 0x86dd)
				packet[14] = 0x60
				packet[20] = 6
				binary.BigEndian.PutUint16(packet[18:], uint16(20+size))
				packet[66] = 0x50
				packet[67] = 0x10
			} else {
				packet = packet[:14+20+20+size]
				binary.BigEndian.PutUint16(packet[12:], 0x800)
				packet[14] = 0x45
				packet[23] = 6
				binary.BigEndian.PutUint16(packet[16:], uint16(40+size))
				packet[46] = 0x50
				packet[47] = 0x10
			}
			flags := 47
			if v6 {
				flags = 67
			}
			for _, flag := range []byte{0x10, 0x02, 0x01, 0x04} {
				packet[flags] = flag
				n, err := vm.Run(packet)
				if err != nil || (n > 0) != (size > 0 || flag != 0x10) {
					t.Fatalf("payload filter v6=%t size=%d flags=%d n=%d err=%v", v6, size, flag, n, err)
				}
			}
		}
	}
}

func TestPayloadRecoveryMatchesDualStackAndNAT(t *testing.T) {
	for _, ingress := range []bool{false, true} {
		c := newPayloadCache()
		plain := payloadTestRecord(100, 7)
		plain.Conn.NATDaddr, plain.Conn.NATDport = [4]uint32{0, 0, 0, 3}, 8080
		if ingress {
			plain.Fn = comm.FnSysRead
			plain.WireBase[0] = 100
		}
		key := payloadKeys(plain)[1]
		c.record(key, 99, true, 1, nil)
		c.record(key, 100, false, 2, []byte("payload"))
		mapped := *plain
		mapped.Conn.Saddr[2], mapped.Conn.Daddr[2], mapped.Conn.NATDaddr[2] = 0xffff0000, 0xffff0000, 0xffff0000
		if !c.recover(&mapped) || string(mapped.Payload) != "payload" || mapped.Conn.Saddr[2] != 0xffff0000 {
			t.Fatal("mapped socket/NAT did not match IPv4 packet or changed exported address")
		}
	}
}

func TestPayloadPressureAdmitsNewSYNAndResumesAfterCapacity(t *testing.T) {
	c := newPayloadCache()
	c.limit = 2 * (payloadStreamCharge + payloadSpanCharge + 4)
	for port := uint32(80); port < 83; port++ {
		d := payloadTestRecord(100, 4)
		d.Conn.Dport = port
		key := payloadKeys(d)[0]
		c.record(key, 99, true, 1, nil)
		c.record(key, 100, false, 2, []byte("data"))
		if c.bytes > c.limit || c.recent.Len() != len(c.streams) || !c.recover(d) {
			t.Fatal("pressure rejected fresh flow, exceeded budget or leaked LRU")
		}
	}
	if len(c.streams) != 2 {
		t.Fatal("old identities blocked admission")
	}
	c = newPayloadCache()
	c.limit = payloadStreamCharge + payloadSpanCharge + 4
	d := payloadTestRecord(100, 5)
	key := payloadKeys(d)[0]
	c.record(key, 99, true, 1, nil)
	c.record(key, 100, false, 2, []byte("large"))
	if c.recover(d) || c.streams[key].invalid {
		t.Fatal("capacity fabricated old data or permanently disabled lifetime")
	}
	c.record(key, 105, false, 3, []byte("next"))
	d.TCPSeq, d.FnCallSize = 105, 4
	if !c.recover(d) || string(d.Payload) != "next" {
		t.Fatal("later exact range did not recover after temporary capacity loss")
	}
}

func TestPayloadIdleIdentityAndValidatedClose(t *testing.T) {
	c := newPayloadCache()
	d := payloadTestRecord(100, 3)
	key := payloadKeys(d)[0]
	c.record(key, 99, true, 1, nil)
	c.record(key, 100, false, 2, []byte("old"))
	c.expire(time.Now().Add(payloadIdentityLifetime + time.Minute))
	if c.streams[key] == nil || c.size != 0 {
		t.Fatal("idle active handshake expired or old bytes were retained")
	}
	c.record(key, 103, false, 3, []byte("new"))
	d.TCPSeq = 103
	if !c.recover(d) || string(d.Payload) != "new" {
		t.Fatal("active connection did not recover after long idle")
	}
	c.closeStream(key, 999, false)
	if !c.streams[key].closed.IsZero() {
		t.Fatal("old FIN retired current stream")
	}
	c.closeStream(key, 106, true)
	c.expire(time.Now().Add(payloadLifetime + time.Second))
	if len(c.streams) != 0 || c.bytes != 0 || c.recent.Len() != 0 {
		t.Fatal("closed stream retained bytes, identity or LRU node")
	}
}

func TestPayloadTCPTimeRejectsOldLifetimeAndAllowsReordering(t *testing.T) {
	c := newPayloadCache()
	d := payloadTestRecord(100, 6)
	key := payloadKeys(d)[0]
	c.record(key, 99, true, 1, nil, 1000)
	peer := key
	peer.Src, peer.Dst = peer.Dst, peer.Src
	peer.Sport, peer.Dport = peer.Dport, peer.Sport
	c.record(peer, 199, true, 1, nil, 2000)
	if c.record(key, 100, false, 2, []byte("old"), 900) || c.record(key, 100, false, 2, []byte("old")) {
		t.Fatal("old or missing negotiated TCP timestamp accepted")
	}
	c.record(key, 103, false, 3, []byte("def"), 1100)
	c.record(key, 100, false, 4, []byte("abc"), 1050)
	if !c.recover(d) || string(d.Payload) != "abcdef" {
		t.Fatal("valid packet reordering failed timestamp-era guard")
	}
	c.record(key, 99, true, 10, nil, ^uint32(0)-1)
	c.record(key, 100, false, 11, []byte("wrap"), 1)
	d.FnCallSize, d.Payload = 4, nil
	if !c.recover(d) || string(d.Payload) != "wrap" {
		t.Fatal("TCP timestamp wrap failed")
	}
}

func TestPayloadTimestampOfferWithoutNegotiation(t *testing.T) {
	c := newPayloadCache()
	d := payloadTestRecord(100, 4)
	key := payloadKeys(d)[0]
	c.record(key, 99, true, 1, nil, 1000)
	peer := key
	peer.Src, peer.Dst = peer.Dst, peer.Src
	peer.Sport, peer.Dport = peer.Dport, peer.Sport
	c.record(peer, 199, true, 1, nil)
	if !c.record(key, 100, false, 2, []byte("data")) || !c.recover(d) {
		t.Fatal("unaccepted timestamp offer blocked valid data")
	}
}

func TestShutdownUnavailablePayloadStillCreditsKnownFixedBody(t *testing.T) {
	protodec.Init()
	ctx, cancel := context.WithCancel(context.Background())
	tracer := newTracer(ctx, &apiTracerConfig{protos: map[protodec.L7Protocol]struct{}{protodec.ProtoHTTP: {}}, selfPid: -1})
	tracer.connWatcher.trace.payload = newPayloadCache()
	request := "POST /last-body HTTP/1.1\r\nHost: example\r\nContent-Length: 4\r\n\r\n"
	response := "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"
	data := []*comm.NetwrkData{
		{Fn: comm.FnSysWrite, Payload: []byte(request), FnCallSize: len(request), TCPSeq: 1000},
		{Fn: comm.FnSysSendfile, FnCallSize: 4, TCPSeq: uint32(1000 + len(request))},
		{Fn: comm.FnSysRead, Payload: []byte(response), FnCallSize: len(response), TCPSeq: 2000},
	}
	id := CUniID{id: 1, ktime: 1}
	for i, d := range data {
		d.Conn = comm.ConnectionInfo{Saddr: [4]uint32{0, 0, 0, 0x0100170a}, Daddr: [4]uint32{0, 0, 0, 0x0200170a}, Sport: 12345, Dport: 80}
		d.CaptureSize, d.Timeline, d.WireSeq = len(d.Payload), true, true
		d.WireBase = [2]uint32{2000, 1000}
		d.SourceSeq, d.TS, d.TSTail = uint64(i+1), uint64(100+i*100), uint64(101+i*100)
		tracer.connWatcher.handle(time.Now().UnixNano(), id, d)
	}
	cancel()
	tracer.connWatcher.finish()
	pts := tracer.aggPool[protodec.ProtoHTTP].Export(nil, nil)
	if len(pts) != 1 || pts[0].Get("count") != int64(1) ||
		pts[0].Get("client_sent") != int64(len(request)+4) || pts[0].Get("server_sent") != int64(len(response)) {
		t.Fatalf("last complete fixed-body HTTP transaction lost: %v", pts)
	}
	if tracer.connWatcher.trace.stateBytes.Load() != 0 {
		t.Fatal("shutdown parser state retained")
	}
}

func TestPayloadExclusionReleasesUnsupportedBytesAndPreservesGeneration(t *testing.T) {
	c := newPayloadCache()
	key := payloadKey{Netns: 42, Src: [4]uint32{0, 0, 0, 1}, Dst: [4]uint32{0, 0, 0, 2}, Sport: 50000, Dport: 80}
	peer := key
	peer.Src, peer.Dst = peer.Dst, peer.Src
	peer.Sport, peer.Dport = peer.Dport, peer.Sport
	c.record(key, 1000, true, 1, nil)
	c.record(peer, 2000, true, 2, nil)
	c.record(key, 1001, false, 3, make([]byte, 128))
	c.record(peer, 2001, false, 4, make([]byte, 128))
	event := &comm.NetwrkData{WireSeq: true, WireBase: [2]uint32{2001, 1001}, Fn: comm.FnSysWrite, Conn: comm.ConnectionInfo{Netns: 42, Saddr: key.Src, Daddr: key.Dst, Sport: 50000, Dport: 80}}
	c.exclude(event)
	if c.size != 0 || c.bytes != 2*payloadStreamCharge {
		t.Fatal("excluded payload retained buffers")
	}
	c.record(key, 1129, false, 5, make([]byte, 128))
	if c.size != 0 {
		t.Fatal("unsupported stream reacquired payload")
	}
	c.closeStream(key, 1257, false)
	if c.streams[key].closed.IsZero() {
		t.Fatal("excluded identity cannot retire")
	}
	// A new handshake admits the same tuple. The old decoder's delayed decision
	// cannot filter it, even though ports and namespace are identical.
	c.record(key, 3000, true, 6, nil)
	c.exclude(event)
	body := []byte("GET / HTTP/1.1\r\nHost: example\r\n\r\n")
	if !c.record(key, 3001, false, 7, body) || c.streams[key].excluded {
		t.Fatal("new TCP lifetime inherited exclusion")
	}
	event.TCPSeq = 3001
	event.WireBase[1] = 3001
	event.FnCallSize = len(body)
	if !c.recover(event) || string(event.Payload) != string(body) {
		t.Fatal("new lifetime lost recovery")
	}
}
