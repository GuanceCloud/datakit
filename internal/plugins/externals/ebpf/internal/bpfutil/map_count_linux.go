//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package bpfutil

import (
	"errors"
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"
)

type mapKeyAttr struct {
	fd, pad          uint32
	key, next, flags uint64
}

// MapEntryCounter counts keys without copying values or allocating per row.
// A failed or rotating traversal must not publish a partial occupancy sample.
type MapEntryCounter struct {
	previous, next []byte
	attr           mapKeyAttr
}

func (c *MapEntryCounter) Count(mp *ebpf.Map) (uint32, error) {
	size := int(mp.KeySize())
	if size < 1 || size > 4096 {
		return 0, fmt.Errorf("invalid map key size %d", size)
	}
	if len(c.previous) != size {
		c.previous = make([]byte, size)
		c.next = make([]byte, size)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	var count uint32
	for first := true; ; first = false {
		c.attr = mapKeyAttr{fd: uint32(mp.FD()), next: uint64(uintptr(unsafe.Pointer(&c.next[0])))}
		if !first {
			c.attr.key = uint64(uintptr(unsafe.Pointer(&c.previous[0])))
		}
		_, _, errno := unix.Syscall(unix.SYS_BPF, unix.BPF_MAP_GET_NEXT_KEY, uintptr(unsafe.Pointer(&c.attr)), unsafe.Sizeof(c.attr))
		runtime.KeepAlive(c)
		runtime.KeepAlive(mp)
		if errno == unix.ENOENT {
			return count, nil
		}
		if errno != 0 {
			return 0, errno
		}
		count++
		if uint64(count) > 4*uint64(mp.MaxEntries()) {
			return 0, errors.New("map key count exceeded traversal budget")
		}
		if count%1024 == 0 && time.Now().After(deadline) {
			return 0, errors.New("map key count exceeded time budget")
		}
		c.previous, c.next = c.next, c.previous
	}
}
