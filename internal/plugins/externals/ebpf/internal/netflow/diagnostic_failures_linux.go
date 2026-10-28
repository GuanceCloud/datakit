// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package netflow

import (
	"github.com/cilium/ebpf"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

// Fixed map and errno classes mirror bpfmap.h; no PID, endpoint or raw error
// message is used as a metric label.
var diagnosticFailureMaps = [...]string{"flow_faults", "connect_failures", "udp_errors", "listener_stats"}
var diagnosticFailureReasons = [...]string{"capacity", "memory", "exists", "missing", "other"}

func observeDiagnosticMapFailures(mp *ebpf.Map, previous *[20]uint64) {
	if mp == nil {
		return
	}
	totals := make(map[string]uint64)
	for mapID, name := range diagnosticFailureMaps {
		for reasonID, reason := range diagnosticFailureReasons {
			key := uint32(mapID*len(diagnosticFailureReasons) + reasonID)
			var current uint64
			if err := mp.Lookup(&key, &current); err != nil {
				exporter.IncBPFMapObserveError(componentID, "bpfmap_diagnostic_failures", "lookup")
				continue
			}
			delta := counterDelta(current, previous[key])
			if current > 0 {
				totals[name+"/"+reason] = current
			}
			exporter.AddDiagnosticMapFailures(name, reason, delta)
			previous[key] = maxCounter(current, previous[key])
		}
	}
	diagnosticCache.Lock()
	diagnosticCache.State.Health.DiagnosticMapFailures = totals
	diagnosticCache.Unlock()
}
