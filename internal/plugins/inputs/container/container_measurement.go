// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

const containerMeasurement = "docker_containers"

type containerMetric struct{}

//nolint:lll
func (*containerMetric) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   containerMeasurement,
		Cat:    point.Metric,
		Desc:   "The metric of containers, only supported Running status.",
		DescZh: "容器指标字段（只有正在运行的容器才能采集）",
		Tags: map[string]interface{}{
			"container_id":              inputs.NewTagInfo(`Container ID`),
			"container_name":            inputs.NewTagInfo("Container name from k8s (label `io.kubernetes.container.name`). If empty then use $container_runtime_name."),
			"container_runtime_name":    inputs.NewTagInfo(`Container name from runtime (like 'docker ps'). If empty then use 'unknown'.`),
			"container_runtime":         inputs.NewTagInfo(`Container runtime (Docker/Containerd/cri-o), or cloud_monitoring for GKE Cloud API collection.`),
			"container_runtime_version": inputs.NewTagInfo(`Container runtime version.`),
			"container_type":            inputs.NewTagInfo(`The type of the container (this container is created by Kubernetes/Docker/Containerd/cri-o).`),
			"image":                     inputs.NewTagInfo("The full name of the container image, example `nginx.org/nginx:1.21.0`."),
			"state":                     inputs.NewTagInfo(`Container status (only Running).`),
			"pod_name":                  inputs.NewTagInfo("The pod name of the container (label `io.kubernetes.pod.name`)."),
			"pod_uid":                   inputs.NewTagInfo("The pod uid of the container (label `io.kubernetes.pod.uid`)."),
			"namespace":                 inputs.NewTagInfo("The namespace of the container (label `io.kubernetes.pod.namespace`)."),
			"deployment":                inputs.NewTagInfo("The name of the Deployment which the object belongs to."),
			"daemonset":                 inputs.NewTagInfo("The name of the DaemonSet which the object belongs to."),
			"statefulset":               inputs.NewTagInfo("The name of the StatefulSet which the object belongs to."),
			"cluster_name_k8s":          inputs.NewTagInfo("K8s cluster name(default is `default`). We can rename it in datakit.yaml on ENV_CLUSTER_NAME_K8S."),
			"host":                      inputs.NewTagInfo("The node where the container is located."),
			"gcp_project_id":            inputs.NewTagInfo("Google Cloud project ID (GKE Autopilot Cloud API mode)."),
			"gcp_location":              inputs.NewTagInfo("GKE cluster region or zone (GKE Autopilot Cloud API mode)."),
			"aws_ecs_cluster_name":      inputs.NewTagInfo("Cluster name of the AWS ECS."),
			"task_family":               inputs.NewTagInfo("The task family of the AWS fargate."),
			"task_version":              inputs.NewTagInfo("The task version of the AWS fargate."),
			"task_arn":                  inputs.NewTagInfo("The task arn of the AWS Fargate."),
		},
		Fields: map[string]interface{}{
			"start_time_seconds":            &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.TimestampSec, Desc: "Unix timestamp in whole seconds of the latest container start, from Docker State.StartedAt (Docker only). Omitted when unavailable."},
			"cpu_usage":                     &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "The actual CPU usage on the system host (percentage)."},
			"cpu_usage_millicores":          &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.Millicores, Desc: "The CPU usage of the container, measured in milli-cores."},
			"cpu_usage_base100":             &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "CPU usage as a percentage of host/node CPU capacity: cpu_usage / cpu_numbers. Omitted when Cloud API usage or capacity is unavailable."},
			"cpu_usage_base_limit":          &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "The CPU usage based on the CPU limit (percentage)."},
			"cpu_usage_base_request":        &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "The CPU usage based on the CPU request (percentage) (only supported in Kubernetes)."},
			"cpu_numbers":                   &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of logical CPUs on the host. Cloud API mode uses Kubernetes Node Capacity and omits unavailable capacity."},
			"cpu_limit_millicores":          &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.Millicores, Desc: "The CPU limit of the container, measured in milli-cores."},
			"cpu_request_millicores":        &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.Millicores, Desc: "The CPU request of the container, measured in milli-cores (only supported in Kubernetes)."},
			"mem_usage":                     &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Container memory usage in bytes. Cloud API mode uses Google non-evictable memory and omits missing usage samples."},
			"mem_capacity":                  &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Host memory capacity in bytes. Cloud API mode uses Kubernetes Node Capacity, not Allocatable, and omits unavailable capacity."},
			"mem_used_percent":              &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "`100 * mem_usage / mem_capacity`. Omitted when Cloud API usage or node capacity is unavailable."},
			"mem_used_percent_base_limit":   &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "The memory usage percentage based on the memory limit."},
			"mem_used_percent_base_request": &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "The memory usage percentage based on the memory request (only supported in Kubernetes)."},
			"mem_limit":                     &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "The memory limit of the container."},
			"mem_request":                   &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "The memory request of the container (only supported in Kubernetes)."},
			"network_bytes_rcvd":            &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Total number of bytes received from the network (only count the usage of the main process in the container, excluding loopback)."},
			"network_bytes_sent":            &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Total number of bytes send to the network (only count the usage of the main process in the container, excluding loopback)."},
			"block_read_byte":               &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Cumulative block I/O bytes read by the container (Docker and Linux containerd with cgroup v1/v2)."},
			"block_write_byte":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Cumulative block I/O bytes written by the container (Docker and Linux containerd with cgroup v1/v2)."},
		},
	}
}

