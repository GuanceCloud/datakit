// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package process

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestReadEnvDocumentedNames(t *testing.T) {
	ipt := defaultInput()
	ipt.Tags["keep"] = "configured"
	ipt.Tags["service"] = "configured"
	values := map[string]string{
		"OpenMetric":             "true",
		"MatchedProcessNames":    "datakit,nginx",
		"RunTime":                "5m",
		"ListenPorts":            "true",
		"Tags":                   "service=env,region=test",
		"OnlyContainerProcesses": "true",
		"MetricInterval":         "20s",
		"ObjectInterval":         "2m",
	}
	envs := make(map[string]string)
	for _, info := range ipt.GetENVDoc() {
		value, ok := values[info.FieldName]
		require.True(t, ok, "missing example for %s", info.FieldName)
		envs[info.ENVName] = value
	}
	ipt.ReadEnv(envs)

	require.True(t, ipt.OpenMetric)
	require.Equal(t, []string{"datakit", "nginx"}, ipt.MatchedProcessNames)
	require.Equal(t, 5*time.Minute, ipt.RunTime.Duration)
	require.True(t, ipt.ListenPorts)
	require.Equal(t, map[string]string{"keep": "configured", "service": "env", "region": "test"}, ipt.Tags)
	require.True(t, ipt.OnlyContainerProcesses)
	require.Equal(t, 20*time.Second, ipt.MetricInterval.Duration)
	require.Equal(t, 2*time.Minute, ipt.ObjectInterval.Duration)
}

func TestReadEnvTagsCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name string
		envs map[string]string
		want map[string]string
	}{
		{
			name: "legacy name",
			envs: map[string]string{"ENV_INPUT_PROCESSES_TAGS": "service=legacy"},
			want: map[string]string{"service": "legacy"},
		},
		{
			name: "documented name",
			envs: map[string]string{"ENV_INPUT_HOST_PROCESSES_TAGS": "service=current"},
			want: map[string]string{"service": "current"},
		},
		{
			name: "documented name takes precedence",
			envs: map[string]string{
				"ENV_INPUT_PROCESSES_TAGS":      "service=legacy,legacy_only=value",
				"ENV_INPUT_HOST_PROCESSES_TAGS": "service=current",
			},
			want: map[string]string{"service": "current"},
		},
		{
			name: "empty documented value does not use legacy value",
			envs: map[string]string{
				"ENV_INPUT_PROCESSES_TAGS":      "service=legacy",
				"ENV_INPUT_HOST_PROCESSES_TAGS": "",
			},
			want: map[string]string{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ipt := &Input{}
			ipt.ReadEnv(tc.envs)
			require.Equal(t, tc.want, ipt.Tags)
		})
	}
}
