// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ebpf

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestEBPFAdvancedEnvironmentReachesChild(t *testing.T) {
	for _, tc := range []struct {
		name     string
		explicit []string
		capacity string
	}{
		{"daemonset", nil, "262144"},
		{"explicit configuration wins", []string{"DK_EBPF_NETFLOW_MAP_MAX_ENTRIES=131072", "CUSTOM_ENV=configured"}, "131072"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inherited := []string{"DK_EBPF_NETFLOW_MAP_MAX_ENTRIES=262144", "DK_EBPF_NETFLOW_CALL_CAPACITY=8192", "HOST_PROC=/rootfs/proc", "HOST_SYS=/rootfs/sys", "HOST_ROOT=/rootfs", "PARENT_ONLY=private", "DK_EBPFOTHER=unrelated"}
			envs := appendInheritedEBPFEnvs(tc.explicit, inherited)
			envs = append(envs, "DK_EBPF_TEST_CHILD=1")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEBPFAdvancedEnvironmentChild$")
			cmd.Env = envs
			out, err := cmd.Output()
			require.NoError(t, err)
			var actual map[string]string
			require.NoError(t, json.Unmarshal(out, &actual))
			require.Equal(t, tc.capacity, actual["capacity"])
			require.Equal(t, "8192", actual["calls"])
			require.Equal(t, "/rootfs/proc", actual["host_proc"])
			require.Equal(t, "/rootfs/sys", actual["host_sys"])
			require.Equal(t, "/rootfs", actual["host_root"])
			require.Empty(t, actual["parent_only"])
			require.Empty(t, actual["unrelated_prefix"])
			if len(tc.explicit) > 0 {
				require.Equal(t, "configured", actual["custom"])
			}
		})
	}
	require.NotNil(t, appendInheritedEBPFEnvs(nil, nil), "empty explicit environment must not enable inheritance of all parent variables")
}

func TestEBPFAdvancedEnvironmentChild(t *testing.T) {
	if os.Getenv("DK_EBPF_TEST_CHILD") != "1" {
		return
	}
	values := map[string]string{
		"capacity":         os.Getenv("DK_EBPF_NETFLOW_MAP_MAX_ENTRIES"),
		"calls":            os.Getenv("DK_EBPF_NETFLOW_CALL_CAPACITY"),
		"host_proc":        os.Getenv("HOST_PROC"),
		"host_sys":         os.Getenv("HOST_SYS"),
		"host_root":        os.Getenv("HOST_ROOT"),
		"parent_only":      os.Getenv("PARENT_ONLY"),
		"unrelated_prefix": os.Getenv("DK_EBPFOTHER"),
		"custom":           os.Getenv("CUSTOM_ENV"),
	}
	if err := json.NewEncoder(os.Stdout).Encode(values); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}
