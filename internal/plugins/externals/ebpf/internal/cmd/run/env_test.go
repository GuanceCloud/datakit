//go:build linux
// +build linux

package run

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEnv(t *testing.T) {
	v1 := "k8s_url"
	t.Setenv(EnvPrefix+EnvK8sURL, v1)
	v2 := "k8s_token"
	t.Setenv(EnvPrefix+EnvBearerToken, v2)
	v3 := "k8s_token_path"
	t.Setenv(EnvPrefix+EnvBearerTokenPath, v3)
	v4 := "netfilter"
	t.Setenv(EnvPrefix+EnvNetlogNetFilter, v4)
	v5 := "host, x-request-id, x-tenant-id"
	t.Setenv(EnvPrefix+EnvNetlogL7LogHeaders, v5)

	fl := Flag{}
	readEnv(&fl)

	assert.Equal(t, v1, fl.K8sInfo.URL)
	assert.Equal(t, v2, fl.K8sInfo.BearerToken)
	assert.Equal(t, v3, fl.K8sInfo.BearerTokenPath)
	assert.Equal(t, v4, fl.BPFNetLog.NetFilter)
	assert.Equal(t, []string{"host", "x-request-id", "x-tenant-id"}, fl.BPFNetLog.L7LogHeaders)

	t.Log(fl)
}

func TestNetworkDiagnosticFullMetricsEnvironment(t *testing.T) {
	fl := Flag{}
	for _, tc := range []struct {
		value string
		want  bool
	}{{"true", true}, {"invalid", true}, {"false", false}} {
		t.Setenv(EnvPrefix+"NETWORK_DIAGNOSTICS_FULL_METRICS", tc.value)
		readEnv(&fl)
		assert.Equal(t, tc.want, fl.EBPFNet.DiagnosticFullMetrics)
	}
}

func TestNetworkDiagnosticLogRecordBudgetEnvironment(t *testing.T) {
	fl := Flag{}
	for _, tc := range []struct {
		value string
		want  int
	}{{"240", 240}, {"invalid", 240}, {"0", 240}, {"-1", 240}, {"120", 120}} {
		t.Setenv(EnvPrefix+"NETWORK_DIAGNOSTICS_LOG_POINTS_PER_MINUTE", tc.value)
		readEnv(&fl)
		assert.Equal(t, tc.want, fl.EBPFNet.DiagnosticLogPointsPerMinute)
	}
}
