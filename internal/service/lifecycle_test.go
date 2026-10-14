// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package service

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	T "testing"
	"time"

	"github.com/kardianos/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type replacingService struct {
	service.Service
	status                 service.Status
	statusErr              error
	stopErr                error
	uninstallErr           error
	installErr             error
	deleteDelay            int
	deleting               bool
	deleted                bool
	pendingError           bool
	clearStatusErrorOnStop bool
	events                 []string
}

func (s *replacingService) Status() (service.Status, error) {
	if s.deleting {
		s.events = append(s.events, "deletion check")
		if s.deleteDelay > 0 {
			s.deleteDelay--
			if s.pendingError {
				return service.StatusUnknown, syscall.Errno(1072)
			}
			return service.StatusStopped, nil
		}
		s.deleted = true
		return service.StatusUnknown, service.ErrNotInstalled
	}
	return s.status, s.statusErr
}

func (s *replacingService) Stop() error {
	s.events = append(s.events, "stop")
	if s.stopErr != nil {
		return s.stopErr
	}
	s.status = service.StatusStopped
	if s.clearStatusErrorOnStop {
		s.statusErr = nil
	}
	return nil
}

func TestLifecycleRecoverFailedSystemdService(t *T.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd failed-state recovery")
	}
	for _, stopFails := range []bool{false, true} {
		t.Run(fmt.Sprint(stopFails), func(t *T.T) {
			svc := &replacingService{
				statusErr:              errors.New("service in failed state"),
				clearStatusErrorOnStop: true,
			}
			if stopFails {
				svc.stopErr = errors.New("permission denied")
				require.ErrorIs(t, DefaultLifecycle().Replace(svc), svc.stopErr)
				assert.NotContains(t, svc.events, "uninstall")
				assert.NotContains(t, svc.events, "install")
			} else {
				require.NoError(t, DefaultLifecycle().Replace(svc))
				assert.Equal(t, []string{"stop", "uninstall", "deletion check", "install"}, svc.events)
			}
		})
	}
}

func (s *replacingService) Uninstall() error {
	s.events = append(s.events, "uninstall")
	if s.uninstallErr != nil {
		return s.uninstallErr
	}
	s.deleting = true
	return nil
}

func (s *replacingService) Install() error {
	s.events = append(s.events, "install")
	if !s.deleted {
		return fmt.Errorf("service already exists")
	}
	return s.installErr
}

func TestLifecycleReplaceWaitsForDeletion(t *T.T) {
	for _, status := range []service.Status{service.StatusRunning, service.StatusStopped} {
		t.Run(fmt.Sprint(status), func(t *T.T) {
			svc := &replacingService{status: status, deleteDelay: 2}
			require.NoError(t, (Lifecycle{Timeout: time.Second, PollInterval: time.Millisecond}).Replace(svc))
			want := []string{"uninstall", "deletion check", "deletion check", "deletion check", "install"}
			if status == service.StatusRunning {
				want = append([]string{"stop"}, want...)
			}
			assert.Equal(t, want, svc.events)
		})
	}
}

func TestLifecycleReplaceFirstInstall(t *T.T) {
	svc := &replacingService{statusErr: service.ErrNotInstalled, deleted: true}
	require.NoError(t, DefaultLifecycle().Replace(svc))
	assert.Equal(t, []string{"install"}, svc.events)
}

func TestLifecycleReplaceFailure(t *T.T) {
	failure := errors.New("access denied")
	for _, tc := range []struct {
		name string
		svc  replacingService
	}{
		{name: "status", svc: replacingService{statusErr: failure}},
		{name: "stop", svc: replacingService{status: service.StatusRunning, stopErr: failure}},
		{name: "uninstall", svc: replacingService{status: service.StatusStopped, uninstallErr: failure}},
	} {
		t.Run(tc.name, func(t *T.T) {
			require.ErrorIs(t, DefaultLifecycle().Replace(&tc.svc), failure)
			assert.NotContains(t, tc.svc.events, "install")
		})
	}
}

func TestLifecycleRemovalTimeout(t *T.T) {
	svc := &replacingService{status: service.StatusStopped, deleteDelay: 1000}
	err := (Lifecycle{Timeout: 5 * time.Millisecond, PollInterval: time.Millisecond}).Replace(svc)
	require.ErrorContains(t, err, "timed out waiting")
	assert.NotContains(t, svc.events, "install")
}

func TestLifecycleInstallFailure(t *T.T) {
	failure := errors.New("access denied")
	svc := &replacingService{statusErr: service.ErrNotInstalled, deleted: true, installErr: failure}
	require.ErrorIs(t, DefaultLifecycle().Replace(svc), failure)
}

func TestLifecycleWindowsPendingDeletion(t *T.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows service deletion error")
	}
	for _, alreadyPending := range []bool{false, true} {
		t.Run(fmt.Sprint(alreadyPending), func(t *T.T) {
			svc := &replacingService{
				status: service.StatusStopped, deleteDelay: 2, pendingError: true, deleting: alreadyPending,
			}
			require.NoError(t, (Lifecycle{Timeout: time.Second, PollInterval: time.Millisecond}).Replace(svc))
			assert.Equal(t, "install", svc.events[len(svc.events)-1])
			if alreadyPending {
				assert.NotContains(t, svc.events, "uninstall")
			}
		})
	}
}
