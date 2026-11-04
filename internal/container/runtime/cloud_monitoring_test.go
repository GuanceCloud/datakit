// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package runtime

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCloudMonitoringRuntime(t *testing.T) {
	t1 := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	t2 := t1.Add(time.Minute)
	var requests atomic.Int64

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		filter := r.URL.Query().Get("filter")
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(filter, metricContainerMemoryUsage) {
			assert.Contains(t, filter, `metric.labels.memory_type = "non-evictable"`)
		}

		switch {
		case strings.Contains(filter, metricContainerUptime):
			_, _ = fmt.Fprintf(w, `{"timeSeries":[%s]}`, containerSeries(
				metricContainerUptime, "DOUBLE", t2, "120", true))
		case strings.Contains(filter, metricContainerCPUUsage):
			_, _ = fmt.Fprintf(w, `{"timeSeries":[%s]}`, containerCPUTimeSeries(t1, t2))
		case strings.Contains(filter, metricContainerCPULimit):
			_, _ = fmt.Fprintf(w, `{"timeSeries":[%s]}`, containerSeries(
				metricContainerCPULimit, "DOUBLE", t2, "2", true))
		case strings.Contains(filter, metricContainerMemoryUsage):
			_, _ = fmt.Fprintf(w, `{"timeSeries":[%s]}`, containerSeries(
				metricContainerMemoryUsage, "INT64", t2, "1048576", false))
		case strings.Contains(filter, metricContainerMemoryLimit):
			_, _ = fmt.Fprintf(w, `{"timeSeries":[%s]}`, containerSeries(
				metricContainerMemoryLimit, "INT64", t2, "2097152", false))
		case strings.Contains(filter, metricPodNetworkReceived):
			_, _ = fmt.Fprintf(w, `{"timeSeries":[%s,%s]}`,
				podSeries(metricPodNetworkReceived, t2, "100"),
				strings.Replace(podSeries(metricPodNetworkReceived, t2, "25"), `"metric":{`, `"metric":{"labels":{"interface":"eth1"},`, 1))
		case strings.Contains(filter, metricPodNetworkSent):
			_, _ = fmt.Fprintf(w, `{"timeSeries":[%s]}`,
				podSeries(metricPodNetworkSent, t2, "75"))
		default:
			http.Error(w, "unexpected filter", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	rt, err := NewCloudMonitoringRuntime(CloudMonitoringConfig{
		ProjectID:   "project-1",
		ClusterName: "cluster-1",
		Location:    "asia-southeast1",
		Endpoint:    server.URL,
	}, server.Client())
	require.NoError(t, err)

	containers, err := rt.ListContainers()
	require.NoError(t, err)
	require.Len(t, containers, 1)
	assert.Equal(t, "app", containers[0].Name)
	assert.Equal(t, CloudMonitoringRuntime, containers[0].RuntimeName)
	assert.Equal(t, "pod-1", containers[0].Labels["io.kubernetes.pod.name"])
	assert.Equal(t, t2.Add(-120*time.Second).Unix(), time.Unix(0, containers[0].CreatedAt).Unix())

	top, err := rt.ContainerTop(containers[0].ID)
	require.NoError(t, err)
	assert.InDelta(t, 10, top.CPUPercent, 0.001)
	assert.Equal(t, int64(100), top.CPUUsageMillicores)
	assert.Equal(t, int64(2000), top.CPULimitMillicores)
	assert.Equal(t, int64(1048576), top.MemoryWorkingSet)
	assert.Equal(t, int64(2097152), top.MemoryLimitInBytes)
	assert.Equal(t, int64(125), top.NetworkRcvd)
	assert.Equal(t, int64(75), top.NetworkSent)

	_, err = rt.ListContainers()
	require.NoError(t, err)
	assert.Equal(t, int64(7), requests.Load(), "the second list should use the short-lived cache")
}

func TestCloudMonitoringRuntimeIgnoresInactiveContainers(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		filter := r.URL.Query().Get("filter")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(filter, metricContainerUptime):
			_, _ = fmt.Fprintf(w, `{"timeSeries":[%s]}`, containerSeries(
				metricContainerUptime, "DOUBLE", now.Add(-10*time.Minute), "120", true))
		case strings.Contains(filter, metricContainerMemoryUsage):
			_, _ = fmt.Fprintf(w, `{"timeSeries":[%s]}`, containerSeries(
				metricContainerMemoryUsage, "INT64", now, "1048576", false))
		default:
			_, _ = fmt.Fprint(w, `{"timeSeries":[]}`)
		}
	}))
	defer server.Close()

	rt, err := NewCloudMonitoringRuntime(CloudMonitoringConfig{
		ProjectID:    "project-1",
		ClusterName:  "cluster-1",
		Location:     "asia-southeast1",
		Endpoint:     server.URL,
		ActiveWithin: 5 * time.Minute,
	}, server.Client())
	require.NoError(t, err)

	containers, err := rt.ListContainers()
	require.NoError(t, err)
	assert.Empty(t, containers)

	containers, err = rt.ListContainers()
	require.NoError(t, err)
	assert.Empty(t, containers)
	assert.Equal(t, int64(7), requests.Load(), "an empty result should also use the short-lived cache")
}

