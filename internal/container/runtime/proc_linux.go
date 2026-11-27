// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux
// +build linux

package runtime

import (
	"fmt"
	"path/filepath"
	"strconv"

	linuxproc "github.com/c9s/goprocinfo/linux"
)

func getCPUCores(mountPoint string) (int64, error) {
	info, err := linuxproc.ReadCPUInfo(filepath.Join(mountPoint, "/proc/cpuinfo"))
	if err != nil {
		return 0, fmt.Errorf("read info fail, err: %w", err)
	}
	return int64(info.NumCore()), nil
}

func getHostMemory(mountPoint string) (int64, error) {
	info, err := linuxproc.ReadMemInfo(filepath.Join(mountPoint, "/proc/meminfo"))
	if err != nil {
		return 0, fmt.Errorf("read meminfo fail, err: %w", err)
	}
	// MemTotal is expressed in KiB.
	return int64(info.MemTotal << 10), nil
}

func getNetworkStat(mountPoint string, pid int) (int64, int64, error) {
	stats, err := linuxproc.ReadNetworkStat(filepath.Join(mountPoint, "/proc", strconv.Itoa(pid), "net/dev"))
	if err != nil {
		return 0, 0, fmt.Errorf("read network stat fail, err: %w", err)
	}
	var rx, tx uint64
	for _, stat := range stats {
		if stat.Iface == "lo" {
			continue
		}
		rx += stat.RxBytes
		tx += stat.TxBytes
	}
	return int64(rx), int64(tx), nil
}
