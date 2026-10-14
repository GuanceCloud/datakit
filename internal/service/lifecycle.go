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
	"time"

	"github.com/kardianos/service"
)

// Lifecycle bounds the wait for asynchronous service deletion on Windows.
type Lifecycle struct {
	Timeout      time.Duration
	PollInterval time.Duration
}

func DefaultLifecycle() Lifecycle {
	return Lifecycle{Timeout: 30 * time.Second, PollInterval: 100 * time.Millisecond}
}

func deletionPending(err error) bool {
	return runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1072))
}

// Stop is idempotent, but does not permit replacing files while a service is running.
func (lc Lifecycle) Stop(svc service.Service) error {
	status, err := svc.Status()
	switch {
	case errors.Is(err, service.ErrNotInstalled):
		return nil
	case deletionPending(err):
		return lc.waitRemoval(svc)
	case err != nil && !(runtime.GOOS == "linux" && err.Error() == "service in failed state"):
		return fmt.Errorf("get service status: %w", err)
	}
	if status == service.StatusStopped {
		return nil
	}
	// kardianos/service reports systemd's failed state as an error. A stop
	// still clears that state; verify the result before replacing any files.
	if status != service.StatusRunning && err == nil {
		return fmt.Errorf("service status unknown")
	}
	if err := svc.Stop(); err != nil {
		return fmt.Errorf("stop service: %w", err)
	}
	status, err = svc.Status()
	if errors.Is(err, service.ErrNotInstalled) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get service status after stop: %w", err)
	}
	if status != service.StatusStopped {
		return fmt.Errorf("service did not stop (status %d)", status)
	}
	return nil
}

// Uninstall waits until the service name can be reused, including on a retry
// after an earlier DeleteService call marked the service for deletion.
func (lc Lifecycle) Uninstall(svc service.Service) error {
	if err := lc.Stop(svc); err != nil {
		return err
	}
	_, err := svc.Status()
	if errors.Is(err, service.ErrNotInstalled) {
		return nil
	}
	if err != nil && !deletionPending(err) {
		return fmt.Errorf("get service status before uninstall: %w", err)
	}
	if !deletionPending(err) {
		if err := svc.Uninstall(); err != nil &&
			!errors.Is(err, service.ErrNotInstalled) && !deletionPending(err) {
			return fmt.Errorf("uninstall service: %w", err)
		}
	}
	return lc.waitRemoval(svc)
}

func (lc Lifecycle) Replace(svc service.Service) error {
	if err := lc.Uninstall(svc); err != nil {
		return err
	}
	if err := svc.Install(); err != nil {
		return fmt.Errorf("install service: %w", err)
	}
	return nil
}

func (lc Lifecycle) waitRemoval(svc service.Service) error {
	deadline := time.Now().Add(lc.Timeout)
	interval := lc.PollInterval
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}
	for {
		_, err := svc.Status()
		if errors.Is(err, service.ErrNotInstalled) {
			return nil
		}
		if err != nil && !deletionPending(err) {
			return fmt.Errorf("check service deletion: %w", err)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("timed out waiting for service deletion; close any open service management consoles and retry")
		}
		if interval > remaining {
			interval = remaining
		}
		time.Sleep(interval)
	}
}
