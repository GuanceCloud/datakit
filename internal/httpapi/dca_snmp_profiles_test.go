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
	dk "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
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
	require.Equal(t, true, response["snmp_profile_batch_supported"])
}

func TestDCAProfilesBackupsAndDeletionPrecheck(t *testing.T) {
	setupDCAActionTestDatakit(t)
	require.NoError(t, snmprefiles.ReleaseFiles())
	base := snmpProfileParam{FileName: "_batch-base.yaml", Category: "custom", Content: "device: {vendor: original}\n", IsNew: true}
	saved := runProfileMutation(t, "save", base)
	requireActionSuccess(t, saved)
	base.IsNew, base.Revision = false, saved.Content.(map[string]string)["revision"]
	before := base.Content
	base.Content = "device: {vendor: updated}\n"
	updated := runProfileMutation(t, "save", base)
	requireActionSuccess(t, updated)
	base.Revision = updated.Content.(map[string]string)["revision"]
	child := snmpProfileParam{FileName: "batch-device.yaml", Category: "custom", IsNew: true, Content: "extends: [_batch-base.yaml]\nsysobjectid: '1.3.6.1.4.1.9876543999'\n"}
	savedChild := runProfileMutation(t, "save", child)
	requireActionSuccess(t, savedChild)
	base.Delete = true
	denied := runProfileMutation(t, "validate", base)
	require.False(t, denied.Success)
	require.Equal(t, "snmp.profile.validation.failed", denied.ErrorCode)
	path := filepath.Join(snmprefiles.GetExtraProfilesRoot(), base.FileName)
	actual, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, base.Content, string(actual), "delete precheck must not mutate files")
	child.IsNew, child.Revision = false, savedChild.Content.(map[string]string)["revision"]
	requireActionSuccess(t, runProfileMutation(t, "delete", child))
	requireActionSuccess(t, runProfileMutation(t, "validate", base))
	requireActionSuccess(t, runProfileMutation(t, "delete", base))
	backups, err := filepath.Glob(filepath.Join(dk.DataDir, "dca", "snmp-profile-backups", base.FileName+"-*.bak"))
	require.NoError(t, err)
	require.Len(t, backups, 2)
	contents := []string{}
	for _, file := range backups {
		body, err := os.ReadFile(file)
		require.NoError(t, err)
		contents = append(contents, string(body))
		info, err := os.Stat(file)
		require.NoError(t, err)
		require.EqualValues(t, 0o600, info.Mode().Perm())
	}
	require.ElementsMatch(t, []string{before, base.Content}, contents)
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