type containerObject struct{}

//nolint:lll
func (*containerObject) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   containerMeasurement,
		Desc:   "The object of containers, only supported Running status.",
		DescZh: "容器对象字段（只有正在运行的容器才能采集）",
		Cat:    point.Object,
		Tags: map[string]interface{}{
			"name":                      inputs.NewTagInfo(`The ID of the container.`),
			"container_id":              inputs.NewTagInfo(`Container ID.`),
			"container_name":            inputs.NewTagInfo("Container name from k8s (label `io.kubernetes.container.name`). If empty then use $container_runtime_name."),
			"container_runtime_name":    inputs.NewTagInfo(`Container name from runtime (like 'docker ps'). If empty then use 'unknown'.`),
			"container_runtime_version": inputs.NewTagInfo(`Container runtime version.`),
			"container_runtime":         inputs.NewTagInfo(`Container runtime (Docker/Containerd/cri-o), or cloud_monitoring for GKE Cloud API collection.`),
			"container_type":            inputs.NewTagInfo(`The type of the container (this container is created by Kubernetes/Docker/Containerd/cri-o).`),
			"image":                     inputs.NewTagInfo("The full name of the container image, example `nginx.org/nginx:1.21.0`."),
			"status":                    inputs.NewTagInfo("The status of the container，example `Up 5 hours`."),
			"state":                     inputs.NewTagInfo(`The state of the Container (only Running).`),
			"pod_name":                  inputs.NewTagInfo("The pod name of the container (label `io.kubernetes.pod.name`)."),
			"pod_uid":                   inputs.NewTagInfo("The pod uid of the container (label `io.kubernetes.pod.uid`)."),
			"namespace":                 inputs.NewTagInfo("The namespace of the container (label `io.kubernetes.pod.namespace`)."),
			"workload_name":             inputs.NewTagInfo("The name of the workload resource."),
			"deployment":                inputs.NewTagInfo("The name of the Deployment which the object belongs to."),
			"daemonset":                 inputs.NewTagInfo("The name of the DaemonSet which the object belongs to."),
			"statefulset":               inputs.NewTagInfo("The name of the StatefulSet which the object belongs to."),
			"cluster_name_k8s":          inputs.NewTagInfo("K8s cluster name(default is `default`). We can rename it in datakit.yaml on ENV_CLUSTER_NAME_K8S."),
			"host":                      inputs.NewTagInfo("The node where the container is located."),
			"gcp_project_id":            inputs.NewTagInfo("Google Cloud project ID (GKE Autopilot Cloud API mode)."),
			"gcp_location":              inputs.NewTagInfo("GKE cluster region or zone (GKE Autopilot Cloud API mode)."),
			"aws_ecs_cluster_name":      inputs.NewTagInfo("Cluster name of the AWS ECS."),
			"task_family":               inputs.NewTagInfo("The task family of the AWS fargate."),
			"task_version":              inputs.NewTagInfo("The task version of the AWS fargate."),
			"task_arn":                  inputs.NewTagInfo("The task arn of the AWS Fargate."),
		},
		Fields: map[string]interface{}{
			"age":                           &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.DurationSecond, Desc: "Age (seconds)."},
			"cpu_usage":                     &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "The actual CPU usage on the system host (percentage)."},
			"cpu_usage_millicores":          &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.Millicores, Desc: "The CPU usage of the container, measured in milli-cores."},
			"cpu_usage_base100":             &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "CPU usage as a percentage of host/node CPU capacity: cpu_usage / cpu_numbers. Omitted when Cloud API usage or capacity is unavailable."},
			"cpu_usage_base_limit":          &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "The CPU usage based on the CPU limit (percentage)."},
			"cpu_usage_base_request":        &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "The CPU usage based on the CPU request (percentage) (only supported in Kubernetes)."},
			"cpu_numbers":                   &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The number of logical CPUs on the host. Cloud API mode uses Kubernetes Node Capacity and omits unavailable capacity."},
			"cpu_limit_millicores":          &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.Millicores, Desc: "The CPU limit of the container, measured in milli-cores."},
			"cpu_request_millicores":        &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.Millicores, Desc: "The CPU request of the container, measured in milli-cores (only supported in Kubernetes)."},
			"mem_usage":                     &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Container memory usage in bytes. Cloud API mode uses Google non-evictable memory and omits missing usage samples."},
			"mem_capacity":                  &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Host memory capacity in bytes. Cloud API mode uses Kubernetes Node Capacity, not Allocatable, and omits unavailable capacity."},
			"mem_used_percent":              &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "`100 * mem_usage / mem_capacity`. Omitted when Cloud API usage or node capacity is unavailable."},
			"mem_used_percent_base_limit":   &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "The memory usage percentage based on the memory limit."},
			"mem_used_percent_base_request": &inputs.FieldInfo{DataType: inputs.Float, Type: inputs.Gauge, Unit: inputs.Percent, Desc: "The memory usage percentage based on the memory request (only supported in Kubernetes)."},
			"mem_limit":                     &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "The memory limit of the container."},
			"mem_request":                   &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "The memory request of the container (only supported in Kubernetes)."},
			"network_bytes_rcvd":            &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Total number of bytes received from the network (only count the usage of the main process in the container, excluding loopback)."},
			"network_bytes_sent":            &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Total number of bytes send to the network (only count the usage of the main process in the container, excluding loopback)."},
			"block_read_byte":               &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Cumulative block I/O bytes read by the container (Docker and Linux containerd with cgroup v1/v2)."},
			"block_write_byte":              &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.SizeByte, Desc: "Cumulative block I/O bytes written by the container (Docker and Linux containerd with cgroup v1/v2)."},
			"message":                       &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Serialized container object details collected from the runtime and orchestration metadata."},
		},
	}
}

