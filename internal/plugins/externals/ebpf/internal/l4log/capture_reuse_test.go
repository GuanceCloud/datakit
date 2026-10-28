//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package l4log

import (
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
)

func TestReusedClosedConnectionsDrainWithoutFullScan(t *testing.T) {
	previous := enableNetlog
	defer func() { enableNetlog = previous }()
	for _, netlog := range []bool{false, true} {
		name := "metrics"
		if netlog {
			name = "netlog"
		}
		t.Run(name, func(t *testing.T) {
			enableNetlog = netlog
			c := NewTCPConns(nil, "", t.Name(), [2]string{}, nil, nil, nil)
			c.connLimit = 2
			logs := 0
			c.feed = func(_ string, _ point.Category, pts []*point.Point) error { logs += len(pts); return nil }
			now := ntp.Now().UnixNano()
			key := PMeta{SrcIP: "10.123.21.1", DstIP: "10.123.21.2", SrcPort: 53001, DstPort: 80}
			closed := func(bytes int) TCPLog {
				return TCPLog{tcpState: TCPClose, direction: directionOutgoing, metric: TCPMetrics{BytesWritten: int64(bytes)},
					chunk: []*PktChunk{{ChunkID: 1, TimePos: now, TXPacket: 1, TxBytes: bytes, TCPSreries: []packetTCPHeader{{TS: 0}}}}}
			}
			old := &PValue{lastGetTS: now, sMACEQ: true, tcpInfo: closed(10)}
			waiting := c.conns.twoMSLPool.insert2LastMap(key, old)
			waiting.markDirty(key)
			wantBytes := int64(10)
			for generation := 2; generation <= 10; generation++ {
				next, _, _ := c.getVal(&key, now, true)
				if next == nil || next == old {
					t.Fatalf("generation %d could not reuse the tuple", generation)
				}
				next.sMACEQ = true
				next.tcpInfo = closed(generation * 10)
				c.markTCPTimeWait(&key)
				c._Gather([]string{key.SrcIP})
				wantBytes += int64(generation * 10)
				var gotBytes int64
				for _, value := range c.agg.data {
					gotBytes += value.bytesWritten
				}
				// The current generation stays in TIME_WAIT until the window or removal;
				// only superseded generations have been committed by this detail pass.
				if want := wantBytes - int64(generation*10); gotBytes != want {
					t.Fatalf("generation %d: bytes=%d want=%d", generation, gotBytes, want)
				}
				if got := c.connCacheEntries(); got != 1 {
					t.Fatalf("generation %d: retained connections=%d want=1", generation, got)
				}
			}
			if netlog && logs != 9 {
				t.Fatalf("retired connection logs=%d want=9", logs)
			}
			c._ForceGather([]string{key.SrcIP})
			var finalBytes int64
			for _, value := range c.agg.data {
				finalBytes += value.bytesWritten
			}
			if finalBytes != wantBytes {
				t.Fatalf("final bytes=%d want=%d", finalBytes, wantBytes)
			}
			if netlog && logs != 10 {
				t.Fatalf("final connection logs=%d want=10", logs)
			}
			if got := c.connCacheEntries(); got != 0 {
				t.Fatalf("connections after shutdown=%d want=0", got)
			}
		})
	}
}
