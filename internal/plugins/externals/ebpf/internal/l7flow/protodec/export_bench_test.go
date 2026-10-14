//go:build linux
// +build linux

package protodec

import (
	"sync/atomic"
	"testing"

	"github.com/GuanceCloud/cliutils/point"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func BenchmarkHTTPDecPipeExport(b *testing.B) {
	dec := &httpDecPipe{direction: comm.DOut}

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		dec.infCache = []*httpInfo{{
			method:      "GET",
			path:        "/bench",
			httpVersion: "1.1",
			statusCode:  200,
			reqBytes:    120,
			respBytes:   240,
			ts:          1,
			ktime:       [4]uint64{1, 2, 3, 4},
		}}
		out := dec.Export(false)
		if len(out) != 1 {
			b.Fatalf("unexpected export size %d", len(out))
		}
	}
}

func BenchmarkH2DecPipeExport(b *testing.B) {
	dec := &h2DecPipe{direction: comm.DOut, proto: ProtoHTTP2}

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		dec.elems = []*h2Info{{
			method:     "GET",
			path:       "/bench",
			statusCode: 200,
			reqBytes:   120,
			respBytes:  240,
			ts:         1,
			ktime:      [4]uint64{1, 2, 3, 4},
			hFinished:  true,
		}}
		out := dec.Export(false)
		if len(out) != 1 {
			b.Fatalf("unexpected export size %d", len(out))
		}
	}
}

func BenchmarkHTTPAggregateOnlyExport(b *testing.B) {
	dec := &httpDecPipe{direction: comm.DOut, aggregateOnly: true}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		dec.infCache = []*httpInfo{{method: "GET", path: "/bench", httpVersion: "1.1", statusCode: 200, reqBytes: 120, respBytes: 240, ts: 1, ktime: [4]uint64{1, 2, 3, 4}}}
		out := dec.Export(false)
		if len(out) != 1 || len(out[0].KVs) != 0 || out[0].HTTP.WrittenBytes != 120 {
			b.Fatal("incorrect typed summary")
		}
	}
}

func BenchmarkHTTPAggregationParallel(b *testing.B) {
	agg := &HTTPAggP{}
	var next atomic.Uint64
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		index := next.Add(1)
		conn := &comm.ConnectionInfo{Saddr: [4]uint32{0, 0, 0, 0x0100000a}, Daddr: [4]uint32{0, 0, 0, uint32(index<<24) | 0x0000000a}, Sport: 50000, Dport: 80, Netns: 9}
		data := &ProtoData{KVs: point.NewKVs(map[string]any{comm.FieldHTTPRoute: "/bench", comm.FieldHTTPMethod: "GET", comm.FieldHTTPStatusCode: "200", comm.FieldHTTPVersion: "1.1", comm.FieldBytesRead: int64(7), comm.FieldBytesWritten: int64(11)}), Direction: comm.DOut, Cost: 1}
		for pb.Next() {
			agg.Obs(conn, data)
		}
	})
}
