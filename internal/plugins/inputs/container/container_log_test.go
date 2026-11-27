// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
)

func TestContainerLogMountPaths(t *testing.T) {
	hostDir, insideDir := t.TempDir(), t.TempDir()
	info := &containerLogInfo{mounts: runtime.Mounts{{Source: hostDir, Destination: insideDir}}}
	cfg := &logConfig{Type: "file", Path: filepath.Join(insideDir, "app.log")}

	require.NoError(t, cfg.setVolumePath(info))
	require.Equal(t, filepath.Join(hostDir, "app.log"), cfg.hostFilePath)

	root := t.TempDir()
	t.Setenv("HOST_ROOT", root)
	require.Equal(t, cfg.Path, cfg.insideFilepath(cfg.hostFilePath))
	require.Equal(t, cfg.Path, cfg.insideFilepath(root+cfg.hostFilePath))
	require.Empty(t, cfg.insideFilepath(filepath.Join(hostDir+"-other", "app.log")))
}
