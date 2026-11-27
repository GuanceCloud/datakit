// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package upgrader

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	T "testing"

	"github.com/kardianos/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type commandServiceSystem struct {
	service.System
	svc *commandService
}

func (*commandServiceSystem) Detect() bool { return true }
func (s *commandServiceSystem) New(service.Interface, *service.Config) (service.Service, error) {
	return s.svc, nil
}

type commandService struct {
	service.Service
	installed, running, deleting bool
	polls, installs              int
	stopErr, startErr            error
}

func (*commandService) Platform() string { return "command fixture" }
func (s *commandService) Status() (service.Status, error) {
	if s.deleting {
		if s.polls > 0 {
			s.polls--
		} else {
			s.installed, s.deleting = false, false
		}
	}
	if !s.installed {
		return service.StatusUnknown, service.ErrNotInstalled
	}
	if s.running {
		return service.StatusRunning, nil
	}
	return service.StatusStopped, nil
}

func (s *commandService) Stop() error {
	if s.stopErr != nil {
		return s.stopErr
	}
	s.running = false
	return nil
}

func (s *commandService) Uninstall() error {
	s.deleting, s.polls = true, 1
	return nil
}

func (s *commandService) Install() error {
	if s.installed || s.deleting {
		return fmt.Errorf("service already exists")
	}
	s.installed = true
	s.installs++
	return nil
}

func (s *commandService) Start() error {
	if s.startErr != nil {
		return s.startErr
	}
	s.running = true
	return nil
}

func useCommandService(t *T.T, s *commandService) {
	t.Helper()
	old := append([]service.System(nil), service.AvailableSystems()...)
	service.ChooseSystem(&commandServiceSystem{svc: s})
	t.Cleanup(func() { service.ChooseSystem(old...) })
}

func TestUpgraderServiceRepeatedReinstallAndUninstall(t *T.T) {
	s := &commandService{installed: true, running: true}
	useCommandService(t, s)
	for round := 1; round <= 3; round++ {
		require.NoError(t, reinstallDKUpgrader())
		assert.Equal(t, round, s.installs)
		assert.True(t, s.running)
	}
	require.NoError(t, uninstallDKUpgrader())
	require.NoError(t, uninstallDKUpgrader(), "repeated uninstall")
	require.NoError(t, reinstallDKUpgrader(), "install after uninstall")
}

func TestUpgraderServiceFailures(t *T.T) {
	failure := errors.New("access denied")
	s := &commandService{installed: true, running: true, stopErr: failure}
	useCommandService(t, s)
	require.ErrorIs(t, reinstallDKUpgrader(), failure)
	assert.Zero(t, s.installs)
	u := &upgraderImpl{}
	require.ErrorIs(t, u.forceStopService(), failure)
	s.stopErr, s.startErr = nil, failure
	require.ErrorIs(t, reinstallDKUpgrader(), failure)
	require.ErrorIs(t, u.tryStartService(), failure)
	s.startErr = nil
	require.NoError(t, reinstallDKUpgrader(), "retry after failed start")
}

func TestUpgradeScriptFailureWithSpacesInPath(t *T.T) {
	useCommandService(t, &commandService{installed: true, running: true})
	t.Setenv("DK_DATAWAY", "https://dataway.example?token=fixture-dataway-token")
	ext := ".sh"
	body := "echo \"$DK_DATAWAY\" >&2\nexit 7\n"
	if runtime.GOOS == "windows" {
		ext = ".ps1"
		body = "Write-Output $env:DK_DATAWAY\nexit 7\n"
	}
	dir := filepath.Join(t.TempDir(), "script directory with spaces")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	script := filepath.Join(dir, "installer"+ext)
	require.NoError(t, os.WriteFile(script, []byte(body), 0o644))
	u := &upgraderImpl{c: &MainConfig{}}
	err := u.doUpgrade(script, "")
	require.ErrorContains(t, err, "exit abnormal")
	require.ErrorContains(t, err, "https://dataway.example?token=******")
	require.NotContains(t, err.Error(), "fixture-dataway-token")
}

func TestUpgraderKeepsAlreadyRunningDatakit(t *T.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows Start waits for native pending states")
	}
	s := &commandService{installed: true, running: true, startErr: errors.New("service already loaded")}
	useCommandService(t, s)
	require.NoError(t, (&upgraderImpl{}).tryStartService())
	assert.True(t, s.running)
}

func TestUpgraderConfigFileClosed(t *T.T) {
	old := MainConfigFile
	MainConfigFile = filepath.Join(t.TempDir(), "main.conf")
	t.Cleanup(func() { MainConfigFile = old })
	c := defaultMainConfig()
	for round := 0; round < 3; round++ {
		require.NoError(t, c.createCfgFile())
		// An open Windows file handle without delete sharing blocks this rename.
		backup := MainConfigFile + ".bak"
		require.NoError(t, os.Rename(MainConfigFile, backup))
		require.NoError(t, os.Remove(backup))
	}
}
