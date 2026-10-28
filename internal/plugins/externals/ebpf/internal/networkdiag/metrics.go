// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package networkdiag

import "strings"

// Every exported field creates a timeline, even with only stable node tags.
// Keep the default schema fixed; per-source counters remain available to logs
// and the explicitly enabled full metric mode.
func nodeMetricFields(values map[string]any) map[string]any {
	fields := make(map[string]any, 41)
	for _, name := range []string{
		"diagnostics_enabled", "connection_evidence_complete",
		"tcp_socket_errno_available", "tcp_queue_snapshots_available", "tcp_retransmit_counter_available", "listener_queue_snapshots_available",
		"dns_capture_available", "udp_collection_available", "namespace_full_scan_available",
		"namespace_counter_sample_at_ns", "namespace_candidates", "namespace_samples",
		"namespace_counter_limit_total", "diagnostic_queue_bytes", "diagnostic_queue_oldest_age_seconds",
		"netflow_pending_bytes", "netflow_queue_oldest_age_seconds",
		"group_admission_failures_total", "samples_omitted_total", "logs_limited_total",
		"output_dropped_points_total", "output_rejected_points_total",
		"netflow_queue_full_points_total", "netflow_rejected_points_total",
		"capture_loss_total", "capture_unavailable_total", "map_pressure_total",
		"connect_refused_total", "connect_timeout_total", "connect_unreachable_total",
		"tcp_retransmit_total", "tcp_rto_total", "listener_overflow_total", "tcp_receive_drop_total",
		"udp_receive_error_total", "udp_receive_buffer_total", "ip_discard_total", "icmp_unreachable_total", "interface_error_total",
		"dns_no_response_total", "dns_error_response_total",
	} {
		value, ok := values[name]
		if !ok {
			if name == "diagnostics_enabled" || strings.HasSuffix(name, "_available") {
				value = false
			} else {
				value = int64(0)
			}
		}
		fields[name] = value
	}
	return fields
}
