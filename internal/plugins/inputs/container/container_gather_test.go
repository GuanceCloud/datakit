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

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

type startTimeTestRuntime struct {
	runtime.ContainerRuntime
	topErr error
}

func (r startTimeTestRuntime) ContainerTop(string) (*runtime.ContainerTop, error) {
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
				runtime: startTimeTestRuntime{topErr: tc.topErr},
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
