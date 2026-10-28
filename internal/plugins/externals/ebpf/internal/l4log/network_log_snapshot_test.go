//go:build linux

package l4log

import (
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netrole"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
)

func TestNetworkLogSnapshotOwnsCompletedPayload(t *testing.T) {
	old := enableNetlog
	enableNetlog = true
	defer func() { enableNetlog = old }()
	key, v, c, http, chunk := benchmarkConnContext()
	http.hState, http.hFinished = 1, true
	pending := &HTTPLogElem{hState: 1, Path: "/pending"}
	h2 := &HTTP2LogElem{hState: 2, hFinished: true, Path: "/h2", Method: "GET", StatusCode: 200}
	h2Pending := &HTTP2LogElem{hState: 1, Path: "/h2-pending"}
	v.httpInfo.elems = []*HTTPLogElem{http, pending}
	v.http2Info.elems = []*HTTP2LogElem{h2, h2Pending}
	active := &PktChunk{ChunkID: 2, TimePos: ntp.Now().UnixNano(), TCPSreries: []packetTCPHeader{{TS: 0}}}
	v.tcpInfo.chunk = []*PktChunk{chunk, active}
	c.conns.Lock()
	snapshot := c.detachNetworkLog(key, v, false, ntp.Now().UnixNano(), []string{key.SrcIP})
	c.conns.Unlock()
	if len(snapshot.http) != 1 || len(snapshot.http2) != 1 || len(snapshot.chunks) != 1 {
		t.Fatal("completed payload did not transfer")
	}
	if v.httpInfo.elems[0] != pending || v.http2Info.elems[0] != h2Pending || v.tcpInfo.chunk[0] != active {
		t.Fatal("unfinished parser state detached")
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			c.conns.Lock()
			pending.Path = "/changed"
			h2Pending.Path = "/changed"
			active.TxBytes++
			v.tcpInfo.synfinTS[0]++
			c.conns.Unlock()
		}
	}()
	pts := snapshot.points(nil, c.nsUID)
	wg.Wait()
	if len(pts) != 3 {
		t.Fatalf("logs=%d, expected HTTP, HTTP/2 and TCP", len(pts))
	}
	if !strings.Contains(pts[0].Get("message").(string), "/bench") || !strings.Contains(pts[1].Get("message").(string), "/h2") {
		t.Fatal("encoder observed live parser mutations")
	}
	if chunk.TCPSreries != nil {
		t.Fatal("encoded packet backing retained")
	}
}

