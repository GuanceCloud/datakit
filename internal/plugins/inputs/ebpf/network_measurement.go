// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ebpf

import (
	"strings"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/networkmetrics"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

type NetworkDiagnosticM struct{}

func (*NetworkDiagnosticM) Info() *inputs.MeasurementInfo {
	fields := map[string]interface{}{}
	for _, name := range []string{"diagnostics_enabled", "tcp_socket_errno_available", "tcp_queue_snapshots_available", "tcp_retransmit_counter_available", "tcp_retransmit_events_available", "udp_collection_available", "udp6_counters_available", "dns_capture_available", "namespace_full_scan_available", "kprobe_profile_available", "listener_queue_snapshots_available", "interface_counters_available", "interface_full_scan_available", "tcp_state_changes_available", "tcp_socket_destroy_available", "tcp_rto_timer_fires_available", "tcp_probe0_calls_available", "tcp_active_reset_calls_available", "tcp_received_resets_available", "tcp_lifecycle_cpu_coverage_available"} {
		fields[name] = &inputs.FieldInfo{DataType: inputs.Bool, Type: inputs.Gauge, Unit: inputs.Bool, Desc: "Availability of this evidence channel; missing or false does not mean no network faults."}
	}
	for _, name := range []string{"connection_evidence_complete", "problem_groups", "diagnostic_state_bytes", "diagnostic_queue_bytes", "diagnostic_queue_oldest_age_seconds", "netflow_pending_bytes", "netflow_pending_batches", "netflow_queue_oldest_age_seconds", "namespace_candidates", "namespace_samples", "namespace_counter_sample_at_ns", "interface_namespaces_sampled", "interfaces_expected", "interfaces_sampled", "diagnostic_max_groups", "diagnostic_log_bytes_per_minute", "diagnostic_log_points_per_minute", "sample_at_ns", "sample_age_seconds"} {
		unit := inputs.NCount
		switch {
		case strings.HasSuffix(name, "_bytes"):
			unit = inputs.SizeByte
		case strings.HasSuffix(name, "_seconds"):
			unit = inputs.DurationSecond
		case strings.HasSuffix(name, "_at_ns"):
			unit = inputs.TimestampNS
		case name == "connection_evidence_complete" || name == "diagnostic_log_bytes_per_minute":
			unit = inputs.NoUnit
		}
		fields[name] = &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: unit, Desc: "Diagnostic state, output queue, or namespace coverage. Names ending in bytes use bytes; age_seconds uses seconds."}
	}
	for _, name := range []string{"listener_idle_evictions_total", "group_admission_failures_total", "samples_omitted_total", "logs_limited_total", "output_dropped_batches_total", "output_dropped_points_total", "output_rejected_points_total", "netflow_queue_full_points_total", "netflow_rejected_points_total", "tcp_lifecycle_lost_total", "tcp_lifecycle_read_errors_total", "dns_capture_loss_epoch_total", "namespace_counter_limit_total", "flow_snapshot_scan_errors_total", "flow_snapshot_deferred_total", "netflow_shutdown_points_total", "netflow_shutdown_frames_total", "udp_errqueue_reads_total", "udp_unbound_io_errors_total", "listener_syn_requests_total", "listener_child_failures_total", "early_connect_failures_total"} {
		fields[name] = &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Cumulative observed collector count since this collector session began."}
	}
	for _, name := range []string{
		"connect_refused", "connect_timeout", "connect_unreachable", "connect_resource", "connect_permission", "connect_failed", "connect_pending", "connect_slow", "connect_canceled", "connect_unknown", "connect_success",
		"io_refused", "io_timeout", "io_unreachable", "io_resource", "io_permission", "io_message_size", "io_reset", "io_other",
		"tcp_socket_error", "tcp_retransmit", "tcp_rto", "tcp_zero_window_probe", "tcp_received_reset", "tcp_active_reset", "tcp_ack_stall", "tcp_receive_backlog", "tcp_srtt_elevated", "tcp_close_wait",
		"listener_queue_full", "listener_overflow", "listener_drop", "tcp_receive_drop", "tcp_memory_abort", "udp_receive_error", "udp_receive_buffer", "udp_send_buffer", "udp_no_port", "ip_discard", "interface_error", "icmp_unreachable", "icmp_time_exceeded", "icmp_packet_too_big",
		"dns_no_response", "dns_error_response", "dns_slow", "dns_answer", "dns_query_unknown", "capture_loss", "capture_unavailable", "map_pressure", "output_backlog",
		"flow_admission", "socket_admission", "io_correlation", "notification", "udp_tuple", "diagnostic_admission", "lifecycle_lost", "lifecycle_read_errors",
		"udp_errors_refused", "udp_errors_timeout", "udp_errors_unreachable", "udp_errors_resource", "udp_errors_permission", "udp_errors_message_size", "udp_errors_reset", "udp_errors_other",
	} {
		fields[name+"_total"] = &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "Cumulative observed evidence count since collector start; hook calls and overlapping error counters are not a wire loss rate or unique connections."}
	}
	for _, counter := range networkmetrics.Counters() {
		description := counter.Description + " (Linux source: " + counter.Source + "). "
		fields[counter.Name+"_total"] = &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: description + "Kernel cumulative count; may include history before attachment and overlap with other counters. Check sample_at_ns and sample_age_seconds."}
		fields[counter.Name+"_delta"] = &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NCount, Desc: description + "Observed increments since the preceding metric window; initial or reset source values establish a baseline."}
	}
	fields["udp_no_port_total"].(*inputs.FieldInfo).Desc = "Node scope: cumulative observed udp_no_port diagnostic increments during this collector session. Namespace scope (full metrics): Linux Udp.NoPorts cumulative count, including pre-attachment history. These scopes are different views of evidence, not independent faults; do not sum them."
	fields["udp_unbound_io_errors_total"] = &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Count, Unit: inputs.NCount, Desc: "UDP negative I/O returns without a complete tuple, including would-block/interrupted returns; not a hard-error or datagram-loss count."}
	return &inputs.MeasurementInfo{Name: "ebpf_network", Cat: point.Metric,
		Desc:   "Defaults to 40 node metric fields. Full metrics add collector fields and namespace/interface counters; first or reset samples establish a baseline.",
		DescZh: "默认上报 40 个节点级核心指标。完整指标模式追加采集器字段及命名空间/网卡计数；首次观测或计数重置时重新建立基线。",
		Tags: map[string]interface{}{
			"host":      &inputs.TagInfo{Desc: "System hostname"},
			"netns":     &inputs.TagInfo{Desc: "Observed namespace in full metric mode; absent on node points"},
			"scope":     &inputs.TagInfo{Desc: "Namespace or interface scope in full metric mode; absent on node points"},
			"interface": &inputs.TagInfo{Desc: "Device name within netns, only present on full-mode interface points"},
		}, Fields: fields}
}

