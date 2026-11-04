// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gcplogging "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/cloudprovider/gcp/logging"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
)

type streamingLogFeeder struct {
	received                             map[string]int
	calls, failCall, maxPoints, maxBytes int
}

func (f *streamingLogFeeder) Feed(_ point.Category, pts []*point.Point, _ ...dkio.FeedOption) error {
	defer datakit.PutbackPoints(pts...)
	f.calls++
	if f.calls == f.failCall {
		return errors.New("test feed failure")
	}
	f.maxPoints = max(f.maxPoints, len(pts))
	size := 0
	for _, pt := range pts {
		f.received[pt.Get("gcp_insert_id").(string)]++
		size += pt.Size()
	}
	f.maxBytes = max(f.maxBytes, size)
	return nil
}
func (*streamingLogFeeder) FeedLastError(string, ...metrics.LastErrorOption) {}

func newStreamingLogTestCollector(t *testing.T, server *httptest.Server, f dkio.Feeder) *gcpCloudLoggingCollector {
	t.Helper()
	ipt := newInput()
	ipt.GCPProjectID = "project"
	ipt.GCPClusterName = "cluster"
	ipt.GCPClusterLocation = "region"
	ipt.GCPCloudLoggingStateFile = filepath.Join(t.TempDir(), "state.json")
	ipt.Feeder = f
	col, err := newGCPCloudLoggingCollector(ipt, server.Client(), nil)
	require.NoError(t, err)
	c := col.(*gcpCloudLoggingCollector)
	c.endpoint = server.URL
	return c
}

func writeLogTestPage(w io.Writer, first, end, total, payload, groups int) {
	_, _ = io.WriteString(w, `{"entries":[`)
	body := strings.Repeat("x", payload)
	for i := first; i < end; i++ {
		if i > first {
			_, _ = io.WriteString(w, ",")
		}
		_, _ = fmt.Fprintf(w, `{"timestamp":"2026-11-03T00:00:00Z","insertId":"%d","textPayload":%q,"resource":{"labels":{"namespace_name":"test","pod_name":"p","container_name":"source-%d"}}}`, i, body, i%groups)
	}
	_, _ = io.WriteString(w, `]`)
	if end < total {
		_, _ = fmt.Fprintf(w, `,"nextPageToken":"%d"`, end)
	}
	_, _ = io.WriteString(w, `}`)
}

func TestCloudLoggingRetriesAfterPartialPageAndFeedFailure(t *testing.T) {
	for _, failure := range []string{"page", "feed"} {
		t.Run(failure, func(t *testing.T) {
			failPage := failure == "page"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req cloudLoggingListRequest
				require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
				first, _ := strconv.Atoi(req.PageToken)
				if failPage && first == 1000 {
					w.WriteHeader(503)
					return
				}
				writeLogTestPage(w, first, min(first+1000, 1300), 1300, 256, 2)
			}))
			defer srv.Close()
			f := &streamingLogFeeder{received: map[string]int{}}
			if failure == "feed" {
				f.failCall = 2
			}
			c := newStreamingLogTestCollector(t, srv, f)
			before := time.Now().Add(-time.Minute)
			c.state.Watermark = before
			c.collect()
			require.Equal(t, before, c.state.Watermark)
			require.NotEmpty(t, f.received)
			require.Less(t, len(f.received), 1300)
			checkpoint, err := gcplogging.LoadState(c.ipt.GCPCloudLoggingStateFile)
			require.NoError(t, err)
			require.True(t, before.Equal(checkpoint.Watermark))
			require.Len(t, checkpoint.Seen, len(f.received))
			failPage = false
			f.failCall = 0
			c.collect()
			require.True(t, c.state.Watermark.After(before))
			require.Len(t, f.received, 1300)
			for id, count := range f.received {
				require.Equal(t, 1, count, "duplicate %s", id)
			}
			require.LessOrEqual(t, f.maxPoints, cloudLogBatchPoints)
			require.LessOrEqual(t, f.maxBytes, cloudLogBatchBytes)
		})
	}
}

func TestCloudLoggingBatchBudgetAcrossSources(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeLogTestPage(w, 0, 200, 200, 20000, 3) }))
	defer srv.Close()
	f := &streamingLogFeeder{received: map[string]int{}}
	c := newStreamingLogTestCollector(t, srv, f)
	c.collect()
	require.Len(t, f.received, 200)
	require.Greater(t, f.calls, 3)
	require.LessOrEqual(t, f.maxBytes, cloudLogBatchBytes)
}

