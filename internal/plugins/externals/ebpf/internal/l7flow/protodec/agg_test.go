//go:build linux
// +build linux

package protodec

import (
	"encoding/binary"
	"net"
	"sync"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"

	"github.com/GuanceCloud/cliutils/point"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func TestHTTPAggPreservesPIDIdentity(t *testing.T) {
	for _, direction := range []comm.Direcion{comm.DOut, comm.DIn} {
		agg := &HTTPAggP{}
		conn := comm.ConnectionInfo{
			Saddr: [4]uint32{0, 0, 0, 0x0100000a}, Daddr: [4]uint32{0, 0, 0, 0x0200000a},
			Dport: 80, Netns: 1, Meta: netflow.ConnL4TCP | netflow.ConnL3IPv4, ProcessName: "http-proc",
		}
		data := &ProtoData{
			HTTP: &HTTPTransaction{Method: "GET", Path: "/demo", Status: 200, Version: "1.1", ReadBytes: 50, WrittenBytes: 30},
			Cost: 1000, Direction: direction, L7Proto: ProtoHTTP,
		}
		for _, pid := range []uint32{5678, 6789} {
			conn.Pid = pid
			for _, port := range []uint32{12345, 23456} {
				conn.Sport, conn.Dport = port, 80
				if direction == comm.DIn {
					conn.Sport, conn.Dport = conn.Dport, conn.Sport
				}
				agg.Obs(&conn, data)
			}
		}
		pts := agg.Export(map[string]string{"pid": "must-not-override-owner"}, nil)
		if len(pts) != 2 {
			t.Fatalf("direction %v: expected 2 process aggregates, got %d", direction, len(pts))
		}
		seen := make(map[string]bool)
		for _, pt := range pts {
			pid := pt.GetTag("pid")
			if (pid != "5678" && pid != "6789") || seen[pid] {
				t.Fatalf("missing or duplicate PID identity %q", pid)
			}
			seen[pid] = true
			if pt.Get("count") != int64(2) || pt.Get("bytes_read") != int64(100) || pt.Get("bytes_written") != int64(60) || pt.Get("latency") != int64(1000) {
				t.Fatalf("process %s: transaction totals changed: %s", pid, pt.LineProto())
			}
			if pt.GetTag("client_port") != "*" || pt.GetTag("server_port") != "80" {
				t.Fatalf("process %s: ephemeral-port rollup changed", pid)
			}
		}
	}
}

func TestHTTPAggObsIgnoresNilInputs(t *testing.T) {
	agg := &HTTPAggP{}

	agg.Obs(nil, nil)
	agg.Obs(&comm.ConnectionInfo{}, nil)
	agg.Obs(nil, &ProtoData{})

	if got := agg.Len(); got != 0 {
		t.Fatalf("agg entries = %d, want 0", got)
	}
}

func TestHTTPAggNormalizesDirectionAndKeepsFirstBytes(t *testing.T) {
	agg := &HTTPAggP{}

	conn := &comm.ConnectionInfo{
		Saddr:       [4]uint32{0, 0, 0, 0x0100000A},
		Daddr:       [4]uint32{0, 0, 0, 0x0200000A},
		Sport:       80,
		Dport:       52345,
		Pid:         5678,
		Netns:       1,
		Meta:        0,
		ProcessName: "http-proc",
	}

	data := &ProtoData{
		KVs: point.NewKVs(map[string]interface{}{
			comm.FieldHTTPRoute:      "/demo",
			comm.FieldHTTPMethod:     "GET",
			comm.FieldHTTPStatusCode: "200",
			comm.FieldHTTPVersion:    "1.1",
			comm.FieldBytesRead:      int64(50),
			comm.FieldBytesWritten:   int64(30),
		}),
		Cost:      1000,
		Duration:  1000,
		Direction: comm.DOut,
		L7Proto:   ProtoHTTP,
	}

	agg.Obs(conn, data)

	pts := agg.Export(nil, nil)
	if len(pts) != 1 {
		t.Fatalf("expected 1 point, got %d", len(pts))
	}

	if got := pts[0].GetTag("direction"); got != DirectionOutgoing {
		t.Fatalf("unexpected direction %q", got)
	}
	if got := pts[0].GetTag("server_port"); got != "52345" {
		t.Fatalf("unexpected server_port %q", got)
	}
	if got := pts[0].GetTag("client_port"); got != "*" {
		t.Fatalf("unexpected client_port %q", got)
	}
	if got := pts[0].Get("bytes_read"); got != int64(50) {
		t.Fatalf("unexpected bytes_read %v", got)
	}
	if got := pts[0].Get("bytes_written"); got != int64(30) {
		t.Fatalf("unexpected bytes_written %v", got)
	}
}

func TestHTTPAggAddsDstDomainFromHTTPHost(t *testing.T) {
	agg := &HTTPAggP{}

	conn := &comm.ConnectionInfo{
		Saddr:       [4]uint32{0, 0, 0, 0x0100000A},
		Daddr:       [4]uint32{0, 0, 0, 0x0200000A},
		Sport:       52345,
		Dport:       443,
		Pid:         5678,
		Netns:       1,
		Meta:        0,
		ProcessName: "http-proc",
	}

	data := &ProtoData{
		KVs: point.NewKVs(map[string]interface{}{
			comm.FieldHTTPRoute:      "/demo",
			comm.FieldHTTPMethod:     "GET",
			comm.FieldHTTPHost:       "api.example.com",
			comm.FieldHTTPStatusCode: "200",
			comm.FieldHTTPVersion:    "1.1",
			comm.FieldBytesRead:      int64(50),
			comm.FieldBytesWritten:   int64(30),
		}),
		Cost:      1000,
		Duration:  1000,
		Direction: comm.DOut,
		L7Proto:   ProtoHTTP,
	}

	agg.Obs(conn, data)

	pts := agg.Export(nil, nil)
	if len(pts) != 1 {
		t.Fatalf("expected 1 point, got %d", len(pts))
	}
	if got := pts[0].GetTag("dst_domain"); got != "api.example.com" {
		t.Fatalf("unexpected dst_domain %q", got)
	}
	if got := pts[0].GetTag("server_domain"); got != "api.example.com" {
		t.Fatalf("unexpected server_domain %q", got)
	}
}

func TestHTTPAggLimitDropsNewKeysAndKeepsExisting(t *testing.T) {
	t.Setenv(httpAggLimitEnv, "1")

	agg := newHTTPAggP(ProtoHTTP).(*HTTPAggP)
	conn := &comm.ConnectionInfo{
		Saddr:       [4]uint32{0, 0, 0, 0x0a000001},
		Daddr:       [4]uint32{0, 0, 0, 0x0a000002},
		Sport:       12345,
		Dport:       80,
		Netns:       1,
		Meta:        0,
		ProcessName: "http-proc",
	}

	agg.Obs(conn, newHTTPAggData("/first", 50, 30))
	agg.Obs(conn, newHTTPAggData("/second", 100, 60))
	agg.Obs(conn, newHTTPAggData("/first", 70, 40))

	if got := agg.Len(); got != 1 {
		t.Fatalf("agg entries = %d, want 1", got)
	}

	pts := agg.Export(nil, nil)
	if len(pts) != 1 {
		t.Fatalf("expected 1 point, got %d", len(pts))
	}
	if got := agg.Len(); got != 0 {
		t.Fatalf("agg entries after export = %d, want 0", got)
	}
	if got := pts[0].Get("path"); got != "/first" {
		t.Fatalf("unexpected path %v", got)
	}
	switch got := pts[0].Get("count").(type) {
	case int:
		if got != 2 {
			t.Fatalf("unexpected count %d", got)
		}
	case int64:
		if got != 2 {
			t.Fatalf("unexpected count %d", got)
		}
	default:
		t.Fatalf("unexpected count type %T", got)
	}
}

func TestHTTPAggLimitEnv(t *testing.T) {
	t.Setenv(httpAggLimitEnv, "bad")
	if got := httpAggLimit(); got != defaultHTTPAggLimit {
		t.Fatalf("invalid env limit = %d, want %d", got, defaultHTTPAggLimit)
	}

	t.Setenv(httpAggLimitEnv, "9999999")
	if got := httpAggLimit(); got != maxHTTPAggLimit {
		t.Fatalf("clamped env limit = %d, want %d", got, maxHTTPAggLimit)
	}
}

func newHTTPAggData(path string, readBytes, writtenBytes int64) *ProtoData {
	return &ProtoData{
		KVs: point.NewKVs(map[string]interface{}{
			comm.FieldHTTPRoute:      path,
			comm.FieldHTTPMethod:     "GET",
			comm.FieldHTTPStatusCode: "200",
			comm.FieldHTTPVersion:    "1.1",
			comm.FieldBytesRead:      readBytes,
			comm.FieldBytesWritten:   writtenBytes,
		}),
		Cost:      1000,
		Duration:  1000,
		Direction: comm.DOut,
		L7Proto:   ProtoHTTP,
	}
}

func TestHTTPAggPreservesIPv6Family(t *testing.T) {
	raw := func(address string) (out [4]uint32) {
		ip := net.ParseIP(address).To16()
		for i := range out {
			out[i] = binary.LittleEndian.Uint32(ip[i*4 : i*4+4])
		}
		return out
	}
	for _, addresses := range [][2]string{{"::2", "::3"}, {"2001:db8::1", "2001:db8::2"}} {
		agg := &HTTPAggP{}
		conn := &comm.ConnectionInfo{Saddr: raw(addresses[0]), Daddr: raw(addresses[1]), Sport: 53000, Dport: 80, Netns: 42, Meta: netflow.ConnL3IPv6, ProcessName: "fixture"}
		agg.Obs(conn, newHTTPAggData("/", 100, 100))
		pts := agg.Export(nil, nil)
		if len(pts) != 1 {
			t.Fatalf("points=%d", len(pts))
		}
		if pts[0].GetTag("family") != "IPv6" || pts[0].GetTag("src_ip") != addresses[0] || pts[0].GetTag("dst_ip") != addresses[1] {
			t.Fatalf("IPv6 endpoints changed: %s", pts[0].LineProto())
		}
	}
	loopback := &comm.ConnectionInfo{Saddr: raw("::1"), Daddr: raw("::1"), Sport: 53000, Dport: 80, Meta: netflow.ConnL3IPv6}
	if ConnNotNeedToFilter(loopback) {
		t.Fatal("IPv6 loopback bypassed the existing exclusion")
	}
}

func TestTypedHTTPAggregationMatchesDetailedFields(t *testing.T) {
	conn := &comm.ConnectionInfo{Saddr: [4]uint32{0, 0, 0, 0x0100000a}, Daddr: [4]uint32{0, 0, 0, 0x0200000a}, Sport: 40000, Dport: 80, Netns: 1, ProcessName: "http-proc"}
	summary := &HTTPTransaction{Method: "POST", Path: "/upload", Host: "example.test", Version: "1.1", Status: 503, ReadBytes: 100, WrittenBytes: 60000}
	typed, detailed := &HTTPAggP{}, &HTTPAggP{}
	typed.Obs(conn, &ProtoData{HTTP: summary, Cost: 1234, Direction: comm.DOut})
	detailed.Obs(conn, &ProtoData{KVs: summary.Fields(ProtoHTTP), Cost: 1234, Direction: comm.DOut})
	left, right := typed.Export(nil, nil), detailed.Export(nil, nil)
	if len(left) != 1 || len(right) != 1 {
		t.Fatal("missing HTTP aggregation")
	}
	for _, name := range []string{"count", "latency", "bytes_read", "bytes_written", "method", "path", "status_code", "http_version"} {
		if left[0].Get(name) != right[0].Get(name) {
			t.Fatalf("field %s differs", name)
		}
	}
}

func TestTypedHTTPMappedIPv4SharesAggregationIdentity(t *testing.T) {
	conn := &comm.ConnectionInfo{Saddr: [4]uint32{0, 0, 0, 0x0100000a}, Daddr: [4]uint32{0, 0, 0, 0x0200000a}, Sport: 40000, Dport: 80, Netns: 9}
	data := &ProtoData{HTTP: &HTTPTransaction{Method: "GET", Path: "/", Status: 200, ReadBytes: 7, WrittenBytes: 11}, Cost: 1, Direction: comm.DOut}
	agg := &HTTPAggP{}
	agg.Obs(conn, data)
	conn.Meta = netflow.ConnL3IPv6
	conn.Saddr[2], conn.Daddr[2] = 0xffff0000, 0xffff0000
	agg.Obs(conn, data)
	pts := agg.Export(nil, nil)
	if len(pts) != 1 || pts[0].Get("count") != int64(2) || pts[0].Get("bytes_read") != int64(14) {
		t.Fatalf("mapped identity split aggregate: %+v", pts)
	}
}

func TestHTTPAggConcurrentWindowHandoff(t *testing.T) {
	agg := &HTTPAggP{}
	conn := comm.ConnectionInfo{Saddr: [4]uint32{0, 0, 0, 0x0100000a}, Daddr: [4]uint32{0, 0, 0, 0x0200000a}, Sport: 50000, Dport: 80, Netns: 9}
	var workers sync.WaitGroup
	done := make(chan struct{})
	totals := make(chan [3]int64, 1)
	go func() {
		var total [3]int64
		collect := func() {
			for _, p := range agg.Export(nil, nil) {
				total[0] += p.Get("count").(int64)
				total[1] += p.Get("bytes_read").(int64)
				total[2] += p.Get("bytes_written").(int64)
			}
		}
		for {
			select {
			case <-done:
				collect()
				totals <- total
				return
			default:
				collect()
			}
		}
	}()
	for i := 0; i < 16; i++ {
		workers.Add(1)
		go func(i int) {
			defer workers.Done()
			data := &ProtoData{HTTP: &HTTPTransaction{Method: "GET", Path: []string{"/a", "/b", "/c"}[i%3], Status: 200, ReadBytes: 7, WrittenBytes: 11}, Direction: comm.DOut, Cost: 1}
			for j := 0; j < 1000; j++ {
				agg.Obs(&conn, data)
			}
		}(i)
	}
	workers.Wait()
	close(done)
	if got := <-totals; got != [3]int64{16000, 112000, 176000} {
		t.Fatalf("concurrent window lost or duplicated transactions: %v", got)
	}
}
