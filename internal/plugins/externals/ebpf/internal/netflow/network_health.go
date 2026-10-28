//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"
)

func (tracer *NetFlowTracer) reportNetworkHealth(state coreState, evidence NetworkEvidence) {
	m := tracer.diagnostics
	if m == nil {
		return
	}
	diagnosticCache.RLock()
	h := diagnosticCache.State.Health
	diagnosticCache.RUnlock()
	values := map[string]int64{"listener_idle_evictions_total": int64(tracer.listenerIdleEvictions), "netflow_pending_bytes": int64(state.OutboxBytes), "netflow_pending_batches": int64(len(state.Outbox)),
		"netflow_queue_full_points_total": int64(state.Dropped.QueueFullPoints), "netflow_shutdown_points_total": int64(state.Dropped.ShutdownPoints), "netflow_shutdown_frames_total": int64(state.Dropped.ShutdownFrames),
		"netflow_rejected_points_total": int64(state.Dropped.RejectedPoints),
		"tcp_lifecycle_lost_total":      int64(h.TCPLifecycleLost), "tcp_lifecycle_read_errors_total": int64(h.TCPLifecycleReadErrors),
		"interface_namespaces_sampled": int64(evidence.InterfaceNamespacesSampled), "interfaces_expected": int64(evidence.InterfacesExpected), "interfaces_sampled": int64(evidence.InterfacesSampled),
		"namespace_counter_read_bytes":           evidence.CounterReadBytes,
		"namespace_counter_read_files":           int64(evidence.CounterReadFiles),
		"namespace_counter_read_errors":          int64(evidence.CounterReadErrors),
		"namespace_counter_read_budget_exceeded": int64(evidence.CounterReadBudgetExceeded),
		"namespace_candidates":                   int64(evidence.NamespacesExpected), "namespace_samples": int64(evidence.NamespacesSampled), "namespace_counter_sample_at_ns": evidence.NamespaceCountersUpdatedAt.UnixNano()}
	caps := map[string]bool{"tcp_retransmit_counter": tracer.retransmitOffset, "listener_queue_snapshots": tracer.listenerQueueOffsets, "tcp_socket_errno": tracer.socketErrorOffset, "tcp_queue_snapshots": tracer.queueOffsets,
		"interface_counters": evidence.InterfaceNamespacesSampled > 0, "interface_full_scan": evidence.InterfaceNamespacesSampled == evidence.NamespacesExpected && evidence.InterfacesSampled == evidence.InterfacesExpected && evidence.NamespacesExpected > 0,
		"udp_collection": enableUDP, "udp6_counters": evidence.UDP6CountersAvailable, "kprobe_profile": h.KprobeProfileAvailable,
		"namespace_full_scan":        evidence.NamespacesExpected > 0 && evidence.NamespacesSampled == evidence.NamespacesExpected && evidence.CounterReadErrors == 0 && evidence.CounterReadBudgetExceeded == 0,
		"tcp_lifecycle_cpu_coverage": h.TCPLifecycleCoverageComplete}
	for name, on := range h.TCPHooks {
		caps["tcp_"+name] = on
	}
	for name, n := range evidence.Observations {
		values[name+"_total"] = int64(n)
	}
	if tracer.lastHealth == nil {
		tracer.lastHealth = map[string]uint64{}
	}
	now := time.Now()
	complete := h.TCPLifecycleCoverageComplete
	deferred := counterDelta(tracer.scanDeferred, tracer.lastHealth["flow_snapshot_deferred"])
	tracer.lastHealth["flow_snapshot_deferred"] = tracer.scanDeferred
	values["flow_snapshot_deferred_total"] = int64(tracer.scanDeferred)
	if deferred > 0 {
		complete = false
		m.Observe(networkdiag.Observation{Entity: networkdiag.Entity{Scope: "collector", Service: "flow_snapshot"}, Type: "capture_unavailable", Level: "info", Count: deferred, Partial: true,
			Sample: networkdiag.Sample{AtNS: now.UnixNano(), Stage: "collection", Detail: "busy flow snapshots deferred to the next scan; retained cumulative counters, not proof of lost traffic"}})
	}
	observeLoss := func(name string, value uint64, partial bool) {
		delta := counterDelta(value, tracer.lastHealth[name])
		tracer.lastHealth[name] = value
		values[name+"_total"] = int64(value)
		if delta == 0 {
			return
		}
		if partial {
			complete = false
		}
		m.Observe(networkdiag.Observation{Entity: networkdiag.Entity{Scope: "collector", Service: name}, Type: "capture_loss", Level: "warn", Count: delta, Partial: partial,
			Sample: networkdiag.Sample{AtNS: now.UnixNano(), Stage: "collection", Detail: name + " increment; affected evidence channel is collector-local"}})
	}
	observeLoss("flow_snapshot_scan_errors", tracer.scanErrors, true)
	for name, n := range h.Failures {
		observeLoss(name, n, name != "notification")
	}
	for name, n := range h.KprobeMisses {
		observeLoss("probe_missed_"+name, n, true)
	}
	observeLoss("lifecycle_lost", h.TCPLifecycleLost, true)
	observeLoss("lifecycle_read_errors", h.TCPLifecycleReadErrors, true)
	for name, usage := range h.Maps {
		values["map_"+name+"_entries"] = int64(usage.Entries)
		values["map_"+name+"_capacity"] = int64(usage.Capacity)
		// Pressure is not an admission failure. Keep one observation per minute.
		key := "map_pressure_" + name
		minute := uint64(now.Unix() / 60)
		if usage.Capacity > 0 && uint64(usage.Entries)*10 >= uint64(usage.Capacity)*9 && tracer.lastHealth[key] != minute {
			tracer.lastHealth[key] = minute
			m.Observe(networkdiag.Observation{Entity: networkdiag.Entity{Scope: "collector", Service: name}, Type: "map_pressure", Level: "info", Count: 1,
				Sample: networkdiag.Sample{AtNS: now.UnixNano(), Stage: "collection", Detail: "map occupancy >=90%; actual admission failures are counted separately"}})
		}
	}
	age := int64(0)
	if len(state.Outbox) > 0 && state.Outbox[0].EnqueuedAt != 0 {
		age = (now.UnixNano() - state.Outbox[0].EnqueuedAt) / int64(time.Second)
	}
	values["netflow_queue_oldest_age_seconds"] = max(age, 0)
	if age >= 60 && tracer.lastHealth["output_backlog"] != uint64(now.Unix()/60) {
		tracer.lastHealth["output_backlog"] = uint64(now.Unix() / 60)
		m.Observe(networkdiag.Observation{Entity: networkdiag.Entity{Scope: "collector", Service: "netflow_output"}, Type: "output_backlog", Level: "warn", Count: 1,
			Sample: networkdiag.Sample{AtNS: now.UnixNano(), Stage: "export", Detail: "oldest queued netflow batch has waited at least 60 seconds"}})
	}
	values["connection_evidence_complete"] = 0
	if complete {
		values["connection_evidence_complete"] = 1
	}
	m.Health(values, caps)
}
