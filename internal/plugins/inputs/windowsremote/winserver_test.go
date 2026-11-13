// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package windowsremote

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/windowsremote/wmi/class"
)

type fakeWMIConnection struct {
	query  func(interface{}) error
	closes int
}

func (c *fakeWMIConnection) Query(_ string, dst interface{}, _ ...interface{}) error {
	return c.query(dst)
}
func (c *fakeWMIConnection) Close() error { c.closes++; return nil }

func TestServerMetricsAndInventory(t *testing.T) {
	conn := &fakeWMIConnection{query: func(dst interface{}) error {
		switch dst := dst.(type) {
		case *[]class.Win32_Processor:
			*dst = []class.Win32_Processor{{Name: "CPU", NumberOfLogicalProcessors: 4}, {Name: "CPU", NumberOfLogicalProcessors: 8}}
		case *[]class.Win32_OperatingSystem:
			*dst = []class.Win32_OperatingSystem{{CSName: "SERVER", TotalVisibleMemorySize: 100, FreePhysicalMemory: 25}}
		case *[]class.Win32_LogicalDisk:
			*dst = []class.Win32_LogicalDisk{{Size: 100, FreeSpace: 20}}
		case *[]class.Win32_PerfFormattedData_PerfOS_Processor:
			*dst = []class.Win32_PerfFormattedData_PerfOS_Processor{{PercentProcessorTime: 60}}
		case *[]class.Win32_PerfFormattedData_PerfDisk_PhysicalDisk:
			*dst = []class.Win32_PerfFormattedData_PerfDisk_PhysicalDisk{{Name: "_Total", DiskReadBytesPersec: 8192, DiskWriteBytesPersec: 4096}}
		case *[]class.Win32_PerfRawData_PerfDisk_PhysicalDisk:
			*dst = []class.Win32_PerfRawData_PerfDisk_PhysicalDisk{{Name: "_Total", DiskReadBytesPersec: 99999}}
		}
		return nil
	}}
	server := &winServer{ctx: context.Background(), conn: conn}
	now := time.Now()
	metrics := server.collectMetric(now)
	require.NotEmpty(t, metrics)
	require.Equal(t, "server", server.host)
	require.Equal(t, 12, server.CPU.NumberOfLogicalProcessors)
	for _, pt := range metrics {
		if pt.Name() == "diskio" {
			require.EqualValues(t, 8192, pt.Get("read_bytes/sec"))
			require.EqualValues(t, 99999, pt.Get("read_bytes"))
		}
	}
	objects := server.toObjectPoints()
	require.Equal(t, 60.0, objects[0].Get("cpu_usage"))
	require.Equal(t, 75.0, objects[0].Get("mem_used_percent"))
	require.Equal(t, 80.0, objects[0].Get("disk_used_percent"))
	require.EqualValues(t, 8192, objects[0].Get("diskio_read_bytes_per_sec"))
}

func TestServerInvalidatesFailedConnection(t *testing.T) {
	conn := &fakeWMIConnection{query: func(interface{}) error { return errors.New("RPC unavailable") }}
	server := &winServer{ctx: context.Background(), conn: conn}
	require.Empty(t, server.collectObject())
	require.Nil(t, server.conn)
	require.Equal(t, 1, conn.closes)
	server.close()
	require.ErrorIs(t, server.connect(), context.Canceled)
}

func TestOptionalInventoryFailureDoesNotBlockHostData(t *testing.T) {
	conn := &fakeWMIConnection{query: func(dst interface{}) error {
		switch dst := dst.(type) {
		case *[]class.Win32_Processor:
			*dst = []class.Win32_Processor{{NumberOfLogicalProcessors: 4}}
		case *[]class.Win32_OperatingSystem:
			*dst = []class.Win32_OperatingSystem{{CSName: "SERVER", TotalVisibleMemorySize: 100, FreePhysicalMemory: 25}}
		case *[]class.Win32_Process:
			return errors.New("process provider unavailable")
		case *[]class.Win32_PerfFormattedData_PerfOS_Processor:
			*dst = []class.Win32_PerfFormattedData_PerfOS_Processor{{PercentProcessorTime: 60}}
		}
		return nil
	}}
	server := &winServer{ctx: context.Background(), conn: conn}
	require.NotEmpty(t, server.collectMetric(time.Now()))
	pts := server.collectObject()
	require.Len(t, pts, 1)
	require.Equal(t, "server", pts[0].GetTag("host"))
	require.Equal(t, 1, conn.closes)
}