func TestCloudLoggingFailureAnchorsInitialWindow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer srv.Close()
	c := newStreamingLogTestCollector(t, srv, &streamingLogFeeder{received: map[string]int{}})
	before := time.Now()
	c.collect()
	require.False(t, c.state.Watermark.IsZero())
	require.False(t, c.state.Watermark.After(before))
	state, err := gcplogging.LoadState(c.ipt.GCPCloudLoggingStateFile)
	require.NoError(t, err)
	require.True(t, c.state.Watermark.Equal(state.Watermark))
	anchor := c.state.Watermark
	c.collect()
	require.Equal(t, anchor, c.state.Watermark)
}

func TestCloudLoggingPauseCancelsRequest(t *testing.T) {
	entered := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(entered)
		<-r.Context().Done()
	}))
	defer srv.Close()
	c := newStreamingLogTestCollector(t, srv, &streamingLogFeeder{received: map[string]int{}})
	gate := c.ipt.leaderGate()
	gate.ConfigureElection(true)
	gate.Resume()
	before := time.Now().Add(-time.Minute)
	c.state.Watermark = before
	done := make(chan struct{})
	go func() { defer close(done); c.collect() }()
	<-entered
	old := gate.Context()
	gate.Pause()
	gate.Resume()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("old collection survived election loss")
	}
	assert.ErrorIs(t, old.Err(), context.Canceled)
	assert.NoError(t, gate.Context().Err())
	assert.Equal(t, before, c.state.Watermark)
}

func TestCloudLoggingLargeEntryBudget(t *testing.T) {
	for _, tc := range []struct {
		name     string
		payload  int
		largeTag bool
		want     int
	}{
		{"single_over_batch_budget", 2 << 20, false, 1},
		{"input_over_limit", gcplogging.MaxEntryBytes, false, 0},
		{"point_over_limit", 32, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeLogTestPage(w, 0, 1, 1, tc.payload, 1) }))
			defer srv.Close()
			f := &streamingLogFeeder{received: map[string]int{}}
			c := newStreamingLogTestCollector(t, srv, f)
			if tc.largeTag {
				c.defaults.extraTags = map[string]string{"large": strings.Repeat("x", cloudLogPointBytes)}
			}
			before := time.Now().Add(-time.Minute)
			c.state.Watermark = before
			c.collect()
			require.Len(t, f.received, tc.want)
			if tc.want == 0 {
				require.Equal(t, before, c.state.Watermark)
				require.Empty(t, c.state.Seen)
			} else {
				require.Greater(t, f.maxBytes, cloudLogBatchBytes)
				require.Equal(t, 1, f.maxPoints)
			}
		})
	}
}

type blockedCloudLogFeeder struct {
	streamingLogFeeder
	entered, release chan struct{}
}

func (f *blockedCloudLogFeeder) Feed(cat point.Category, pts []*point.Point, opts ...dkio.FeedOption) error {
	if f.calls == 0 {
		close(f.entered)
		<-f.release
	}
	return f.streamingLogFeeder.Feed(cat, pts, opts...)
}

func TestCloudLoggingBackpressureDoesNotFetchNextPage(t *testing.T) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var req cloudLoggingListRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		first, _ := strconv.Atoi(req.PageToken)
		writeLogTestPage(w, first, min(first+1000, 5000), 5000, 128, 1)
	}))
	defer srv.Close()
	f := &blockedCloudLogFeeder{streamingLogFeeder: streamingLogFeeder{received: map[string]int{}}, entered: make(chan struct{}), release: make(chan struct{})}
	c := newStreamingLogTestCollector(t, srv, f)
	done := make(chan struct{})
	go func() { defer close(done); c.collect() }()
	<-f.entered
	// The callback is blocked with the first batch. Neither the remaining page
	// nor another request may advance while the consumer is not ready.
	time.Sleep(20 * time.Millisecond)
	got := requests.Load()
	close(f.release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("collector did not resume")
	}
	require.Equal(t, int64(1), got)
	require.Equal(t, int64(5), requests.Load())
	require.Len(t, f.received, 5000)
}
