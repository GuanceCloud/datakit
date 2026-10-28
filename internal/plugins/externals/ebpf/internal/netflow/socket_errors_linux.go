// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package netflow

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

const socketErrorBatchRows = 256

type socketFailureDrain struct {
	lookupAttr flowLookupAttr
	next       socketErrorKey
	read       func(*ebpf.Map, bool) (int, error)
	disabled   bool
	cursor     socketErrorKey
	keys       [socketErrorBatchRows]socketErrorKey
	values     [socketErrorBatchRows]failedConnectC
	attr       flowBatchAttr
}

// Immutable samples can be claimed atomically. No per-event lookup/delete pair,
// reflection allocation or second unbounded userspace queue is required.
func (d *socketFailureDrain) batch(mp *ebpf.Map, first bool) (int, error) {
	d.attr = flowBatchAttr{MapFD: uint32(mp.FD()), Count: socketErrorBatchRows,
		OutBatch: uint64(uintptr(unsafe.Pointer(&d.cursor))), Keys: uint64(uintptr(unsafe.Pointer(&d.keys[0]))), Values: uint64(uintptr(unsafe.Pointer(&d.values[0])))}
	if !first {
		d.attr.InBatch = d.attr.OutBatch
	}
	_, _, errno := unix.Syscall(unix.SYS_BPF, unix.BPF_MAP_LOOKUP_AND_DELETE_BATCH, uintptr(unsafe.Pointer(&d.attr)), unsafe.Sizeof(d.attr))
	runtime.KeepAlive(d)
	runtime.KeepAlive(mp)
	// The UAPI can return a successfully claimed prefix with an error.
	// EFAULT leaves output untrustworthy; unsupported preflight leaves Count
	// unchanged. Never discard a reported partial prefix on ENOSPC.
	if errno == unix.EFAULT || errno != 0 && errno != unix.ENOENT && errno != unix.ENOSPC && d.attr.Count == socketErrorBatchRows {
		return 0, errno
	}
	if d.attr.Count > socketErrorBatchRows {
		return 0, unix.EOVERFLOW
	}
	if errno == unix.ENOENT {
		return int(d.attr.Count), ebpf.ErrKeyNotExist
	}
	if errno != 0 {
		return int(d.attr.Count), errno
	}
	return int(d.attr.Count), nil
}

func (d *socketFailureDrain) drain(mp *ebpf.Map, name string, consume func(failedConnectC)) {
	if d.disabled {
		d.iterator(mp, name, consume)
		return
	}
	delivered := 0
	read := d.read
	if read == nil {
		read = d.batch
	}
	for first := true; delivered < int(mp.MaxEntries()); first = false {
		n, err := read(mp, first)
		if n < 0 || n > len(d.values) || errors.Is(err, unix.EFAULT) {
			exporter.IncBPFMapObserveError(componentID, name, "claim_batch")
			return
		}
		for i := 0; i < n; i++ {
			consume(d.values[i])
		}
		delivered += n
		if errors.Is(err, ebpf.ErrKeyNotExist) {
			return
		}
		if err != nil {
			if flowBatchFallback(err) {
				d.disabled = true
				d.iterator(mp, name, consume)
			} else {
				exporter.IncBPFMapObserveError(componentID, name, "claim_batch")
			}
			return
		}
		if n == 0 {
			exporter.IncBPFMapObserveError(componentID, name, "claim_empty_batch")
			return
		}
	}
}

// Legacy kernels use the same stable native buffers. Prefetch the successor
// while the current immutable key still exists, then claim by successful delete.
// There is no reflective iterator or temporary map of every pending sample.
func (d *socketFailureDrain) mapOp(mp *ebpf.Map, op uintptr, key, value unsafe.Pointer) error {
	d.lookupAttr = flowLookupAttr{MapFD: uint32(mp.FD()), Key: uint64(uintptr(key)), Value: uint64(uintptr(value))}
	_, _, errno := unix.Syscall(unix.SYS_BPF, op, uintptr(unsafe.Pointer(&d.lookupAttr)), unsafe.Sizeof(d.lookupAttr))
	runtime.KeepAlive(d)
	runtime.KeepAlive(mp)
	if errno == unix.ENOENT {
		return ebpf.ErrKeyNotExist
	}
	if errno != 0 {
		return errno
	}
	return nil
}

