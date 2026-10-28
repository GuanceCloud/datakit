//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// Copyright 2021-present Guance, Inc.

package procwatch

import (
	"errors"
	"fmt"
	"io"
)

type goTrackedSyscall struct {
	id     int32
	events []string
}

// Named syscall tracepoints avoid running our GoID program for unrelated
// syscalls on every process in the node. Keep IDs and hook names together;
// the same ID predicate protects the raw fallback and ABI-specific contexts.
func goTrackedSyscalls(arch string) []goTrackedSyscall {
	result := make([]goTrackedSyscall, 0, 19)
	for _, call := range []struct {
		name               string
		amd64, arm64, i386 int32
	}{
		{"read", 0, 63, 3}, {"write", 1, 64, 4}, {"close", 3, 57, 6},
		{"pread64", 17, 67, 180}, {"pwrite64", 18, 68, 181},
		{"readv", 19, 65, 145}, {"writev", 20, 66, 146}, {"sendfile", 40, 71, 187},
		{"connect", 42, 203, 362}, {"accept", 43, 202, -1},
		{"sendto", 44, 206, 369}, {"recvfrom", 45, 207, 371},
		{"sendmsg", 46, 211, 370}, {"recvmsg", 47, 212, 372},
		{"shutdown", 48, 210, 373}, {"splice", 275, 76, -1},
		{"accept4", 288, 242, 364}, {"recvmmsg", 299, 243, 337}, {"sendmmsg", 307, 269, 345},
		{"socketcall", -1, -1, 102}, {"sendfile64", -1, -1, 239},
	} {
		var id int32
		switch arch {
		case "amd64":
			id = call.amd64
		case "arm64":
			id = call.arm64
		case "386":
			id = call.i386
		default:
			return nil
		}
		if id < 0 {
			continue
		}
		names := []string{"sys_enter_" + call.name}
		if call.name == "sendfile" && arch != "386" {
			names = []string{"sys_enter_sendfile64", "sys_enter_sendfile"}
		}
		if arch == "386" {
			switch call.name {
			case "pread64", "pwrite64":
				names = []string{"sys_enter_ia32_" + call.name, "sys_enter_" + call.name}
			case "recvmmsg":
				names = []string{"sys_enter_recvmmsg_time32", "sys_enter_recvmmsg"}
			}
		}
		result = append(result, goTrackedSyscall{id: id, events: names})
	}
	return result
}

type goSyscallHooks struct {
	links []io.Closer
	raw   bool
}

func (h *goSyscallHooks) Close() error {
	var failures []error
	for _, hook := range h.links {
		if err := hook.Close(); err != nil {
			failures = append(failures, err)
		}
	}
	h.links = nil
	return errors.Join(failures...)
}

// Either the complete named set or one raw hook is installed. An unavailable
// syscall tracepoint must not silently remove GoID coverage; older kernels
// keep the prior ID-filtered raw path after all partial named links are closed.
func attachGoSyscallHooks(arch string, attach func(string, string) (io.Closer, error)) (*goSyscallHooks, error) {
	calls := goTrackedSyscalls(arch)
	if len(calls) == 0 {
		return nil, fmt.Errorf("unsupported Go syscall ABI %s", arch)
	}
	hooks := &goSyscallHooks{}
	for _, call := range calls {
		var hook io.Closer
		var err error
		for _, name := range call.events {
			hook, err = attach("syscalls", name)
			if err == nil {
				break
			}
		}
		if err == nil {
			hooks.links = append(hooks.links, hook)
			continue
		}
		if closeErr := hooks.Close(); closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		log.Debugf("Go named syscall hook unavailable (%s): %v; using raw fallback", arch, err)
		raw, rawErr := attach("raw_syscalls", "sys_enter")
		if rawErr != nil {
			return nil, errors.Join(err, rawErr)
		}
		return &goSyscallHooks{links: []io.Closer{raw}, raw: true}, nil
	}
	return hooks, nil
}
