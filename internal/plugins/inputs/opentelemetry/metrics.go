// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"github.com/GuanceCloud/cliutils/metrics"
	"github.com/prometheus/client_golang/prometheus"
)

var otelMetricPoints = prometheus.NewSummaryVec(
	prometheus.SummaryOpts{
		Namespace: "datakit",
		Subsystem: "input_opentelemetry",
		Name:      "metric_points",
		Help:      "Input OpenTelemetry collected metric points on single HTTP/gRPC request",
		Objectives: map[float64]float64{
			0.5:  0.05,
			0.9:  0.01,
			0.99: 0.001,
		},
	},
	[]string{
		"type",
	},
)

var (
	securityContextRecords = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "datakit",
			Subsystem: "input_opentelemetry",
			Name:      "beacon_security_records_total",
			Help:      "Beacon security OTLP log records by source and processing result.",
		},
		[]string{"source", "result"},
	)
	securityContextCacheEvents = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "datakit",
			Subsystem: "input_opentelemetry",
			Name:      "beacon_security_cache_events_total",
			Help:      "Beacon security cache lifecycle events.",
		},
		[]string{"action"},
	)
	securityContextCacheEntries = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "datakit",
			Subsystem: "input_opentelemetry",
			Name:      "beacon_security_cache_entries",
			Help:      "Current Beacon security cache entries.",
		},
		[]string{"type"},
	)
	securityContextCacheBytes = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "datakit",
			Subsystem: "input_opentelemetry",
			Name:      "beacon_security_cache_bytes",
			Help:      "Current approximate Beacon security cache size in bytes.",
		},
		[]string{"type"},
	)
	securityContextPoints = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "datakit",
			Subsystem: "input_opentelemetry",
			Name:      "beacon_security_points_total",
			Help:      "Beacon security points by category and delivery result.",
		},
		[]string{"category", "result"},
	)
	securityContextRejectedRecords = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "datakit",
			Subsystem: "input_opentelemetry",
			Name:      "beacon_security_rejected_log_records_total",
			Help:      "Rejected Beacon security OTLP log records by source and reason.",
		},
		[]string{"source", "reason"},
	)
)

func Metrics() []prometheus.Collector {
	return []prometheus.Collector{
		otelMetricPoints,
		securityContextRecords,
		securityContextCacheEvents,
		securityContextCacheEntries,
		securityContextCacheBytes,
		securityContextPoints,
		securityContextRejectedRecords,
	}
}

func doRegister() {
	metrics.MustRegister(
		otelMetricPoints,
		securityContextRecords,
		securityContextCacheEvents,
		securityContextCacheEntries,
		securityContextCacheBytes,
		securityContextPoints,
		securityContextRejectedRecords,
	)
}

// nolint:gochecknoinits
func init() {
	doRegister()
}
