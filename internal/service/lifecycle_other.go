// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build !windows

package service

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/kardianos/service"
)

func WithPlatformLifecycle(svc service.Service, name string) service.Service {
	if runtime.GOOS == "linux" && svc.Platform() == "unix-systemv" {
		return &sysvLifecycle{Service: svc, initFile: filepath.Join("/etc/init.d", name)}
	}
	return svc
}

type sysvLifecycle struct {
	service.Service
	initFile string
}

func (s *sysvLifecycle) Status() (service.Status, error) {
	// The vendored SysV implementation returns exec.ExitError for a missing
	// init script. Normalize it so first install and repeated uninstall work.
	if _, err := os.Stat(s.initFile); os.IsNotExist(err) {
		return service.StatusUnknown, service.ErrNotInstalled
	} else if err != nil {
		return service.StatusUnknown, err
	}
	// The SysV script reports a normal stop with "Stopped" and exit code 1.
	// Read stdout here because the service library discards it on command errors.
	out, err := exec.Command("service", filepath.Base(s.initFile), "status").Output() //nolint:gosec // Known init script name, passed without a shell.
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && strings.TrimSpace(string(out)) == "Stopped" {
			return service.StatusStopped, nil
		}
		return service.StatusUnknown, err
	}
	switch {
	case strings.HasPrefix(string(out), "Running"):
		return service.StatusRunning, nil
	case strings.HasPrefix(string(out), "Stopped"):
		return service.StatusStopped, nil
	default:
		return service.StatusUnknown, service.ErrNotInstalled
	}
}
