//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"
)

const flowBatchRows = 256

// The kernel's __aligned_u64 fields keep the same offsets on i386 and amd64.
type flowBatchAttr struct {
	InBatch, OutBatch, Keys, Values uint64
	Count, MapFD                    uint32
	ElemFlags, Flags                uint64
}

var (
	_ [56 - unsafe.Sizeof(flowBatchAttr{})]byte
	_ [unsafe.Sizeof(flowBatchAttr{}) - 56]byte
	_ [32 - unsafe.Offsetof(flowBatchAttr{}.Count)]byte
	_ [unsafe.Offsetof(flowBatchAttr{}.Count) - 32]byte
	_ [40 - unsafe.Offsetof(flowBatchAttr{}.ElemFlags)]byte
	_ [unsafe.Offsetof(flowBatchAttr{}.ElemFlags) - 40]byte
)

type flowLookupAttr struct {
	MapFD             uint32
	Pad               uint32
	Key, Value, Flags uint64
}

var (
	_ [32 - unsafe.Sizeof(flowLookupAttr{})]byte
	_ [unsafe.Sizeof(flowLookupAttr{}) - 32]byte
	_ [8 - unsafe.Offsetof(flowLookupAttr{}.Key)]byte
	_ [unsafe.Offsetof(flowLookupAttr{}.Key) - 8]byte
)

func readKernelMap(mp *ebpf.Map, b *kernelFlowBatch, command uintptr, key, value unsafe.Pointer) error {
	b.lookupAttr = flowLookupAttr{MapFD: uint32(mp.FD()), Key: uint64(uintptr(key)), Value: uint64(uintptr(value))}
	_, _, errno := unix.Syscall(unix.SYS_BPF, command, uintptr(unsafe.Pointer(&b.lookupAttr)), unsafe.Sizeof(b.lookupAttr))
	runtime.KeepAlive(b)
	runtime.KeepAlive(mp)
	if errno == unix.ENOENT {
		return ebpf.ErrKeyNotExist
	}
	if errno != 0 {
		return errno
	}
	return nil
}

func lookupKernelFlow(mp *ebpf.Map, b *kernelFlowBatch, key, value unsafe.Pointer) error {
	return readKernelMap(mp, b, unix.BPF_MAP_LOOKUP_ELEM, key, value)
}

// All syscall buffers and its opaque cursor belong to this heap object. Native
// map layouts avoid v0.11's per-batch allocation and reflection of private fields.
type kernelFlowBatch struct {
	read             func(*ebpf.Map, *kernelFlowBatch, bool) (int, error)
	rowKey           flowKey
	faultKey         faultKey
	rowRaw, rowAfter flowSnapshot
	lookupAttr       flowLookupAttr
	keys             [flowBatchRows]flowKey
	values           [flowBatchRows]kernelFlowSnapshot
	cursor           flowKey
	attr             flowBatchAttr
	disabled         bool
}

func readKernelFlowBatch(mp *ebpf.Map, b *kernelFlowBatch, first bool) (int, error) {
	b.attr = flowBatchAttr{MapFD: uint32(mp.FD()), Count: flowBatchRows,
		OutBatch: uint64(uintptr(unsafe.Pointer(&b.cursor))),
		Keys:     uint64(uintptr(unsafe.Pointer(&b.keys[0]))), Values: uint64(uintptr(unsafe.Pointer(&b.values[0])))}
	if !first {
		b.attr.InBatch = b.attr.OutBatch
	}
	_, _, errno := unix.Syscall(unix.SYS_BPF, unix.BPF_MAP_LOOKUP_BATCH, uintptr(unsafe.Pointer(&b.attr)), unsafe.Sizeof(b.attr))
	runtime.KeepAlive(b)
	runtime.KeepAlive(mp)
	if errno != 0 && errno != unix.ENOENT {
		return 0, errno
	}
	if b.attr.Count > flowBatchRows {
		return 0, fmt.Errorf("invalid flow batch count %d", b.attr.Count)
	}
	if errno == unix.ENOENT {
		return int(b.attr.Count), ebpf.ErrKeyNotExist
	}
	return int(b.attr.Count), nil
}

func flowBatchFallback(err error) bool {
	return errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.ENOSPC)
}

func (s kernelFlowStore) scanBatches(visit func(flowKey, flowSnapshot) error) (uint32, error) {
	b := s.batch
	b.cursor = flowKey{}
	read := b.read
	if read == nil {
		read = readKernelFlowBatch
	}
	var count uint32
	for first := true; ; first = false {
		n, err := read(s.mp, b, first)
		if err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
			return count, err
		}
		if n < 0 || n > flowBatchRows {
			return count, fmt.Errorf("invalid flow batch count %d", n)
		}
		if n == 0 && err == nil {
			return count, errors.New("flow batch returned no rows without end of map")
		}
		for i := 0; i < n; i++ {
			count++
			if count > 4*s.capacity() {
				return count, errors.New("flow batch traversal exceeded its scan budget")
			}
			var raw flowSnapshot
			*(*kernelFlowSnapshot)(unsafe.Pointer(&raw)) = b.values[i]
			if err := s.visitSnapshot(b.keys[i], raw, visit); err != nil {
				return count, err
			}
		}
		if errors.Is(err, ebpf.ErrKeyNotExist) {
			return count, nil
		}
	}
}
