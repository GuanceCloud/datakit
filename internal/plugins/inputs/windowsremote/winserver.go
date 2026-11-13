// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package windowsremote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/windowsremote/wmi"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/windowsremote/wmi/class"
)

type wmiConnection interface {
	wmi.Queryer
	Close() error
}

type winServer struct {
	ip                     string
	user, pw               string
	host                   string
	conn                   wmiConnection
	CPU                    class.Win32_Processor
	CPUs                   []class.Win32_Processor
	ctx                    context.Context
	closed                 bool
	System                 class.Win32_OperatingSystem
	Disk                   []class.Win32_LogicalDisk
	Net                    []class.Win32_NetworkAdapterConfiguration
	Process                []class.Process
	cpuPercent             float64
	diskIOReadBytesPerSec  int64
	diskIOWriteBytesPerSec int64
	netRecvBytesPerSec     int64
	netSendBytesPerSec     int64
	tags                   map[string]string
	lock                   sync.Mutex
	logs                   logCursor
}

func (s *winServer) close() {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.closed = true
	s.disconnect()
}

func (s *winServer) idle() {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.disconnect()
}

func (s *winServer) disconnect() {
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

func (s *winServer) connect() error {
	if s.closed {
		return context.Canceled
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if s.conn != nil {
		return nil
	}
	conn, err := initWmiClient(s.ctx, s.ip, s.user, s.pw)
	if err != nil {
		return err
	}
	s.conn = conn
	return nil
}

func (s *winServer) collectObject() []*point.Point {
	s.lock.Lock()
	defer s.lock.Unlock()
	if err := s.connect(); err != nil {
		l.Warnf("WMI connect %s: %s", s.ip, err)
		return nil
	}
	if err := s.loadMetadata(); err != nil {
		l.Warnf("WMI metadata %s: %s", s.ip, err)
		s.disconnect()
		return nil
	}
	if err := s.collectInventory(); err != nil {
		l.Warnf("WMI inventory %s: %s", s.ip, err)
		s.disconnect()
	}
	return s.toObjectPoints()
}

func (s *winServer) toObjectPoints() []*point.Point {
	var pts []*point.Point
	//组建hostinfo.
	hostInfo := &HostInfo{
		HostMeta:               &HostMetaInfo{},
		CPU:                    make([]*CPUInfo, 0),
		Mem:                    &MemInfo{},
		Net:                    make([]*NetInfo, 0),
		Disk:                   make([]*DiskInfo, 0),
		cpuPercent:             s.cpuPercent,
		diskIOReadBytesPerSec:  s.diskIOReadBytesPerSec,
		diskIOWriteBytesPerSec: s.diskIOWriteBytesPerSec,
		netRecvBytesPerSec:     s.netRecvBytesPerSec,
		netSendBytesPerSec:     s.netSendBytesPerSec,
	}
	hostMeta := HostMetaInfo{
		HostName:        strings.ToLower(s.System.CSName),
		BootTime:        uint64(s.System.LastBootUpTime.UnixMilli() / 1000),
		OS:              "windows",
		Platform:        s.System.Caption,
		PlatformFamily:  "",
		PlatformVersion: fmt.Sprintf("%s (Build %s)", s.System.Version, s.System.BuildNumber),
		Kernel:          fmt.Sprintf("%s (Build %s)", s.System.Version, s.System.BuildNumber),
		Arch:            s.System.OSArchitecture,
	}

	hostInfo.HostMeta = &hostMeta

	used := s.System.TotalVisibleMemorySize - s.System.FreePhysicalMemory
	usedPercent := 0.0
	if s.System.TotalVisibleMemorySize > 0 {
		usedPercent = 100 * float64(used) / float64(s.System.TotalVisibleMemorySize)
	}
	mem := &MemInfo{
		MemoryTotal: s.System.TotalVisibleMemorySize * 1024,
		SwapTotal:   s.System.TotalVirtualMemorySize * 1024,
		usedPercent: usedPercent,
	}
	hostInfo.Mem = mem
	for _, cpu := range s.CPUs {
		hostInfo.CPU = append(hostInfo.CPU, &CPUInfo{
			Vendor: cpu.Manufacturer, Module: cpu.Name,
			Cores: int32(cpu.NumberOfLogicalProcessors), Mhz: float64(cpu.MaxClockSpeed),
			CacheSize: int32(cpu.L2CacheSize + cpu.L3CacheSize),
		})
	}
	for i, adapter := range s.Net {
		v4, v6, _ := classifyIPs(adapter.IPAddress)
		ip4, ip6 := "", ""
		if len(v4) > 0 {
			ip4 = v4[0]
		}
		if len(v6) > 0 {
			ip6 = v6[0]
		}
		net := &NetInfo{
			Index:        i,
			MTU:          0, //待定
			Name:         adapter.Description,
			HardwareAddr: "",
			Flags:        nil,
			IP4:          ip4,
			IP6:          ip6,
			IP4All:       v4,
			IP6All:       v6,
			Addrs:        adapter.IPAddress,
		}
		hostInfo.Net = append(hostInfo.Net, net)
	}
	total, usedTotal := uint64(0), uint64(0)
	for _, logicalDisk := range s.Disk {
		disk := &DiskInfo{
			Device:     logicalDisk.DeviceID,
			Total:      logicalDisk.Size,
			Fstype:     logicalDisk.FileSystem,
			MountPoint: logicalDisk.Name,
			Opts:       "",
		}
		total += logicalDisk.Size
		usedTotal += logicalDisk.Size - logicalDisk.FreeSpace
		hostInfo.Disk = append(hostInfo.Disk, disk)
	}

	diskUsedPercent := 0.0
	if total > 0 {
		diskUsedPercent = 100 * float64(usedTotal) / float64(total)
	}
	message := &HostObjectMessage{
		Host:       hostInfo,
		Collectors: nil,
		Config:     nil,
	}
	messageData, err := json.Marshal(message)
	if err != nil {
		l.Errorf("json marshal err:%s", err.Error())
		return nil
	}

	l.Debugf("messageData len: %d", len(messageData))
	var kvs point.KVs
	for k, v := range s.tags {
		kvs = kvs.AddTag(k, v)
	}
	kvs = kvs.Set("message", string(messageData)).
		Set("start_time", message.Host.HostMeta.BootTime*1000).
		Set("datakit_ver", datakit.Version).
		Set("cpu_usage", message.Host.cpuPercent).
		Set("mem_used_percent", message.Host.Mem.usedPercent).
		// Add("load", message.Host.load5, false, true).
		Set("disk_used_percent", diskUsedPercent).
		Set("diskio_read_bytes_per_sec", s.diskIOReadBytesPerSec).
		Set("diskio_write_bytes_per_sec", s.diskIOWriteBytesPerSec).
		Set("net_recv_bytes_per_sec", s.netRecvBytesPerSec).
		Set("net_send_bytes_per_sec", s.netSendBytesPerSec).
		// Add("logging_level", message.Host.loggingLevel, false, true).
		AddTag("name", message.Host.HostMeta.HostName).
		AddTag("os", message.Host.HostMeta.OS).
		Add("num_cpu", s.CPU.NumberOfLogicalProcessors).
		// AddTag("unicast_ip", message.Config.IP).
		Set("disk_total", total).
		AddTag("arch", message.Host.HostMeta.Arch).
		AddTag("host", s.host).
		AddTag("ip", s.ip)
	opts := point.DefaultObjectOptions()
	pt := point.NewPoint(hostobjectMeasurement, kvs, opts...)
	pt.SetTime(ntp.Now())
	pts = append(pts, pt)

	for _, p := range s.Process {
		pts = append(pts, p.ToPoint(s.tags))
	}
	l.Debugf("toObjectPoints pts %d", len(pts))
	return pts
}

func (s *winServer) loadMetadata() error {
	cpus, err := wmi.QueryProcessors(s.conn)
	if err != nil {
		return err
	}
	systems, err := wmi.QueryOperatingSystem(s.conn)
	if err != nil {
		return err
	}
	s.CPUs, s.CPU = cpus, cpus[0]
	s.CPU.NumberOfLogicalProcessors = 0
	for _, cpu := range cpus {
		s.CPU.NumberOfLogicalProcessors += cpu.NumberOfLogicalProcessors
	}
	s.System = systems[0]
	s.host = strings.ToLower(s.System.CSName)
	return nil
}

func (s *winServer) collectInventory() error {
	var networkErr, diskErr, processErr error
	s.Net, networkErr = wmi.QueryNetworkAdapterConfiguration(s.conn)
	s.Disk, diskErr = wmi.QueryDisk(s.conn)
	s.Process, processErr = wmi.QueryProcess(s.conn)
	return errors.Join(networkErr, diskErr, processErr)
}

func (s *winServer) collectMetric(now time.Time) []*point.Point {
	s.lock.Lock()
	defer s.lock.Unlock()
	if err := s.connect(); err != nil {
		l.Warnf("WMI connect %s: %s", s.ip, err)
		return nil
	}
	if s.host == "" {
		if err := s.loadMetadata(); err != nil {
			l.Warnf("WMI inventory %s: %s", s.ip, err)
			s.disconnect()
			return nil
		}
	}
	var pts []*point.Point
	var queryErr error
	defer func() {
		if queryErr != nil {
			s.disconnect()
		}
	}()
	// cpu
	perCPU, err := wmi.QueryPerfOSProcessor(s.conn)
	if err != nil {
		queryErr = err
		l.Errorf("wmi query percpu error: %s", err)
	} else {
		s.cpuPercent = float64(perCPU[0].PercentProcessorTime)
		pts = append(pts, perCPU[0].ToPoint(s.host, &s.CPU))
	}
	// disk
	disks, err := wmi.QueryDisk(s.conn)
	if err != nil {
		queryErr = err
		l.Errorf("wmi query disk error: %s", err)
	} else {
		s.Disk = disks
		for _, disk := range disks {
			pts = append(pts, disk.ToPoint())
		}
	}
	// diskio
	diskIOs, err := wmi.QueryPerOSDisk(s.conn)
	if err != nil {
		queryErr = err
		l.Warnf("WMI diskio %s: %s", s.ip, err)
	}
	rawDisks, rawErr := wmi.QueryRawDisk(s.conn)
	if rawErr != nil {
		queryErr = rawErr
		l.Warnf("WMI raw diskio %s: %s", s.ip, rawErr)
	}
	diskReadPerSec, diskWritePerSec := int64(0), int64(0)
	for _, diskio := range diskIOs {
		diskReadPerSec += int64(diskio.DiskReadBytesPersec)
		diskWritePerSec += int64(diskio.DiskWriteBytesPersec)
		pt := diskio.ToPoint(s.host)
		for _, raw := range rawDisks {
			if raw.Name == diskio.Name {
				pt.SetKVs(raw.KVs()...)
				break
			}
		}
		pts = append(pts, pt)
	}
	s.diskIOReadBytesPerSec = diskReadPerSec
	s.diskIOWriteBytesPerSec = diskWritePerSec
	// mem.
	system, err := wmi.QueryOperatingSystem(s.conn)
	if err != nil {
		queryErr = err
		l.Errorf("wmi query system error: %s", err)
	} else {
		s.System = system[0]
		pts = append(pts, system[0].ToMemPoint(s.host))
	}
	// net.
	netSendSec, netRecvSec := int64(0), int64(0)
	networks, err := wmi.QueryNetworkInterfaces(s.conn)
	if err != nil {
		queryErr = err
		l.Warnf("WMI network %s: %s", s.ip, err)
	} else {
		for _, network := range networks {
			netSendSec += int64(network.BytesSentPersec)
			netRecvSec += int64(network.BytesReceivedPersec)
			pts = append(pts, network.ToPoint(s.host))
		}
	}

	s.netSendBytesPerSec = netSendSec
	s.netRecvBytesPerSec = netRecvSec
	// -- 设置统一的时间
	for _, pt := range pts {
		pt.SetTime(now)
		if len(s.tags) > 0 {
			var kvs point.KVs
			for k, v := range s.tags {
				kvs = kvs.AddTag(k, v)
			}
			pt.SetKVs(kvs...)
		}
	}
	l.Debugf("collect metric len=%d", len(pts))
	return pts
}

func (s *winServer) collectLog(feed func([]*point.Point) error) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if err := s.connect(); err != nil {
		l.Warnf("WMI connect %s: %s", s.ip, err)
		return
	}
	err := s.logs.collect(time.Now(), func(from, until time.Time, first, last uint64) ([]class.Win32_NTLogEvent, error) {
		events, err := wmi.QueryLogEvent(s.conn, from, until, first, last)
		if err != nil && !errors.Is(err, wmi.ErrResultLimit) {
			s.disconnect()
		}
		return events, err
	}, feed, s.tags)
	if err != nil {
		l.Warnf("WMI logging %s: %s", s.ip, err)
	}
}

func classifyIPs(ips []string) (ipv4s []string, ipv6s []string, invalidIPs []string) {
	for _, ip := range ips {
		parsedIP := net.ParseIP(ip)
		if parsedIP == nil {
			invalidIPs = append(invalidIPs, ip)
			continue
		}

		// 检查是IPv4还是IPv6
		if parsedIP.To4() != nil {
			ipv4s = append(ipv4s, ip)
		} else {
			ipv6s = append(ipv6s, ip)
		}
	}

	return
}
