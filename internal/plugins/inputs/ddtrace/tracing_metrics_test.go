// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"

	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
)

func Test_initP8SMetrics(t *testing.T) {
	labels = itrace.DefaultLabelNames
	initP8SMetrics(labels)

	pts := make([]*point.Point, 0)
	for i := 0; i < 10; i++ {
		var kvs point.KVs
		kvs = kvs.AddTag("service", "test").
			AddTag("source", "ddtrace").
			AddTag("operation", "name").
			AddTag("span_type", "span_type").
			AddTag("env", "prod").
			AddTag("version", "v1.0.0").
			AddTag("status", "ok").
			AddTag("host", "localhost").
			Add("resource", "selece * from db").
			Add("message", "xxxxxxxxxxxxxxxxxxxxxxxxxxxxx").
			Add("duration", 1000*i)
		if i == 0 {
			kvs = kvs.Del("duration").Add("duration", 60000000*60) // 1 hour
			pt := point.NewPoint(inputName, kvs, point.DefaultLoggingOptions()...)
			pts = append(pts, pt)
		}

		for _, pt := range pts {
			spanMetrics(pt, labels, []string{})
		}

		time.Sleep(time.Millisecond)

		metricPts := itrace.GatherPoints(reg, map[string]string{})

		t.Logf("pts len = %d", len(metricPts))
		for _, pt := range metricPts {
			assert.NotEmpty(t, pt.GetTag(itrace.TagService))
			assert.NotEmpty(t, pt.GetTag(itrace.TagEnv))
			assert.NotEmpty(t, pt.GetTag(itrace.TagVersion))
			assert.NotEmpty(t, pt.GetTag(itrace.FieldResource))
		}
	}
}

func TestTraceMetricDurationUnit(t *testing.T) {
	oldReg, oldHits, oldHitsByStatus := reg, traceHits, TraceHitsByHTTPStatus
	oldLatency, oldErrors, oldErrorsByStatus, oldApdex := traceLatency, traceErrors, traceErrorsByHTTPStatus, traceApdex
	t.Cleanup(func() {
		reg, traceHits, TraceHitsByHTTPStatus = oldReg, oldHits, oldHitsByStatus
		traceLatency, traceErrors, traceErrorsByHTTPStatus, traceApdex = oldLatency, oldErrors, oldErrorsByStatus, oldApdex
	})

	reg = prometheus.NewRegistry()
	metricLabels := []string{itrace.TagService, itrace.TagHttpStatusCode}
	initP8SMetrics(metricLabels)
	traceMetric(DDTrace{
		{Service: "checkout", Resource: "/", Duration: int64(500 * time.Millisecond), Meta: map[string]string{"http.status_code": "200"}},
		{Service: "checkout", Resource: "/", Duration: int64(3 * time.Second), Meta: map[string]string{"http.status_code": "200"}},
		{Service: "checkout", Resource: "/", Duration: int64(9 * time.Second), Meta: map[string]string{"http.status_code": "200"}},
	}, metricLabels, nil)

	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var latency, apdex *dto.Histogram
	for _, family := range families {
		switch family.GetName() {
		case "latency":
			latency = family.Metric[0].GetHistogram()
		case "apdex":
			apdex = family.Metric[0].GetHistogram()
		}
	}
	if latency == nil || apdex == nil {
		t.Fatalf("missing histograms: latency=%v apdex=%v", latency, apdex)
	}
	if got, want := latency.GetSampleSum(), float64(12500000); got != want {
		t.Errorf("latency sum = %v, want %v microseconds", got, want)
	}
	for _, tc := range []struct {
		name      string
		histogram *dto.Histogram
		bound     float64
		want      uint64
	}{
		{name: "latency", histogram: latency, bound: 500000, want: 1},
		{name: "apdex satisfied", histogram: apdex, bound: 2000000, want: 1},
		{name: "apdex tolerated", histogram: apdex, bound: 8000000, want: 2},
	} {
		found := false
		for _, bucket := range tc.histogram.GetBucket() {
			if bucket.GetUpperBound() == tc.bound {
				found = true
				if got := bucket.GetCumulativeCount(); got != tc.want {
					t.Errorf("%s bucket le=%v count = %d, want %d", tc.name, tc.bound, got, tc.want)
				}
			}
		}
		if !found {
			t.Errorf("%s bucket le=%v missing", tc.name, tc.bound)
		}
	}
}

func TestTraceMetricHTTPClassification(t *testing.T) {
	tests := []struct {
		name     string
		meta     map[string]string
		wantHTTP bool
	}{
		{name: "non HTTP", meta: map[string]string{"env": "test"}},
		{name: "HTTP dotted status", meta: map[string]string{"env": "test", "http.status_code": "200"}, wantHTTP: true},
		{name: "HTTP underscored status", meta: map[string]string{"env": "test", "http_status_code": "200"}, wantHTTP: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			oldReg, oldHits, oldHitsByStatus := reg, traceHits, TraceHitsByHTTPStatus
			oldLatency, oldErrors, oldErrorsByStatus, oldApdex := traceLatency, traceErrors, traceErrorsByHTTPStatus, traceApdex
			t.Cleanup(func() {
				reg, traceHits, TraceHitsByHTTPStatus = oldReg, oldHits, oldHitsByStatus
				traceLatency, traceErrors, traceErrorsByHTTPStatus, traceApdex = oldLatency, oldErrors, oldErrorsByStatus, oldApdex
			})

			reg = prometheus.NewRegistry()
			metricLabels := []string{itrace.TagService, itrace.TagEnv}
			initP8SMetrics(metricLabels)
			traceMetric(DDTrace{{Service: "svc", Resource: "resource", Meta: tc.meta}}, metricLabels, nil)

			families, err := reg.Gather()
			if err != nil {
				t.Fatal(err)
			}
			found := make(map[string]bool, len(families))
			for _, family := range families {
				found[family.GetName()] = len(family.Metric) > 0
			}
			for _, name := range []string{"hits", "latency"} {
				if !found[name] {
					t.Errorf("missing general metric %q", name)
				}
			}
			for _, name := range []string{"hits_by_http_status", "apdex"} {
				if found[name] != tc.wantHTTP {
					t.Errorf("metric %q present = %v, want %v", name, found[name], tc.wantHTTP)
				}
			}
		})
	}
}
