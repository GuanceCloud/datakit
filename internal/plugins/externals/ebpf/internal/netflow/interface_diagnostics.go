//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/networkdiag"
)

// /proc/net/dev is namespace scoped. Device errors and drops can overlap, so
// expose each counter rather than summing them as a packet loss estimate.
func parseInterfaceCounters(raw string) map[string]map[string]uint64 {
	out := map[string]map[string]uint64{}
	for _, line := range strings.Split(raw, "\n") {
		name, rest, ok := strings.Cut(line, ":")
		f := strings.Fields(rest)
		name = strings.TrimSpace(name)
		if !ok || name == "" || len(name) > 15 || len(f) != 16 {
			continue
		}
		counts := map[string]uint64{}
		for _, item := range []struct {
			name  string
			index int
		}{
			{"rx_errors", 2}, {"rx_dropped", 3}, {"tx_errors", 10}, {"tx_dropped", 11},
		} {
			if n, err := strconv.ParseUint(f[item.index], 10, 64); err == nil {
				counts[item.name] = n
			}
		}
		if len(counts) == 4 {
			out[name] = counts
		}
	}
	return out
}

func (tracer *NetFlowTracer) observeInterfaces(ns string, raw string, at time.Time, result *NetworkEvidence) {
	counts := parseInterfaceCounters(raw)
	if len(counts) == 0 {
		return
	}
	result.InterfaceNamespacesSampled++
	result.InterfacesExpected += len(counts)
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, iface := range names[:min(32, len(names))] {
		result.InterfacesSampled++
		if tracer.diagnostics == nil {
			continue
		}
		for counter, value := range counts[iface] {
			delta := tracer.diagnostics.InterfaceCounter(ns, iface, counter, value, at)
			if delta == 0 {
				continue
			}
			tracer.diagnostics.Observe(networkdiag.Observation{Entity: networkdiag.Entity{Scope: "interface", NetNS: ns, Interface: iface}, Type: "interface_error", Level: "warn", Count: delta,
				Sample: networkdiag.Sample{AtNS: at.UnixNano(), Stage: "network_device", Detail: counter + " increment; device/driver scoped, no per-connection or path attribution"}})
		}
	}
}
