// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

func TestRunGatherLimitsActiveContainers(t *testing.T) {
	collector := &containerCollector{maxConcurrent: 2}
	var items []*runtime.Container
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		items = append(items, &runtime.Container{ID: id}, &runtime.Container{
			Labels: map[string]string{"io.kubernetes.docker.type": "podsandbox"},
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan string, len(items))
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		collector.runGather(ctx, items, func(ctx context.Context, item *runtime.Container) *point.Point {
			started <- item.ID
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil
		})
	}()
	t.Cleanup(func() { cancel(); <-done })

	for range collector.maxConcurrent {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("timed out waiting for workers")
		}
	}
	select {
	case id := <-started:
		t.Fatalf("container %s exceeded the concurrency limit", id)
	case <-time.After(30 * time.Millisecond):
	}

	release <- struct{}{}
	select {
	case <-started: // Work continues while the other original task is blocked.
	case <-ctx.Done():
		t.Fatal("no replacement worker started")
	}
	cancel()
	<-done
	require.Empty(t, started)
}

type gatherTestRuntime struct {
	runtime.ContainerRuntime
	topErr error
	items  []*runtime.Container
}

func (r gatherTestRuntime) ListContainers() ([]*runtime.Container, error) {
	return r.items, nil
}

func (r gatherTestRuntime) ContainerTop(string) (*runtime.ContainerTop, error) {
	if r.topErr != nil {
		return nil, r.topErr
	}
	return &runtime.ContainerTop{CPUUsageMillicores: 123, MemoryWorkingSet: 456}, nil
}

func TestContainerMetricStartedAt(t *testing.T) {
	started := time.Unix(1793667723, 125000000)
	for _, tc := range []struct {
		name, runtime string
		start         time.Time
		topErr        error
		want          bool
	}{
		{"docker", runtime.DockerRuntime, started, nil, true},
		{"unavailable", runtime.DockerRuntime, time.Time{}, nil, false},
		{"stats failure", runtime.DockerRuntime, started, errors.New("stats unavailable"), true},
		{"containerd", "containerd", started, nil, false},
		{"cri-o", "cri-o", started, nil, false},
		{"fargate", "ecsfargate", started, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			collector := &containerCollector{
				runtime: gatherTestRuntime{topErr: tc.topErr},
				ptsTime: time.Now(), extraTags: map[string]string{"host": "node-a"},
			}
			item := &runtime.Container{
				ID: "test-id", Name: "app", RuntimeName: tc.runtime,
				CreatedAt: time.Now().Add(-time.Hour).UnixNano(), StartedAt: tc.start,
			}
			pt := collector.buildMetricPoints(context.Background(), item)
			value, exists := pt.GetF("start_time_seconds")
			require.Equal(t, tc.want, exists)
			if tc.want {
				require.Equal(t, 1793667723.0, value)
			} else {
				require.Nil(t, pt.KVs().Get("start_time_seconds"))
			}
			require.Equal(t, "node-a", pt.KVs().GetTag("host"))
			require.Equal(t, "test-id", pt.KVs().GetTag("container_id"))
			require.Equal(t, "app", pt.KVs().GetTag("container_name"))
			if tc.topErr == nil {
				require.EqualValues(t, 123, pt.KVs().Get("cpu_usage_millicores").GetI())
				require.EqualValues(t, 456, pt.KVs().Get("mem_usage").GetI())
			}

			object := collector.buildObjectPoint(context.Background(), item)
			require.Nil(t, object.KVs().Get("start_time_seconds"))
			require.InDelta(t, 3600, object.KVs().Get("age").GetI(), 2)
		})
	}
	info := (&containerMetric{}).Info().Fields["start_time_seconds"].(*inputs.FieldInfo)
	require.Equal(t, inputs.Float, info.DataType)
	require.Equal(t, inputs.Gauge, info.Type)
	require.Equal(t, inputs.TimestampSec, info.Unit)
}

func TestGatherContainerBatches(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	feeder := &cloudLoggingTestFeeder{}
	collector := &containerCollector{
		runtime: gatherTestRuntime{items: []*runtime.Container{
			{ID: "app-1", Labels: map[string]string{"io.kubernetes.pod.namespace": "prod"}},
			{ID: "app-2", Labels: map[string]string{"io.kubernetes.pod.namespace": "prod"}},
			{ID: "standalone"},
		}},
		feeder: feeder, localNodeName: "worker", maxConcurrent: 2, ptsTime: now,
	}

	collector.gatherContainers(point.Metric)
	require.Equal(t, []point.Category{point.Metric}, feeder.categories)
	require.Equal(t, []string{"container-metric"}, feeder.sources)
	require.Len(t, feeder.points, 4)
	for _, pt := range feeder.points[:3] {
		require.Equal(t, containerMeasurement, pt.Name())
		require.Equal(t, now.UnixNano(), pt.Time().UnixNano())
		require.Nil(t, pt.Get("message"))
	}
	count := feeder.points[3]
	require.Equal(t, "kubernetes", count.Name())
	require.Equal(t, "prod", count.GetTag("namespace"))
	require.Equal(t, "worker", count.GetTag("node_name"))
	require.EqualValues(t, 2, count.Get("container"))

	collector.gatherContainers(point.Object)
	require.Equal(t, []point.Category{point.Metric, point.Object}, feeder.categories)
	require.Equal(t, []string{"container-metric", "container-object"}, feeder.sources)
	require.Len(t, feeder.points, 7)
	for _, pt := range feeder.points[4:] {
		require.Equal(t, containerMeasurement, pt.Name())
		require.Equal(t, pt.GetTag("container_id"), pt.GetTag("name"))
		require.NotEmpty(t, pt.Get("message"))
	}
}
