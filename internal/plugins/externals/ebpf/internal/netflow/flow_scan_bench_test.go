//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"fmt"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"
)

func BenchmarkRecoveryChangedFlows(b *testing.B) {
	for _, entries := range []int{1000, 10000, 65536} {
		b.Run(fmt.Sprint(entries), func(b *testing.B) {
			for _, percent := range []int{1, 100} {
				b.Run(fmt.Sprint(percent, "percent"), func(b *testing.B) {
					core, store, tracer := benchmarkFlowCore(b, entries)
					keys := make([]flowKey, 0, entries*percent/100)
					for key := range store.rows {
						keys = append(keys, key)
						if len(keys) >= entries*percent/100 {
							break
						}
					}
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						for _, key := range keys {
							raw := store.rows[key]
							raw.Stats.sent_bytes++
							raw.Stats.timestamp++
							store.rows[key] = raw
						}
						if err := tracer.recoverFromStore(core, store); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}

func BenchmarkRecoveryHealthyDiagnostics(b *testing.B) {
	for _, entries := range []int{1000, 10000, 65536} {
		b.Run(fmt.Sprint(entries), func(b *testing.B) {
			core, store, tracer := benchmarkFlowCore(b, entries)
			for key, raw := range store.rows {
				raw.TCP.state_transitions = 1 << TCP_ESTABLISHED
				raw.Diagnostics.State = TCP_ESTABLISHED
				raw.Diagnostics.Established = 150
				store.rows[key] = raw
			}
			tracer.SetDiagnostics(networkdiag.New(networkdiag.DefaultConfig(), nil))
			if err := tracer.recoverFromStore(core, store); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := tracer.recoverFromStore(core, store); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
