//go:build linux
// +build linux

package l7flow

import (
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

const (
	netDataSize64  = 64
	netDataSize128 = 128
	netDataSize256 = 256
	netDataSize512 = 512
	netDataSize1k  = 1024
	netDataSize2k  = 2048
	netDataSize4k  = 4096
)

var (
	netwrksyncPool64  = newNetDataPool(netDataSize64)
	netwrksyncPool128 = newNetDataPool(netDataSize128)
	netwrksyncPool256 = newNetDataPool(netDataSize256)
	netwrksyncPool512 = newNetDataPool(netDataSize512)
	netwrksyncPool1k  = newNetDataPool(netDataSize1k)
	netwrksyncPool2k  = newNetDataPool(netDataSize2k)
	netwrksyncPool4k  = newNetDataPool(netDataSize4k)
)

// Explicit free lists bound idle retention independently of GC cycles. Active
// event ownership is charged to the async/decoder budgets, never to this cache.
// Seven size classes retain at most 3.5 MiB altogether, with no shared
// accounting atomic in the per-event fast path.
const netDataPoolIdleBytes = 512 << 10

type netDataPool struct {
	size   int
	charge int64
	free   chan *comm.NetwrkData
}

func newNetDataPool(size int) *netDataPool {
	charge := ownedNetworkDataBytes + int64(size) + 64
	return &netDataPool{size: size, charge: charge, free: make(chan *comm.NetwrkData, int(netDataPoolIdleBytes/charge))}
}

func (p *netDataPool) get() *comm.NetwrkData {
	select {
	case data := <-p.free:
		return data
	default:
		return &comm.NetwrkData{Payload: make([]byte, 0, p.size)}
	}
}

func (p *netDataPool) put(data *comm.NetwrkData) {
	if cap(data.Payload) != p.size {
		return
	}
	select {
	case p.free <- data:
	default:
	}
}

func getNetwrkData(bufLen int) *comm.NetwrkData {
	switch {
	case bufLen <= netDataSize64:
		return netwrksyncPool64.get()
	case bufLen <= netDataSize128:
		return netwrksyncPool128.get()
	case bufLen <= netDataSize256:
		return netwrksyncPool256.get()
	case bufLen <= netDataSize512:
		return netwrksyncPool512.get()
	case bufLen <= netDataSize1k:
		return netwrksyncPool1k.get()
	case bufLen <= netDataSize2k:
		return netwrksyncPool2k.get()
	case bufLen <= netDataSize4k:
		return netwrksyncPool4k.get()
	default:
		return nil
	}
}

func putNetwrkData(data *comm.NetwrkData) {
	if data == nil {
		return
	}

	data = resetNetwrkData(data)

	switch {
	case cap(data.Payload) <= netDataSize64:
		netwrksyncPool64.put(data)
	case cap(data.Payload) <= netDataSize128:
		netwrksyncPool128.put(data)
	case cap(data.Payload) <= netDataSize256:
		netwrksyncPool256.put(data)
	case cap(data.Payload) <= netDataSize512:
		netwrksyncPool512.put(data)
	case cap(data.Payload) <= netDataSize1k:
		netwrksyncPool1k.put(data)
	case cap(data.Payload) <= netDataSize2k:
		netwrksyncPool2k.put(data)
	case cap(data.Payload) <= netDataSize4k:
		netwrksyncPool4k.put(data)
	default:
	}
}

func resetNetwrkData(data *comm.NetwrkData) *comm.NetwrkData {
	payload := data.Payload[:0]
	*data = comm.NetwrkData{Payload: payload}
	return data
}

func netDataPoolIdleSize() int64 {
	var total int64
	for _, p := range []*netDataPool{netwrksyncPool64, netwrksyncPool128, netwrksyncPool256, netwrksyncPool512, netwrksyncPool1k, netwrksyncPool2k, netwrksyncPool4k} {
		total += int64(len(p.free)) * p.charge
	}
	return total
}
