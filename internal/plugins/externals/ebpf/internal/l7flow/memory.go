//go:build linux

package l7flow

import (
	"unsafe"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

const flowPipeMemoryLimit = 128 << 20
const flowPipeBaseBytes = int64(unsafe.Sizeof(FlowPipe{}))
const ownedNetworkDataBytes = int64(unsafe.Sizeof(comm.NetwrkData{}))

func (pipe *FlowPipe) reconcileMemoryBudget() bool {
	if pipe.budget == nil {
		return true
	}
	used := flowPipeBaseBytes
	used += pipe.sort.sourceIndexBytes() + pipe.sort.bufferedBytes() + int64(cap(pipe.sort.li))*int64(unsafe.Sizeof((*comm.NetwrkData)(nil)))
	for _, d := range pipe.detectRecords {
		if d != nil {
			used += ownedNetworkDataBytes + int64(cap(d.Payload))
		}
	}
	for _, b := range pipe.detectPrefix {
		used += int64(cap(b))
	}
	if d, ok := pipe.Decoder.(interface{ BufferedBytes() int }); ok {
		used += int64(d.BufferedBytes())
	}
	delta := used - pipe.memoryBytes
	if pipe.budget.Add(delta) <= flowPipeMemoryLimit {
		pipe.memoryBytes = used
		return true
	}
	pipe.budget.Add(-delta)
	pipe.releaseQueuedDataLocked()
	pipe.desynchronized = true
	pipe.Decoder = nil
	pipe.detectRecords = nil
	pipe.detectPrefix = [2][]byte{}
	pipe.budget.Add(flowPipeBaseBytes - pipe.memoryBytes)
	pipe.memoryBytes = flowPipeBaseBytes
	pipe.Proto = 0
	pipe.detecTimes = 0
	exporter.IncBPFEventDrop("l7flow", "decoder", "memory_limit")
	return false
}
