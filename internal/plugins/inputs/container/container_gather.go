// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/pointutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/goroutine"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/kubernetes/podutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	apicorev1 "k8s.io/api/core/v1"
)

func (c *containerCollector) gatherMetric() {
	start := time.Now()
	defer func() {
		collectCostVec.WithLabelValues("metric").Observe(time.Since(start).Seconds())
	}()

	ctx, cancel := c.gatherContext()
	defer cancel()
	list, err := c.listContainers(ctx)
	if err != nil {
		l.Warn(err)
		return
	}

	pts := c.runGather(ctx, list, c.buildMetricPoints)
	if ctx.Err() != nil {
		datakit.PutbackPoints(pts...)
		return
	}

	nsCount := make(map[string]int)
	for _, pt := range pts {
		kvs := pt.KVs()
		if ns := kvs.GetTag("namespace"); ns != "" {
			nsCount[ns]++
		}
	}

	opts := point.DefaultMetricOptions()
	for ns, count := range nsCount {
		var kvs point.KVs
		kvs = kvs.AddTag("namespace", ns)
		kvs = kvs.Add("container", count)
		if c.localNodeName != "" {
			kvs = kvs.AddTag("node_name", c.localNodeName)
		}

		pt := point.NewPoint("kubernetes", kvs, append(opts, point.WithTime(c.ptsTime))...)
		pts = append(pts, pt)
	}

	collectPtsVec.WithLabelValues("metric").Add(float64(len(pts)))

	if err := c.feeder.Feed(point.Metric, pts, c.gatherFeedOptions(ctx, "container-metric")...); err != nil {
		l.Warnf("container-metric feed failed, err: %s", err)
	}
}

func (c *containerCollector) gatherObject() {
	start := time.Now()
	defer func() {
		collectCostVec.WithLabelValues("object").Observe(time.Since(start).Seconds())
	}()

	ctx, cancel := c.gatherContext()
	defer cancel()
	list, err := c.listContainers(ctx)
	if err != nil {
		l.Warn(err)
		return
	}

	pts := c.runGather(ctx, list, c.buildObjectPoint)
	if ctx.Err() != nil {
		datakit.PutbackPoints(pts...)
		return
	}
	collectPtsVec.WithLabelValues("object").Add(float64(len(pts)))

	if err := c.feeder.Feed(point.Object, pts, c.gatherFeedOptions(ctx, "container-object")...); err != nil {
		l.Warnf("container-object feed failed, err: %s", err)
	}
}

func (c *containerCollector) runGather(
	ctx context.Context,
	list []*runtime.Container,
	buildPointsFunc func(context.Context, *runtime.Container) *point.Point,
) []*point.Point {
	var pts []*point.Point
	var mu sync.Mutex

	g := goroutine.NewGroup(goroutine.Option{Name: "container-gather"})

	for idx := range list {
		if ctx.Err() != nil {
			break
		}
		if isPauseContainer(list[idx]) {
			continue
		}

		func(item *runtime.Container) {
			g.Go(func(_ context.Context) error {
				pt := buildPointsFunc(ctx, item)
				mu.Lock()
				pts = append(pts, pt)
				mu.Unlock()
				return nil
			})
		}(list[idx])

		if (idx+1)%c.maxConcurrent == 0 {
			if err := g.Wait(); err != nil {
				l.Warn("waiting err: %s", err)
			}
		}
	}

	if err := g.Wait(); err != nil {
		l.Warn("waiting err: %s", err)
	}

	return pts
}

func (c *containerCollector) containerStats(ctx context.Context, item *runtime.Container, usage podMetadataUsage) (*runtime.ContainerTop, *apicorev1.Pod) {
	top, err := c.runtime.ContainerTop(item.ID)
	if err != nil {
		l.Warnf("query stats failed, err: %s", err)
		top = nil
	}
	pod, _ := c.getPodMetadata(ctx, usage,
		getPodNamespaceForLabels(item.Labels), getPodNameForLabels(item.Labels))
	if top != nil && pod != nil && item.RuntimeName == runtime.CloudMonitoringRuntime {
		// Runtime stats may be cached. Enrich a copy without changing ownership.
		enriched := *top
		capacity := c.cloudNodeCapacity.get(ctx, pod.Spec.NodeName)
		enriched.CPUCores = capacity.cpu
		enriched.CPUCapacityMissing = capacity.cpu == 0
		enriched.MemoryCapacity = capacity.memory
		top = &enriched
	}
	return top, pod
}

