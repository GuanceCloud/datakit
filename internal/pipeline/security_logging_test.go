// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package pipeline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/GuanceCloud/pipeline-go/constants"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/pipeline/plval"
)

func TestSecurityLoggingPipeline(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "security_logging")
	require.NoError(t, os.Mkdir(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "beacon_security.p"), []byte(`add_key(parsed_by, "local")`), 0o600))
	mgr := plval.NewScriptManager(nil, nil)
	mgr.LoadScriptsFromWorkspace(constants.NSDefault, root, nil)

	for _, ns := range []string{"local", "remote"} {
		t.Run(ns, func(t *testing.T) {
			if ns == "remote" {
				require.NoError(t, mgr.LoadScriptsChecked(constants.NSRemote, map[point.Category]map[string]string{
					point.SecurityLogging: {"beacon_security.p": `add_key(parsed_by, "remote")`},
				}, nil))
			}
			lease, ok := mgr.Acquire()
			require.True(t, ok)
			defer lease.Release()
			pt := point.NewPoint("beacon_security", point.KVs{}.AddTag("source", "beacon_security").Add("message", "{}"))
			script, ok := searchScript(lease.Manager(), lease, point.SecurityLogging, pt, nil)
			require.True(t, ok)
			result, err := (&Pipeline{Script: script}).Run(point.SecurityLogging, pt, nil, nil)
			require.NoError(t, err)
			require.Equal(t, ns, result.Point().Get("parsed_by"))
			_, ok = searchScript(lease.Manager(), lease, point.Logging, pt, nil)
			require.False(t, ok)
		})
	}
}