type containerLog struct{}

//nolint:lll
func (*containerLog) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   "<CONTAINER-NAME>",
		Desc:   "The logging of the container.",
		DescZh: "容器日志采集",
		Cat:    point.Logging,
		Tags: map[string]interface{}{
			"host":            inputs.NewTagInfo(`Host name`),
			"service":         inputs.NewTagInfo("The name of the service, if `service` is empty then use `source`."),
			"filepath":        inputs.NewTagInfo("The filepath to the log file on the host system where the log is stored."),
			"inside_filepath": inputs.NewTagInfo("The path to the log file inside the container (only applicable for log collection from within containers)."),
			"container_id":    inputs.NewTagInfo(`Container ID.`),
			"container_name":  inputs.NewTagInfo("Container name from k8s (label `io.kubernetes.container.name`). If empty then use $container_runtime_name."),
			"image":           inputs.NewTagInfo("The full name of the container image, example `nginx.org/nginx:1.21.0`."),
			"pod_name":        inputs.NewTagInfo("The pod name of the container (label `io.kubernetes.pod.name`)."),
			"pod_ip":          inputs.NewTagInfo("The pod ip of the container."),
			"namespace":       inputs.NewTagInfo("The namespace of the container (label `io.kubernetes.pod.namespace`)."),
			"deployment":      inputs.NewTagInfo("The name of the Deployment which the object belongs to."),
			"daemonset":       inputs.NewTagInfo("The name of the DaemonSet which the object belongs to."),
			"statefulset":     inputs.NewTagInfo("The name of the StatefulSet which the object belongs to."),
			"stream":          inputs.NewTagInfo("Container log stream, stdout or stderr."),
			"gcp_project_id":  inputs.NewTagInfo("Google Cloud project ID (GKE Autopilot Cloud API mode)."),
			"gcp_location":    inputs.NewTagInfo("GKE cluster region or zone (GKE Autopilot Cloud API mode)."),
		},
		Fields: map[string]interface{}{
			"status":               &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Log record status, defaulting to `info`."},
			"log_read_lines":       &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The lines of the read file."},
			"log_file_inode":       &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The inode of the log file, which uniquely identifies it on the file system (requires enabling the global configuration `enable_debug_fields`)."},
			"log_read_offset":      &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: "The current offset in the log file where reading has occurred, used to track progress during log collection (requires enabling the global configuration `enable_debug_fields`)."},
			"gcp_insert_id":        &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Cloud Logging insert ID (GKE Autopilot Cloud API mode)."},
			"gcp_trace":            &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Original Cloud Logging trace, when metadata retention is enabled."},
			"gcp_span_id":          &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Cloud Logging span ID, when metadata retention is enabled."},
			"gcp_trace_sampled":    &inputs.FieldInfo{DataType: inputs.Bool, Type: inputs.Bool, Unit: inputs.NoUnit, Desc: "Cloud Logging sampling flag; explicit false is retained, absent values are omitted."},
			"gcp_log_labels":       &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "JSON string of allowlisted top-level Cloud Logging labels, excluding resource.labels."},
			"gcp_http_request":     &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "JSON string of allowlisted Cloud Logging HTTP request members."},
			"gcp_metadata_omitted": &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "JSON string mapping metadata groups to omission reasons: invalid_type, item_too_large, total_too_large, field_conflict."},
			"message":              &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Container log message text."},
		},
	}
}
