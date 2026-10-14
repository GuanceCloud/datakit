// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
)

const (
	maxLatencyBucketRules = 32
	maxLatencyBuckets     = 50
)

// TracingMetricLatencyBucketRule matches one exact service and resource pair.
// Buckets are cumulative upper bounds in microseconds.
type TracingMetricLatencyBucketRule struct {
	Service  string    `toml:"service" json:"service"`
	Resource string    `toml:"resource" json:"resource"`
	Buckets  []float64 `toml:"buckets" json:"buckets"`
}

type metricRuleKey struct {
	service, resource string
}

type ruleMetrics struct {
	registry *prometheus.Registry
	hits     *prometheus.CounterVec
	errors   *prometheus.CounterVec
	latency  *prometheus.HistogramVec
}

var ruleMetricLabels = []string{
	itrace.TagService, itrace.FieldResource, itrace.TagSpanStatus,
	itrace.TagEnv, itrace.TagVersion, itrace.TagSource,
}

func validateLatencyBuckets(buckets []float64) error {
	if len(buckets) == 0 || len(buckets) > maxLatencyBuckets {
		return fmt.Errorf("bucket count must be between 1 and %d", maxLatencyBuckets)
	}
	previous := 0.0
	for _, boundary := range buckets {
		if math.IsNaN(boundary) || math.IsInf(boundary, 0) || boundary <= previous {
			return fmt.Errorf("bucket boundaries must be finite, positive, and strictly increasing")
		}
		previous = boundary
	}
	return nil
}

func newRuleMetrics(buckets []float64) *ruleMetrics {
	m := &ruleMetrics{
		registry: prometheus.NewRegistry(),
		hits:     itrace.NewTraceHits(ruleMetricLabels),
		errors:   itrace.NewTraceErrors(ruleMetricLabels),
		latency:  itrace.NewTraceLatencyWithBuckets(ruleMetricLabels, buckets),
	}
	m.registry.MustRegister(m.hits, m.errors, m.latency)
	return m
}

func (m *ruleMetrics) observe(span *DDSpan) {
	status := itrace.StatusOk
	if span.Error != 0 {
		status = itrace.StatusErr
	}
	values := []string{
		span.Service, strings.ReplaceAll(span.Resource, "\n", " "), status,
		firstMetaValue(span.Meta, "env", "dd.env"),
		firstMetaValue(span.Meta, "version", "dd.version"), inputName,
	}
	m.hits.WithLabelValues(values...).Inc()
	if span.Error != 0 {
		m.errors.WithLabelValues(values...).Inc()
	}
	m.latency.WithLabelValues(values...).Observe(float64(span.Duration) / float64(time.Microsecond))
}

func (m *ruleMetrics) reset() {
	m.hits.Reset()
	m.errors.Reset()
	m.latency.Reset()
}

func (ipt *Input) configureTracingMetrics() {
	buckets := ipt.TracingMetricLatencyBuckets
	if len(buckets) == 0 {
		buckets = itrace.DefaultTraceLatencyBuckets
	} else if err := validateLatencyBuckets(buckets); err != nil {
		log.Errorf("invalid tracing_metric_latency_buckets: %v; using default buckets", err)
		buckets = itrace.DefaultTraceLatencyBuckets
	}
	initP8SMetricsWithBuckets(labels, buckets)

	ipt.metricRules = make(map[metricRuleKey]*ruleMetrics)
	for i, rule := range ipt.TracingMetricLatencyBucketRules {
		if i >= maxLatencyBucketRules {
			log.Errorf("tracing_metric_latency_bucket_rules exceeds %d rules; ignoring the rest", maxLatencyBucketRules)
			break
		}
		if rule.Service == "" || rule.Resource == "" {
			log.Errorf("tracing_metric_latency_bucket_rules[%d] needs service and resource", i)
			continue
		}
		key := metricRuleKey{rule.Service, rule.Resource}
		if _, exists := ipt.metricRules[key]; exists {
			log.Errorf("duplicate tracing_metric_latency_bucket_rules[%d] for %q / %q; first rule wins", i, rule.Service, rule.Resource)
			continue
		}
		ruleBuckets := rule.Buckets
		if len(ruleBuckets) == 0 {
			ruleBuckets = buckets
		} else if err := validateLatencyBuckets(ruleBuckets); err != nil {
			log.Errorf("invalid tracing_metric_latency_bucket_rules[%d]: %v; ignoring rule", i, err)
			continue
		}
		ipt.metricRules[key] = newRuleMetrics(ruleBuckets)
	}

	ipt.metricKinds = make(map[string]struct{}, len(ipt.TracingMetricLatencySpanKinds))
	for _, kind := range ipt.TracingMetricLatencySpanKinds {
		if kind != "" {
			ipt.metricKinds[strings.ToLower(kind)] = struct{}{}
		}
	}
}

func (ipt *Input) traceMetricWithRules(trace DDTrace, sourceLabels []string, values []string) {
	ipt.metricMu.RLock()
	defer ipt.metricMu.RUnlock()

	if len(ipt.metricRules) == 0 {
		traceMetric(trace, sourceLabels, values)
		return
	}
	for _, span := range trace {
		if span == nil {
			continue
		}
		if rule := ipt.metricRules[metricRuleKey{span.Service, span.Resource}]; rule != nil {
			if len(ipt.metricKinds) > 0 {
				kind := strings.ToLower(firstMetaValue(span.Meta, "span.kind", "span_kind"))
				if _, ok := ipt.metricKinds[kind]; !ok {
					continue
				}
			}
			rule.observe(span)
			continue
		}
		traceMetric(DDTrace{span}, sourceLabels, values[:0])
	}
}
