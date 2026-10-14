// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
)

func TestGatherMetricsRetainsSpansObservedDuringFeed(t *testing.T) {
	oldReg, oldLabels := reg, labels
	oldHits, oldHitsByStatus, oldLatency := traceHits, TraceHitsByHTTPStatus, traceLatency
	oldErrors, oldErrorsByStatus, oldApdex := traceErrors, traceErrorsByHTTPStatus, traceApdex
	t.Cleanup(func() {
		reg, labels = oldReg, oldLabels
		traceHits, TraceHitsByHTTPStatus, traceLatency = oldHits, oldHitsByStatus, oldLatency
		traceErrors, traceErrorsByHTTPStatus, traceApdex = oldErrors, oldErrorsByStatus, oldApdex
	})
	reg = prometheus.NewRegistry()
	labels = []string{itrace.TagService, itrace.TagSpanStatus}

	feeder := &blockingQPSFeeder{
		MockedFeeder: dkio.NewMockedFeeder(),
		entered:      make(chan struct{}),
		release:      make(chan struct{}),
	}
	defer func() {
		select {
		case <-feeder.release:
		default:
			close(feeder.release)
		}
	}()
	ipt := &Input{
		feeder:              feeder,
		TracingMetricEnable: true,
		TracingMetricLatencyBucketRules: []TracingMetricLatencyBucketRule{
			{Service: "svc", Resource: "GET /pay", Buckets: []float64{1000000}},
		},
	}
	ipt.configureTracingMetrics()
	observe := func() {
		ipt.traceMetricWithRules(DDTrace{
			{Service: "svc", Resource: "GET /pay", Duration: int64(time.Millisecond)},
			{Service: "svc", Resource: "GET /other", Duration: int64(time.Millisecond)},
		}, labels, nil)
	}
	observe()
	done := make(chan struct{})
	go func() {
		ipt.gatherMetrics()
		close(done)
	}()
	select {
	case <-feeder.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("Feed was not entered")
	}

	observed := make(chan struct{})
	go func() {
		observe()
		close(observed)
	}()
	select {
	case <-observed:
	case <-time.After(2 * time.Second):
		t.Fatal("span observation blocked by Feed")
	}
	close(feeder.release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("gatherMetrics did not return")
	}

	for name, registry := range map[string]*prometheus.Registry{
		"default": reg,
		"rule":    ipt.metricRules[metricRuleKey{"svc", "GET /pay"}].registry,
	} {
		families, err := registry.Gather()
		if err != nil {
			t.Fatal(err)
		}
		var hits float64
		var latencyCount uint64
		for _, family := range families {
			for _, metric := range family.Metric {
				switch family.GetName() {
				case "hits":
					hits += metric.GetCounter().GetValue()
				case "latency":
					latencyCount += metric.GetHistogram().GetSampleCount()
				}
			}
		}
		if hits != 1 || latencyCount != 1 {
			t.Errorf("%s next-window hits/latency_count = %v/%d, want 1/1", name, hits, latencyCount)
		}
	}
}