func TestCloudMonitoringRuntimeUsagePresence(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	zeroCPU := strings.ReplaceAll(containerCPUTimeSeries(now.Add(-time.Minute), now), "doubleValue\":20", "doubleValue\":14")
	for _, tc := range []struct {
		name          string
		cpu           string
		memory        string
		cpuError      bool
		cpuMissing    bool
		memoryMissing bool
	}{
		{name: "missing samples", cpuMissing: true, memoryMissing: true},
		{name: "real zero", cpu: zeroCPU, memory: "0"},
		{name: "cpu only", cpu: containerCPUTimeSeries(now.Add(-time.Minute), now), memoryMissing: true},
		{name: "memory only", memory: "1048576", cpuMissing: true},
		{name: "cpu query fails independently", cpuError: true, memory: "1048576", cpuMissing: true},
		{name: "invalid memory", cpu: zeroCPU, memory: "-1", memoryMissing: true},
		{name: "overflowing memory", cpu: zeroCPU, memory: "9223372036854775808", memoryMissing: true},
		{name: "insufficient cpu samples", cpu: containerSeries(metricContainerCPUUsage, "DOUBLE", now, "0", true), cpuMissing: true, memoryMissing: true},
		{name: "counter reset", cpu: strings.ReplaceAll(containerCPUTimeSeries(now.Add(-time.Minute), now), "doubleValue\":20", "doubleValue\":0"), cpuMissing: true, memoryMissing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				filter := r.URL.Query().Get("filter")
				series := ""
				switch {
				case strings.Contains(filter, metricContainerUptime):
					series = containerSeries(metricContainerUptime, "DOUBLE", now, "120", true)
				case strings.Contains(filter, metricContainerCPUUsage):
					if tc.cpuError {
						http.Error(w, "permission denied", http.StatusForbidden)
						return
					}
					series = tc.cpu
				case strings.Contains(filter, metricContainerMemoryUsage):
					if tc.memory != "" {
						series = containerSeries(metricContainerMemoryUsage, "INT64", now, tc.memory, false)
					}
				}
				_, _ = fmt.Fprintf(w, `{"timeSeries":[%s]}`, series)
			}))
			defer server.Close()
			rt, err := NewCloudMonitoringRuntime(CloudMonitoringConfig{
				ProjectID: "project-1", ClusterName: "cluster-1", Location: "asia-southeast1", Endpoint: server.URL,
			}, server.Client())
			require.NoError(t, err)
			items, err := rt.ListContainers()
			require.NoError(t, err)
			require.Len(t, items, 1)
			top, err := rt.ContainerTop(items[0].ID)
			require.NoError(t, err)
			assert.Equal(t, tc.cpuMissing, top.CPUUsageMissing)
			assert.Equal(t, tc.memoryMissing, top.MemoryUsageMissing)
			assert.True(t, top.CPUCapacityMissing)
			if tc.name == "real zero" {
				assert.Zero(t, top.CPUPercent)
				assert.Zero(t, top.MemoryWorkingSet)
			}
		})
	}
}

func containerSeries(metricType, valueType string, end time.Time, value string, doubleValue bool) string {
	valueJSON := fmt.Sprintf(`"int64Value":%q`, value)
	if doubleValue {
		valueJSON = fmt.Sprintf(`"doubleValue":%s`, value)
	}
	return fmt.Sprintf(`{
		"metric":{"type":%q},
		"resource":{"type":"k8s_container","labels":{
			"namespace_name":"default","pod_name":"pod-1","container_name":"app"
		}},
		"valueType":%q,
		"points":[{"interval":{"endTime":%q},"value":{%s}}]
	}`, metricType, valueType, end.Format(time.RFC3339Nano), valueJSON)
}

func containerCPUTimeSeries(start, end time.Time) string {
	return fmt.Sprintf(`{
		"metric":{"type":%q},
		"resource":{"type":"k8s_container","labels":{
			"namespace_name":"default","pod_name":"pod-1","container_name":"app"
		}},
		"points":[
			{"interval":{"endTime":%q},"value":{"doubleValue":20}},
			{"interval":{"endTime":%q},"value":{"doubleValue":14}}
		]
	}`, metricContainerCPUUsage, end.Format(time.RFC3339Nano), start.Format(time.RFC3339Nano))
}

