// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package trace

import (
	"reflect"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

func TestAddLabels(t *testing.T) {
	type args struct {
		labels []string
		tags   []string
	}
	tests := []struct {
		name string
		args args
		want []string
	}{
		{name: "case01", args: args{labels: []string{"a", "b"}, tags: []string{"c", "d"}}, want: []string{"a", "b", "c", "d"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := AddLabels(tt.args.labels, tt.args.tags); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("AddLabels() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDelLabels(t *testing.T) {
	type args struct {
		labels []string
		tags   []string
	}
	tests := []struct {
		name string
		args args
		want []string
	}{
		{name: "case01", args: args{labels: []string{"a", "b", "c", "d"}, tags: []string{"c"}}, want: []string{"a", "b", "d"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DelLabels(tt.args.labels, tt.args.tags); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("AddLabels() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGatherPointsIncludesInfiniteLatencyBucket(t *testing.T) {
	for _, tc := range []struct {
		name     string
		duration float64
	}{
		{name: "inside last finite bucket", duration: 500000},
		{name: "above last finite bucket", duration: 301000000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := prometheus.NewRegistry()
			latency := NewTraceLatency([]string{TagService})
			registry.MustRegister(latency)
			latency.WithLabelValues("checkout").Observe(tc.duration)

			var total, infinite uint64
			foundTotal, foundInfinite := false, false
			for _, pt := range GatherPoints(registry, nil) {
				if value := pt.Get("latency_count"); value != nil {
					total = value.(uint64)
					foundTotal = true
				}
				if pt.GetTag("le") == "+Inf" {
					infinite = pt.Get("latency_bucket").(uint64)
					foundInfinite = true
				}
			}
			if !foundTotal || !foundInfinite {
				t.Fatalf("missing latency series: count=%t +Inf=%t", foundTotal, foundInfinite)
			}
			if infinite != total {
				t.Errorf("+Inf bucket = %d, want latency_count %d", infinite, total)
			}
		})
	}
}
