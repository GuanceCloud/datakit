// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
)

func TestTracingMetricRuleTOML(t *testing.T) {
	var config struct {
		Inputs struct {
			DDTrace []Input `toml:"ddtrace"`
		} `toml:"inputs"`
	}
	const sample = `
[[inputs.ddtrace]]
tracing_metric_enable = true
tracing_metric_latency_buckets = [100000, 1200000]
tracing_metric_latency_span_kinds = ["server"]
[[inputs.ddtrace.tracing_metric_latency_bucket_rules]]
service = "checkout"
resource = "GET /pay"
buckets = [100000, 1800000]
`
	if _, err := toml.Decode(sample, &config); err != nil {
		t.Fatal(err)
	}
	if len(config.Inputs.DDTrace) != 1 || len(config.Inputs.DDTrace[0].TracingMetricLatencyBucketRules) != 1 {
		t.Fatalf("rules not decoded: %+v", config.Inputs.DDTrace)
	}
	rule := config.Inputs.DDTrace[0].TracingMetricLatencyBucketRules[0]
	if rule.Service != "checkout" || rule.Resource != "GET /pay" || rule.Buckets[1] != 1800000 {
		t.Errorf("decoded rule = %+v", rule)
	}
}

func TestSampleConfigRuleAndQPS(t *testing.T) {
	// Activate the two examples together so a misplaced rule table cannot capture QPS settings.
	active := strings.NewReplacer(
		"  # tracing_metric_qps_enable = false", "  tracing_metric_qps_enable = true",
		"  # tracing_metric_interval = \"60s\"", "  tracing_metric_interval = \"1s\"",
		"  # [[inputs.ddtrace.tracing_metric_latency_bucket_rules]]", "  [[inputs.ddtrace.tracing_metric_latency_bucket_rules]]",
		"  #   service = \"checkout\"", "    service = \"checkout\"",
		"  #   resource = \"GET /pay\"", "    resource = \"GET /pay\"",
		"  #   buckets = [100000, 1200000, 1800000, 3000000, 5000000]", "    buckets = [100000, 1200000, 1800000, 3000000, 5000000]",
	).Replace(sampleConfig)
	var config struct {
		Inputs struct {
			DDTrace []Input `toml:"ddtrace"`
		} `toml:"inputs"`
	}
	if _, err := toml.Decode(active, &config); err != nil {
		t.Fatal(err)
	}
	if len(config.Inputs.DDTrace) != 1 {
		t.Fatalf("decoded %d ddtrace inputs, want 1", len(config.Inputs.DDTrace))
	}
	input := &config.Inputs.DDTrace[0]
	if !input.TracingMetricQPSEnable || input.TracingMetricInterval.Duration != time.Second ||
		len(input.TracingMetricLatencyBucketRules) != 1 {
		t.Errorf("metric settings lost in sample config: qps=%t, interval=%s, rules=%d",
			input.TracingMetricQPSEnable, input.TracingMetricInterval.Duration, len(input.TracingMetricLatencyBucketRules))
	}
}

func TestValidateLatencyBuckets(t *testing.T) {
	for _, buckets := range [][]float64{
		nil, {0}, {-1}, {100, 100}, {200, 100}, {1, math.NaN()}, {1, math.Inf(1)}, make([]float64, maxLatencyBuckets+1),
	} {
		if err := validateLatencyBuckets(buckets); err == nil {
			t.Errorf("accepted invalid buckets %v", buckets)
		}
	}
	if err := validateLatencyBuckets([]float64{100000, 1200000, 1800000, 3000000}); err != nil {
		t.Fatal(err)
	}
}

