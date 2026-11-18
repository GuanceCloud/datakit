// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package run

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ebpflifecycle"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"golang.org/x/sys/unix"
)

// Keep the lease inode across exits: unlinking a locked file lets another
// process lock a different inode. A stale numeric pidfile never blocks restart.
func acquirePIDFile(path string) (func() error, error) {
	fd, err := unix.Open(path+".lock", unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("eBPF collector lease %s: %w", path, err)
	} //nolint:errcheck
	pid := []byte(strconv.Itoa(os.Getpid()))
	if b, err := bpfutil.ReadFileLimit(path, 64); err == nil {
		if previous, err := strconv.Atoi(string(b)); err == nil && previous > 0 && previous != os.Getpid() {
			if comm, err := bpfutil.ReadFileLimit(fmt.Sprintf("/proc/%d/comm", previous), 256); err == nil && string(comm) == "datakit-ebpf\n" &&
				!ebpflifecycle.ProcessExited("/proc", strconv.Itoa(previous)) {
				unix.Close(fd) //nolint:errcheck
				return nil, fmt.Errorf("legacy eBPF collector still running: PID %d", previous)
			}
		}
	}
	if err := writePID(path, pid); err != nil {
		unix.Close(fd)
		return nil, err
	} //nolint:errcheck,gosec
	var once sync.Once
	var result error
	return func() error {
		once.Do(func() {
			// An older binary does not participate in this lease. Preserve its
			// pidfile if it replaced ours while we were shutting down.
			if b, err := bpfutil.ReadFileLimit(path, 64); err == nil && string(b) == string(pid) {
				result = os.Remove(path)
			}
			if err := unix.Close(fd); result == nil {
				result = err
			}
		})
		return result
	}, nil
}

func writePID(path string, pid []byte) error {
	fd, err := unix.Open(path, unix.O_WRONLY|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0o644)
	if err != nil {
		return err
	}
	defer unix.Close(fd) //nolint:errcheck
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG {
		return errors.New("PID file must be regular")
	}
	if err := unix.Ftruncate(fd, 0); err != nil {
		return err
	}
	n, err := unix.Write(fd, pid)
	if err == nil && n != len(pid) {
		return errors.New("short PID write")
	}
	return err
}
