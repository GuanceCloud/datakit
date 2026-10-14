// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package cmds

import (
	"errors"
	"fmt"
	T "testing"

	"github.com/kardianos/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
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
	polls, installs, stops       int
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
	s.stops++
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

func TestDatakitServiceRepeatedReinstallAndUninstall(t *T.T) {
	s := &commandService{installed: true, running: true}
	useCommandService(t, s)
	for round := 1; round <= 3; round++ {
		require.NoError(t, reinstallDatakit(config.DefaultConfig()))
		assert.Equal(t, round, s.installs)
		assert.True(t, s.running)
	}
	require.NoError(t, uninstallDatakit())
	require.NoError(t, uninstallDatakit(), "repeated uninstall")
	assert.False(t, s.installed)
	require.NoError(t, reinstallDatakit(config.DefaultConfig()), "install after uninstall")
}

func TestDatakitServiceReinstallFailures(t *T.T) {
	failure := errors.New("access denied")
	s := &commandService{installed: true, running: true, stopErr: failure}
	useCommandService(t, s)
	require.ErrorIs(t, reinstallDatakit(config.DefaultConfig()), failure)
	assert.Zero(t, s.installs)
	s.stopErr, s.startErr = nil, failure
	require.ErrorIs(t, reinstallDatakit(config.DefaultConfig()), failure)
	s.startErr = nil
	require.NoError(t, reinstallDatakit(config.DefaultConfig()), "retry after failed start")
}
