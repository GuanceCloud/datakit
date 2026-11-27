// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail/multiline"
)

const sourceMultilineEnv = "ENV_INPUT_CONTAINER_LOGGING_SOURCE_MULTILINE_MAP_JSON"

func TestSourceMultilineRules(t *testing.T) {
	ipt := newInput()
	ipt.LoggingSourceMultilineMap = map[string]string{"api": "^OLD", "legacy": "^TOML"}
	ipt.ReadEnv(map[string]string{sourceMultilineEnv: `{
		"api-*":"^OLD", "*":"^ALL", "api-*":"^API", "worker-*":"^WORKER",
		"api":"^EXACT", "skip":""
	}`})

	for _, tc := range []struct {
		config, want string
		disabled     bool
	}{
		{`[{"source":"api","multiline_match":"^LOCAL"}]`, "^EXACT", false},
		{`[{"source":"legacy"}]`, "^TOML", false},
		{`[{"source":"api-web","multiline_match":"^LOCAL"}]`, "^LOCAL", false},
		{`[{"source":"api-web"}]`, "^API", false},    // Duplicate key keeps its first position and last value.
		{`[{"source":"worker-web"}]`, "^ALL", false}, // The earlier "*" wins.
		{`[{"source":"skip"}]`, "", false},           // An empty exact rule skips globs.
		{`[{"source":"api-web"}]`, "", true},
	} {
		ipt.LoggingEnableMultline = !tc.disabled
		configs, _, err := newLogConfigs(newLoggingDefaults(ipt), testContainerLogInfo(), tc.config)
		require.NoError(t, err)
		require.Len(t, configs, 1)
		require.Equal(t, tc.want, configs[0].multilinePattern, tc.config)
		require.Equal(t, tc.want == "" && !tc.disabled, configs[0].autoMultiline, tc.config)
	}
}

func TestSourceMultilineRulesInvalidEnv(t *testing.T) {
	ipt := newInput()
	ipt.ReadEnv(map[string]string{sourceMultilineEnv: `{"*":"^OLD"}`})
	for _, value := range []string{`{"*":"^NEW","api":42}`, `{"*":"^NEW","worker[v-2]":"^INVALID"}`} {
		ipt.ReadEnv(map[string]string{sourceMultilineEnv: value})
		require.Equal(t, map[string]string{"*": "^OLD"}, ipt.LoggingSourceMultilineMap, value)
	}
	configs, _, err := newLogConfigs(newLoggingDefaults(ipt), testContainerLogInfo(), "")
	require.NoError(t, err)
	require.Len(t, configs, 1)
	require.Equal(t, "^OLD", configs[0].multilinePattern)
}

func TestSourceMultilineRulesKeepJSONContinuation(t *testing.T) {
	ipt := newInput()
	ipt.LoggingExtraSourceMap = map[string]string{"^app$": "payment-app"}
	ipt.ReadEnv(map[string]string{sourceMultilineEnv: `{"payment-*":"^[0-9]{4}-"}`})
	info := testContainerLogInfo()
	info.mergedDir = t.TempDir()
	configs, _, err := newLogConfigs(newLoggingDefaults(ipt), info, `[{"type":"file","path":"/var/log/app.log","source":"app"}]`)
	require.NoError(t, err)
	require.Len(t, configs, 1)
	require.Equal(t, "payment-app", configs[0].Source)
	require.False(t, configs[0].autoMultiline)

	m, err := multiline.New([]string{configs[0].multilinePattern})
	require.NoError(t, err)
	const first = "2026-11-16 first event"
	const detail = `{"detail":"JSON continuation"}`
	m.ProcessLineString(first)
	m.ProcessLineString(detail)
	record, _ := m.ProcessLineString("2026-11-17 next event")
	require.Equal(t, first+"\n"+detail, record)
}
