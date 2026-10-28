//go:build linux
// +build linux

package l4log

import (
	"math"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
)

func TestFlowAggTCPAppendAggregates(t *testing.T) {
	agg := &FlowAggTCP{}
	info := &PMeta{
		SrcIP:   "10.20.30.40",
		DstIP:   "10.20.30.50",
		SrcPort: 43210,
		DstPort: 8080,
	}
	stats := &TCPMetrics{
		BytesRead:    64,
		BytesWritten: 128,
		RTT:          100,
		RTTVar:       20,
		Retransmits:  2,
		recEstab:     true,
	}
	stats.recClose[1] = true

	agg.Append(info, stats, "42", directionOutgoing, false, true, []string{"10.20.30.40"})

	if agg.Len() != 1 {
		t.Fatalf("expected 1 flow, got %d", agg.Len())
	}
	if stats.BytesRead != 0 || stats.BytesWritten != 0 || stats.Retransmits != 0 {
		t.Fatalf("expected stats to be reset, got %+v", stats)
	}
	if stats.recEstab || stats.recClose[1] {
		t.Fatalf("expected state flags to be cleared, got %+v", stats)
	}

	for _, value := range agg.data {
		if value.bytesRead != 64 || value.bytesWritten != 128 {
			t.Fatalf("unexpected aggregated bytes: %+v", value)
		}
		if value.tcpEstablished != 1 || value.tcpClosed != 1 {
			t.Fatalf("unexpected tcp counters: %+v", value)
		}
	}
}

func TestFlowAggHTTPAppendAggregates(t *testing.T) {
	agg := &FlowAggHTTP{}
	info := &PMeta{
		SrcIP:   "10.20.30.40",
		DstIP:   "10.20.30.50",
		SrcPort: 43210,
		DstPort: 8080,
	}
	stats := &HTTPLogElem{
		Method:     "GET",
		Path:       "/health",
		StatusCode: 200,
		Direction:  DIncoming,
		txBytes:    128,
		rxBytes:    64,
	}

	agg.Append(info, stats, "42", false, true, []string{"10.20.30.40"}, 15)
	agg.Append(info, stats, "42", false, true, []string{"10.20.30.40"}, 25)

	if agg.Len() != 1 {
		t.Fatalf("expected 1 flow, got %d", agg.Len())
	}

	for _, value := range agg.data {
		if value.count != 2 {
			t.Fatalf("expected 2 requests, got %+v", value)
		}
		if value.latency != 40 || value.recvBytes != 128 || value.sendBytes != 256 {
			t.Fatalf("unexpected aggregated http value: %+v", value)
		}
	}
}

func TestFlowAggTCPToPointAddsDstDomain(t *testing.T) {
	agg := &FlowAggTCP{}
	info := &PMeta{
		SrcIP:   "10.20.30.40",
		DstIP:   "10.20.30.50",
		SrcPort: 43210,
		DstPort: 443,
	}
	stats := &TCPMetrics{
		BytesRead:    64,
		BytesWritten: 128,
	}
	netflow.RecordPeerDomain("10.20.30.50", 443, "tcp", "42", "api.example.com")

	agg.Append(info, stats, "42", directionOutgoing, false, true, []string{"10.20.30.40"})
	pts := agg.ToPoint(nil, nil)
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

func TestFlowAggHTTPToPointAddsDstDomain(t *testing.T) {
	agg := &FlowAggHTTP{}
	info := &PMeta{
		SrcIP:   "10.20.30.40",
		DstIP:   "10.20.30.60",
		SrcPort: 43210,
		DstPort: 443,
	}
	stats := &HTTPLogElem{
		Method:     "GET",
		Path:       "/health",
		StatusCode: 200,
		Direction:  DOutging,
		txBytes:    128,
		rxBytes:    64,
	}
	netflow.RecordPeerDomain("10.20.30.60", 443, "tcp", "42", "frontend.example.com")

	agg.Append(info, stats, "42", false, true, []string{"10.20.30.40"}, 15)
	pts := agg.ToPoint(nil, nil)
	if len(pts) != 1 {
		t.Fatalf("expected 1 point, got %d", len(pts))
	}
	if got := pts[0].GetTag("dst_domain"); got != "frontend.example.com" {
		t.Fatalf("unexpected dst_domain %q", got)
	}
}

func BenchmarkFlowAggTCPAppend(b *testing.B) {
	agg := &FlowAggTCP{}
	info := &PMeta{
		SrcIP:   "10.20.30.40",
		DstIP:   "10.20.30.50",
		SrcPort: 43210,
		DstPort: 8080,
	}
	nicIPList := []string{"10.20.30.40"}

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		stats := &TCPMetrics{
			BytesRead:    64,
			BytesWritten: 128,
			RTT:          100,
			RTTVar:       20,
			Retransmits:  1,
		}
		agg.Append(info, stats, "42", directionOutgoing, false, true, nicIPList)
	}
}

