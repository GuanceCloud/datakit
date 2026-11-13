// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package service

import (
	"os"
	"path/filepath"
	T "testing"

	"github.com/kardianos/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSysVAbsentServiceLifecycle(t *T.T) {
	name := filepath.Base(t.TempDir()) + "-datakit-missing-test"
	_, err := os.Stat(filepath.Join("/etc/init.d", name))
	require.True(t, os.IsNotExist(err))
	for _, system := range service.AvailableSystems() {
		if system.String() != "unix-systemv" {
			continue
		}
		s, err := system.New(nil, &service.Config{Name: name})
		require.NoError(t, err)
		_, err = s.Status()
		require.Error(t, err, "the vendored implementation returns a command error")
		assert.NotErrorIs(t, err, service.ErrNotInstalled)
		s = WithPlatformLifecycle(s, name)
		_, err = s.Status()
		require.ErrorIs(t, err, service.ErrNotInstalled)
		require.NoError(t, DefaultLifecycle().Stop(s))
		require.NoError(t, DefaultLifecycle().Uninstall(s))
		require.NoError(t, DefaultLifecycle().Uninstall(s))
		return
	}
	t.Fatal("SysV backend unavailable")
}

func TestSysVServiceLifecycle(t *T.T) {
	for _, tc := range []struct {
		name, output, exitCode string
		wantStatus             service.Status
		wantError              bool
	}{
		{name: "running", output: "Running", exitCode: "0", wantStatus: service.StatusRunning},
		{name: "stopped", output: "Stopped", exitCode: "1", wantStatus: service.StatusStopped},
		{name: "stopped-zero", output: "Stopped", exitCode: "0", wantStatus: service.StatusStopped},
		{name: "command-error", output: "Permission denied", exitCode: "1", wantError: true},
		{name: "ambiguous-stop", output: "Stopped with an error", exitCode: "1", wantError: true},
		{name: "stopped-with-error", output: "Stopped", exitCode: "2", wantError: true},
		{name: "running-with-error", output: "Running", exitCode: "1", wantError: true},
	} {
		t.Run(tc.name, func(t *T.T) {
			dir := t.TempDir()
			const name = "datakit-sysv-test"
			initFile := filepath.Join(dir, name)
			require.NoError(t, os.WriteFile(initFile, nil, 0o600))
			// Exercise the real SysV backend without controlling a host service.
			const script = `#!/bin/sh
[ "$1" = "datakit-sysv-test" ] || exit 2
case "$2" in
status)
    if [ -f "$SYSV_TEST_STOPPED" ]; then
        echo Stopped
        exit 1
    fi
    echo "$SYSV_TEST_OUTPUT"
    exit "$SYSV_TEST_EXIT"
    ;;
stop) touch "$SYSV_TEST_STOPPED" ;;
*) exit 2 ;;
esac
`
			require.NoError(t, os.WriteFile(filepath.Join(dir, "service"), []byte(script), 0o700))
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("SYSV_TEST_STOPPED", filepath.Join(dir, "stopped"))
			t.Setenv("SYSV_TEST_OUTPUT", tc.output)
			t.Setenv("SYSV_TEST_EXIT", tc.exitCode)

			var raw service.Service
			for _, system := range service.AvailableSystems() {
				if system.String() == "unix-systemv" {
					var err error
					raw, err = system.New(nil, &service.Config{Name: name})
					require.NoError(t, err)
					break
				}
			}
			require.NotNil(t, raw, "SysV backend unavailable")
			svc := &sysvLifecycle{Service: raw, initFile: initFile}
			status, err := svc.Status()
			if tc.wantError {
				require.Error(t, err)
				assert.Equal(t, service.StatusUnknown, status)
				require.Error(t, DefaultLifecycle().Stop(svc))
				_, err := os.Stat(filepath.Join(dir, "stopped"))
				require.True(t, os.IsNotExist(err), "an unknown status must not be treated as stopped")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantStatus, status)
			require.NoError(t, DefaultLifecycle().Stop(svc))
			require.NoError(t, DefaultLifecycle().Stop(svc), "stopping an already stopped service is idempotent")
			status, err = svc.Status()
			require.NoError(t, err)
			assert.Equal(t, service.StatusStopped, status)
		})
	}
}
