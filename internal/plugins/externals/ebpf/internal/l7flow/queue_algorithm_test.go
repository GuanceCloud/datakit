// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package l7flow

import (
	"fmt"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func BenchmarkTimelineBurstAdmission(b *testing.B) {
	for _, n := range []int{36, 256, 4096} {
		for _, order := range []string{"ordered", "cpu_interleaved", "reversed"} {
			b.Run(fmt.Sprintf("%d/%s", n, order), func(b *testing.B) {
				records := make([]*comm.NetwrkData, n)
				for i := range records {
					cpu, seq := 0, uint64(i+1)
					switch order {
					case "cpu_interleaved":
						cpu, seq = i%4, uint64(i/4+1)
					case "reversed":
						seq = uint64(n - i)
					}
					records[i] = &comm.NetwrkData{Timeline: true, WireSeq: true, Fn: comm.FnSysWrite,
						TCPSeq: uint32(100 + i), TSTail: uint64(i + 1), SourceCPU: cpu, SourceSeq: seq}
				}
				backing := make([]*comm.NetwrkData, 0, n)
				b.ReportAllocs()
				b.ResetTimer()
				for b.Loop() {
					q := dataQueue{timelineReady: true, li: backing}
					for _, data := range records {
						if !q.insertTimeline(data) {
							b.Fatal("unique source event rejected")
						}
					}
					if len(q.li) != n {
						b.Fatal("event count changed")
					}
				}
			})
		}
	}
}

func BenchmarkSequenceGapSweep(b *testing.B) {
	for _, idle := range []int{0, 4096, 65536} {
		b.Run(fmt.Sprint(idle), func(b *testing.B) {
			trace := &NetTrace{connShardLimit: 65536}
			watcher := &ConnWatcher{trace: trace}
			for i := 0; i < idle; i++ {
				id := CUniID{id: uint32(i + 1), ktime: 1}
				if pipe := trace.getOrCreatePipe(1, id, &comm.NetwrkData{Fn: comm.FnSysWrite}); pipe == nil {
					b.Fatal("idle fixture rejected")
				}
			}
			var waiting []*FlowPipe
			for i := 0; i < 4; i++ {
				id := CUniID{id: uint32(idle + i + 1), ktime: 1}
				data := &comm.NetwrkData{Timeline: true, WireSeq: true, Fn: comm.FnSysWrite,
					WireBase: [2]uint32{100, 100}, TCPSeq: 104, FnCallSize: 1, SourceSeq: 1}
				pipe := trace.getOrCreatePipe(1, id, data)
				trace.processPipe(1, pipe, data)
				waiting = append(waiting, pipe)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				now := time.Now()
				for _, pipe := range waiting {
					pipe.sort.gapSince = now
					pipe.sort.li[0].QueuedAt = now
				}
				watcher.flushSequenceGaps(0, 1)
			}
			b.ReportMetric(float64(flowPipeBaseBytes), "pipe_base_B")
		})
	}
}

var flowPipeAllocationSink *FlowPipe

func BenchmarkFlowPipeAllocation(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		flowPipeAllocationSink = &FlowPipe{}
	}
	b.ReportMetric(float64(flowPipeBaseBytes), "pipe_base_B")
}
