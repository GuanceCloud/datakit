// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package inputs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConfigInfoMissingFileSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cpu.conf")
	mtx.Lock()
	previous := ConfigInfo
	ConfigInfo = ConfigInfoItem{Inputs: map[string]*Config{"cpu": {ConfigPaths: []*ConfigPathStat{{Path: path, Loaded: 2}}}}}
	mtx.Unlock()
	t.Cleanup(func() { mtx.Lock(); ConfigInfo = previous; mtx.Unlock() })

	missing := GetConfigInfo().Inputs["cpu"].ConfigPaths[0]
	require.True(t, missing.Missing)
	require.EqualValues(t, 2, missing.Loaded)
	require.False(t, ConfigInfo.Inputs["cpu"].ConfigPaths[0].Missing, "snapshot must not change runtime metadata")
	require.NoError(t, os.WriteFile(path, []byte("interval = '10s'"), 0600))
	require.False(t, GetConfigInfo().Inputs["cpu"].ConfigPaths[0].Missing)
	require.True(t, missing.Missing, "earlier snapshots remain unchanged")
	require.NoError(t, os.Remove(path))
	require.True(t, GetConfigInfo().Inputs["cpu"].ConfigPaths[0].Missing)
}
