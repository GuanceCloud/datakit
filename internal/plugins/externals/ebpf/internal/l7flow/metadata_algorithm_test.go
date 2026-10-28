// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package l7flow

import (
	"context"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
)

func BenchmarkProcessMetadataParallel(b *testing.B) {
	for _, cached := range []bool{true, false} {
		name := "generation_cached"
		if !cached {
			name = "generation_uncached"
		}
		b.Run(name, func(b *testing.B) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			catalog := procwatch.NewCatalog(ctx, procwatch.WithSelfPID(-1))
			pid := os.Getpid()
			if _, _, err := catalog.Resolve(pid); err != nil {
				b.Fatal(err)
			}
			deadline := time.Now().Add(time.Second)
			for {
				if _, ok := catalog.Lookup(pid); ok {
					break
				}
				if time.Now().After(deadline) {
					b.Fatal("process catalog did not publish metadata")
				}
				time.Sleep(time.Millisecond)
			}
			tracer := &Tracer{catalog: catalog}
			var mono unix.Timespec
			if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &mono); err != nil {
				b.Fatal(err)
			}
			birth := uint64(mono.Nano())
			if !cached {
				birth = 0
			}
			b.ReportAllocs()
			b.ResetTimer()
			var before, after unix.Rusage
			if err := unix.Getrusage(unix.RUSAGE_SELF, &before); err != nil {
				b.Fatal(err)
			}
			b.RunParallel(func(pb *testing.PB) {
				var lookup procwatch.GenerationLookup
				conn := comm.ConnectionInfo{Pid: uint32(pid)}
				for pb.Next() {
					if !tracer.populateProcessInfo(&conn, birth, &lookup) || conn.ProcessName == "" {
						b.Fatal("process metadata unavailable")
					}
				}
			})
			if err := unix.Getrusage(unix.RUSAGE_SELF, &after); err != nil {
				b.Fatal(err)
			}
			cpuNS := func(r unix.Rusage) int64 {
				return r.Utime.Nano() + r.Stime.Nano()
			}
			b.ReportMetric(float64(cpuNS(after)-cpuNS(before))/float64(b.N), "cpu_ns/op")
		})
	}
}
