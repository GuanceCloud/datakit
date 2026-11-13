// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package class

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDiskPercentAndByteRates(t *testing.T) {
	disk := Win32_LogicalDisk{Size: 100, FreeSpace: 20}
	require.Equal(t, 80.0, disk.ToPoint().Get("used_percent"))
	disk = Win32_LogicalDisk{}
	require.Equal(t, 0.0, disk.ToPoint().Get("used_percent"))
	counters := Win32_PerfFormattedData_PerfDisk_PhysicalDisk{DiskReadBytesPersec: 12288, DiskWriteBytesPersec: 4096}
	require.EqualValues(t, 12288, counters.ToPoint("host").Get("read_bytes/sec"))
	raw := Win32_PerfRawData_PerfDisk_PhysicalDisk{DiskReadBytesPersec: 100000, PercentDiskReadTime: 30000}
	pt := counters.ToPoint("host")
	pt.SetKVs(raw.KVs()...)
	require.EqualValues(t, 100000, pt.Get("read_bytes"))
	require.EqualValues(t, 3, pt.Get("read_time"))
}

func TestProcessUsesCumulativeIOAndResidentMemory(t *testing.T) {
	p := Process{Win32_Process: Win32_Process{
		ProcessId: 42, CSName: "SERVER", Name: "app", CreationDate: time.Now().Add(-100 * time.Second),
		ReadOperationCount: 7, WriteOperationCount: 8, ReadTransferCount: 7000, WriteTransferCount: 8000,
		WorkingSetSize: 9000, VirtualSize: 19000, UserModeTime: 100000000, KernelModeTime: 50000000,
	}, Win32_PerfFormattedData_PerfProc_Process: Win32_PerfFormattedData_PerfProc_Process{PercentProcessorTime: 80}}
	pt := p.ToPoint(nil)
	for field, want := range map[string]int64{"pid": 42, "proc_syscr": 7, "proc_syscw": 8, "proc_read_bytes": 7000, "proc_write_bytes": 8000, "rss": 9000} {
		require.EqualValues(t, want, pt.Get(field), field)
	}
	require.InDelta(t, 15.0, pt.Get("cpu_usage"), 0.01)
	require.Equal(t, 80.0, pt.Get("cpu_usage_top"))
	require.Nil(t, pt.Get("open_files")) // Windows handle count is not a file count.
}
