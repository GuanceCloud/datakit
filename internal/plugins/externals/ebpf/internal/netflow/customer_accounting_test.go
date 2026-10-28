//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
)

func TestLargeReportConservesDeliveredPointsAndBytes(t *testing.T) {
	const count = 40000
	// Keep the production 16 MiB queue budget. This report is larger than it.
	produce := func(emit func(*point.Point) error) error {
		for i := 0; i < count; i++ {
			kvs := point.NewTags(map[string]string{
				"client_ip": fmt.Sprintf("10.1.%d.%d", i/256, i%256), "client_port": "*",
				"server_ip": "10.2.0.1", "server_port": "4000", "transport": "tcp", "direction": "outgoing",
				"process_name": "go-biz-finance-center", "service": "go-biz-finance-center",
				"client_k8s_namespace": "production", "client_k8s_workload_name": "go-biz-finance-center",
				"client_k8s_pod_name": fmt.Sprintf("go-biz-finance-center-%d", i),
				"host":                "customer-node", "dst_domain": strings.Repeat("region.", 8) + "db-cluster.private.example.com",
			})
			kvs = append(kvs, point.NewKVs(map[string]any{"bytes_written": int64(1000 + i), "bytes_read": int64(200 + i), "tcp_established": int64(1), "retransmits": int64(0)})...)
			if err := emit(point.NewPoint("netflow", kvs)); err != nil {
				return err
			}
		}
		return nil
	}
	old := newFlowCore(count * 2)
	require.NoError(t, NewNetFlowTracer(nil).encodeOutput(old, count, produce, nil))
	require.Positive(t, old.state.Dropped.QueueFullPoints, "fixture must exceed the original queue")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	core := newFlowCore(count * 2)
	work, delivered := make(chan encodedOutput), make(chan outputDelivery, 1)
	pump := &flowOutputPump{ctx: ctx, work: work, delivered: delivered}
	type result struct {
		points        int
		written, read int64
		err           error
	}
	done := make(chan result, 1)
	go func() {
		var out result
		for {
			select {
			case batch := <-work:
				lp, err := point.PB2LP(batch.Payload)
				if err != nil {
					out.err = err
				} else {
					for _, line := range strings.Split(strings.TrimSpace(string(lp)), "\n") {
						if line == "" {
							continue
						}
						out.points++
						for _, key := range []string{"bytes_written", "bytes_read"} {
							_, tail, ok := strings.Cut(line, key+"=")
							if !ok {
								out.err = fmt.Errorf("missing field %s", key)
								continue
							}
							end := strings.IndexByte(tail, 'i')
							if end < 0 {
								out.err = fmt.Errorf("missing integer suffix")
								continue
							}
							n, e := strconv.ParseInt(tail[:end], 10, 64)
							if e != nil {
								out.err = e
							}
							if key == "bytes_written" {
								out.written += n
							} else {
								out.read += n
							}
						}
					}
				}
				delivered <- outputDelivery{ID: batch.ID}
			case <-ctx.Done():
				done <- out
				return
			}
		}
	}()
	require.NoError(t, NewNetFlowTracer(nil).encodeOutput(core, count, produce, pump))
	writer := flowOutputWriter{core: core, pump: pump, deadline: time.Now().Add(5 * time.Second)}
	for len(core.state.Outbox) > 0 {
		pump.poll(core)
		writer.waitForSpace(core.maxOutboxBytes)
		require.True(t, time.Now().Before(writer.deadline), "drain timed out")
	}
	cancel()
	got := <-done
	require.NoError(t, got.err)
	require.Zero(t, core.state.Dropped.QueueFullPoints)
	require.Equal(t, count, got.points)
	require.Equal(t, int64(count)*1000+int64(count)*(count-1)/2, got.written)
	require.Equal(t, int64(count)*200+int64(count)*(count-1)/2, got.read)
	t.Logf("same 16 MiB budget: burst-only queue discarded=%d/%d; streaming delivered=%d, written=%d, read=%d", old.state.Dropped.QueueFullPoints, count, got.points, got.written, got.read)
}
