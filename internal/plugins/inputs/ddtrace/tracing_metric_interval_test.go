// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
)

func TestTracingMetricIntervals(t *testing.T) {
	for _, tc := range []struct {
		name        string
		configured  time.Duration
		wantCollect time.Duration
		wantReport  time.Duration
	}{
		{name: "default", wantCollect: time.Minute, wantReport: time.Minute},
		{name: "one second", configured: time.Second, wantCollect: time.Second, wantReport: 10 * time.Second},
		{name: "nine seconds", configured: 9 * time.Second, wantCollect: 9 * time.Second, wantReport: 10 * time.Second},
		{name: "ten seconds", configured: 10 * time.Second, wantCollect: 10 * time.Second, wantReport: 10 * time.Second},
		{name: "thirty seconds", configured: 30 * time.Second, wantCollect: 30 * time.Second, wantReport: 30 * time.Second},
		{name: "sixty seconds", configured: time.Minute, wantCollect: time.Minute, wantReport: time.Minute},
		{name: "below minimum", configured: 500 * time.Millisecond, wantCollect: time.Minute, wantReport: time.Minute},
		{name: "above maximum", configured: 61 * time.Second, wantCollect: time.Minute, wantReport: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ipt := &Input{}
			ipt.TracingMetricInterval.Duration = tc.configured
			collect, report := ipt.metricIntervals()
			assert.Equal(t, tc.wantCollect, collect)
			assert.Equal(t, tc.wantReport, report)
		})
	}
}

func TestTracingMetricIntervalConfig(t *testing.T) {
	ipt := defaultInput()
	require.Equal(t, time.Minute, ipt.TracingMetricInterval.Duration)

	var config struct {
		Inputs struct {
			DDTrace []Input `toml:"ddtrace"`
		} `toml:"inputs"`
	}
	_, err := toml.Decode("[[inputs.ddtrace]]\ntracing_metric_interval = \"30s\"\n", &config)
	require.NoError(t, err)
	require.Len(t, config.Inputs.DDTrace, 1)
	assert.Equal(t, 30*time.Second, config.Inputs.DDTrace[0].TracingMetricInterval.Duration)

	ipt.ReadEnv(map[string]string{"ENV_INPUT_DDTRACE_TRACING_METRIC_INTERVAL": "1s"})
	assert.Equal(t, time.Second, ipt.TracingMetricInterval.Duration)
	ipt.ReadEnv(map[string]string{"ENV_INPUT_DDTRACE_TRACING_METRIC_INTERVAL": "invalid"})
	assert.Equal(t, time.Second, ipt.TracingMetricInterval.Duration)
}

func TestTracingMetricWindowsWaitForReport(t *testing.T) {
	oldReg, oldHits, oldHitsByStatus := reg, traceHits, TraceHitsByHTTPStatus
	oldLatency, oldErrors, oldErrorsByStatus, oldApdex := traceLatency, traceErrors, traceErrorsByHTTPStatus, traceApdex
	t.Cleanup(func() {
		reg, traceHits, TraceHitsByHTTPStatus = oldReg, oldHits, oldHitsByStatus
		traceLatency, traceErrors, traceErrorsByHTTPStatus, traceApdex = oldLatency, oldErrors, oldErrorsByStatus, oldApdex
	})

	reg = prometheus.NewRegistry()
	initP8SMetrics([]string{itrace.TagService})
	feeder := dkio.NewMockedFeeder()
	ipt := &Input{TracingMetricEnable: true, feeder: feeder}
	base := time.Unix(1_700_000_000, 0)

	traceHits.WithLabelValues("svc").Inc()
	first := ipt.collectMetricPoints(base.Add(time.Second))
	traceHits.WithLabelValues("svc").Add(2)
	second := ipt.collectMetricPoints(base.Add(2 * time.Second))
	_, err := feeder.AnyPoints(10 * time.Millisecond)
	require.ErrorIs(t, err, dkio.ErrTimeout)

	ipt.reportMetrics(append(first, second...), base.Add(10*time.Second))
	points, err := feeder.AnyPoints(time.Second)
	require.NoError(t, err)
	require.Len(t, points, 2)
	assert.Equal(t, base.Add(time.Second), points[0].Time())
	assert.Equal(t, float64(1), points[0].Get("hits"))
	assert.Equal(t, base.Add(2*time.Second), points[1].Time())
	assert.Equal(t, float64(2), points[1].Get("hits"))
}