func (c *containerCollector) buildMetricPoints(ctx context.Context, item *runtime.Container) *point.Point {
	var kvs point.KVs
	kvs = append(kvs, buildInfoKVs(item)...)
	kvs = append(kvs, buildECSFargateKVs(item)...)

	if item.RuntimeName == runtime.DockerRuntime && !item.StartedAt.IsZero() {
		kvs = kvs.Add("start_time_seconds", float64(item.StartedAt.Unix()))
	}

	top, pod := c.containerStats(ctx, item, podMetadataUsageMetric)
	if top != nil {
		kvs = append(kvs, buildTopKVs(top)...)
	}

	var (
		containerName = getContainerNameForLabels(item.Labels)
		image         = item.Image
		nodeName      string
	)

	if pod != nil {
		kvs = kvs.SetTag("pod_uid", string(pod.UID))
		if img := podutil.ContainerImageFromPod(containerName, pod); img != "" {
			image = img
		}
		kvs = append(kvs, buildPodKVs(containerName, pod, top)...)
		kvs = kvs.Del("workload_name") // Metric does not add a workload_name
		kvs = append(kvs, pointutil.LabelsToPointKVs(pod.Labels,
			c.podLabelAsTagsForMetric.all,
			c.podLabelAsTagsForMetric.keys)...)
		nodeName = pod.Spec.NodeName
	}

	kvs = kvs.AddTag("image", image)
	kvs = append(kvs, point.NewTags(c.extraTags)...)

	if c.leaderOnly && nodeName != "" {
		kvs = kvs.SetTag("host", nodeName)
	}

	return point.NewPoint(containerMeasurement, kvs,
		append(point.DefaultMetricOptions(), point.WithTime(c.ptsTime))...)
}

func (c *containerCollector) buildObjectPoint(ctx context.Context, item *runtime.Container) *point.Point {
	var kvs point.KVs
	kvs = append(kvs, buildInfoKVs(item)...)
	kvs = append(kvs, buildECSFargateKVs(item)...)
	kvs = append(kvs, pointutil.ConvertDFLabels(item.Labels)...)

	top, pod := c.containerStats(ctx, item, podMetadataUsageObject)
	if top != nil {
		kvs = append(kvs, buildTopKVs(top)...)
	}

	var (
		containerName = getContainerNameForLabels(item.Labels)
		image         = item.Image
		nodeName      string
	)

	if pod != nil {
		kvs = kvs.SetTag("pod_uid", string(pod.UID))
		if img := podutil.ContainerImageFromPod(containerName, pod); img != "" {
			// 优先使用 Pod 存在的 image
			image = img
		}
		kvs = append(kvs, buildPodKVs(containerName, pod, top)...)

		// add source_code
		kvs = append(kvs, pointutil.ExtractSourceCodeFromAnnotations(pod.Annotations)...)

		// 容器的 message 包含 Labels，k8s message 不包含 Labels
		kvs = append(kvs, pointutil.LabelsToPointKVs(pod.Labels, c.podLabelAsTagsForNonMetric.all, c.podLabelAsTagsForNonMetric.keys)...)
		nodeName = pod.Spec.NodeName
	}

	kvs = kvs.AddTag("name", item.ID)
	kvs = kvs.Add("age", time.Since(time.Unix(0, item.CreatedAt)).Milliseconds()/1e3)
	kvs = kvs.AddTag("image", image)

	msg := pointutil.PointKVsToJSON(kvs)
	kvs = kvs.Add("message", pointutil.TrimString(msg, maxMessageLength))
	kvs = append(kvs, point.NewTags(c.extraTags)...)

	if c.leaderOnly && nodeName != "" {
		kvs = kvs.SetTag("host", nodeName)
	}

	return point.NewPoint(containerMeasurement, kvs,
		append(point.DefaultObjectOptions(), point.WithTime(ntp.Now()))...)
}

