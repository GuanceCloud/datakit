// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package ddtrace handle DDTrace APM traces.
package ddtrace

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/storage"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/workerpool"
)

func loadEnvs() map[string]string {
	envs := make(map[string]string)
	for _, env := range os.Environ() {
		ss := strings.Split(env, "=")
		if len(ss) == 2 {
			envs[ss[0]] = ss[1]
		}
	}

	return envs
}

func TestReadEnv(t *testing.T) {
	cases := []struct {
		name     string
		envs     map[string]string
		expected *Input
	}{
		{
			name: "dd_env_tc_1",
			envs: map[string]string{
				"ENV_INPUT_DDTRACE_ENDPOINTS":                           `["/v0.3/traces", "/v0.4/traces", "/v0.5/traces"]`,
				"ENV_INPUT_DDTRACE_CUSTOMER_TAGS":                       `["block1", "block2"]`,
				"ENV_INPUT_DDTRACE_COMPATIBLE_OTEL":                     `false`,
				"ENV_INPUT_DDTRACE_KEEP_RARE_RESOURCE":                  `true`,
				"ENV_INPUT_DDTRACE_OMIT_ERR_STATUS":                     `["404", "403", "400"]`,
				"ENV_INPUT_DDTRACE_CLOSE_RESOURCE":                      `{"service1":["resource1"], "service2":["resource2"], "service3":["resource3"]}`,
				"ENV_INPUT_DDTRACE_SAMPLER":                             `0.3`,
				"ENV_INPUT_DDTRACE_TAGS":                                `{"k1":"v1", "k2":"v2", "k3":"v3"}`,
				"ENV_INPUT_DDTRACE_THREADS":                             `{"buffer":1000, "threads":100}`,
				"ENV_INPUT_DDTRACE_STORAGE":                             `{"storage":"./ddtrace_storage", "capacity": 5120}`,
				"ENV_INPUT_DDTRACE_MAX_SPANS":                           `10`,
				"ENV_INPUT_DDTRACE_MAX_BODY_MB":                         `11`,
				"ENV_INPUT_DDTRACE_SAMPLING_PRIORITY_DROP_EXCLUDES":     `[0, -1, 0, 2]`,
				"ENV_INPUT_DDTRACE_TRACING_METRIC_LATENCY_BUCKETS":      `[100000, 1200000]`,
				"ENV_INPUT_DDTRACE_TRACING_METRIC_LATENCY_BUCKET_RULES": `[{"service":"checkout","resource":"GET /pay","buckets":[100000,1200000]}]`,
				"ENV_INPUT_DDTRACE_TRACING_METRIC_LATENCY_SPAN_KINDS":   `["server"]`,
				"ENV_INPUT_DDTRACE_TRACING_METRIC_QPS_ENABLE":           `true`,
				"ENV_INPUT_DDTRACE_TRACING_METRIC_QPS_TAGS":             `["service", "http_method"]`,
				"ENV_INPUT_DDTRACE_TRACING_METRIC_QPS_MAX_SERIES":       `123`,
			},
			expected: &Input{
				Endpoints:                       []string{"/v0.3/traces", "/v0.4/traces", "/v0.5/traces"},
				CustomerTags:                    []string{"block1", "block2"},
				KeepRareResource:                true,
				CompatibleOTEL:                  false,
				OmitErrStatus:                   []string{"404", "403", "400"},
				CloseResource:                   map[string][]string{"service1": {"resource1"}, "service2": {"resource2"}, "service3": {"resource3"}},
				Sampler:                         &trace.Sampler{SamplingRateGlobal: 0.3},
				Tags:                            map[string]string{"k1": "v1", "k2": "v2", "k3": "v3"},
				WPConfig:                        &workerpool.WorkerPoolConfig{Buffer: 1000, Threads: 100},
				LocalCacheConfig:                &storage.StorageConfig{Path: "./ddtrace_storage", Capacity: 5120},
				TraceMaxSpans:                   10,
				MaxTraceBodyMB:                  11,
				SamplingPriorityDropExcludes:    []int{0, -1},
				TracingMetricLatencyBuckets:     []float64{100000, 1200000},
				TracingMetricLatencyBucketRules: []TracingMetricLatencyBucketRule{{Service: "checkout", Resource: "GET /pay", Buckets: []float64{100000, 1200000}}},
				TracingMetricLatencySpanKinds:   []string{"server"},
				TracingMetricQPSEnable:          true,
				TracingMetricQPSTags:            []string{"service", "http_method"},
				TracingMetricQPSMaxSeries:       123,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// set env values
			for k, v := range tc.envs {
				assert.NoError(t, os.Setenv(k, v))
			}
			// call ddtrace.Input.ReadEnv
			ipt := &Input{}
			ipt.ReadEnv(loadEnvs())
			// compare
			assert.Equal(t, tc.expected, ipt, "test case: %s, expected: %v, actual: %v", tc.expected, ipt)
			// clear env values
			t.Cleanup(func() {
				for k := range tc.envs {
					assert.NoError(t, os.Unsetenv(k))
				}
			})
		})
	}
}

func TestQPSEnvDocNames(t *testing.T) {
	ipt := &Input{}
	want := map[string]string{
		"TracingMetricInterval":           "ENV_INPUT_DDTRACE_TRACING_METRIC_INTERVAL",
		"TracingMetricLatencyBuckets":     "ENV_INPUT_DDTRACE_TRACING_METRIC_LATENCY_BUCKETS",
		"TracingMetricLatencyBucketRules": "ENV_INPUT_DDTRACE_TRACING_METRIC_LATENCY_BUCKET_RULES",
		"TracingMetricLatencySpanKinds":   "ENV_INPUT_DDTRACE_TRACING_METRIC_LATENCY_SPAN_KINDS",
		"TracingMetricQPSEnable":          "ENV_INPUT_DDTRACE_TRACING_METRIC_QPS_ENABLE",
		"TracingMetricQPSTags":            "ENV_INPUT_DDTRACE_TRACING_METRIC_QPS_TAGS",
		"TracingMetricQPSMaxSeries":       "ENV_INPUT_DDTRACE_TRACING_METRIC_QPS_MAX_SERIES",
		"TraceMaxSpans":                   "ENV_INPUT_DDTRACE_MAX_SPANS",
		"MaxTraceBodyMB":                  "ENV_INPUT_DDTRACE_MAX_BODY_MB",
	}

	for _, info := range ipt.GetENVDoc() {
		if envName, ok := want[info.FieldName]; ok {
			assert.Equal(t, envName, info.ENVName)
			delete(want, info.FieldName)
		}
	}
	assert.Empty(t, want)
}