func TestGatherSlowOutputAllowsCaptureAndPreservesNewDirtyKeys(t *testing.T) {
	old := enableNetlog
	enableNetlog = true
	defer func() { enableNetlog = old }()
	c := NewTCPConns(nil, "", "42", [2]string{}, nil, nil, nil)
	pool := c.conns.pool.maps[0]
	now := ntp.Now().UnixNano()
	const entries = 40
	keys := make([]PMeta, entries)
	for i := range keys {
		key := PMeta{SrcIP: "10.0.0.1", DstIP: "10.0.0.2", SrcPort: uint16(1000 + i), DstPort: 80}
		keys[i] = key
		// A completed first chunk and a live tail force output without deleting the connection.
		v := &PValue{lastGetTS: now, sMACEQ: true, tcpInfo: TCPLog{tcpState: TCPEstablished, direction: directionOutgoing, metric: TCPMetrics{BytesWritten: 1}, chunk: []*PktChunk{{ChunkID: 1, TCPSreries: []packetTCPHeader{{TS: 1}}}, {ChunkID: 2, TimePos: now, TCPSreries: []packetTCPHeader{{TS: 0}}}}}}
		pool.insert(key, v)
		pool.markDirty(key)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var output int
	c.feed = func(_ string, _ point.Category, pts []*point.Point) error {
		output += len(pts)
		once.Do(func() { close(entered); <-release })
		return nil
	}
	done := make(chan struct{})
	go func() { defer close(done); c._Gather([]string{"10.0.0.1"}) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("gather produced no completed output")
	}
	advanced := make(chan struct{})
	go func() {
		c.conns.Lock()
		v, _ := pool.get(keys[0])
		v.tcpInfo.metric.BytesWritten += 7
		pool.markDirty(keys[0])
		// Insertion while output is paused also exercises iterator safety.
		pool.insert(PMeta{SrcPort: 999}, &PValue{lastGetTS: now})
		c.conns.Unlock()
		close(advanced)
	}()
	select {
	case <-advanced:
	case <-time.After(time.Second):
		close(release)
		<-done
		t.Fatal("sender blocked the capture connection lock")
	}
	close(release)
	<-done
	if output != entries {
		t.Fatalf("output=%d want %d", output, entries)
	}
	if _, ok := pool.dirtySet[keys[0]]; !ok {
		t.Fatal("concurrent packet's dirty marker was cleared by older gather")
	}
	// A reporting boundary also settles counters from connections whose detail
	// markers were consumed before the sender stalled.
	c.feedNetworkLog(pool, false, false, true, true, []string{"10.0.0.1"})
	var bytes int64
	for _, v := range c.agg.data {
		bytes += v.bytesWritten
	}
	if bytes != entries+7 {
		t.Fatalf("bytes=%d want %d", bytes, entries+7)
	}
}

func TestGatherStreamsLargeConnectionInBoundedBatches(t *testing.T) {
	old := enableNetlog
	enableNetlog = true
	defer func() { enableNetlog = old }()
	key, v, c, elem, _ := benchmarkConnContext()
	elem.hState, elem.hFinished = 1, true
	for i := 0; i < 100; i++ {
		copy := *elem
		v.httpInfo.elems = append(v.httpInfo.elems, &copy)
	}
	pool := newConnMap()
	v.lastGetTS = ntp.Now().UnixNano()
	pool.insert(*key, v)
	pool.markDirty(*key)
	var total int
	c.feed = func(_ string, _ point.Category, pts []*point.Point) error {
		if len(pts) > maxFeedCount {
			t.Fatalf("batch=%d exceeds %d", len(pts), maxFeedCount)
		}
		total += len(pts)
		return nil
	}
	c.feedNetworkLog(pool, false, false, false, true, []string{key.SrcIP})
	if total != 100 {
		t.Fatalf("logs=%d want 100", total)
	}
}

func BenchmarkCaptureEncodingLockWindow(b *testing.B) {
	for _, tc := range []struct {
		name    string
		outside bool
	}{{"encode_under_lock", false}, {"encode_outside_lock", true}} {
		b.Run(tc.name, func(b *testing.B) {
			outside := tc.outside
			old := enableNetlog
			enableNetlog = true
			defer func() { enableNetlog = old }()
			key, value, c, elem, _ := benchmarkConnContext()
			elem.hState, elem.hFinished = 1, true
			elem.ReqHeaders = map[string]string{"user-agent": strings.Repeat("x", 256), "x-request-id": strings.Repeat("r", 64), "accept": "application/json"}
			var locked time.Duration
			b.ReportAllocs()
			for b.Loop() {
				for i := 0; i < 32; i++ {
					copy := *elem
					value.httpInfo.elems = append(value.httpInfo.elems, &copy)
				}
				start := time.Now()
				c.conns.Lock()
				snap := c.detachNetworkLog(key, value, true, time.Now().UnixNano(), []string{key.SrcIP})
				if !outside {
					if len(snap.points(nil, c.nsUID)) != 32 {
						b.Fatal("logs omitted")
					}
				}
				c.conns.Unlock()
				locked += time.Since(start)
				if outside {
					if len(snap.points(nil, c.nsUID)) != 32 {
						b.Fatal("logs omitted")
					}
				}
			}
			b.ReportMetric(float64(locked.Nanoseconds())/float64(b.N), "ns/connection_lock")
		})
	}
}

func TestUnknownNATPortsRollUpWithoutChangingConnectionDetails(t *testing.T) {
	c := NewTCPConns(nil, "", "4026531992", [2]string{}, nil, nil, nil)
	pool := newConnMap()
	now := ntp.Now().UnixNano()
	for _, port := range []uint16{2967, 2999} {
		key := PMeta{SrcIP: "172.16.161.45", DstIP: "172.16.162.15", SrcPort: port, DstPort: 3306}
		value := &PValue{lastGetTS: now, sMACEQ: true, tcpInfo: TCPLog{tcpState: TCPEstablished, metric: TCPMetrics{BytesWritten: 25, BytesRead: 15}}}
		pool.insert(key, value)
		pool.markDirty(key)
		c.snapshotNetworkLogEntry(pool, false, false, now, true, []string{key.SrcIP})
		details := buildCommKVs(&key, value, c)
		if details.Get("src_port").GetS() != strconv.Itoa(int(port)) || details.Get("dst_port").GetS() != "3306" {
			t.Fatal("aggregation rewrote raw connection endpoints")
		}
		if details.Get("conn_side").GetS() != "unknown" || details.Get("server_port") != nil || details.Get("client_port") != nil {
			t.Fatal("unknown connection detail invents a role")
		}
	}
	points := c.agg.ToPoint(nil, nil)
	if len(points) != 1 {
		t.Fatalf("NAT source-port fanout produced %d rows", len(points))
	}
	pt := points[0]
	if pt.GetTag("direction") != "unknown" || pt.GetTag("src_port") != "*" || pt.GetTag("dst_port") != "*" || pt.Get("bytes_written") != int64(50) || pt.Get("bytes_read") != int64(30) {
		t.Fatalf("bad address-pair aggregate: %v", pt)
	}
}

func TestDerivedPacketRoleIsNotPromotedToLifetimeFact(t *testing.T) {
	key, value, c, _, _ := benchmarkConnContext()
	value.tcpInfo.direction = directionUnknown
	value.tcpInfo.roleSource = netrole.Unknown
	known := buildCommKVs(key, value, c, "outgoing")
	if known.Get("conn_side").GetS() != "client" || value.tcpInfo.roleSource == netrole.Observed || value.tcpInfo.direction != directionUnknown {
		t.Fatal("derived NAT role was latched into packet lifetime facts")
	}
	unknown := buildCommKVs(key, value, c, "unknown")
	if unknown.Get("conn_side").GetS() != "unknown" || unknown.Get("server_port") != nil {
		t.Fatal("missing or conflicting NAT proof retained old role labels")
	}
}
