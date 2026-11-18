// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpflifecycle

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
)

// Linux reserves PROC_PID_INIT_INO for the initial PID namespace. A container
// procfs can expose PID 1 too, but it cannot enumerate the host's collectors.
const initialPIDNamespace = 0xeffffffc

func verifyHostProc(root string) (uint32, error) {
	self, err := readScopedOwner(root, "self")
	if err != nil {
		return 0, err
	}
	if self.Namespace != initialPIDNamespace {
		return 0, fmt.Errorf("%s does not expose the initial PID namespace", root)
	}
	if err := verifyProcVisibility(root); err != nil {
		return 0, err
	}
	return self.PID, nil
}

func verifyProcVisibility(root string) error {
	var stat unix.Stat_t
	if err := unix.Stat(root, &stat); err != nil {
		return err
	}
	info, err := readText("/proc/self/mountinfo", 4<<20)
	if err != nil {
		return err
	}
	device := fmt.Sprintf("%d:%d", unix.Major(stat.Dev), unix.Minor(stat.Dev))
	if err := verifyProcMount(info, device); err != nil {
		return fmt.Errorf("check %s visibility: %w", root, err)
	}
	return nil
}

func verifyProcMount(info []byte, device string) error {
	for _, line := range strings.Split(string(info), "\n") {
		before, after, ok := strings.Cut(line, " - ")
		mount, fs := strings.Fields(before), strings.Fields(after)
		if !ok || len(mount) < 6 || len(fs) != 3 || mount[2] != device || mount[3] != "/" || fs[0] != "proc" {
			continue
		}
		// hidepid can omit process directories without returning an error.
		for _, option := range strings.Split(fs[2], ",") {
			name, value, _ := strings.Cut(option, "=")
			if name == "hidepid" && value != "0" && value != "off" {
				return errors.New("procfs has restricted process visibility (hidepid)")
			}
		}
		return nil
	}
	return errors.New("full procfs mount not found")
}