func BenchmarkFlowAggHTTPAppend(b *testing.B) {
	agg := &FlowAggHTTP{}
	info := &PMeta{
		SrcIP:   "10.20.30.40",
		DstIP:   "10.20.30.50",
		SrcPort: 43210,
		DstPort: 8080,
	}
	nicIPList := []string{"10.20.30.40"}

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		stats := &HTTPLogElem{
			Method:     "GET",
			Path:       "/bench",
			StatusCode: 200,
			Direction:  DIncoming,
			txBytes:    128,
			rxBytes:    64,
		}
		agg.Append(info, stats, "42", false, true, nicIPList, 15)
	}
}

func TestTCPAggregateRollsUpClientPorts(t *testing.T) {
	for _, tc := range []struct {
		name     string
		dir      conndirection
		service  uint16
		incoming bool
	}{
		{"unknown incoming", directionUnknown, 8080, true},
		{"incoming", directionIncoming, 8080, true},
		{"outgoing", directionOutgoing, 8080, false},
		{"incoming high service", directionIncoming, 45000, true},
		{"outgoing high service", directionOutgoing, 45000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var agg FlowAggTCP
			for _, first := range []int{10000, 50000} {
				for port := first; port < first+1000; port++ {
					info := PMeta{SrcIP: "10.20.30.40", DstIP: "10.20.30.50", SrcPort: uint16(port), DstPort: tc.service}
					if tc.incoming {
						info.SrcPort, info.DstPort = info.DstPort, info.SrcPort
					}
					agg.Append(&info, &TCPMetrics{BytesRead: 64, BytesWritten: 128, recEstab: true}, "42", tc.dir, false, true, []string{"10.20.30.40"})
				}
			}
			if agg.Len() != 1 {
				t.Fatalf("2000 client ports produced %d aggregate rows", agg.Len())
			}
			for key, value := range agg.data {
				service, client := key.DPort, key.SPort
				wantDirection := netflow.DirectionOutgoing
				if tc.incoming {
					service, client = key.SPort, key.DPort
					wantDirection = netflow.DirectionIncoming
				}
				wantService := uint32(tc.service)
				if tc.dir == directionUnknown {
					wantDirection, wantService = netflow.DirectionUnknown, math.MaxUint32
				}
				if key.direction != wantDirection || service != wantService || client != math.MaxUint32 {
					t.Fatalf("incorrect service endpoint: %+v", key)
				}
				count := int64(2000)
				if value.bytesRead != count*64 || value.bytesWritten != count*128 || value.tcpEstablished != count {
					t.Fatalf("incorrect accounting: %+v", value)
				}
			}
		})
	}
}

func BenchmarkTCPUnknownPortFanout(b *testing.B) {
	var agg FlowAggTCP
	info := PMeta{SrcIP: "172.16.161.45", DstIP: "172.16.162.15", DstPort: 3306}
	nics := []string{info.SrcIP}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		info.SrcPort = uint16(1024 + i%60000)
		metrics := TCPMetrics{BytesRead: 64, BytesWritten: 128, recEstab: true}
		agg.Append(&info, &metrics, "42", directionUnknown, false, true, nics)
	}
	b.ReportMetric(float64(agg.Len()), "rows")
}
