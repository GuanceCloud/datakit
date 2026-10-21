// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package trace

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomTagsDDTraceMetricFields(t *testing.T) {
	publicTags := map[string]string{"builtin.metric": "builtin_metric"}
	customTags := NewCustomTags(
		[]string{"custom.metric", `reg:^business\.`},
		publicTags,
	)

	metrics, kvs := customTags.DDTraceMetricFields(map[string]float64{
		"custom.metric":    1,
		"business.latency": 2,
		"builtin.metric":   3,
		"other.metric":     4,
	}, nil)

	customMetric := kvs.Get("custom_metric")
	require.NotNil(t, customMetric)
	assert.Equal(t, float64(1), customMetric.Raw())
	businessLatency := kvs.Get("business_latency")
	require.NotNil(t, businessLatency)
	assert.Equal(t, float64(2), businessLatency.Raw())
	assert.Equal(t, map[string]float64{
		"builtin.metric": 3,
		"other.metric":   4,
	}, metrics)
}

func TestNewCustomTagsDoesNotOverridePublicAliases(t *testing.T) {
	publicTags := map[string]string{"http.request.method": "http_method"}
	first := NewCustomTags([]string{"http.request.method", "custom.name"}, publicTags)
	second := NewCustomTags(nil, publicTags)

	assert.Equal(t, "http_method", first.OTELRegexKey("http.request.method", true))
	assert.Equal(t, "http_method", second.OTELRegexKey("http.request.method", true))
	assert.Equal(t, "custom_name", first.OTELRegexKey("custom.name", false))
	assert.Equal(t, "", second.OTELRegexKey("custom.name", false))
	assert.Equal(t, map[string]string{"http.request.method": "http_method"}, publicTags)
}

func TestDDTraceRegexKeyConcurrentAddTag(t *testing.T) {
	customTags := NewCustomTags([]string{"common.key"}, nil)
	var workers sync.WaitGroup
	workers.Add(2)

	go func() {
		defer workers.Done()
		for i := 0; i < 200; i++ {
			customTags.AddTag(map[string]string{"added.key": ""})
		}
	}()

	go func() {
		defer workers.Done()
		for i := 0; i < 200; i++ {
			meta := map[string]string{"common.key": "value", "unmatched": "keep"}
			remaining, kvs := customTags.DDTraceRegexKey(meta)
			if !kvs.Has("common_key") || remaining["unmatched"] != "keep" {
				t.Errorf("unexpected DDTrace tags: remaining=%v kvs=%v", remaining, kvs)
				return
			}
		}
	}()

	workers.Wait()
}

func BenchmarkDDTraceRegexKeyConcurrent(b *testing.B) {
	customTags := NewCustomTags([]string{"k0", "k1", "k2", "k3"}, nil)
	b.SetParallelism(8)
	b.RunParallel(func(worker *testing.PB) {
		for worker.Next() {
			meta := map[string]string{
				"k0": "v0", "k1": "v1", "k2": "v2", "k3": "v3",
				"unmatched": "keep",
			}
			customTags.DDTraceRegexKey(meta)
		}
	})
}
