// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	apicorev1 "k8s.io/api/core/v1"
)

func (c *containerCollector) gatherContainers(category point.Category) {
	start := time.Now()
	defer func() {
		collectCostVec.WithLabelValues(category.String()).Observe(time.Since(start).Seconds())
	}()

	ctx, cancel := c.gatherContext()
	defer cancel()
	list, err := runtime.ListContainersForStats(ctx, c.runtime)
	if err != nil {
		l.Warn(err)
		return
	}

	buildPoint := c.buildObjectPoint
	if category == point.Metric {
		buildPoint = c.buildMetricPoints
	}
	pts := c.runGather(ctx, list, buildPoint)
	if ctx.Err() != nil {
		datakit.PutbackPoints(pts...)
		return
	}

	source := "container-" + category.String()
	opts := []dkio.FeedOption{dkio.WithElection(c.election), dkio.WithSource(source)}
	if category == point.Metric {
		pts = c.appendNamespaceCounts(pts)
		opts = append(opts, dkio.WithInput(inputName))
	}
	if c.leaderOnly {
		opts = append(opts, dkio.WithQueueContext(ctx), dkio.WithPipelineContext(ctx))
	}
	collectPtsVec.WithLabelValues(category.String()).Add(float64(len(pts)))
	if err := c.feeder.Feed(category, pts, opts...); err != nil {
		l.Warnf("%s feed failed, err: %s", source, err)
	}
}

func (c *containerCollector) appendNamespaceCounts(pts []*point.Point) []*point.Point {
	nsCount := make(map[string]int)
	for _, pt := range pts {
		kvs := pt.KVs()
		if ns := kvs.GetTag("namespace"); ns != "" {
			nsCount[ns]++
		}
	}

	opts := append(point.DefaultMetricOptions(), point.WithTime(c.ptsTime))
	for ns, count := range nsCount {
		var kvs point.KVs
		kvs = kvs.AddTag("namespace", ns)
		kvs = kvs.Add("container", count)
		if c.localNodeName != "" {
			kvs = kvs.AddTag("node_name", c.localNodeName)
		}

		pt := point.NewPoint("kubernetes", kvs, opts...)
		pts = append(pts, pt)
	}
	return pts
}

func isPauseContainer(item *runtime.Container) bool {
	return item.Labels["io.kubernetes.docker.type"] == "podsandbox"
}

func (c *containerCollector) runGather(
	ctx context.Context,
	list []*runtime.Container,
	buildPointsFunc func(context.Context, *runtime.Container) *point.Point,
) []*point.Point {
	pts := make([]*point.Point, 0, len(list))
	var mu sync.Mutex

	g := goroutine.NewGroup(goroutine.Option{Name: "container-gather"})
	slots := make(chan struct{}, c.maxConcurrent)

schedule:
	for _, item := range list {
		if isPauseContainer(item) {
			continue
		}
		select {
		case <-ctx.Done():
			break schedule
		case slots <- struct{}{}:
		}
		g.Go(func(_ context.Context) error {
			defer func() { <-slots }()
			if ctx.Err() == nil {
				pt := buildPointsFunc(ctx, item)
				if pt != nil {
					mu.Lock()
					pts = append(pts, pt)
					mu.Unlock()
				}
			}
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		l.Warnf("waiting for container collection: %s", err)
	}

	return pts
}

func (c *containerCollector) containerStats(ctx context.Context, item *runtime.Container, usage podMetadataUsage) (*runtime.ContainerTop, *apicorev1.Pod, bool) {
	top, err := runtime.CollectContainerTop(ctx, c.runtime, item)
	if errors.Is(err, runtime.ErrContainerGone) || ctx.Err() != nil {
		return nil, nil, false
	}
	if err != nil {
		l.Warnf("query stats failed, err: %s", err)
		top = nil
	}
	pod, _ := c.getPodMetadata(ctx, usage,
		item.Labels[podNamespaceLabel], item.Labels[podNameLabel])
	if top != nil && pod != nil && item.RuntimeName == runtime.CloudMonitoringRuntime {
		// Runtime stats may be cached. Enrich a copy without changing ownership.
		enriched := *top
		capacity := c.cloudNodeCapacity.get(ctx, pod.Spec.NodeName)
		enriched.CPUCores = capacity.cpu
		enriched.CPUCapacityMissing = capacity.cpu == 0
		enriched.MemoryCapacity = capacity.memory
		top = &enriched
	}
	return top, pod, true
}

func collectionContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-datakit.Exit.Wait():
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() { cancel(); <-done }
}

func (c *containerCollector) gatherContext() (context.Context, context.CancelFunc) {
	if c.leaderOnly {
		return collectionContext(c.ipt.leaderGate().Context())
	}
	return collectionContext(context.Background())
}