func TestTracingMetricBucketRules(t *testing.T) {
	oldReg, oldHits, oldHitsByStatus, oldLabels := reg, traceHits, TraceHitsByHTTPStatus, labels
	oldLatency, oldErrors, oldErrorsByStatus, oldApdex := traceLatency, traceErrors, traceErrorsByHTTPStatus, traceApdex
	t.Cleanup(func() {
		reg, traceHits, TraceHitsByHTTPStatus, labels = oldReg, oldHits, oldHitsByStatus, oldLabels
		traceLatency, traceErrors, traceErrorsByHTTPStatus, traceApdex = oldLatency, oldErrors, oldErrorsByStatus, oldApdex
	})
	reg = prometheus.NewRegistry()
	labels = itrace.DelLabels(itrace.AddLabels(itrace.DefaultLabelNames, nil), []string{"resource", "operation"})
	ipt := &Input{
		TracingMetricLatencyBuckets: []float64{100000, 1000000},
		TracingMetricLatencyBucketRules: []TracingMetricLatencyBucketRule{
			{Service: "checkout", Resource: "GET /pay", Buckets: []float64{100000, 1200000}},
			{Service: "checkout", Resource: "GET /pay", Buckets: []float64{200000}},
		},
		TracingMetricLatencySpanKinds: []string{"server"},
	}
	ipt.configureTracingMetrics()
	ipt.traceMetricWithRules(DDTrace{
		{Service: "checkout", Resource: "GET /pay", Duration: int64(800 * time.Millisecond), Meta: map[string]string{"span.kind": "server"}},
		{Service: "checkout", Resource: "GET /pay", Duration: int64(2 * time.Second), Error: 1, Meta: map[string]string{"span.kind": "server"}},
		{Service: "checkout", Resource: "GET /pay", Duration: int64(100 * time.Millisecond), Meta: map[string]string{"span.kind": "client"}},
		{Service: "checkout", Resource: "GET /other", Duration: int64(800 * time.Millisecond), Meta: map[string]string{"span.kind": "server"}},
		{Service: "checkout", Resource: "GET /other", Duration: int64(800 * time.Millisecond), Meta: map[string]string{"span.kind": "client"}},
		{Service: "checkout", Resource: "GET /other", Duration: int64(800 * time.Millisecond)},
	}, labels, nil)

	key := metricRuleKey{"checkout", "GET /pay"}
	rule := ipt.metricRules[key]
	if rule == nil || len(ipt.metricRules) != 1 {
		t.Fatalf("expected first exact-match rule only, got %d", len(ipt.metricRules))
	}
	families, err := rule.registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var latency *dto.Histogram
	for _, family := range families {
		switch family.GetName() {
		case "hits":
			var total float64
			for _, metric := range family.Metric {
				total += metric.GetCounter().GetValue()
				assertRuleLabels(t, metric)
			}
			if total != 2 {
				t.Errorf("rule hits = %v, want 2", total)
			}
		case "errors":
			if len(family.Metric) != 1 || family.Metric[0].GetCounter().GetValue() != 1 {
				t.Errorf("rule errors = %v, want 1", family.Metric)
			}
		case "latency":
			for _, metric := range family.Metric {
				assertRuleLabels(t, metric)
				if labelValue(metric, "status") == "ok" {
					latency = metric.GetHistogram()
				}
			}
		}
	}
	if latency == nil || latency.GetSampleCount() != 1 || latency.GetBucket()[1].GetUpperBound() != 1200000 || latency.GetBucket()[1].GetCumulativeCount() != 1 {
		t.Errorf("good latency histogram = %v", latency)
	}
	var infinityBuckets, goodCount int
	for _, pt := range itrace.GatherPoints(rule.registry, nil) {
		if pt.GetTag("le") == "+Inf" {
			infinityBuckets++
		}
		if pt.GetTag("status") == "ok" && pt.Get("latency_count") != nil {
			goodCount++
		}
	}
	if infinityBuckets != 2 || goodCount != 1 {
		t.Errorf("reported infinity buckets = %d, good count series = %d", infinityBuckets, goodCount)
	}
	defaultFamilies, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var defaultHits float64
	var defaultLatencyCount uint64
	for _, family := range defaultFamilies {
		for _, metric := range family.Metric {
			switch family.GetName() {
			case "hits":
				defaultHits += metric.GetCounter().GetValue()
			case "latency":
				defaultLatencyCount += metric.GetHistogram().GetSampleCount()
			}
		}
	}
	if defaultHits != 3 || defaultLatencyCount != 3 {
		t.Errorf("unmatched hits/latency_count = %v/%d, want 3/3", defaultHits, defaultLatencyCount)
	}
}

func assertRuleLabels(t *testing.T, metric *dto.Metric) {
	t.Helper()
	if labelValue(metric, "service") != "checkout" || labelValue(metric, "resource") != "GET /pay" || labelValue(metric, "status") == "" {
		t.Errorf("rule metric lacks interface/error labels: %v", metric.Label)
	}
}

func labelValue(metric *dto.Metric, name string) string {
	for _, label := range metric.Label {
		if label.GetName() == name {
			return label.GetValue()
		}
	}
	return ""
}
