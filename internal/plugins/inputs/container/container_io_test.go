// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/container/runtime"
)

func TestBlockIOFields(t *testing.T) {
	for _, tc := range []struct {
		top         runtime.ContainerTop
		read, write interface{}
	}{
		{},
		{top: runtime.ContainerTop{BlockIOAvailable: true}, read: int64(0), write: int64(0)},
		{top: runtime.ContainerTop{BlockIOAvailable: true, BlockRead: 12}, read: int64(12), write: int64(0)},
		{top: runtime.ContainerTop{BlockRead: 12}, read: int64(12)},
		{top: runtime.ContainerTop{BlockWrite: 34}, write: int64(34)},
		{top: runtime.ContainerTop{BlockRead: 12, BlockWrite: 34}, read: int64(12), write: int64(34)},
	} {
		pt := point.NewPoint(containerMeasurement, buildTopKVs(&tc.top))
		require.Equal(t, tc.read, pt.Get("block_read_byte"))
		require.Equal(t, tc.write, pt.Get("block_write_byte"))
	}
}

func TestBlockIOPreservesOtherFields(t *testing.T) {
	for _, top := range []runtime.ContainerTop{
		{CPUPercent: 25, CPUUsageMillicores: 250, CPULimitMillicores: 1000, CPUCores: 4,
			MemoryWorkingSet: 1024, MemoryLimitInBytes: 4096, MemoryCapacity: 8192,
			NetworkRcvd: 123, NetworkSent: 456},
		{CPUUsageMissing: true, CPUCapacityMissing: true, MemoryUsageMissing: true},
	} {
		before := buildTopKVs(&top)
		top.BlockIOAvailable = true
		top.BlockRead, top.BlockWrite = 12, 34
		after := buildTopKVs(&top).Del("block_read_byte").Del("block_write_byte")
		require.Equal(t, before, after, "I/O availability must not change CPU, memory, or network fields")
	}
}
