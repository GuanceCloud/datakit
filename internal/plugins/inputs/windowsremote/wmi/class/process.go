// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package class

import (
	"fmt"
	"strings"
	"time"

	"github.com/GuanceCloud/cliutils/point"
)

type Process struct {
	Win32_Process
	Win32_PerfFormattedData_PerfProc_Process
}

func (p Process) ToPoint(tags map[string]string) *point.Point {
	if p.CommandLine == "" {
		p.CommandLine = p.Name
	}
	var kvs point.KVs
	for k, v := range tags {
		kvs = kvs.AddTag(k, v)
	}
	kvs = kvs.AddTag("host", strings.ToLower(p.CSName)).
		AddTag("name", fmt.Sprintf("%s_%d", p.CSName, p.ProcessId)).
		AddTag("process_name", p.Name).
		Add("pid", p.ProcessId).Add("cmdline", p.CommandLine).
		Add("proc_syscr", p.ReadOperationCount).Add("proc_read_bytes", p.ReadTransferCount).
		Add("proc_syscw", p.WriteOperationCount).Add("proc_write_bytes", p.WriteTransferCount).
		Add("rss", p.WorkingSetSize).Add("vms", p.VirtualSize).
		Add("threads", p.ThreadCount).Add("cpu_usage_top", float64(p.PercentProcessorTime)).
		Add("handles", p.HandleCount)
	// CreationDate may be unavailable for protected processes.
	if !p.CreationDate.IsZero() {
		elapsed := time.Since(p.CreationDate).Seconds()
		if elapsed > 0 {
			usage := (float64(p.UserModeTime) + float64(p.KernelModeTime)) / 1e7 / elapsed * 100
			kvs = kvs.Add("start_time", p.CreationDate.UnixMilli()).
				Add("started_duration", uint64(elapsed)).Add("cpu_usage", usage)
		}
	}
	return point.NewPoint("host_processes", kvs, point.DefaultObjectOptions()...)
}

type Win32_Process struct {
	Name                string
	ProcessId           uint32
	CommandLine         string
	CSName              string
	CreationDate        time.Time
	ReadOperationCount  uint64
	ReadTransferCount   uint64
	WriteOperationCount uint64
	WriteTransferCount  uint64
	WorkingSetSize      uint64
	VirtualSize         uint64
	ThreadCount         uint32
	HandleCount         uint32
	UserModeTime        uint64
	KernelModeTime      uint64
}

type Win32_PerfFormattedData_PerfProc_Process struct {
	IDProcess            uint32
	PercentProcessorTime uint64
}
