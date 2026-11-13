// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package wmi

import (
	"fmt"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/windowsremote/wmi/class"
)

type Queryer interface {
	Query(string, interface{}, ...interface{}) error
}

func QueryProcessors(service Queryer) (cpus []class.Win32_Processor, err error) {
	err = service.Query(CreateQuery(&cpus, ""), &cpus)
	if err == nil && len(cpus) == 0 {
		err = fmt.Errorf("processors are empty")
	}
	return
}

func QueryOperatingSystem(service Queryer) (systems []class.Win32_OperatingSystem, err error) {
	err = service.Query(CreateQuery(&systems, ""), &systems)
	if err == nil && len(systems) == 0 {
		err = fmt.Errorf("operating system is empty")
	}
	return
}

func QueryNetworkAdapterConfiguration(service Queryer) (networks []class.Win32_NetworkAdapterConfiguration, err error) {
	err = service.Query(CreateQuery(&networks, "WHERE IPEnabled = TRUE"), &networks)
	return
}

func QueryNetworkInterfaces(service Queryer) (networks []class.Win32_PerfFormattedData_Tcpip_NetworkInterface, err error) {
	// Performance instance names can differ from adapter descriptions.
	err = service.Query(CreateQuery(&networks, ""), &networks)
	return
}

func QueryDisk(service Queryer) (disks []class.Win32_LogicalDisk, err error) {
	err = service.Query(CreateQuery(&disks, "WHERE DriveType = 3"), &disks)
	return
}

func QueryPerOSDisk(service Queryer) (disks []class.Win32_PerfFormattedData_PerfDisk_PhysicalDisk, err error) {
	err = service.Query(CreateQuery(&disks, "WHERE Name = '_Total'"), &disks)
	return
}

func QueryRawDisk(service Queryer) (disks []class.Win32_PerfRawData_PerfDisk_PhysicalDisk, err error) {
	err = service.Query(CreateQuery(&disks, "WHERE Name = '_Total'"), &disks)
	return
}

func QueryPerfOSProcessor(service Queryer) (processors []class.Win32_PerfFormattedData_PerfOS_Processor, err error) {
	err = service.Query(CreateQuery(&processors, "WHERE Name = '_Total'"), &processors)
	if err == nil && len(processors) == 0 {
		err = fmt.Errorf("processor counters are empty")
	}
	return
}

func QueryProcess(service Queryer) (processes []class.Process, err error) {
	var entries []class.Win32_Process
	if err = service.Query(CreateQuery(&entries, ""), &entries); err != nil {
		return
	}
	var counters []class.Win32_PerfFormattedData_PerfProc_Process
	if err = service.Query(CreateQuery(&counters, ""), &counters); err != nil {
		return
	}
	byPID := make(map[uint32]class.Win32_PerfFormattedData_PerfProc_Process, len(counters))
	for _, counter := range counters {
		byPID[counter.IDProcess] = counter
	}
	for _, entry := range entries {
		if entry.ProcessId == 0 {
			continue
		} // Idle is not a process object.
		processes = append(processes, class.Process{Win32_Process: entry, Win32_PerfFormattedData_PerfProc_Process: byPID[entry.ProcessId]})
	}
	return
}

func QueryLogEvent(service Queryer, from, until time.Time, first, last uint64) (events []class.Win32_NTLogEvent, err error) {
	const dmtfUTC = "20060102150405.000000+000"
	where := fmt.Sprintf("WHERE TimeGenerated >= '%s' AND TimeGenerated < '%s'", from.UTC().Format(dmtfUTC), until.UTC().Format(dmtfUTC))
	where += fmt.Sprintf(" AND RecordNumber >= %d AND RecordNumber <= %d", first, last-1)
	err = service.Query(CreateQuery(&events, where), &events)
	return
}