func podSeries(metricType string, end time.Time, value string) string {
	return fmt.Sprintf(`{
		"metric":{"type":%q},
		"resource":{"type":"k8s_pod","labels":{
			"namespace_name":"default","pod_name":"pod-1"
		}},
		"points":[{"interval":{"endTime":%q},"value":{"int64Value":%q}}]
	}`, metricType, end.Format(time.RFC3339Nano), value)
}

func TestCloudMonitoringSeriesAcrossPages(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		filter := r.URL.Query().Get("filter")
		assert.Contains(t, filter, `resource.labels.project_id = "project"`)
		end, value, next := now, "200", ",\"nextPageToken\":\"second\""
		if r.URL.Query().Get("pageToken") != "" {
			end = now.Add(-time.Minute)
			value = "100"
			next = ""
		}
		var series string
		switch {
		case strings.Contains(filter, metricContainerUptime):
			series = containerSeries(metricContainerUptime, "DOUBLE", end, "120", true)
		case strings.Contains(filter, metricContainerCPUUsage):
			value = "20"
			if next == "" {
				value = "14"
			}
			series = containerSeries(metricContainerCPUUsage, "DOUBLE", end, value, true)
		case strings.Contains(filter, metricContainerMemoryUsage):
			series = containerSeries(metricContainerMemoryUsage, "INT64", end, value, false)
		case strings.Contains(filter, metricPodNetworkReceived):
			series = podSeries(metricPodNetworkReceived, end, value)
		default:
			_, _ = io.WriteString(w, `{}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"timeSeries":[%s]%s}`, series, next)
	}))
	defer srv.Close()
	rt, err := NewCloudMonitoringRuntime(CloudMonitoringConfig{ProjectID: "project", ClusterName: "cluster", Location: "region", Endpoint: srv.URL}, srv.Client())
	require.NoError(t, err)
	items, err := rt.ListContainers()
	require.NoError(t, err)
	require.Len(t, items, 1)
	top, err := rt.ContainerTop(items[0].ID)
	require.NoError(t, err)
	require.False(t, top.CPUUsageMissing)
	assert.EqualValues(t, 100, top.CPUUsageMillicores)
	assert.EqualValues(t, 200, top.MemoryWorkingSet)
	assert.EqualValues(t, 200, top.NetworkRcvd)
	assert.Equal(t, now.Add(-120*time.Second).Unix(), time.Unix(0, items[0].CreatedAt).Unix())
}

func TestCloudMonitoringCanceledRefresh(t *testing.T) {
	entered := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done() }))
	defer srv.Close()
	rt, err := NewCloudMonitoringRuntime(CloudMonitoringConfig{ProjectID: "project", ClusterName: "cluster", Location: "region", Endpoint: srv.URL}, srv.Client())
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := rt.(*cloudMonitoringRuntime).ListContainersWithContext(ctx); done <- err }()
	<-entered
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("Monitoring refresh did not cancel")
	}
}

func TestCloudMonitoringResponseBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		code       int
	}{
		{"error", "sensitive-value", 503},
		{"oversize", strings.Repeat(" ", maxCloudResponseBytes) + `{}`, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body))}
			err := decodeCloudResponse(resp, &cloudTimeSeriesListResponse{})
			require.Error(t, err)
			require.NotContains(t, err.Error(), "sensitive-value")
		})
	}
	var series cloudTimeSeries
	series.Resource.Labels = map[string]string{"project_id": "other", "namespace_name": "test", "pod_name": "pod", "container_name": "app"}
	series.Points = []cloudPoint{{}}
	series.Points[0].Interval.EndTime = time.Now().Format(time.RFC3339Nano)
	series.Points[0].Value.Int64Value = []byte(`"10"`)
	c := &cloudMonitoringRuntime{cfg: CloudMonitoringConfig{ProjectID: "project"}}
	containers := map[string]*Container{}
	c.applySeries(metricContainerUptime, []cloudTimeSeries{series}, containers, map[string]*ContainerTop{}, map[string]*ContainerTop{}, time.Now().Add(-time.Minute))
	require.Empty(t, containers, "foreign project must never receive local Pod capacity")
}

func TestCloudMonitoringSeriesBudget(t *testing.T) {
	page := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Large labels across valid small pages exercise the retained-data cap.
		_, _ = fmt.Fprintf(w, `{"timeSeries":[{"resource":{"labels":{"pod_name":"%d","padding":%q}}}],"nextPageToken":"%d"}`, page, strings.Repeat("x", 1<<20), page+1)
		page++
	}))
	defer srv.Close()
	c := &cloudMonitoringRuntime{cfg: CloudMonitoringConfig{ProjectID: "project", ClusterName: "cluster", Location: "region", Endpoint: srv.URL}, client: srv.Client()}
	_, err := c.listTimeSeries(context.Background(), cloudMetricSpec{metricType: metricContainerUptime}, time.Now().Add(-time.Minute), time.Now())
	require.ErrorContains(t, err, "budget")
	require.Less(t, page, 20)
}
