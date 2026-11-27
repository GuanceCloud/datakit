// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	containerfilter "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/filter"
	containerruntime "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
	corev1 "k8s.io/api/core/v1"
)

func TestReadEnvMetricCollectInterval(t *testing.T) {
	const key = "ENV_INPUT_CONTAINER_METRIC_COLLEC_INTERVAL"
	ipt := newInput()
	ipt.ReadEnv(nil)
	require.Equal(t, time.Minute, ipt.MetricCollecInterval)

	ipt.ReadEnv(map[string]string{key: "30s"})
	require.Equal(t, 30*time.Second, ipt.MetricCollecInterval)
	require.Equal(t, 30*time.Second, buildK8sConfig(ipt).MetricCollecInterval)

	for _, value := range []string{"invalid", "0s", "-1s"} {
		ipt.ReadEnv(map[string]string{key: value})
		assert.Equal(t, 30*time.Second, ipt.MetricCollecInterval, "value %q", value)
	}
}

func TestBuildLabelsOption(t *testing.T) {
	cases := []struct {
		inAsTagKeys    []string
		inCustomerKeys []string
		out            labelsOption
	}{
		{
			inAsTagKeys:    []string{"app"},
			inCustomerKeys: []string{},
			out:            labelsOption{all: false, keys: []string{"app"}},
		},
		{
			inAsTagKeys:    []string{"app", "name"},
			inCustomerKeys: []string{"sink-project", "name"},
			out:            labelsOption{all: false, keys: []string{"app", "name", "sink-project"}},
		},
		{
			inAsTagKeys:    []string{""},
			inCustomerKeys: []string{"sink-project", "name"},
			out:            labelsOption{all: true, keys: nil},
		},
	}

	for _, tc := range cases {
		res := buildLabelsOption(tc.inAsTagKeys, tc.inCustomerKeys)
		assert.Equal(t, tc.out, res)
	}
}

func TestShouldPullLogs(t *testing.T) {
	cases := []struct {
		include, exclude []string
		in               *containerLogInfo
		should           bool
	}{
		{
			include: []string{"image:redis*", "namespace:kube-system"},
			in: &containerLogInfo{
				image:        "redis:1.23",
				podNamespace: "kube-system",
			},
			should: true,
		},
		{
			include: []string{"image:redis*", "namespace:kube-system"},
			in: &containerLogInfo{
				image:        "redis:1.23",
				podNamespace: "middleware",
			},
			should: false,
		},
		{
			// exclude
			exclude: []string{"image:redis*", "namespace:kube-system"},
			in: &containerLogInfo{
				image:        "redis:1.23",
				podNamespace: "middleware",
			},
			should: false,
		},
		{
			// exclude
			exclude: []string{"image:redis*", "namespace:kube-system"},
			in: &containerLogInfo{
				image:        "<invalid>:1.23",
				podNamespace: "kube-system",
			},
			should: false,
		},
		{
			// exclude
			exclude: []string{"image:redis*", "namespace:kube-system"},
			in: &containerLogInfo{
				image:        "nginx:1.23",
				podNamespace: "middleware",
			},
			should: true,
		},
		{
			include: []string{"image:redis*", "namespace:kube-system"},
			exclude: []string{"image:nginx*", "namespace:middleware"},
			in: &containerLogInfo{
				image:        "redis:1.23",
				podNamespace: "kube-system",
			},
			should: true,
		},
		{
			include: []string{"image:redis*", "namespace:kube-system"},
			exclude: []string{"image:nginx*", "namespace:middleware"},
			in: &containerLogInfo{
				image:        "redis:1.23",
				podNamespace: "middleware",
			},
			should: false,
		},
		{
			include: []string{"image:redis*", "namespace:kube-system"},
			exclude: []string{"image:nginx*", "namespace:middleware"},
			in: &containerLogInfo{
				image:        "nginx:1.12",
				podNamespace: "kube-system",
			},
			should: false,
		},
	}

	for idx, tc := range cases {
		t.Run(fmt.Sprintf("%d", idx), func(t *testing.T) {
			filter, err := containerfilter.NewFilter(tc.include, tc.exclude)
			assert.Nil(t, err)

			imageMatch := filter.Match(containerfilter.FilterImage, tc.in.image)
			nsMatch := filter.Match(containerfilter.FilterNamespace, tc.in.podNamespace)
			res := imageMatch && nsMatch
			assert.Equal(t, tc.should, res)
		})
	}
}

type cloudCancellationRuntime struct{ cloudStatsRuntime }

func (r cloudCancellationRuntime) ListContainers() ([]*containerruntime.Container, error) {
	return []*containerruntime.Container{{RuntimeName: containerruntime.CloudMonitoringRuntime, Labels: map[string]string{"io.kubernetes.pod.namespace": "test", "io.kubernetes.pod.name": "pod"}}}, nil
}

type blockingCloudPodProvider struct{ entered chan struct{} }

func (p blockingCloudPodProvider) Get(ctx context.Context, _, _ string) (*corev1.Pod, error) {
	close(p.entered)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestCloudMonitoringPauseCancelsPodLookup(t *testing.T) {
	ipt := newInput()
	gate := ipt.leaderGate()
	gate.ConfigureElection(true)
	gate.Resume()
	provider := blockingCloudPodProvider{entered: make(chan struct{})}
	feeder := &cloudLoggingTestFeeder{}
	c := &containerCollector{ipt: ipt, leaderOnly: true, runtime: cloudCancellationRuntime{}, podMetadata: provider, feeder: feeder, maxConcurrent: 1}
	done := make(chan struct{})
	go func() { c.gatherContainers(point.Metric); close(done) }()
	<-provider.entered
	gate.Pause()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Pod query did not cancel on election loss")
	}
	require.Zero(t, feeder.feeds.Load(), "canceled metrics must not enter IO")
}
