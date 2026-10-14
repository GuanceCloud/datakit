//go:build linux
// +build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package bpfutil

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"
)

// CommandRunner invokes a borrowed socket-filter program through a private Unix
// socket pair. This also works on kernels lacking BPF_PROG_TEST_RUN, without
// generating network traffic. The program must return skb->len to acknowledge
// delivery. Close the runner before the program's owning runtime.
type CommandRunner struct {
	mu      sync.Mutex
	program *ebpf.Program
	sockets [2]int
	closed  bool
}

func NewCommandRunner(program *ebpf.Program) (*CommandRunner, error) {
	if program == nil || program.Type() != ebpf.SocketFilter {
		return nil, fmt.Errorf("maintenance requires a socket-filter program")
	}
	runner := &CommandRunner{program: program, sockets: [2]int{-1, -1}}
	if err := runner.openSockets(); err != nil {
		return nil, err
	}
	return runner, nil
}

func (r *CommandRunner) openSockets() error {
	sockets, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("create maintenance socket pair: %w", err)
	}
	r.sockets = sockets
	timeout := unix.NsecToTimeval(int64(250 * time.Millisecond))
	if err := unix.SetsockoptTimeval(sockets[0], unix.SOL_SOCKET, unix.SO_SNDTIMEO, &timeout); err != nil {
		return errors.Join(err, r.closeSockets())
	}
	if err := unix.SetsockoptTimeval(sockets[1], unix.SOL_SOCKET, unix.SO_RCVTIMEO, &timeout); err != nil {
		return errors.Join(err, r.closeSockets())
	}
	if err := unix.SetsockoptInt(sockets[1], unix.SOL_SOCKET, unix.SO_ATTACH_BPF, r.program.FD()); err != nil {
		return errors.Join(fmt.Errorf("attach maintenance filter: %w", err), r.closeSockets())
	}
	return nil
}

func (r *CommandRunner) Run(command []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return fmt.Errorf("maintenance runner closed")
	}
	if len(command) == 0 || len(command) > 4096 {
		return fmt.Errorf("invalid maintenance command length %d", len(command))
	}
	if r.sockets[0] < 0 {
		if err := r.openSockets(); err != nil {
			return err
		}
	}
	if n, err := unix.Write(r.sockets[0], command); err != nil || n != len(command) {
		return errors.Join(fmt.Errorf("send maintenance command: bytes=%d error=%v", n, err), r.closeSockets())
	}
	response := make([]byte, len(command)+1)
	if n, err := unix.Read(r.sockets[1], response); err != nil || n != len(command) || !bytes.Equal(response[:n], command) {
		return errors.Join(fmt.Errorf("acknowledge maintenance command: bytes=%d error=%v", n, err), r.closeSockets())
	}
	return nil
}

func (r *CommandRunner) closeSockets() error {
	var failures []error
	for i, fd := range r.sockets {
		if fd >= 0 {
			if err := unix.Close(fd); err != nil {
				failures = append(failures, err)
			}
			r.sockets[i] = -1
		}
	}
	return errors.Join(failures...)
}

func (r *CommandRunner) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	return r.closeSockets()
}
