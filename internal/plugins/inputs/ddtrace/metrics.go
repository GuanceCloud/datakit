// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"github.com/GuanceCloud/cliutils/metrics"
	p8s "github.com/prometheus/client_golang/prometheus"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

var (
	droppedTraces,
	truncatedTraceSpans *p8s.CounterVec
	traceSpans                    *p8s.SummaryVec
	proxyTelemetryBody            *p8s.SummaryVec
	samplingPriorityTraceDecision *p8s.CounterVec
	samplingPrioritySpanDecision  *p8s.CounterVec
	droppedQPSSpans               *p8s.CounterVec
	clientStatsRequests           *p8s.CounterVec
	clientStatsBuckets            p8s.Counter
	clientStatsEntries            p8s.Counter
	clientStatsDuration           p8s.Histogram
)

func metricsSetup() {
	truncatedTraceSpans = p8s.NewCounterVec(
		p8s.CounterOpts{
			Namespace: "datakit",
			Subsystem: "input_ddtrace",
			Name:      "truncated_spans_total",
			Help:      "Truncated trace spans",
		},
		[]string{"input"},
	)

	droppedTraces = p8s.NewCounterVec(
		p8s.CounterOpts{
			Namespace: "datakit",
			Subsystem: "input_ddtrace",
			Name:      "dropped_trace_total",
			Help:      "Dropped illegal traces",
		},
		[]string{"url"},
	)

	traceSpans = p8s.NewSummaryVec(
		p8s.SummaryOpts{
			Namespace:  "datakit",
			Subsystem:  "input_ddtrace",
			Name:       "trace_spans",
			Help:       "Trace spans(include truncated spans)",
			Objectives: datakit.P8sStandardObjectives,
		},
		[]string{"input"},
	)
	proxyTelemetryBody = p8s.NewSummaryVec(
		p8s.SummaryOpts{
			Namespace:  "datakit",
			Subsystem:  "input_ddtrace",
			Name:       "proxy_body",
			Help:       "Body length of DDTrace route `/telemetry/proxy/api/v2/apmtelemetry` data",
			Objectives: datakit.P8sStandardObjectives,
		},
		[]string{"service"},
	)

	samplingPriorityTraceDecision = p8s.NewCounterVec(
		p8s.CounterOpts{
			Namespace: "datakit",
			Subsystem: "input_ddtrace",
			Name:      "sampling_priority_trace_total",
			Help:      "DDTrace trace decisions caused by rejected sampling priorities",
		},
		[]string{"priority", "action", "service"},
	)

	samplingPrioritySpanDecision = p8s.NewCounterVec(
		p8s.CounterOpts{
			Namespace: "datakit",
			Subsystem: "input_ddtrace",
			Name:      "sampling_priority_span_total",
			Help:      "DDTrace span decisions caused by rejected sampling priorities",
		},
		[]string{"priority", "action", "service"},
	)

	droppedQPSSpans = p8s.NewCounterVec(
		p8s.CounterOpts{
			Namespace: "datakit",
			Subsystem: "input_ddtrace",
			Name:      "qps_dropped_spans_total",
			Help:      "DDTrace QPS spans dropped to keep pending aggregation memory bounded",
		},
		[]string{"reason"},
	)

	clientStatsRequests = p8s.NewCounterVec(p8s.CounterOpts{
		Namespace: "datakit", Subsystem: "input_ddtrace", Name: "client_stats_requests_total",
		Help: "Client stats POST requests by outcome",
	}, []string{"outcome"})
	clientStatsBuckets = p8s.NewCounter(p8s.CounterOpts{
		Namespace: "datakit", Subsystem: "input_ddtrace", Name: "client_stats_buckets_total",
		Help: "Client stats buckets accepted",
	})
	clientStatsEntries = p8s.NewCounter(p8s.CounterOpts{
		Namespace: "datakit", Subsystem: "input_ddtrace", Name: "client_stats_entries_total",
		Help: "Client stats aggregate entries accepted",
	})
	clientStatsDuration = p8s.NewHistogram(p8s.HistogramOpts{
		Namespace: "datakit", Subsystem: "input_ddtrace", Name: "client_stats_processing_seconds",
		Help: "Client stats POST processing duration",
	})
}

// nolint: gochecknoinits
func init() {
	metricsSetup()

	metrics.MustRegister(
		truncatedTraceSpans,
		droppedTraces,
		traceSpans,
		proxyTelemetryBody,
		samplingPriorityTraceDecision,
		samplingPrioritySpanDecision,
		droppedQPSSpans,
		clientStatsRequests,
		clientStatsBuckets,
		clientStatsEntries,
		clientStatsDuration,
	)
}
