// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpflifecycle

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"

	"golang.org/x/sys/unix"
)

// WatchParent is optional for a collector launched directly from a terminal.
// A pipe avoids Pdeathsig's Linux dependency on the particular parent OS thread.
func WatchParent(ctx context.Context, cancel context.CancelFunc) (func(), error) {
	value := os.Getenv(ParentFDEnv)
	if value == "" {
		return func() {}, nil
	}
	fd, err := strconv.Atoi(value)
	if err != nil || fd < 3 {
		return nil, fmt.Errorf("invalid parent pipe descriptor %q", value)
	}
	unix.CloseOnExec(fd)
	if err := unix.SetNonblock(fd, true); err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "datakit-parent")
	info, err := file.Stat()
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		file.Close() //nolint:errcheck
		return nil, fmt.Errorf("invalid parent pipe: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		var b [1]byte
		for {
			if _, err := file.Read(b[:]); err != nil {
				if ctx.Err() == nil {
					cancel()
				}
				return
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { file.Close(); <-done }) }, nil //nolint:errcheck
}
