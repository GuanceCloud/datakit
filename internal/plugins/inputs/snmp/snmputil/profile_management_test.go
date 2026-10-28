// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package snmputil

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp/snmprefiles"
)

func TestValidateExtraProfile(t *testing.T) {
	setupProfileTestConfd(t, map[string]string{
		"_base.yaml":  "device:\n  vendor: original\n",
		"device.yaml": "sysobjectid: '1.3.6.1.4.1.1'\nextends: [_base.yaml]\n",
	}, map[string]string{
		"_custom.yaml":   "device:\n  vendor: custom\n",
		"dependent.yaml": "sysobjectid: '1.3.6.1.4.1.2'\nextends: [_custom.yaml]\n",
	})
	for _, tc := range []struct {
		name, content, wantError string
	}{
		{"valid.yaml", "sysobjectid: '1.3.6.1.4.1.3'\nextends: [_base.yaml]\n", ""},
		{"device.yaml", "sysobjectid: '1.3.6.1.4.1.1'\nextends: [device.yaml]\n", ""},
		{"_template.yaml", "extends: [_base.yaml]\n", ""},
		{"empty.yaml", "", "must not be empty"},
		{"missing.yaml", "device: {vendor: x}", "sysobjectid is required"},
		{"wrong.yaml", "sysobjectid: 'bad oid'", "invalid sysobjectid"},
		{"duplicate.yaml", "sysobjectid: '1.3.6.1.4.1.1'", "already used"},
		{"unknown.yaml", "sysobjectid: '1.3.6.1.4.1.3'\nunknown_field: true", "field unknown_field"},
		{"duplicate-key.yaml", "sysobjectid: '1.3.6.1.4.1.3'\nsysobjectid: '1.3.6.1.4.1.4'", "already set"},
		{"missing-base.yaml", "sysobjectid: '1.3.6.1.4.1.3'\nextends: [missing.yaml]", "extend does not exist"},
		{"_cycle.yaml", "extends: [_cycle.yaml]", "extend does not exist"},
		{"metric.yaml", "sysobjectid: '1.3.6.1.4.1.3'\nmetrics: [{symbol: {name: missing_oid}}]", "OID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateExtraProfile(tc.name, []byte(tc.content))
			if tc.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantError)
			}
		})
	}
	require.ErrorContains(t, ValidateExtraProfile("_custom.yaml", nil), "extend does not exist")
	require.NoError(t, ValidateExtraProfile("dependent.yaml", nil))
	// Changing a reusable template must also validate its dependent profiles.
	require.Error(t, ValidateExtraProfile("_custom.yaml", []byte("metrics: [{symbol: {name: missing_oid}}]")))
}

func TestResetDefaultProfilesCache(t *testing.T) {
	setupProfileTestConfd(t, map[string]string{"device.yaml": "sysobjectid: '1.3.6.1.4.1.1'\ndevice: {vendor: before}"}, nil)
	before, err := LoadDefaultProfiles()
	require.NoError(t, err)
	require.Equal(t, "before", before["device"].Device.Vendor)
	require.NoError(t, os.WriteFile(filepath.Join(snmprefiles.GetProfilesRoot(), "device.yaml"),
		[]byte("sysobjectid: '1.3.6.1.4.1.1'\ndevice: {vendor: after}"), 0o644))
	cached, err := LoadDefaultProfiles()
	require.NoError(t, err)
	require.Equal(t, "before", cached["device"].Device.Vendor)
	ResetDefaultProfilesCache()
	after, err := LoadDefaultProfiles()
	require.NoError(t, err)
	require.Equal(t, "after", after["device"].Device.Vendor)
	require.Equal(t, "before", before["device"].Device.Vendor)
}
