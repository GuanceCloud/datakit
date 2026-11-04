// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
)

type cloudLoggingTestFeeder struct {
	feeds            atomic.Int64
	points           []*point.Point
	err              error
	categories       []point.Category
	sources, indexes []string
}

func (f *cloudLoggingTestFeeder) Feed(category point.Category, points []*point.Point, opts ...dkio.FeedOption) error {
	if f.err != nil {
		return f.err
	}
	f.feeds.Add(1)
	f.points = append(f.points, points...)
	fd := dkio.GetFeedData()
	for _, opt := range opts {
		opt(fd)
	}
	f.categories = append(f.categories, category)
	f.sources = append(f.sources, fd.GetFeedSource())
	f.indexes = append(f.indexes, fd.GetStorageIndex())
	return nil
}

func (f *cloudLoggingTestFeeder) FeedLastError(string, ...metrics.LastErrorOption) {}

func TestGCPCloudLoggingDeduplication(t *testing.T) {
	timestamp := time.Date(2026, 6, 9, 1, 2, 3, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request cloudLoggingListRequest
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&request)) {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		assert.Equal(t, "timestamp desc", request.OrderBy)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"entries":[{
				"logName":"projects/project-1/logs/stdout",
				"timestamp":%q,
				"insertId":"insert-1",
				"severity":"INFO",
				"textPayload":"hello from autopilot",
				"trace":"projects/project-1/traces/abc",
				"traceSampled":false,
				"spanId":99,
				"resource":{"type":"k8s_container","labels":{
					"cluster_name":"cluster-1",
					"location":"asia-southeast1",
					"namespace_name":"default",
					"pod_name":"pod-1",
					"container_name":"app"
				}}
			}]
		}`, timestamp.Format(time.RFC3339Nano))
	}))
	defer server.Close()

	stateFile := filepath.Join(t.TempDir(), "state.json")
	feeder := &cloudLoggingTestFeeder{}
	ipt := newInput()
	ipt.GCPProjectID = "project-1"
	ipt.GCPClusterName = "cluster-1"
	ipt.GCPClusterLocation = "asia-southeast1"
	ipt.GCPCloudLoggingStateFile = stateFile
	ipt.Feeder = feeder
	ipt.GCPCloudLoggingMetadataEnabled = true

	collector, err := newGCPCloudLoggingCollector(ipt, server.Client(), nil)
	require.NoError(t, err)
	cloudCollector := collector.(*gcpCloudLoggingCollector)
	cloudCollector.endpoint = server.URL

	cloudCollector.collect()
	cloudCollector.collect()

	assert.Equal(t, int64(1), feeder.feeds.Load())
	require.Len(t, feeder.points, 1)
	assert.Equal(t, "hello from autopilot", feeder.points[0].KVs().Get("message").GetS())
	assert.Equal(t, "app", feeder.points[0].Name())
	assert.Equal(t, timestamp.UnixNano(), feeder.points[0].Time().UnixNano())
	assert.Equal(t, "projects/project-1/traces/abc", feeder.points[0].Get("gcp_trace"))
	assert.Equal(t, false, feeder.points[0].Get("gcp_trace_sampled"))
	assert.JSONEq(t, `{"span_id":["invalid_type"]}`, feeder.points[0].Get(cloudLogMetadataOmitted).(string))
	assert.Equal(t, []point.Category{point.Logging}, feeder.categories)
	assert.Equal(t, []string{dkio.FeedSource("logging", "app")}, feeder.sources)
	assert.FileExists(t, stateFile)

	restartedFeeder := &cloudLoggingTestFeeder{}
	ipt.Feeder = restartedFeeder
	restarted, err := newGCPCloudLoggingCollector(ipt, server.Client(), nil)
	require.NoError(t, err)
	restarted.(*gcpCloudLoggingCollector).endpoint = server.URL
	restarted.(*gcpCloudLoggingCollector).collect()
	assert.Zero(t, restartedFeeder.feeds.Load())
}

func TestGCPCloudLoggingWatermarkUsesCompletedQueryTime(t *testing.T) {
	now := time.Date(2026, 6, 9, 2, 0, 0, 0, time.UTC)
	collector := &gcpCloudLoggingCollector{}

	collector.advanceWatermark(now)
	assert.Equal(t, now, collector.state.Watermark)

	collector.advanceWatermark(now.Add(-time.Minute))
	assert.Equal(t, now, collector.state.Watermark)
}
