// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package runtime

import "sync"

// hostCapacity is shared by containers from one list and read only when stats are collected.
type hostCapacity struct {
	once   sync.Once
	cores  int64
	memory int64
}

func (c *Container) hostStats(procMountPoint string, readCPU bool) *hostCapacity {
	h := c.host
	if h == nil {
		h = &hostCapacity{}
	}
	h.once.Do(func() {
		if readCPU {
			h.cores, _ = getCPUCores(procMountPoint)
		}
		h.memory, _ = getHostMemory(procMountPoint)
	})
	return h
}
