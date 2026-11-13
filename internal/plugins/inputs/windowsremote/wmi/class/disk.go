// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package class

import (
	"strings"

	"github.com/GuanceCloud/cliutils/point"
)

// nolint:stylecheck
type Win32_LogicalDisk struct {
	Name       string `wmi:"Name"`
	SystemName string `wmi:"SystemName"`
	FileSystem string `wmi:"FileSystem"`
	DriveType  int    `wmi:"DriveType"` // 只有3是本地磁盘，不需要采集网络磁盘/u盘 等等
	DeviceID   string `wmi:"DeviceID"`
	Size       uint64 `wmi:"Size"`      // 磁盘总大小
	FreeSpace  uint64 `wmi:"FreeSpace"` // 空余大小
}

func (disk *Win32_LogicalDisk) ToPoint() *point.Point {
	opts := point.DefaultMetricOptions()
	used := disk.Size - disk.FreeSpace
	percent := 0.0
	if disk.Size > 0 {
		percent = 100 * float64(used) / float64(disk.Size)
	}
	var kvs point.KVs
	kvs = kvs.AddTag("device", disk.DeviceID).
		AddTag("host", strings.ToLower(disk.SystemName)).
		AddTag("fstype", disk.FileSystem).
		Add("free", disk.FreeSpace).
		Add("total", disk.Size).
		Add("used", used).
		Add("used_percent", percent)
	return point.NewPoint("disk", kvs, opts...)
}

// Only select properties used by the collector; each property is read through COM.
type Win32_PerfFormattedData_PerfDisk_PhysicalDisk struct {
	Name                 string
	DiskReadBytesPersec  uint64
	DiskWriteBytesPersec uint64
}

func (perDisk *Win32_PerfFormattedData_PerfDisk_PhysicalDisk) ToPoint(host string) *point.Point {
	opts := point.DefaultMetricOptions()
	var kvs point.KVs
	kvs = kvs.AddTag("host", host).
		AddTag("name", "total").
		Add("read_bytes/sec", perDisk.DiskReadBytesPersec).
		Add("write_bytes/sec", perDisk.DiskWriteBytesPersec)

	return point.NewPoint("diskio", kvs, opts...)
}

// Raw byte and operation counters are cumulative despite their Persec names.
// The time counters accumulate 100 ns intervals; diskio reports milliseconds.
type Win32_PerfRawData_PerfDisk_PhysicalDisk struct {
	Name                 string
	DiskReadBytesPersec  uint64
	DiskWriteBytesPersec uint64
	DiskReadsPersec      uint32
	DiskWritesPersec     uint32
	PercentDiskReadTime  uint64
	PercentDiskWriteTime uint64
	PercentDiskTime      uint64
}

func (disk Win32_PerfRawData_PerfDisk_PhysicalDisk) KVs() point.KVs {
	var kvs point.KVs
	return kvs.Add("read_bytes", disk.DiskReadBytesPersec).
		Add("write_bytes", disk.DiskWriteBytesPersec).
		Add("reads", disk.DiskReadsPersec).Add("writes", disk.DiskWritesPersec).
		Add("read_time", disk.PercentDiskReadTime/10000).
		Add("write_time", disk.PercentDiskWriteTime/10000).
		Add("io_time", disk.PercentDiskTime/10000)
}
