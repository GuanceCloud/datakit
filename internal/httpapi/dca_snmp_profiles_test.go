// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp/snmprefiles"
)

func runProfileMutation(t *testing.T, operation string, param snmpProfileParam) *ws.DCAResponse {
	t.Helper()
	body, err := json.Marshal(param)
	require.NoError(t, err)
	response := &ws.DCAResponse{}
	mutateSNMPProfileAction(operation)(nil, response, &ws.ActionData{Body: string(body)}, nil)
	return response
}

func TestDCAProfilesLifecycle(t *testing.T) {
	setupDCAActionTestDatakit(t)
	require.NoError(t, snmprefiles.ReleaseFiles())
	param := snmpProfileParam{FileName: "vendor.yaml", Category: "custom", IsNew: true,
		Content: "extends: [generic-router.yaml]\nsysobjectid: '1.3.6.1.4.1.987654321.*'\n"}
	requireActionSuccess(t, runProfileMutation(t, "validate", param))
	_, err := os.Stat(snmprefiles.GetExtraProfilesRoot())
	require.True(t, os.IsNotExist(err), "validation must not create files or directories")
	response := runProfileMutation(t, "save", param)
	requireActionSuccess(t, response)
	param.Revision = response.Content.(map[string]string)["revision"]
	require.False(t, runProfileMutation(t, "save", param).Success, "creating a duplicate must not overwrite")
	response = &ws.DCAResponse{}
	getSNMPProfileAction(nil, response, &ws.ActionData{Query: url.Values{"fileName": {param.FileName}, "category": {"custom"}}}, nil)
	requireActionSuccess(t, response)
	require.Equal(t, param.Content, response.Content.(map[string]string)["content"])
	param.IsNew = false
	param.Content += "device: {vendor: custom}\n"
	response = runProfileMutation(t, "save", param)
	requireActionSuccess(t, response)
	require.False(t, runProfileMutation(t, "save", param).Success, "stale revision must not overwrite newer changes")
	require.False(t, runProfileMutation(t, "delete", param).Success, "stale revision must not delete newer changes")
	param.Revision = response.Content.(map[string]string)["revision"]
	response = &ws.DCAResponse{}
	listSNMPProfilesAction(nil, response, nil, nil)
	requireActionSuccess(t, response)
	list := response.Content.([]snmpProfileInfo)
	require.Greater(t, len(list), 1)
	require.Equal(t, "custom", list[0].Category)
	requireActionSuccess(t, runProfileMutation(t, "delete", param))
	_, err = os.Stat(filepath.Join(snmprefiles.GetExtraProfilesRoot(), param.FileName))
	require.True(t, os.IsNotExist(err))
}

func TestDCAStatsAdvertisesSNMPProfileReload(t *testing.T) {
	setupDCAActionTestDatakit(t)
	stats, err := getDatakitStats()
	require.NoError(t, err)
	encoded, err := json.Marshal(stats)
	require.NoError(t, err)
	var response map[string]any
	require.NoError(t, json.Unmarshal(encoded, &response))
	require.Equal(t, true, response["snmp_profile_reload_supported"])
}

func TestDCAProfilesRejectUnsafeRequests(t *testing.T) {
	setupDCAActionTestDatakit(t)
	for _, name := range []string{"../escape.yaml", `..\escape.yaml`, "/tmp/profile.yaml", "file.conf", "file.yml", "", strings.Repeat("x", 130) + ".yaml"} {
		t.Run(name, func(t *testing.T) {
			response := runProfileMutation(t, "save", snmpProfileParam{FileName: name, Category: "custom", IsNew: true, Content: "sysobjectid: '1.3.6.1.4.1.123'"})
			require.False(t, response.Success)
		})
	}
	require.False(t, runProfileMutation(t, "save", snmpProfileParam{Category: "builtin", FileName: "generic-router.yaml"}).Success)
	require.False(t, runProfileMutation(t, "save", snmpProfileParam{Category: "custom", FileName: "large.yaml", Content: strings.Repeat("x", maxSNMPProfileSize+1)}).Success)
	response := runProfileMutation(t, "save", snmpProfileParam{Category: "custom", FileName: "invalid.yaml", IsNew: true, Content: "sysobjectid: ["})
	require.False(t, response.Success)
	_, err := os.Stat(snmprefiles.GetExtraProfilesRoot())
	require.True(t, os.IsNotExist(err))
}

func TestDCAProfilesRejectSymlinks(t *testing.T) {
	setupDCAActionTestDatakit(t)
	dir := snmprefiles.GetExtraProfilesRoot()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	outside := filepath.Join(t.TempDir(), "outside.yaml")
	require.NoError(t, os.WriteFile(outside, []byte("sysobjectid: '1.2.3'"), 0o644))
	if err := os.Symlink(outside, filepath.Join(dir, "linked.yaml")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, err := snmpProfilePath("custom", "linked.yaml")
	require.ErrorContains(t, err, "symbolic links")
	response := &ws.DCAResponse{}
	listSNMPProfilesAction(nil, response, nil, nil)
	requireActionSuccess(t, response)
	require.Empty(t, response.Content.([]snmpProfileInfo))
}
