// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build !datakit_aws_lambda

package inputs

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

type metricsSingletonInput struct{ Input }

func (*metricsSingletonInput) Singleton() {}

func TestRunInputsRemovesStaleInstanceMetrics(t *testing.T) {
	old := inputInstanceVec
	inputInstanceVec = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "datakit_inputs_instance", Help: "Input instance count"}, []string{"input"})
	t.Cleanup(func() { inputInstanceVec = old })
	registry := prometheus.NewRegistry()
	registry.MustRegister(inputInstanceVec)
	inputInstanceVec.WithLabelValues("removed").Set(2)
	inputInstanceVec.WithLabelValues("retained").Set(3)
	replaceInputInstanceMetrics(map[string][]*InputInfo{"retained": {{}}})
	families, err := registry.Gather()
	require.NoError(t, err)
	require.Len(t, families, 1)
	require.Len(t, families[0].Metric, 1)
	require.Equal(t, "retained", families[0].Metric[0].Label[0].GetValue())
	require.Equal(t, float64(1), families[0].Metric[0].Gauge.GetValue())
	replaceInputInstanceMetrics(map[string][]*InputInfo{
		"retained":  {{}, {}},
		"singleton": {{Input: &metricsSingletonInput{}}, {Input: &metricsSingletonInput{}}},
	})
	families, err = registry.Gather()
	require.NoError(t, err)
	counts := map[string]float64{}
	for _, metric := range families[0].Metric {
		counts[metric.Label[0].GetValue()] = metric.Gauge.GetValue()
	}
	require.Equal(t, map[string]float64{"retained": 2, "singleton": 1}, counts)
	replaceInputInstanceMetrics(map[string][]*InputInfo{})
	families, err = registry.Gather()
	require.NoError(t, err)
	require.Empty(t, families, "deleting the last collector must remove its instance metric")
}