type NetworkEventM struct{}

func (*NetworkEventM) Info() *inputs.MeasurementInfo {
	fields := map[string]interface{}{}
	for _, name := range []string{"message", "collector_session", "event_id", "scope", "netns", "process_name", "service", "transport", "conn_side", "local_ip", "remote_ip", "event_status", "status", "interface"} {
		fields[name] = &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Network evidence context. message contains ebpf_network_event/v1 and up to three representative samples. event_status is observed, ongoing, recovered, or closed. Severe connection issues retain up to three snapshots for one connection."}
	}
	fields["connection_id"] = &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Socket-generation identity for tcp_connection_issue logs; a field, never a metric tag."}
	for _, name := range []string{"k8s_pod_name", "k8s_namespace", "k8s_workload_name"} {
		fields[name] = &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Local Pod ownership from the cached PID mapping when a severe connection issue first appears. Retained through closure; omitted when no mapping is available. Log fields, never metric tags."}
	}
	for _, name := range []string{"pid", "service_port", "occurrences", "occurrences_total", "first_seen_ns", "last_seen_ns"} {
		fields[name] = &inputs.FieldInfo{DataType: inputs.Int, Type: inputs.Gauge, Unit: inputs.NoUnit, Desc: "Context or observed event count, not unique connections. Timestamps are Unix nanoseconds."}
	}
	fields["evidence_partial"] = &inputs.FieldInfo{DataType: inputs.Bool, Type: inputs.Gauge, Unit: inputs.Bool, Desc: "Incomplete evidence or a UDP error without original datagram attribution."}
	return &inputs.MeasurementInfo{Name: "ebpf_network_event", Cat: point.Logging,
		Desc:   "Bounded grouped network fault evidence and informational clues with explicit attribution scope.",
		DescZh: "有界、按组汇总的网络故障证据与排障线索，明确事实的归属范围。",
		Tags: map[string]interface{}{
			"host":         &inputs.TagInfo{Desc: "System hostname"},
			"source":       &inputs.TagInfo{Desc: "Fixed value ebpf_network_event"},
			"problem_type": &inputs.TagInfo{Desc: "Bounded network problem classification"},
			"level":        &inputs.TagInfo{Desc: "info for factual clues; warn for hard errors or observed drops"},
		}, Fields: fields}
}
