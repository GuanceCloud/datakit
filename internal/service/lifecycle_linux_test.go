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
