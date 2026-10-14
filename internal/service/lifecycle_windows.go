// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/kardianos/service"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type windowsLifecycle struct {
	service.Service
	name string
}

// WithPlatformLifecycle retains the underlying service implementation while
// distinguishing STOP_PENDING from STOPPED and bounding Stop's wait.
func WithPlatformLifecycle(s service.Service, name string) service.Service {
	if s.Platform() != "windows-service" {
		return s
	}
	return &windowsLifecycle{Service: s, name: name}
}

func (s *windowsLifecycle) Status() (service.Status, error) {
	m, err := mgr.Connect()
	if err != nil {
		return service.StatusUnknown, err
	}
	defer m.Disconnect()
	native, err := m.OpenService(s.name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return service.StatusUnknown, service.ErrNotInstalled
	}
	if err != nil {
		return service.StatusUnknown, err
	}
	defer native.Close()
	status, err := native.Query()
	if err != nil {
		return service.StatusUnknown, err
	}
	if status.State == svc.Stopped {
		return service.StatusStopped, nil
	}
	// Pending and paused services still own their executable.
	return service.StatusRunning, nil
}

func (s *windowsLifecycle) Stop() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	native, err := m.OpenService(s.name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer native.Close()
	status, err := native.Query()
	if err != nil {
		return err
	}
	// SCM can report STOPPED just before the executable exits. Keep the process
	// handle so returning success also means its executable image is released.
	var process windows.Handle
	if status.ProcessId != 0 {
		process, err = windows.OpenProcess(windows.SYNCHRONIZE, false, status.ProcessId)
		if err != nil && !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return fmt.Errorf("open service process: %w", err)
		}
		if process != 0 {
			defer windows.CloseHandle(process) //nolint:errcheck
		}
	}
	deadline := time.Now().Add(30 * time.Second)
	if err := stopWindowsService(native, time.Until(deadline), 50*time.Millisecond); err != nil {
		return err
	}
	if process != 0 {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("timed out waiting for Windows service process to exit")
		}
		result, err := windows.WaitForSingleObject(process, uint32(remaining/time.Millisecond))
		if err != nil {
			return err
		}
		if result != windows.WAIT_OBJECT_0 {
			return fmt.Errorf("timed out waiting for Windows service process to exit")
		}
	}
	return nil
}

func (s *windowsLifecycle) Start() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	native, err := m.OpenService(s.name)
	if err != nil {
		return err
	}
	defer native.Close()
	return startWindowsService(native, 30*time.Second, 50*time.Millisecond)
}

type windowsServiceStart interface {
	Query() (svc.Status, error)
	Start(...string) error
}

func startWindowsService(s windowsServiceStart, timeout, interval time.Duration) error {
	deadline := time.Now().Add(timeout)
	started := false
	for {
		status, err := s.Query()
		if err != nil {
			return err
		}
		switch status.State {
		case svc.Running:
			return nil
		case svc.Stopped:
			if started {
				return fmt.Errorf("Windows service stopped during startup (exit code %d/%d)",
					status.Win32ExitCode, status.ServiceSpecificExitCode)
			}
			if err := s.Start(); err != nil {
				return err
			}
			started = true
		case svc.StartPending:
			started = true
		case svc.StopPending:
			// Allow a previous stop to finish before sending the start request.
		default:
			return fmt.Errorf("cannot start Windows service in state %d", status.State)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("timed out waiting for Windows service to start (state %d)", status.State)
		}
		if interval > remaining {
			interval = remaining
		}
		time.Sleep(interval)
	}
}

type windowsServiceControl interface {
	Query() (svc.Status, error)
	Control(svc.Cmd) (svc.Status, error)
}

func stopWindowsService(s windowsServiceControl, timeout, interval time.Duration) error {
	deadline := time.Now().Add(timeout)
	stopSent := false
	for {
		status, err := s.Query()
		if err != nil {
			return err
		}
		if status.State == svc.Stopped {
			return nil
		}
		if !stopSent && (status.State == svc.Running || status.State == svc.Paused) {
			if _, err := s.Control(svc.Stop); err != nil {
				return err
			}
			stopSent = true
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("timed out waiting for Windows service to stop (state %d)", status.State)
		}
		if interval > remaining {
			interval = remaining
		}
		time.Sleep(interval)
	}
}