func buildInfoKVs(item *runtime.Container) point.KVs {
	var kvs point.KVs

	kvs = kvs.AddTag("container_id", item.ID)
	kvs = kvs.AddTag("container_runtime", item.RuntimeName)
	kvs = kvs.AddTag("container_runtime_version", item.RuntimeVersion)
	kvs = kvs.AddTag("state", item.State)

	kvs = kvs.SetTag("image", item.Image)

	if item.Name != "" {
		kvs = kvs.AddTag("container_runtime_name", item.Name)
	} else {
		kvs = kvs.AddTag("container_runtime_name", "unknown")
	}

	if containerIsFromKubernetes(item.Labels) {
		kvs = kvs.AddTag("container_type", "kubernetes")
	} else {
		kvs = kvs.AddTag("container_type", item.RuntimeName)
	}

	if name := getContainerNameForLabels(item.Labels); name != "" {
		kvs = kvs.AddTag("container_name", name)
	} else {
		kvs = kvs.AddTag("container_name", item.Name)
	}

	if uid := getPodUIDForLabels(item.Labels); uid != "" {
		kvs = kvs.AddTag("pod_uid", uid)
	}
	if podname := getPodNameForLabels(item.Labels); podname != "" {
		kvs = kvs.AddTag("pod_name", podname)
	}
	if namespace := getPodNamespaceForLabels(item.Labels); namespace != "" {
		kvs = kvs.AddTag("namespace", namespace)
	}

	return kvs
}

func buildTopKVs(top *runtime.ContainerTop) point.KVs {
	var kvs point.KVs

	if !top.CPUUsageMissing {
		kvs = kvs.Add("cpu_usage", top.CPUPercent)
		kvs = kvs.Add("cpu_usage_millicores", top.CPUUsageMillicores)
	}
	if !top.CPUCapacityMissing {
		kvs = kvs.Add("cpu_numbers", top.CPUCores)
	}

	if top.CPUCores != 0 && !top.CPUUsageMissing {
		kvs = kvs.Add("cpu_usage_base100", top.CPUPercent/float64(top.CPUCores))
	}
	if top.CPULimitMillicores != 0 {
		kvs = kvs.Add("cpu_limit_millicores", top.CPULimitMillicores)
		if !top.CPUUsageMissing {
			kvs = kvs.Add("cpu_usage_base_limit", float64(top.CPUUsageMillicores)/float64(top.CPULimitMillicores)*100)
		}
	}

	if !top.MemoryUsageMissing {
		kvs = kvs.Add("mem_usage", top.MemoryWorkingSet)
	}
	if top.MemoryCapacity != 0 && top.MemoryCapacity != math.MaxInt64 {
		kvs = kvs.Add("mem_capacity", top.MemoryCapacity)
		if !top.MemoryUsageMissing {
			kvs = kvs.Add("mem_used_percent", float64(top.MemoryWorkingSet)/float64(top.MemoryCapacity)*100)
		}
	}
	if top.MemoryLimitInBytes != 0 {
		kvs = kvs.Add("mem_limit", top.MemoryLimitInBytes)
		if !top.MemoryUsageMissing {
			kvs = kvs.Add("mem_used_percent_base_limit", float64(top.MemoryWorkingSet)/float64(top.MemoryLimitInBytes)*100)
		}
	}

	kvs = kvs.Add("network_bytes_rcvd", top.NetworkRcvd)
	kvs = kvs.Add("network_bytes_sent", top.NetworkSent)

	// only supported docker
	if top.BlockRead != 0 {
		kvs = kvs.Add("block_read_byte", top.BlockRead)
	}
	if top.BlockWrite != 0 {
		kvs = kvs.Add("block_write_byte", top.BlockWrite)
	}

	return kvs
}

func buildPodKVs(containerName string, pod *apicorev1.Pod, top *runtime.ContainerTop) point.KVs {
	var kvs point.KVs

	if ownerKind, ownerName := podutil.PodOwner(pod); ownerKind != "" && ownerName != "" {
		kvs = kvs.AddTag(ownerKind, ownerName)
		kvs = kvs.AddTag("workload_name", ownerName)
	}

	if image := podutil.ContainerImageFromPod(containerName, pod); image != "" {
		kvs = kvs.SetTag("image", image)
	}

	cpuLimit, memLimit := podutil.ContainerLimitInPod(containerName, pod)
	if cpuLimit != 0 {
		kvs = kvs.Set("cpu_limit_millicores", cpuLimit) // use force
		if top != nil && !top.CPUUsageMissing {
			kvs = kvs.Set("cpu_usage_base_limit", float64(top.CPUUsageMillicores)/float64(cpuLimit)*100)
		}
	}
	if memLimit != 0 {
		kvs = kvs.Set("mem_limit", memLimit)
		if top != nil && !top.MemoryUsageMissing {
			kvs = kvs.Set("mem_used_percent_base_limit", float64(top.MemoryWorkingSet)/float64(memLimit)*100)
		}
	}

	cpuRequest, memRequest := podutil.ContainerRequestInPod(containerName, pod)
	if cpuRequest != 0 {
		kvs = kvs.Add("cpu_request_millicores", cpuRequest)
		if top != nil && !top.CPUUsageMissing {
			kvs = kvs.Add("cpu_usage_base_request", float64(top.CPUUsageMillicores)/float64(cpuRequest)*100)
		}
	}
	if memRequest != 0 {
		kvs = kvs.Add("mem_request", memRequest)
		if top != nil && !top.MemoryUsageMissing {
			kvs = kvs.Add("mem_used_percent_base_request", float64(top.MemoryWorkingSet)/float64(memRequest)*100)
		}
	}

	return kvs
}

