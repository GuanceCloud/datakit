// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build !windows

package service

import (
	"os"
	"path/filepath"
	"runtime"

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
	return s.Service.Status()
}
