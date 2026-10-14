// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package bpfutil

import (
	"fmt"
	"strconv"
	"strings"
)

// PossibleCPUCount sizes arrays and budgets for CPUs which may come online.
func PossibleCPUCount() (int, error) {
	data, err := ReadFileLimit("/sys/devices/system/cpu/possible", 64<<10)
	if err != nil {
		return 0, err
	}
	return cpuArraySize(string(data))
}

func cpuArraySize(spec string) (int, error) {
	highest := -1
	for _, part := range strings.Split(strings.TrimSpace(spec), ",") {
		bounds := strings.Split(part, "-")
		if len(bounds) > 2 {
			return 0, fmt.Errorf("invalid CPU range %q", part)
		}
		first, err := strconv.Atoi(bounds[0])
		if err != nil || first < 0 {
			return 0, fmt.Errorf("invalid CPU range %q", part)
		}
		last := first
		if len(bounds) == 2 {
			last, err = strconv.Atoi(bounds[1])
		}
		if err != nil || last < first || last > 65535 {
			return 0, fmt.Errorf("invalid CPU range %q", part)
		}
		if last > highest {
			highest = last
		}
	}
	return highest + 1, nil
}