func buildECSFargateKVs(item *runtime.Container) point.KVs {
	var kvs point.KVs

	if name := getAWSClusterNameForLabels(item.Labels); name != "" {
		kvs = kvs.AddTag("aws_ecs_cluster_name", name)
	}
	if family := getTaskFamilyForLabels(item.Labels); family != "" {
		kvs = kvs.AddTag("task_family", family)
	}
	if version := getTaskVersionForLabels(item.Labels); version != "" {
		kvs = kvs.AddTag("task_version", version)
	}
	if arn := getTaskARNForLabels(item.Labels); arn != "" {
		kvs = kvs.AddTag("task_arn", arn)
	}

	return kvs
}

// get container info for k8s

func getPodNameForLabels(labels map[string]string) string {
	return labels["io.kubernetes.pod.name"]
}

func getPodUIDForLabels(labels map[string]string) string {
	return labels["io.kubernetes.pod.uid"]
}

func containerIsFromKubernetes(labels map[string]string) bool {
	if labels["io.kubernetes.pod.uid"] != "" {
		return true
	}
	return labels["io.kubernetes.pod.name"] != "" &&
		labels["io.kubernetes.pod.namespace"] != ""
}

func getPodNamespaceForLabels(labels map[string]string) string {
	return labels["io.kubernetes.pod.namespace"]
}

func getContainerNameForLabels(labels map[string]string) string {
	return labels["io.kubernetes.container.name"]
}

func getDockerTypeForLabels(labels map[string]string) string {
	return labels["io.kubernetes.docker.type"]
}

func isPauseContainer(info *runtime.Container) bool {
	typ := getDockerTypeForLabels(info.Labels)
	return typ == "podsandbox"
}

/// get task info for ecs fargate

func getAWSClusterNameForLabels(labels map[string]string) string {
	return trimClusterName(labels["com.amazonaws.ecs.cluster"])
}

func getTaskFamilyForLabels(labels map[string]string) string {
	return labels["com.amazonaws.ecs.task-definition-family"]
}

func getTaskVersionForLabels(labels map[string]string) string {
	return labels["com.amazonaws.ecs.task-definition-version"]
}

func getTaskARNForLabels(labels map[string]string) string {
	return labels["com.amazonaws.ecs.task-arn"]
}

func trimClusterName(s string) string {
	// e.g. arn:aws-cn:ecs:cn-north-1:123123123:cluster/datakit-dev-cluster
	flag := "cluster/"
	index := strings.LastIndex(s, flag)
	if index == -1 {
		return ""
	}
	return s[index+len(flag):]
}

func (c *containerCollector) gatherContext() (context.Context, context.CancelFunc) {
	if c.leaderOnly {
		return cloudCollectionContext(c.ipt.leaderGate().Context())
	}
	return context.Background(), func() {}
}

func (c *containerCollector) listContainers(ctx context.Context) ([]*runtime.Container, error) {
	if rt, ok := c.runtime.(interface {
		ListContainersWithContext(context.Context) ([]*runtime.Container, error)
	}); ok {
		return rt.ListContainersWithContext(ctx)
	}
	return c.runtime.ListContainers()
}

func (c *containerCollector) gatherFeedOptions(ctx context.Context, source string) []dkio.FeedOption {
	opts := []dkio.FeedOption{dkio.WithElection(c.election), dkio.WithSource(source)}
	if source == "container-metric" {
		opts = append(opts, dkio.WithInput(inputName))
	}
	if c.leaderOnly {
		opts = append(opts, dkio.WithQueueContext(ctx), dkio.WithPipelineContext(ctx))
	}
	return opts
}
