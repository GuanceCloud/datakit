// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package exporter

import (
	"testing"

	dto "github.com/prometheus/client_model/go"
)

func TestStateMetricsSumAndReleaseInstances(t *testing.T) {
	a, b := NewStateMetrics(), NewStateMetrics()
	defer a.Close()
	defer b.Close()
	a.Cache("contribution-test", "pool", 10)
	b.Cache("contribution-test", "pool", 20)
	if got := gaugeValue(t, eCacheEntriesVec.WithLabelValues("contribution-test", "pool")); got != 30 {
		t.Fatalf("total = %v", got)
	}
	a.Cache("contribution-test", "pool", 5)
	b.Close()
	b.Close()
	if got := gaugeValue(t, eCacheEntriesVec.WithLabelValues("contribution-test", "pool")); got != 5 {
		t.Fatalf("released total = %v", got)
	}
	a.Aggregate("contribution-test", 3)
	b.Aggregate("contribution-test", 100)
	if got := gaugeValue(t, eAggEntriesVec.WithLabelValues("contribution-test")); got != 3 {
		t.Fatalf("aggregate = %v", got)
	}
	a.Close()
	if got := gaugeValue(t, eCacheEntriesVec.WithLabelValues("contribution-test", "pool")); got != 0 {
		t.Fatalf("final total = %v", got)
	}
}

func gaugeValue(t *testing.T, gauge interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	var metric dto.Metric
	if err := gauge.Write(&metric); err != nil {
		t.Fatal(err)
	}
	return metric.GetGauge().GetValue()
}
