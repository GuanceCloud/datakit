//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

func TestOutputBurstDrainsWithinOriginalQueueBudget(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	core := newFlowCore(1024)
	core.maxOutboxBytes, core.maxOutboxBatches = 8<<10, 2
	work, delivered := make(chan encodedOutput), make(chan outputDelivery, 1)
	pump := &flowOutputPump{ctx: ctx, work: work, delivered: delivered}
	var bodies [][]byte
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case batch := <-work:
				bodies = append(bodies, append([]byte(nil), batch.Payload...))
				select {
				case delivered <- outputDelivery{ID: batch.ID}:
				case <-ctx.Done():
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	tracer := NewNetFlowTracer(nil)
	const count = 2048
	err := tracer.encodeOutput(core, count, func(emit func(*point.Point) error) error {
		for i := 0; i < count; i++ {
			if err := emit(point.NewPoint("netflow", point.NewKVs(map[string]any{"ordinal": i, "bytes_written": 7}))); err != nil {
				return err
			}
			if core.state.OutboxBytes > core.maxOutboxBytes || len(core.state.Outbox) > core.maxOutboxBatches {
				t.Fatal("queue exceeded its memory or batch budget")
			}
		}
		return nil
	}, pump)
	require.NoError(t, err)
	writer := flowOutputWriter{core: core, pump: pump, deadline: time.Now().Add(time.Second)}
	// Make every final queued batch complete, without adding another payload.
	for len(core.state.Outbox) > 0 {
		pump.poll(core)
		writer.waitForSpace(core.maxOutboxBytes)
		require.True(t, time.Now().Before(writer.deadline), "final batch was not acknowledged")
	}
	cancel()
	<-done
	require.Zero(t, core.state.Dropped.QueueFullPoints)
	require.Zero(t, core.state.OutboxBytes)
	points := 0
	for _, body := range bodies {
		lp, err := point.PB2LP(body)
		require.NoError(t, err)
		points += strings.Count(string(lp), "bytes_written=7i")
	}
	require.Equal(t, count, points)
}

func TestOutputWriterSharesOneBoundedWaitAcrossBurst(t *testing.T) {
	core := newFlowCore(1)
	core.maxOutboxBytes, core.maxOutboxBatches = 4, 1
	pump := &flowOutputPump{ctx: context.Background(), work: make(chan encodedOutput), delivered: make(chan outputDelivery)}
	writer := flowOutputWriter{core: core, pump: pump, deadline: time.Now().Add(20 * time.Millisecond)}
	batch := exporter.EncodedPoints{Payload: []byte("full"), Points: 3}
	start := time.Now()
	for i := 0; i < 20; i++ {
		writer.enqueue(batch)
	}
	require.Less(t, time.Since(start), time.Second)
	require.Equal(t, uint64(19), core.state.Dropped.QueueFullBatches)
	require.Equal(t, uint64(57), core.state.Dropped.QueueFullPoints)
	require.Equal(t, 4, core.state.OutboxBytes)
}

func TestEncodingFailureDoesNotReplayAcceptedPrefix(t *testing.T) {
	core := newFlowCore(1024)
	tracer := NewNetFlowTracer(nil)
	injected := errors.New("producer failed")
	err := tracer.encodeOutput(core, 100, func(emit func(*point.Point) error) error {
		for i := 0; i < 65; i++ {
			if err := emit(point.NewPoint("netflow", point.NewKVs(map[string]any{"bytes_written": 7}))); err != nil {
				return err
			}
		}
		return injected
	}, nil)
	require.ErrorIs(t, err, injected)
	require.Equal(t, uint64(2), core.state.Period)
	require.Equal(t, uint64(36), core.state.Dropped.EncodeErrorPoints)
	require.Len(t, core.state.Outbox, 1)
	payload := append([]byte(nil), core.state.Outbox[0].Payload...)
	require.NoError(t, tracer.prepareOutput(core, nil))
	require.Len(t, core.state.Outbox, 1)
	require.Equal(t, payload, core.state.Outbox[0].Payload)
}
