//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"strconv"
	"time"
	"unsafe"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"
)

func (tracer *NetFlowTracer) observeListenerEvidence() {
	if tracer.diagnostics == nil {
		return
	}
	mp, err := tracer.runtime.LookupMap("bpfmap_listener_stats")
	if err != nil {
		return
	}
	if tracer.listenerWatermarks == nil {
		tracer.listenerWatermarks = map[ConnectionInfoC]uint64{}
	}
	iter := mp.Iterate()
	var key ConnectionInfoC
	var value listenerStats
	seen := map[ConnectionInfoC]bool{}
	mono, now := monotonicNS(), time.Now()
	for iter.Next(unsafe.Pointer(&key), unsafe.Pointer(&value)) {
		if seen[key] {
			continue
		}
		seen[key] = true
		if value.Writers != 0 {
			continue
		}
		var second listenerStats
		if mp.Lookup(&key, unsafe.Pointer(&second)) != nil || second.Writers != 0 || value.Version != second.Version {
			continue
		}
		if _, exists := tracer.listenerWatermarks[key]; !exists && len(tracer.listenerWatermarks) >= int(mp.MaxEntries()) {
			continue
		}
		delta := tracer.consumeListenerSnapshot(key, second, mono, func() error { return mp.Delete(unsafe.Pointer(&key)) })
		if delta == 0 {
			continue
		}
		info := ReadConnInfo(&key, [4]uint32{}, 0)
		_, local, _, _ := diagnosticEndpoints(info)
		tracer.diagnostics.Observe(networkdiag.Observation{Entity: networkdiag.Entity{Scope: "listener_endpoint", NetNS: strconv.FormatUint(uint64(info.Netns), 10), Protocol: "tcp", Role: "server", RoleSource: "listener", LocalIP: U32BEToIP(info.Saddr, !ConnAddrIsIPv4(info.Meta)).String(), ServicePort: info.Sport}, Type: "listener_queue_full", Level: "info", Count: delta,
			Sample: networkdiag.Sample{AtNS: now.UnixNano() + int64(second.LastSeen) - int64(mono), Stage: "accept", Local: local, AcceptQueue: second.AcceptQueue, AcceptQueueLimit: second.AcceptQueueLimit, QueueValuesAvailable: second.QueueAvailable != 0,
				Detail: "accept queue exceeded backlog at SYN hook; endpoint may contain SO_REUSEPORT listeners, PID unavailable, not proof this SYN was dropped"}})
	}
	updateDiagnosticMap("listener_stats", uint32(len(seen)), mp.MaxEntries())
	if iter.Err() != nil {
		exporter.IncBPFMapObserveError(componentID, "bpfmap_listener_stats", "iterate")
	}
}

// Retire inactive endpoints so churn cannot permanently occupy every listener
// slot. The caller has validated the kernel snapshot's writers and version.
func (tracer *NetFlowTracer) consumeListenerSnapshot(key ConnectionInfoC, value listenerStats, mono uint64, remove func() error) uint64 {
	delta := counterDelta(value.QueueFullSamples, tracer.listenerWatermarks[key])
	tracer.listenerWatermarks[key] = max(value.QueueFullSamples, tracer.listenerWatermarks[key])
	if value.LastSeen != 0 && mono >= value.LastSeen && mono-value.LastSeen > uint64(30*time.Minute) {
		if err := remove(); err == nil {
			delete(tracer.listenerWatermarks, key)
			tracer.listenerIdleEvictions++
		} else {
			exporter.IncBPFMapObserveError(componentID, "bpfmap_listener_stats", "delete_idle")
		}
	}
	return delta
}
