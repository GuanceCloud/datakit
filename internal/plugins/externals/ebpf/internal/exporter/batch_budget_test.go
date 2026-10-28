// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package exporter

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
)

func TestEncodedBatchesBoundBytesWithoutChangingPoints(t *testing.T) {
	pts := make([]*point.Point, 100)
	for i := range pts {
		pts[i] = point.NewPoint("test", point.NewKVs(map[string]any{"id": i, "message": strings.Repeat("x", 128<<10)}))
	}
	batches, err := EncodePoints(pts)
	require.NoError(t, err)
	total := 0
	for _, batch := range batches {
		require.LessOrEqual(t, len(batch.Payload), maxBatchBytes)
		var decoded point.PBPoints
		require.NoError(t, decoded.Unmarshal(batch.Payload))
		require.Equal(t, batch.Points, len(decoded.Arr))
		for _, actual := range decoded.Arr {
			require.Equal(t, pts[total].PBPoint(), actual)
			total++
		}
	}
	require.Equal(t, len(pts), total)
	require.Greater(t, len(batches), 2)
}

func TestSenderBulkCannotConsumeReservedHeadroom(t *testing.T) {
	s := &Sender{ctx: context.Background(), ch: make(chan *task, 4), maxQueueBytes: 100, reservedQueueBytes: 20, enqueueTimeout: time.Millisecond}
	first := &task{input: "bpf-netlog/netlog", payload: make([]byte, 80), points: 1}
	_, err := s.enqueueTask(first)
	require.NoError(t, err)
	reason, err := s.enqueueTask(&task{input: "bpf-netlog/netlog", payload: []byte{1}, points: 1})
	require.Error(t, err)
	require.Equal(t, "byte_limit", reason)
	protected := &task{input: "ebpf-net/httpflow", payload: make([]byte, 20), points: 1}
	_, err = s.enqueueTask(protected)
	require.NoError(t, err)
	require.Equal(t, 100, s.queueBytes)
	s.releaseTask(first)
	s.releaseTask(protected)
	require.Zero(t, s.queueBytes)
	reason, err = s.enqueueTask(&task{payload: make([]byte, 101), points: 1})
	require.Error(t, err)
	require.Equal(t, "batch_too_large", reason)
	reason, err = s.enqueueTask(&task{input: "bpf-netlog/netlog", payload: make([]byte, 81), points: 1})
	require.Error(t, err)
	require.Equal(t, "batch_too_large", reason)
}

func TestSenderFeedSurvivesTemporaryOutputStall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	sender := NewSender(ctx, buildTarget("http://127.0.0.1:9529", ""), nil)
	defer func() { cancel(); sender.workers.Wait() }()
	sender.maxQueueBytes = 16 << 10
	sender.reservedQueueBytes = 0
	gate := make(chan struct{})
	entered := make(chan struct{}, 1)
	sender.httpCli = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-gate:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})}
	points := make([]*point.Point, 8)
	for i := range points {
		points[i] = point.NewPoint("test", point.NewKVs(map[string]any{"id": i, "message": strings.Repeat("x", 6<<10)}))
	}
	done := make(chan error, 1)
	go func() { done <- sender.feed("bpf-netlog/netlog", point.Logging, points) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		close(gate)
		t.Fatal("no request reached downstream")
	}
	// Longer than the previous default enqueue deadline, below the new bounded
	// wait. The sampler and capture reader are not part of this output worker.
	timer := time.NewTimer(1500 * time.Millisecond)
	<-timer.C
	close(gate)
	require.NoError(t, <-done)
	for _, p := range points {
		require.Nil(t, p)
	}
}

func TestSenderTimeoutDefaultsKeepDNSConsumerBounded(t *testing.T) {
	for _, configured := range []string{"", "250ms"} {
		t.Run(configured, func(t *testing.T) {
			t.Setenv(envSenderEnqueueTimeout, configured)
			ctx, cancel := context.WithCancel(context.Background())
			s := NewSender(ctx, nil, nil)
			defer func() { cancel(); s.workers.Wait() }()
			if configured == "" {
				require.Equal(t, time.Second, s.enqueueTimeout)
				require.Equal(t, 5*time.Second, s.bulkEnqueueTimeout)
			} else {
				require.Equal(t, 250*time.Millisecond, s.enqueueTimeout)
				require.Equal(t, s.enqueueTimeout, s.bulkEnqueueTimeout)
			}
		})
	}
}
