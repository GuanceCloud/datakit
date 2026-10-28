// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package exporter

import "github.com/prometheus/client_golang/prometheus"

var eDiagnosticMapFailures = prometheus.NewCounterVec(prometheus.CounterOpts{
	Namespace: "dkebpf", Subsystem: "exporter", Name: "diagnostic_map_update_failures_total",
	Help: "Failed network diagnostic map updates by bounded map and errno class",
}, []string{"map", "reason"})

func AddDiagnosticMapFailures(name, reason string, count uint64) {
	if count > 0 {
		eDiagnosticMapFailures.WithLabelValues(name, reason).Add(float64(count))
	}
}
