// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/pointutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/kubernetes/podutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	apicorev1 "k8s.io/api/core/v1"
)

func (c *containerCollector) buildMetricPoints(ctx context.Context, item *runtime.Container) *point.Point {
	top, pod, active := c.containerStats(ctx, item, podMetadataUsageMetric)
	if !active {
		return nil
	}
	kvs := buildInfoKVs(item)
	kvs = append(kvs, buildECSFargateKVs(item)...)

	if item.RuntimeName == runtime.DockerRuntime && !item.StartedAt.IsZero() {
		kvs = kvs.Add("start_time_seconds", float64(item.StartedAt.Unix()))
	}

	if top != nil {
		kvs = append(kvs, buildTopKVs(top)...)
	}

	if pod != nil {
		containerName := item.Labels[containerNameLabel]
		kvs = kvs.SetTag("pod_uid", string(pod.UID))
		kvs = append(kvs, buildPodKVs(containerName, pod, top)...)
		kvs = kvs.Del("workload_name") // Metric does not add a workload_name
		kvs = append(kvs, pointutil.LabelsToPointKVs(pod.Labels,
			c.podLabelAsTagsForMetric.all,
			c.podLabelAsTagsForMetric.keys)...)
	}

	kvs = c.appendExtraTags(kvs, pod)

	return point.NewPoint(containerMeasurement, kvs,
		append(point.DefaultMetricOptions(), point.WithTime(c.ptsTime))...)
}

func (c *containerCollector) buildObjectPoint(ctx context.Context, item *runtime.Container) *point.Point {
	top, pod, active := c.containerStats(ctx, item, podMetadataUsageObject)
	if !active {
		return nil
	}
	kvs := buildInfoKVs(item)
	kvs = append(kvs, buildECSFargateKVs(item)...)
	kvs = append(kvs, pointutil.ConvertDFLabels(item.Labels)...)

	if top != nil {
		kvs = append(kvs, buildTopKVs(top)...)
	}

	if pod != nil {
		containerName := item.Labels[containerNameLabel]
		kvs = kvs.SetTag("pod_uid", string(pod.UID))
		kvs = append(kvs, buildPodKVs(containerName, pod, top)...)

		// add source_code
		kvs = append(kvs, pointutil.ExtractSourceCodeFromAnnotations(pod.Annotations)...)

		// 容器的 message 包含 Labels，k8s message 不包含 Labels
		kvs = append(kvs, pointutil.LabelsToPointKVs(pod.Labels, c.podLabelAsTagsForNonMetric.all, c.podLabelAsTagsForNonMetric.keys)...)
	}

	kvs = kvs.AddTag("name", item.ID)
	kvs = kvs.Add("age", time.Since(time.Unix(0, item.CreatedAt)).Milliseconds()/1e3)

	msg := pointutil.PointKVsToJSON(kvs)
	kvs = kvs.Add("message", pointutil.TrimString(msg, maxMessageLength))
	kvs = c.appendExtraTags(kvs, pod)

	return point.NewPoint(containerMeasurement, kvs,
		append(point.DefaultObjectOptions(), point.WithTime(ntp.Now()))...)
}

func (c *containerCollector) appendExtraTags(kvs point.KVs, pod *apicorev1.Pod) point.KVs {
	kvs = append(kvs, point.NewTags(c.extraTags)...)
	if c.leaderOnly && pod != nil && pod.Spec.NodeName != "" {
		kvs = kvs.SetTag("host", pod.Spec.NodeName)
	}
	return kvs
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

	if name := item.Labels[containerNameLabel]; name != "" {
		kvs = kvs.AddTag("container_name", name)
	} else {
		kvs = kvs.AddTag("container_name", item.Name)
	}

	if uid := item.Labels[podUIDLabel]; uid != "" {
		kvs = kvs.AddTag("pod_uid", uid)
	}
	if podname := item.Labels[podNameLabel]; podname != "" {
		kvs = kvs.AddTag("pod_name", podname)
	}
	if namespace := item.Labels[podNamespaceLabel]; namespace != "" {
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

	if top.BlockIOAvailable || top.BlockRead != 0 {
		kvs = kvs.Add("block_read_byte", top.BlockRead)
	}
	if top.BlockIOAvailable || top.BlockWrite != 0 {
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

	if name := trimClusterName(item.Labels["com.amazonaws.ecs.cluster"]); name != "" {
		kvs = kvs.AddTag("aws_ecs_cluster_name", name)
	}
	if family := item.Labels["com.amazonaws.ecs.task-definition-family"]; family != "" {
		kvs = kvs.AddTag("task_family", family)
	}
	if version := item.Labels["com.amazonaws.ecs.task-definition-version"]; version != "" {
		kvs = kvs.AddTag("task_version", version)
	}
	if arn := item.Labels["com.amazonaws.ecs.task-arn"]; arn != "" {
		kvs = kvs.AddTag("task_arn", arn)
	}

	return kvs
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