func (d *socketFailureDrain) iterator(mp *ebpf.Map, name string, consume func(failedConnectC)) {
	if err := d.mapOp(mp, unix.BPF_MAP_GET_NEXT_KEY, nil, unsafe.Pointer(&d.cursor)); err != nil {
		if !errors.Is(err, ebpf.ErrKeyNotExist) {
			exporter.IncBPFMapObserveError(componentID, name, "next_key")
		}
		return
	}
	for attempts := uint32(0); attempts < mp.MaxEntries(); attempts++ {
		err := d.mapOp(mp, unix.BPF_MAP_LOOKUP_ELEM, unsafe.Pointer(&d.cursor), unsafe.Pointer(&d.values[0]))
		if err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
			exporter.IncBPFMapObserveError(componentID, name, "lookup")
			return
		}
		nextErr := d.mapOp(mp, unix.BPF_MAP_GET_NEXT_KEY, unsafe.Pointer(&d.cursor), unsafe.Pointer(&d.next))
		if nextErr != nil && !errors.Is(nextErr, ebpf.ErrKeyNotExist) {
			exporter.IncBPFMapObserveError(componentID, name, "next_key")
			return
		}
		if err == nil {
			if err := d.mapOp(mp, unix.BPF_MAP_DELETE_ELEM, unsafe.Pointer(&d.cursor), nil); err == nil {
				consume(d.values[0])
			} else if !errors.Is(err, ebpf.ErrKeyNotExist) {
				exporter.IncBPFMapObserveError(componentID, name, "delete")
				return
			}
		}
		if nextErr != nil {
			return
		}
		d.cursor = d.next
	}
}

type socketFailureSource struct {
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func (s *socketFailureSource) Close() {
	if s != nil {
		s.once.Do(func() { s.cancel(); <-s.done })
	}
}

// Start before data probes attach. Error draining must not wait for flow table
// scans, namespace proc reads, offset initialization or an output backlog.
func (tracer *NetFlowTracer) startSocketFailures(rt *bpfutil.Runtime) error {
	if tracer.socketFailures != nil {
		return nil
	}
	tcp, tcpErr := rt.LookupMap("bpfmap_connect_failures")
	udp, udpErr := rt.LookupMap("bpfmap_udp_errors")
	if tcpErr != nil || udpErr != nil {
		return nil
	}
	for _, mp := range []*ebpf.Map{tcp, udp} {
		if mp.KeySize() != uint32(unsafe.Sizeof(socketErrorKey{})) || mp.ValueSize() != uint32(unsafe.Sizeof(failedConnectC{})) {
			return errors.New("unexpected socket error map ABI")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	source := &socketFailureSource{cancel: cancel, done: make(chan struct{})}
	tracer.socketFailures = source
	go func() {
		defer close(source.done)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		drains := [2]socketFailureDrain{}
		var recent [1024]failedConnectC
		drain := func() {
			count := 0
			drains[0].drain(tcp, "bpfmap_connect_failures", func(v failedConnectC) {
				recent[count%len(recent)] = v
				count++
				tracer.observeSocketFailure(v, false)
			})
			if count > 0 {
				n := min(count, len(recent))
				values := make([]FailedConnect, 0, n)
				for i := count - n; i < count; i++ {
					v := recent[i%len(recent)]
					info := ReadConnInfo(&v.Conn, [4]uint32{}, 0)
					values = append(values, FailedConnect{v.Start, v.End, info.Pid, info.Netns, U32BEToIP(info.Daddr, !ConnAddrIsIPv4(info.Meta)).String(), info.Dport, v.Errno, syscall.Errno(-v.Errno).Error()})
				}
				publishSocketFailures(values)
			}
			drains[1].drain(udp, "bpfmap_udp_errors", func(v failedConnectC) { tracer.observeSocketFailure(v, true) })
		}
		for {
			select {
			case <-ticker.C:
				drain()
			case <-ctx.Done():
				drain()
				return
			}
		}
	}()
	return nil
}

// Publish a fresh immutable backing; diagnostics JSON can retain the old one
// after releasing its read lock. The fast reader is the only history writer.
func publishSocketFailures(values []FailedConnect) {
	diagnosticCache.Lock()
	defer diagnosticCache.Unlock()
	old := diagnosticCache.State.Evidence.ConnectFailures
	keep := min(len(old), max(0, 1024-len(values)))
	next := make([]FailedConnect, 0, keep+len(values))
	next = append(next, old[len(old)-keep:]...)
	next = append(next, values...)
	diagnosticCache.State.Evidence.ConnectFailures = next
}
