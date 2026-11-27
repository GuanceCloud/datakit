// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package promv2

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/election"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

func TestGitReloadAppliesElectionBeforePromRuns(t *testing.T) {
	repoName, repoPath := datakit.GitReposRepoName, datakit.GitReposRepoFullPath
	info, hashes, configs := inputs.AllInputsInfo, inputs.ConfigFileHash, inputs.ConfigInfo
	t.Cleanup(func() {
		election.Start(election.WithElectionEnabled(false))
		datakit.GitReposRepoName, datakit.GitReposRepoFullPath = repoName, repoPath
		inputs.AllInputsInfo, inputs.ConfigFileHash, inputs.ConfigInfo = info, hashes, configs
	})
	inputs.AllInputsInfo = nil
	inputs.ConfigInfo = inputs.ConfigInfoItem{Inputs: map[string]*inputs.Config{}}
	datakit.GitReposRepoName, datakit.GitReposRepoFullPath = "fixture", t.TempDir()

	// No Git configuration exists when this node is excluded from election.
	election.Start(election.WithElectionEnabled(true), election.WithID("follower"),
		election.WithElectionWhitelist([]string{"other-node"}))
	dir := filepath.Join(datakit.GitReposRepoFullPath, datakit.GitRepoSubDirNameConfd)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "snmp.conf"), []byte(`
[[inputs.promv2]]
  election = true
[[inputs.promv2]]
  election = false
`), 0o600))
	require.NoError(t, config.ReloadInputConfig())
	instances := inputs.AllInputsInfo[inputName]
	require.Len(t, instances, 2)
	require.True(t, instances[0].Input.(*Input).pause.Load(), "follower must not scrape immediately after reload")
	require.False(t, instances[1].Input.(*Input).pause.Load(), "opted-out collector must keep scraping")

	election.Start(election.WithElectionEnabled(false))
	require.NoError(t, config.ReloadInputConfig())
	require.False(t, inputs.AllInputsInfo[inputName][0].Input.(*Input).pause.Load(), "global election disabled")
}
